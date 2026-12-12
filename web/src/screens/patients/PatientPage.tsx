import { useQuery } from '@tanstack/react-query'
import { Link, useParams } from 'react-router'
import { bloodGroup, medicineName, medicineQuantity, staffName } from '../../api/directory'
import { getCare, getPatient } from '../../api/patients'
import { getBeds, getStays } from '../../api/places'
import { listRequests } from '../../api/requests'
import { getSharedEntries } from '../../api/shared'
import type { CareEntry, Department } from '../../api/types'
import failed from '../../assets/glyphs/failed.svg'
import { Button } from '../../components/Button/Button'
import { PatientStrip } from '../../components/PatientStrip/PatientStrip'
import { RequestStatus } from '../../components/RequestStatus/RequestStatus'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { ageOf, formatNin } from '../../i18n/patient'
import { useSession } from '../../session/SessionProvider'
import { formatDate } from './patients'
import styles from './PatientPage.module.css'

// S4 (Figma 156:2587): one patient. Her strip; her open stay and what was
// done, newest first, with who and when; the requests sent for her. Entries
// from another hospital are invented until the shared file has a route
// (#41, #42).

export function PatientPage() {
  const { t, language } = useLanguage()
  const { id = '' } = useParams()
  const { person } = useSession()
  const here = (person?.roles[0]?.department ?? 'maternity') as Department
  const patient = useQuery({ queryKey: ['patient', id], queryFn: () => getPatient(id) })
  const care = useQuery({ queryKey: ['care', id], queryFn: () => getCare(id) })
  const stays = useQuery({ queryKey: ['stays', here], queryFn: () => getStays(here) })
  const beds = useQuery({ queryKey: ['beds'], queryFn: getBeds })
  const sent = useQuery({ queryKey: ['requests', 'out', here], queryFn: () => listRequests('out'), refetchInterval: 5000 })

  if (patient.isError) return <p className={styles.missing}>{t('patient.notFound')}</p>
  if (!patient.data) return null

  const p = patient.data
  const age = ageOf(p)
  const stay = stays.data?.find((s) => s.patient === id && s.open)
  const bed = stay ? beds.data?.beds.find((b) => b.stay === stay.id) : undefined
  const entries = [...(care.data?.entries ?? [])].sort((a, b) => b.at.localeCompare(a.at))
  const arrival = entries.find((e) => e.arrival)?.arrival
  const shared = getSharedEntries(id)
  const requests = (sent.data ?? []).filter((r) => r.patient === id)
  const who = (e: CareEntry) => t('entry.by', { who: staffName(e.by, language), department: t(`department.${e.department}` as TextKey) })

  return (
    <div className={styles.screen}>
      <PatientStrip
        number="01"
        title={t('patient.selected')}
        allergies={care.data?.allergies}
        fields={[
          { label: t('strip.name'), value: p.name_fr || p.name_ar || '—', kind: 'name' },
          { label: t('strip.age'), value: age === null ? '—' : t('patient.age', { n: age }) },
          { label: t('strip.sex'), value: t(`sex.short.${p.sex}` as TextKey) },
          { label: t('strip.group'), value: <bdi>{bloodGroup(id)}</bdi> },
          { label: t('strip.nin'), value: p.nin ? formatNin(p.nin) : p.identity_confirmed ? '—' : t('patient.unconfirmed'), kind: 'data' },
          { label: t('strip.reason'), value: arrival?.reason ?? stay?.reason ?? '—', kind: 'wide' },
        ]}
      />

      <div className={styles.body}>
        <section className={styles.entries} aria-labelledby="stay">
          <SectionLabel
            number="02"
            id="stay"
            title={
              stay
                ? [
                    t('stay.open', { department: t(`department.${stay.responsible}` as TextKey), time: formatTime(new Date(stay.opened_at)) }),
                    bed ? t('stay.bed', { bed: bed.label }) : t('stay.noBed'),
                  ].join(' · ')
                : t('stay.none')
            }
            count={t('stay.count', { n: entries.length + shared.length, others: shared.length })}
          />
          <ol className={styles.list}>
            {entries.map((e, i) => (
              <li key={`${e.at}-${i}`} className={styles.entry}>
                <div className={styles.when}>
                  <p className="overline">{t(`entry.${e.type.split('.')[1]}` as TextKey)}</p>
                  <p className="data">{formatTime(new Date(e.at))}</p>
                </div>
                <div className={styles.what}>
                  {e.arrival && (
                    <>
                      <p className={styles.title}>
                        {[
                          e.arrival.reason,
                          e.arrival.systolic ? t('entry.pressure', { s: e.arrival.systolic, d: e.arrival.diastolic ?? '' }) : '',
                          e.arrival.pulse ? t('entry.pulse', { n: e.arrival.pulse }) : '',
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                      </p>
                      <p className={styles.sub}>
                        {t('entry.urgency', { urgency: t(`urgency.${e.arrival.urgency}` as TextKey) })}{' '}
                        {e.arrival.allergies.status === 'known'
                          ? t('entry.allergies', { items: (e.arrival.allergies.items ?? []).join(', ') })
                          : t(`allergy.${e.arrival.allergies.status}` as TextKey)}
                      </p>
                    </>
                  )}
                  {e.medicine && (
                    <>
                      <p className={styles.title}>
                        {medicineName(e.medicine.medicine, language)} · {medicineQuantity(e.medicine.medicine, e.medicine.quantity, language)}
                      </p>
                      <p className={styles.sub}>{t('entry.cupboard', { batches: e.medicine.batches.map((b) => b.batch).join(', ') })}</p>
                    </>
                  )}
                  {e.birth && (
                    <>
                      <p className={styles.title}>
                        {e.birth.map((c) => t(`entry.child.${c.sex}` as TextKey, { weight: c.weight_grams.toLocaleString('fr') })).join(' · ')}
                      </p>
                      <p className={styles.sub}>{t('entry.childFile')}</p>
                    </>
                  )}
                  <p className={styles.sub}>{who(e)}</p>
                </div>
                <p className={styles.version}>v1</p>
              </li>
            ))}
            {shared.map((s) => (
              <li key={s.id} className={styles.entry}>
                <div className={styles.when}>
                  <p className="overline">{t('entry.group')}</p>
                  <p className="data">{s.written}</p>
                </div>
                <div className={styles.what}>
                  <p className={styles.title}>
                    <bdi>{s.value}</bdi>
                  </p>
                  <p className={styles.sub}>{t('entry.groupFrom', { hospital: s.hospital })}</p>
                  <p className={styles.from}>
                    {t('entry.receivedFrom', { hospital: s.hospital, date: formatDate(s.received), time: formatTime(new Date(s.received)) })}
                    <span className={styles.recheck}>
                      <img src={failed} width={14} height={14} alt="" />
                      {t('entry.recheck')}
                    </span>
                  </p>
                </div>
                <p className={styles.version}>{s.agreed ? t('entry.v1agreed') : 'v1'}</p>
              </li>
            ))}
          </ol>
          {entries.length + shared.length === 0 && <p className={styles.sub}>{t('entry.none')}</p>}
        </section>

        <aside className={styles.requests} aria-labelledby="requests">
          <SectionLabel number="03" title={t('patient.requests', { department: t(`department.${here}` as TextKey) })} id="requests" />
          <ul className={styles.list}>
            {requests.map((r) => (
              <li key={r.id} className={styles.request}>
                <div>
                  <p className={styles.title}>
                    {t(`kind.${r.kind}` as TextKey)} · {r.kind === 'medicine' && r.medicine ? medicineName(r.medicine, language, true) : r.reason}
                  </p>
                  <p className={styles.sub}>{t(`department.${r.to}` as TextKey)}</p>
                </div>
                <RequestStatus request={r} />
              </li>
            ))}
          </ul>
          {requests.length === 0 && <p className={styles.sub}>{t('patient.noRequests')}</p>}
          <Button kind="secondary" disabled>
            {t('patient.newRequest')}
          </Button>
          <p className={styles.sub}>{t('patient.newRequestLater')}</p>
          <Link className={styles.back} to={`/transfers?patient=${encodeURIComponent(id)}`}>
            {t('patient.transfer')}
          </Link>
          <Link className={styles.back} to={`/patients/${id}/shared`}>
            {t('patient.sharedFile')}
          </Link>
          <Link className={styles.back} to="/patients">
            {t('patient.back')}
          </Link>
        </aside>
      </div>
    </div>
  )
}

