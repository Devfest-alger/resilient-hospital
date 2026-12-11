import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '../../api/client'
import { departmentPhone, medicineName, medicineQuantity, staffName } from '../../api/directory'
import { getCare } from '../../api/patients'
import { getStock } from '../../api/places'
import { acceptRequest, declineRequest, dispense } from '../../api/requests'
import type { PatientDetail, Request } from '../../api/types'
import { Button } from '../../components/Button/Button'
import { DetailLines } from '../../components/DetailLines/DetailLines'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { ageOf } from '../../i18n/patient'
import { DeclineForm } from './DeclineForm'
import { expiryMonth, stockForRequest } from './pharmacy'
import styles from './Inbox.module.css'

// Section 02 of S2c (Figma 156:2652): one medicine request, the batch that
// leaves first, what remains, the patient's allergies, and the next action.
export function PharmacyDetail({ request: r, patient }: { request: Request; patient: PatientDetail | undefined }) {
  const { t, language } = useLanguage()
  const queryClient = useQueryClient()
  const [declining, setDeclining] = useState(false)
  const [showPhone, setShowPhone] = useState(false)
  const stock = useQuery({ queryKey: ['stock', 'pharmacy'], queryFn: () => getStock('pharmacy') })
  const care = useQuery({ queryKey: ['care', r.patient], queryFn: () => getCare(r.patient) })

  // Nothing shows as done before the node answers: refetch, then the list
  // and this panel show the new state.
  const done = () => {
    setDeclining(false)
    return Promise.all([
      queryClient.invalidateQueries({ queryKey: ['requests'] }),
      queryClient.invalidateQueries({ queryKey: ['stock'] }),
    ])
  }
  const accept = useMutation({ mutationFn: () => acceptRequest(r.id), onSuccess: done })
  const decline = useMutation({ mutationFn: (reason: string) => declineRequest(r.id, reason), onSuccess: done })
  const give = useMutation({ mutationFn: () => dispense(r.id), onSuccess: done })
  const error = accept.error ?? decline.error ?? give.error
  const busy = accept.isPending || decline.isPending || give.isPending

  const medicine = r.medicine ?? ''
  const asked = r.quantity ?? 1
  const s = stockForRequest(stock.data?.lines ?? [], medicine, asked)
  const amount = (n: number) => medicineQuantity(medicine, n, language)
  const age = patient ? ageOf(patient) : null
  const allergies = r.allergies ?? { status: 'unknown' as const }
  const recorded = care.data?.allergies

  const lines = [
    {
      key: 'medicine',
      main: medicineName(medicine, language),
      sub: t('pharmacy.asked', { amount: amount(asked), priority: t(`priority.${r.priority}`).toLowerCase() }),
      value: amount(asked),
    },
    s.first
      ? {
          key: 'batch',
          main: t('pharmacy.batch', { batch: s.first.batch }),
          sub: t('pharmacy.batch.sub', { month: expiryMonth(s.first.expiry) }),
          value: t('pharmacy.in_stock', { n: s.first.quantity }),
        }
      : { key: 'batch', main: t('pharmacy.no_batch'), sub: t('pharmacy.no_batch.sub'), value: t('pharmacy.in_stock', { n: 0 }) },
    {
      key: 'after',
      main: t('pharmacy.after'),
      sub: s.short > 0 ? t('pharmacy.short', { n: s.short }) : t('pharmacy.after.sub'),
      value: t('pharmacy.left', { n: s.after }),
    },
  ]

  return (
    <aside className={styles.detail} aria-labelledby="detail">
      <SectionLabel number="02" title={t('pharmacy.title')} id="detail" />
      <p className={styles.title}>
        {age === null ? r.patient_name : t('inbox.patient_age', { name: r.patient_name, age: t('patient.age', { n: age }) })}
      </p>
      <p className={styles.meta}>
        {t('inbox.asked_by', {
          who: staffName(r.created_by, language),
          from: t(`department.${r.from}`),
          time: formatTime(new Date(r.created_at)),
        })}
      </p>
      <DetailLines lines={lines} />

      <section className={styles.scope} aria-label={t('allergy.title')}>
        <p className={styles.scopeTitle}>
          {allergies.status === 'known'
            ? t('pharmacy.allergy.known', { items: (allergies.items ?? []).join(', ').toLowerCase() })
            : t(`pharmacy.allergy.${allergies.status}`)}
        </p>
        <p className={styles.meta}>
          {recorded?.at
            ? t('pharmacy.allergy.source', {
                who: staffName(recorded.by ?? '', language),
                time: formatTime(new Date(recorded.at)),
                the: t(`department.the.${r.from}` as TextKey).toLowerCase(),
              })
            : t('pharmacy.allergy.ask', { the: t(`department.the.${r.from}` as TextKey).toLowerCase() })}
        </p>
      </section>

      {declining ? (
        <DeclineForm busy={busy} onDecline={(reason) => decline.mutate(reason)} onCancel={() => setDeclining(false)} />
      ) : (
        <div className={styles.actions}>
          {r.state === 'requested' && (
            <>
              <Button onClick={() => accept.mutate()} disabled={busy}>
                {t('inbox.accept')}
              </Button>
              <Button kind="secondary" onClick={() => setDeclining(true)} disabled={busy}>
                {t('inbox.decline')}
              </Button>
            </>
          )}
          {(r.state === 'accepted' || r.state === 'in_progress') && (
            <Button onClick={() => give.mutate()} disabled={busy || s.given === 0}>
              {t('pharmacy.dispense', { amount: amount(s.given || asked) })}
            </Button>
          )}
          <Button kind="ghost" onClick={() => setShowPhone(true)}>
            {t(`detail.call.${r.from}` as TextKey)}
          </Button>
          {showPhone && <span className={`data ${styles.title}`}>{t('detail.phone', { phone: departmentPhone(r.from) })}</span>}
        </div>
      )}
      {error && (
        <p role="alert" className={styles.alert}>
          {error instanceof ApiError && error.code === 'no_access' ? t('error.no_access') : t('error.unknown')}
        </p>
      )}
      <p className={styles.note}>{t('pharmacy.note', { the: t(`department.the.${r.from}` as TextKey) })}</p>
    </aside>
  )
}
