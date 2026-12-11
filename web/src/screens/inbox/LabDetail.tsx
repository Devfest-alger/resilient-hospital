import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '../../api/client'
import { staffName } from '../../api/directory'
import { acceptRequest, declineRequest, enterResult, getResult, releaseResult, stepRequest } from '../../api/requests'
import type { LabValue, Request } from '../../api/types'
import { Button } from '../../components/Button/Button'
import { DetailLines } from '../../components/DetailLines/DetailLines'
import { Field } from '../../components/Field/Field'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { StateGlyph } from '../../components/StateGlyph/StateGlyph'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { useSession } from '../../session/SessionProvider'
import { DeclineForm } from './DeclineForm'
import styles from './Inbox.module.css'

const EMPTY_ROW: LabValue = { test: '', value: '', unit: '' }

// Section 02 of S2b (Figma 156:2612): a lab request from its specimen to its
// release. Values are recorded, never interpreted: no range, no flag. The
// person who entered a result does not release it, unless alone on duty and
// with a reason.
export function LabDetail({ request: r }: { request: Request }) {
  const { t, language } = useLanguage()
  const { person } = useSession()
  const queryClient = useQueryClient()
  const [declining, setDeclining] = useState(false)
  const [alone, setAlone] = useState(false)
  const [reason, setReason] = useState('')
  const [rows, setRows] = useState<LabValue[]>([EMPTY_ROW, EMPTY_ROW, EMPTY_ROW])
  const result = useQuery({ queryKey: ['result', r.id, r.step], queryFn: () => getResult(r.id), enabled: r.state !== 'requested' })

  const done = () => {
    setDeclining(false)
    setAlone(false)
    return Promise.all([
      queryClient.invalidateQueries({ queryKey: ['requests'] }),
      queryClient.invalidateQueries({ queryKey: ['result', r.id] }),
    ])
  }
  const accept = useMutation({ mutationFn: () => acceptRequest(r.id), onSuccess: done })
  const decline = useMutation({ mutationFn: (why: string) => declineRequest(r.id, why), onSuccess: done })
  const receive = useMutation({ mutationFn: () => stepRequest(r.id, 'received'), onSuccess: done })
  const enter = useMutation({ mutationFn: (values: LabValue[]) => enterResult(r.id, values), onSuccess: done })
  const release = useMutation({ mutationFn: (why: string) => releaseResult(r.id, why !== '', why), onSuccess: done })
  const error = accept.error ?? decline.error ?? receive.error ?? enter.error ?? release.error
  const busy = accept.isPending || decline.isPending || receive.isPending || enter.isPending || release.isPending

  const name = (id: string) => staffName(id, language)
  const time = (iso: string) => formatTime(new Date(iso))
  const entered = result.data?.released ?? result.data?.draft
  const enteredByMe = Boolean(entered && person && entered.entered_by === person.id)
  const at = ['collected', 'received', 'entered', 'released'].indexOf(r.state === 'done' ? 'released' : r.step)

  const steps = [
    {
      key: 'specimen',
      reached: at >= 0,
      text: r.specimen
        ? t(at >= 1 ? 'lab.step.specimen_received' : 'lab.step.specimen', {
            number: r.specimen.number,
            time: time(r.specimen.collected_at),
            who: name(r.specimen.collector),
          })
        : t('lab.step.no_specimen'),
    },
    {
      key: 'entered',
      reached: at >= 2,
      text: entered ? t('lab.step.entered', { time: time(entered.entered_at), who: name(entered.entered_by) }) : t('lab.step.to_enter'),
    },
    {
      key: 'release',
      reached: at >= 3,
      text: entered && at < 3 ? t('lab.step.release_by_other', { who: name(entered.entered_by) }) : t('lab.step.released'),
    },
    { key: 'visible', reached: at >= 3, text: t('lab.step.visible', { the: t(`department.the.${r.from}` as TextKey).toLowerCase() }) },
  ]
  const firstPending = steps.findIndex((s) => !s.reached)
  const values = entered?.values ?? []
  const filled = rows.filter((v) => v.test.trim() && v.value.trim())
  const setRow = (i: number, field: keyof LabValue, value: string) =>
    setRows((all) => all.map((row, j) => (j === i ? { ...row, [field]: value } : row)))

  return (
    <aside className={styles.detail} aria-labelledby="detail">
      <SectionLabel number="02" title={t(r.step === 'entered' ? 'lab.title.release' : 'lab.title')} id="detail" />
      <p className={styles.title}>{t('lab.patient_from', { name: r.patient_name, from: t(`department.${r.from}`) })}</p>

      {r.state !== 'requested' && (
        <ol className={styles.steps}>
          {steps.map((s, i) => (
            <li key={s.key} className={firstPending >= 0 && i > firstPending ? styles.stepLater : styles.step}>
              <StateGlyph glyph={s.reached ? 'delivered' : 'draft'} />
              <span>{s.text}</span>
            </li>
          ))}
        </ol>
      )}

      {values.length > 0 && (
        <DetailLines compact lines={values.map((v, i) => ({ key: `${v.test}-${i}`, main: v.test, value: v.value, unit: v.unit }))} />
      )}

      {declining && <DeclineForm busy={busy} onDecline={(why) => decline.mutate(why)} onCancel={() => setDeclining(false)} />}

      {!declining && r.state === 'requested' && (
        <div className={styles.actions}>
          <Button onClick={() => accept.mutate()} disabled={busy}>
            {t('inbox.accept')}
          </Button>
          <Button kind="secondary" onClick={() => setDeclining(true)} disabled={busy}>
            {t('inbox.decline')}
          </Button>
        </div>
      )}

      {!declining && r.state === 'accepted' && <p className={styles.note}>{t('lab.waiting_specimen')}</p>}

      {!declining && r.state === 'in_progress' && r.step === 'collected' && (
        <div className={styles.actions}>
          <Button onClick={() => receive.mutate()} disabled={busy}>
            {t('lab.receive')}
          </Button>
          <Button kind="secondary" onClick={() => setDeclining(true)} disabled={busy}>
            {t('lab.refuse_tube')}
          </Button>
        </div>
      )}

      {!declining && r.state === 'in_progress' && r.step === 'received' && (
        <form
          className={styles.result}
          onSubmit={(e) => {
            e.preventDefault()
            if (filled.length) enter.mutate(filled.map((v) => ({ test: v.test.trim(), value: v.value.trim(), unit: v.unit.trim() })))
          }}
        >
          {rows.map((row, i) => (
            <div key={i} className={styles.resultRow}>
              <Field id={`test-${i}`} label={t('lab.field.test')} value={row.test} onChange={(e) => setRow(i, 'test', e.target.value)} />
              <Field id={`value-${i}`} label={t('lab.field.value')} value={row.value} onChange={(e) => setRow(i, 'value', e.target.value)} />
              <Field id={`unit-${i}`} label={t('lab.field.unit')} value={row.unit} onChange={(e) => setRow(i, 'unit', e.target.value)} />
            </div>
          ))}
          <div className={styles.actions}>
            <Button type="submit" disabled={busy || filled.length === 0}>
              {t('lab.save_result')}
            </Button>
            <Button kind="ghost" onClick={() => setRows((all) => [...all, EMPTY_ROW])}>
              {t('lab.add_row')}
            </Button>
          </div>
        </form>
      )}

      {!declining && r.state === 'in_progress' && r.step === 'entered' && !alone && (
        <>
          <div className={styles.actions}>
            <Button onClick={() => release.mutate('')} disabled={busy || enteredByMe}>
              {t('lab.release')}
            </Button>
            {enteredByMe && (
              <Button kind="secondary" onClick={() => setAlone(true)} disabled={busy}>
                {t('lab.release_alone')}
              </Button>
            )}
          </div>
          {enteredByMe && <p className={styles.note}>{t('lab.release_other_reason')}</p>}
        </>
      )}

      {!declining && alone && (
        <form
          className={styles.decline}
          onSubmit={(e) => {
            e.preventDefault()
            if (reason.trim()) release.mutate(reason.trim())
          }}
        >
          <Field id="alone-reason" label={t('lab.alone.reason')} value={reason} onChange={(e) => setReason(e.target.value)} autoFocus />
          <div className={styles.actions}>
            <Button type="submit" kind="danger" disabled={busy || !reason.trim()}>
              {t('lab.alone.confirm')}
            </Button>
            <Button kind="ghost" onClick={() => setAlone(false)}>
              {t('inbox.decline.cancel')}
            </Button>
          </div>
        </form>
      )}

      {error && (
        <p role="alert" className={styles.alert}>
          {error instanceof ApiError && error.code === 'no_access' ? t('error.no_access') : t('error.unknown')}
        </p>
      )}
      <p className={styles.note}>{t('lab.note', { the: t(`department.the.${r.from}` as TextKey).toLowerCase() })}</p>
    </aside>
  )
}
