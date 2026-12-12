import { useMemo } from 'react'
import { useQueries, useQuery } from '@tanstack/react-query'
import { bloodGroup, medicineName, medicineQuantity, staffName } from '../../api/directory'
import { getDepartmentsStatus } from '../../api/node'
import { getCare, getPatient } from '../../api/patients'
import { listRequests } from '../../api/requests'
import type { Department, PatientDetail, Request } from '../../api/types'
import { useBannerAction } from '../../app/bannerAction'
import { BackToList } from '../../components/BackToList/BackToList'
import { PatientStrip } from '../../components/PatientStrip/PatientStrip'
import { RequestStatus } from '../../components/RequestStatus/RequestStatus'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { Cell, WorkList, type Column } from '../../components/WorkList/WorkList'
import { formatTime } from '../../i18n/dates'
import { useLanguage } from '../../i18n/i18n'
import { isolate } from '../../i18n/isolate'
import { ageOf, formatNin } from '../../i18n/patient'
import { useSession } from '../../session/SessionProvider'
import { usePane } from './pane'
import { RequestDetail } from './RequestDetail'
import { requestSub, waitingFor } from './workList'
import styles from './WorkListScreen.module.css'

const POLL_MS = 5000

// Screen S2a (Figma 156:2448), and S2d in Arabic (156:2516): the requests a
// care department sent, and what each one waits for, while another
// department may be down. The selected request is in the URL (?r=), so
// switching language keeps it.
export function MaternityWorkList() {
  const { t, language } = useLanguage()
  const { person } = useSession()
  const department = person?.roles[0]?.department
  const { params, pane, select, open, back } = usePane()

  const sent = useQuery({
    queryKey: ['requests', 'out', department],
    queryFn: () => listRequests('out'),
    refetchInterval: POLL_MS,
  })
  // The banner polls the same query; this reads its cache.
  const siblings = useQuery({ queryKey: ['departments-status'], queryFn: getDepartmentsStatus })

  const rows = useMemo(() => sent.data ?? [], [sent.data])
  const down = useMemo(() => (siblings.data ?? []).filter((s) => !s.reachable).map((s) => s.name), [siblings.data])
  const selectedId = params.get('r') ?? rows.find((r) => r.call_them)?.id ?? rows[0]?.id ?? null
  const selected = rows.find((r) => r.id === selectedId) ?? null

  const patientIds = [...new Set(rows.map((r) => r.patient))]
  const patients = useQueries({
    queries: patientIds.map((id) => ({ queryKey: ['patient', id], queryFn: () => getPatient(id), staleTime: 60_000 })),
  })
  const patientById = new Map<string, PatientDetail>()
  patients.forEach((q) => q.data && patientById.set(q.data.id, q.data))
  const care = useQuery({
    queryKey: ['care', selected?.patient],
    queryFn: () => getCare(selected!.patient),
    enabled: Boolean(selected),
  })

  const waiting = waitingFor(rows, down)
  useBannerAction(
    waiting.length ? { label: t('worklist.waiting', { count: waiting.length }), onClick: () => open(waiting[0].id) } : null,
  )

  const name = (id: string) => staffName(id, language)
  const time = (iso: string) => (iso ? formatTime(new Date(iso)) : '')
  const ageAndGroup = (patient: string) => {
    const p = patientById.get(patient)
    const age = p ? ageOf(p) : null
    return [age === null ? null : t('patient.age', { n: age }), isolate(bloodGroup(patient))].filter(Boolean).join(' · ')
  }
  const what = (r: Request) =>
    r.kind === 'medicine' && r.medicine
      ? `${medicineName(r.medicine, language, true)} · ${medicineQuantity(r.medicine, r.quantity ?? 1, language, true)}`
      : r.reason

  const columns: Column<Request>[] = [
    { key: 'state', title: t('worklist.col.state'), width: '180px', cell: (r) => <RequestStatus request={r} /> },
    { key: 'time', title: t('worklist.col.time'), width: '64px', cell: (r) => <Cell main={time(r.created_at)} data /> },
    { key: 'patient', title: t('worklist.col.patient'), width: '236px', cell: (r) => <Cell main={r.patient_name} sub={ageAndGroup(r.patient)} weight="strong" /> },
    { key: 'request', title: t('worklist.col.request'), width: 'minmax(0, 1fr)', cell: (r) => <Cell main={what(r)} sub={requestSub(r, down, t, name, time)} /> },
    { key: 'to', title: t('worklist.col.to'), width: '90px', cell: (r) => <Cell main={t(`department.${r.to}`)} weight="strong" /> },
  ]

  const patient = selected ? patientById.get(selected.patient) : undefined
  const age = patient ? ageOf(patient) : null

  return (
    <div className={styles.screen} data-pane={pane}>
      {selected && pane === 'detail' && <BackToList onBack={back} />}
      {selected && (
        <div className={styles.stripPane}>
          <PatientStrip
            number="01"
            title={t('patient.selected')}
            allergies={care.data?.allergies}
            fields={[
              { label: t('strip.name'), value: selected.patient_name, kind: 'name' },
              { label: t('strip.age'), value: age === null ? '—' : t('patient.age', { n: age }) },
              { label: t('strip.sex'), value: patient ? t(`sex.short.${patient.sex}`) : '—' },
              { label: t('strip.group'), value: <bdi>{bloodGroup(selected.patient)}</bdi> },
              { label: t('strip.nin'), value: patient?.nin ? formatNin(patient.nin) : '—', kind: 'data' },
              { label: t('strip.reason'), value: selected.reason, kind: 'wide' },
            ]}
          />
        </div>
      )}
      <div className={styles.body}>
        <section className={`${styles.list} ${styles.listPane}`} aria-labelledby="sent">
          <SectionLabel number="02" title={t('worklist.sent')} count={rows.length} id="sent" />
          <WorkList
            label={t('worklist.sent')}
            rows={rows}
            columns={columns}
            rowKey={(r) => r.id}
            selected={selected?.id ?? null}
            onSelect={select}
            onOpen={open}
            empty={sent.isPending ? '' : t('worklist.empty')}
          />
        </section>
        {selected && (
          <div className={styles.detailPane}>
            <RequestDetail request={selected} down={down as Department[]} siblings={siblings.data ?? []} />
          </div>
        )}
      </div>
    </div>
  )
}
