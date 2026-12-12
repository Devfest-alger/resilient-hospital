import { useState } from 'react'
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { bloodGroup } from '../../api/directory'
import { getPatient } from '../../api/patients'
import { assignBed, getBeds, getStays, setBedState } from '../../api/places'
import type { Bed, BedState, Department, PatientDetail } from '../../api/types'
import { BackToList } from '../../components/BackToList/BackToList'
import { Button } from '../../components/Button/Button'
import { SelectField } from '../../components/Field/SelectField'
import { heard } from '../../components/LastHeard/heard'
import { LastHeard } from '../../components/LastHeard/LastHeard'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { StateGlyph } from '../../components/StateGlyph/StateGlyph'
import { Cell, WorkList, type Column } from '../../components/WorkList/WorkList'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { ageOf } from '../../i18n/patient'
import { useSession } from '../../session/SessionProvider'
import { actionError } from '../inbox/actionError'
import { usePane } from '../work-list/pane'
import list from '../work-list/WorkListScreen.module.css'
import { BED_GLYPH, bedCounts, sortBeds, staysWithoutBed } from './beds'
import styles from './Beds.module.css'

// S5 (Figma 167:3372): the beds of this department. GET /api/beds (with when
// each department was last heard), POST /api/beds/{id}/assign {stay} and
// /state {state}. Only a free bed is given, and only to an open stay this
// department is responsible for; "to clean" on an occupied bed frees it.

export function Beds() {
  const { t } = useLanguage()
  const { person } = useSession()
  const here = person?.roles[0]?.department
  const department: Department = here === 'surgery' || here === 'admission' ? here : 'maternity'
  const client = useQueryClient()
  const { params, pane, select, open, back } = usePane()
  const overview = useQuery({ queryKey: ['beds'], queryFn: getBeds, refetchInterval: 5000 })
  const stays = useQuery({ queryKey: ['stays', department], queryFn: () => getStays(department) })
  const [chosen, setChosen] = useState('')

  const mine = sortBeds((overview.data?.beds ?? []).filter((b) => b.department === department))
  const counts = bedCounts(mine)
  const selected = mine.find((b) => b.id === params.get('r')) ?? mine[0] ?? null
  const stayOf = (b: Bed) => stays.data?.find((s) => s.id === b.stay)
  const waiting = staysWithoutBed(stays.data ?? [], overview.data?.beds ?? [], department)
  const target = waiting.find((s) => s.id === chosen) ?? waiting[0]

  const patients = useQueries({
    queries: [...new Set(mine.map((b) => b.patient).filter(Boolean))].map((id) => ({ queryKey: ['patient', id], queryFn: () => getPatient(id), staleTime: 60_000 })),
  })
  const byId = new Map<string, PatientDetail>()
  patients.forEach((q) => q.data && byId.set(q.data.id, q.data))

  const done = () => {
    client.invalidateQueries({ queryKey: ['beds'] })
    client.invalidateQueries({ queryKey: ['stays'] })
  }
  // The list sorts by state: keep the bed just changed selected.
  const assign = useMutation({
    mutationFn: ({ bed, stay }: { bed: string; stay: string }) => assignBed(bed, stay),
    onSuccess: (_, { bed }) => {
      done()
      select(bed)
    },
  })
  const change = useMutation({
    mutationFn: ({ bed, state }: { bed: string; state: Exclude<BedState, 'used'> }) => setBedState(bed, state),
    onSuccess: (_, { bed }) => {
      done()
      select(bed)
    },
  })
  const error = assign.error ?? change.error
  const busy = assign.isPending || change.isPending

  const when = (b: Bed) => (b.at ? formatTime(new Date(b.at)) : '—')
  const columns: Column<Bed>[] = [
    {
      key: 'state',
      title: t('beds.col.state'),
      width: '180px',
      cell: (b) => (
        <p className={styles.state}>
          <StateGlyph glyph={BED_GLYPH[b.state]} />
          <span>{t(`bed.${b.state}` as TextKey)}</span>
        </p>
      ),
    },
    { key: 'label', title: t('beds.col.bed'), width: '64px', cell: (b) => <Cell main={b.label} data /> },
    {
      key: 'patient',
      title: t('beds.col.patient'),
      width: '236px',
      cell: (b) => {
        const p = byId.get(b.patient)
        const age = p ? ageOf(p) : null
        return b.patient ? (
          <Cell main={stayOf(b)?.patient_name ?? p?.name_fr ?? b.patient} sub={[age === null ? '' : t('patient.age', { n: age }), bloodGroup(b.patient)].filter(Boolean).join(' · ')} weight="strong" />
        ) : (
          <Cell main={t('beds.nobody')} sub={t(b.state === 'closed' ? 'beds.closedSub' : 'beds.freeSub')} />
        )
      },
    },
    { key: 'since', title: t('beds.col.since'), width: 'minmax(0, 1fr)', cell: (b) => <Cell main={when(b)} sub={stayOf(b)?.reason ?? t(`beds.since.${b.state}` as TextKey)} data /> },
    { key: 'stay', title: t('beds.col.stay'), width: '90px', cell: (b) => <Cell main={stayOf(b) ? formatTime(new Date(stayOf(b)!.opened_at)) : t('beds.none')} weight="strong" /> },
  ]

  return (
    <div className={list.screen} data-pane={pane}>
      {selected && pane === 'detail' && <BackToList onBack={back} />}
      <div className={styles.body}>
        <section className={`${list.list} ${list.listPane}`} aria-labelledby="beds">
          <SectionLabel
            number="01"
            id="beds"
            title={t('beds.title', { department: t(`department.${department}` as TextKey) })}
            count={t('beds.counts', { all: counts.all, free: counts.free, clean: counts.to_clean, closed: counts.closed })}
          />
          <WorkList label={t('beds.title', { department: t(`department.${department}` as TextKey) })} rows={mine} columns={columns} rowKey={(b) => b.id} selected={selected?.id ?? null} onSelect={select} onOpen={open} empty={overview.isPending ? '' : t('beds.empty')} />
        </section>

        <div className={list.detailPane}>
          <aside className={styles.detail} aria-labelledby="bed">
            {selected && (
              <>
                <SectionLabel number="02" title={t('beds.selected')} id="bed" />
                <h2 className={styles.head}>
                  {t('beds.bed', { label: selected.label })} · <span className="data">{selected.id}</span>
                </h2>
                <p className={styles.body15}>
                  {selected.state === 'used'
                    ? t('beds.usedText', { name: stayOf(selected)?.patient_name ?? selected.patient, time: when(selected) })
                    : selected.state === 'free'
                      ? target
                        ? t('beds.freeText', { time: when(selected), name: target.patient_name, opened: formatTime(new Date(target.opened_at)) })
                        : t('beds.freeNobody', { time: when(selected) })
                      : t(`beds.text.${selected.state}` as TextKey, { time: when(selected) })}
                </p>
                {selected.state === 'free' && waiting.length > 1 && (
                  <SelectField id="bed-stay" label={t('beds.chooseStay')} value={target?.id ?? ''} onChange={(e) => setChosen(e.target.value)} options={waiting.map((s) => ({ value: s.id, label: s.patient_name }))} />
                )}
                <div className={styles.actions}>
                  {selected.state === 'free' && target && (
                    <Button disabled={busy} onClick={() => assign.mutate({ bed: selected.id, stay: target.id })}>
                      {t('beds.assign', { name: target.patient_name })}
                    </Button>
                  )}
                  {selected.state === 'free' && (
                    <Button kind="secondary" disabled={busy} onClick={() => change.mutate({ bed: selected.id, state: 'closed' })}>
                      {t('beds.close')}
                    </Button>
                  )}
                  {selected.state === 'used' && (
                    <Button kind="secondary" disabled={busy} onClick={() => change.mutate({ bed: selected.id, state: 'to_clean' })}>
                      {t('beds.toClean')}
                    </Button>
                  )}
                  {(selected.state === 'to_clean' || selected.state === 'closed') && (
                    <Button disabled={busy} onClick={() => change.mutate({ bed: selected.id, state: 'free' })}>
                      {t(selected.state === 'closed' ? 'beds.reopen' : 'beds.markFree')}
                    </Button>
                  )}
                </div>
                {error && (
                  <p className={styles.error} role="alert">
                    {t(actionError(error))}
                  </p>
                )}
              </>
            )}

            <SectionLabel number="03" title={t('beds.heard')} />
            <ul className={styles.heard}>
              {(overview.data?.departments ?? []).map((d) => {
                const n = (overview.data?.beds ?? []).filter((b) => b.department === d.name).length
                return (
                  <li key={d.name}>
                    <p className={styles.dept}>
                      <span className={styles.strong}>{t(`department.${d.name}` as TextKey)}</span>
                      <span className={styles.sub}>{n ? t('beds.n', { n }) : t('beds.noBeds')}</span>
                    </p>
                    {d.here ? <p className={styles.sub}>{t('heard.now')}</p> : <LastHeard state={heard(true, d.last_heard, null)} />}
                  </li>
                )
              })}
            </ul>
            <p className={styles.sub}>{t('beds.note')}</p>
          </aside>
        </div>
      </div>
    </div>
  )
}
