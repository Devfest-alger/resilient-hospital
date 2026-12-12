import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '../../api/client'
import { approveRequest, HOSPITAL_LIST_KEY, inviteHospital, listHospitals, refuseRequest, type Invitation, type JoinRequest } from '../../api/hospitals'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { Cell, WorkList, type Column } from '../../components/WorkList/WorkList'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { actionError } from '../inbox/actionError'
import beds from '../beds/Beds.module.css'
import list from '../work-list/WorkListScreen.module.css'
import { groupFingerprint, HOSPITAL_NAME, matchesSpoken, minutesLeft, SPOKEN } from './hospitals'
import styles from './Admin.module.css'

// #182: new hospitals, for the administrator at the gateway. Invite one (a
// code for one name, 30 minutes, once), then read each join request as text
// and approve it, after the new hospital has read the start of its
// fingerprint by phone, or refuse it. The gateway checks everything again:
// the fingerprint of the bytes it holds, and that the list only adds that
// hospital. GET /api/hospitals, POST /api/hospitals/invitations,
// POST /api/hospitals/requests/{at}/{id}/approve | refuse.

export function Hospitals() {
  const { t } = useLanguage()
  const client = useQueryClient()
  const view = useQuery({ queryKey: HOSPITAL_LIST_KEY, queryFn: listHospitals, refetchInterval: 10_000 })
  const [name, setName] = useState('')
  const [tried, setTried] = useState(false)
  const [invitation, setInvitation] = useState<(Invitation & { minutes: number }) | null>(null)
  const [selected, setSelected] = useState<string | null>(null)
  const [spoken, setSpoken] = useState('')

  const data = view.data
  const requests = data?.requests ?? []
  const key = (r: JoinRequest) => `${r.at}/${r.id}`
  const request = requests.find((r) => key(r) === selected) ?? null
  const done = () => client.invalidateQueries({ queryKey: HOSPITAL_LIST_KEY })

  const invite = useMutation({ mutationFn: (n: string) => inviteHospital(n), onSuccess: (i) => setInvitation({ ...i, minutes: minutesLeft(i.expires, new Date()) }) })
  const approve = useMutation({ mutationFn: approveRequest, onSuccess: done })
  const refuse = useMutation({ mutationFn: refuseRequest, onSuccess: done })

  const nameError = !HOSPITAL_NAME.test(name.trim()) ? t('hospitals.nameBad') : undefined
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setTried(true)
    if (!nameError) invite.mutate(name.trim())
  }
  const pick = (k: string) => {
    setSelected(k)
    setSpoken('')
    approve.reset()
    refuse.reset()
  }

  const errorText = (e: unknown) =>
    e instanceof ApiError && (e.code === 'refused' || e.code === 'invalid') ? e.message : e ? t(actionError(e)) : ''
  const signedBy = (r: JoinRequest) => t('hospitals.signed', { n: r.signed_by.length, need: r.need, who: r.signed_by.join(', ') || '—' })
  const state = (r: JoinRequest) =>
    r.state === 'proposed' ? t(r.answer === 'accepted' ? 'hospitals.state.accepted' : 'hospitals.state.rejected') : t(`hospitals.state.${r.state}` as TextKey)
  const signedHere = (r: JoinRequest) => Boolean(data && r.signed_by.includes(data.here))

  const columns: Column<JoinRequest>[] = [
    { key: 'name', title: t('hospitals.col.name'), width: '170px', cell: (r) => <Cell main={r.name} sub={t('hospitals.atDoor', { h: r.at })} weight="strong" /> },
    { key: 'address', title: t('hospitals.col.address'), width: '170px', cell: (r) => <Cell main={r.address} sub={r.range} /> },
    { key: 'signed', title: t('hospitals.col.signed'), width: 'minmax(0, 1fr)', cell: (r) => <Cell main={signedBy(r)} /> },
    { key: 'state', title: t('hospitals.col.state'), width: '150px', cell: (r) => <Cell main={state(r)} weight="strong" /> },
  ]

  return (
    <div className={list.screen}>
      <div className={styles.body}>
        <section className={list.list} aria-labelledby="requests">
          <div className={styles.head}>
            <SectionLabel number="01" id="requests" title={t('hospitals.requests')} count={String(requests.length)} />
          </div>
          {data && <p className={beds.sub}>{t('hospitals.trusted', { version: data.version, list: data.hospitals.join(', ') })}</p>}
          <WorkList label={t('hospitals.requests')} rows={requests} columns={columns} rowKey={key} selected={selected} onSelect={pick} empty={view.isPending ? '' : t('hospitals.empty')} />
          {view.error && (
            <p className={beds.error} role="alert">
              {errorText(view.error)}
            </p>
          )}

          {request && (
            <div className={styles.summary} aria-live="polite">
              <p className={beds.strong}>{t('hospitals.asks', { name: request.name, h: request.at })}</p>
              <p className={beds.sub}>{t('hospitals.addressLine', { address: request.address, range: request.range })}</p>
              <p className={beds.sub}>{t('hospitals.fingerprint')}</p>
              <p className={styles.code} dir="ltr">
                {groupFingerprint(request.fingerprint)}
              </p>
              <p className={beds.sub}>{signedBy(request)} · {t('hospitals.maySign', { who: request.signers.join(', ') })}</p>
              <p className={beds.strong}>{state(request)}{request.state === 'proposed' && request.position ? ` · ${t('hospitals.position', { n: request.position })}` : ''}</p>
              {request.state === 'pending' && !signedHere(request) && (
                <form
                  className={styles.form}
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (matchesSpoken(request.fingerprint, spoken)) approve.mutate(request)
                  }}
                >
                  <Field id="spoken" label={t('hospitals.spoken', { n: SPOKEN })} value={spoken} dir="ltr" autoComplete="off" onChange={(e) => setSpoken(e.target.value)} />
                  {(approve.error || refuse.error) && (
                    <p className={beds.error} role="alert">
                      {errorText(approve.error ?? refuse.error)}
                    </p>
                  )}
                  <div className={beds.actions}>
                    <Button type="submit" disabled={!matchesSpoken(request.fingerprint, spoken) || approve.isPending}>
                      {t('hospitals.approve')}
                    </Button>
                    <Button type="button" kind="danger" disabled={refuse.isPending} onClick={() => refuse.mutate(request)}>
                      {t('hospitals.refuse')}
                    </Button>
                  </div>
                </form>
              )}
              {request.state === 'pending' && signedHere(request) && <p className={beds.sub}>{t('hospitals.signedHere')}</p>}
            </div>
          )}
        </section>

        <aside className={beds.detail} aria-labelledby="invite">
          <SectionLabel number="02" id="invite" title={t('hospitals.invite')} />
          <form className={styles.form} onSubmit={submit} noValidate>
            <Field id="hospital-name" label={t('hospitals.name')} value={name} placeholder="D" dir="ltr" onChange={(e) => setName(e.target.value)} error={tried ? nameError : undefined} />
            {invite.error && (
              <p className={beds.error} role="alert">
                {errorText(invite.error)}
              </p>
            )}
            <div className={beds.actions}>
              <Button type="submit" disabled={invite.isPending}>
                {t('hospitals.makeCode')}
              </Button>
            </div>
          </form>
          {invitation && (
            <div className={styles.summary} aria-live="polite">
              <p className={beds.strong}>{t('hospitals.codeFor', { name: invitation.name, min: invitation.minutes })}</p>
              <p className={styles.code} dir="ltr">
                {invitation.code}
              </p>
              <div className={beds.actions}>
                <Button type="button" kind="secondary" onClick={() => navigator.clipboard?.writeText(invitation.code)}>
                  {t('hospitals.copy')}
                </Button>
                <Button type="button" kind="secondary" onClick={() => setInvitation(null)}>
                  {t('hospitals.hide')}
                </Button>
              </div>
              <p className={beds.sub}>{t('hospitals.codeNote')}</p>
            </div>
          )}
          <p className={beds.sub}>{t('hospitals.note')}</p>
        </aside>
      </div>
    </div>
  )
}
