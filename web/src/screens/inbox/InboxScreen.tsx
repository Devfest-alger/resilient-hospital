import { useMemo, type ReactNode } from 'react'
import { useQueries, useQuery } from '@tanstack/react-query'
import { medicineName, medicineQuantity, staffName } from '../../api/directory'
import { getPatient } from '../../api/patients'
import { listRequests } from '../../api/requests'
import type { Department, PatientDetail, Request } from '../../api/types'
import { BackToList } from '../../components/BackToList/BackToList'
import { RequestStatus } from '../../components/RequestStatus/RequestStatus'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { Cell, WorkList, type Column } from '../../components/WorkList/WorkList'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { ageOf } from '../../i18n/patient'
import { usePane } from '../work-list/pane'
import listStyles from '../work-list/WorkListScreen.module.css'
import styles from './Inbox.module.css'

const POLL_MS = 5000

// The requests a department receives: urgent first, then oldest, as the node
// sorts them. Used by the pharmacy (S2c) and the laboratory (S2b); each gives
// its own detail panel. The selected request is in the URL (?r=).
type Props = {
  department: Department
  hint: TextKey
  detail: (request: Request, patient: PatientDetail | undefined) => ReactNode
}

export function InboxScreen({ department, hint, detail }: Props) {
  const { t, language } = useLanguage()
  const { params, pane, select, open, back } = usePane()
  const inbox = useQuery({ queryKey: ['requests', 'in', department], queryFn: () => listRequests('in'), refetchInterval: POLL_MS })
  const rows = useMemo(() => inbox.data ?? [], [inbox.data])
  const selectedId = params.get('r') ?? rows[0]?.id ?? null
  const selected = rows.find((r) => r.id === selectedId) ?? null

  const patients = useQueries({
    queries: [...new Set(rows.map((r) => r.patient))].map((id) => ({
      queryKey: ['patient', id],
      queryFn: () => getPatient(id),
      staleTime: 60_000,
    })),
  })
  const byId = new Map<string, PatientDetail>()
  patients.forEach((q) => q.data && byId.set(q.data.id, q.data))

  const ageAndSex = (id: string) => {
    const p = byId.get(id)
    if (!p) return ''
    const age = ageOf(p)
    return [age === null ? null : t('patient.age', { n: age }), t(`sex.short.${p.sex}`)].filter(Boolean).join(' · ')
  }
  // The request, and under it: urgent requests say so first; otherwise who asked.
  const what = (r: Request) => {
    const isMedicine = r.kind === 'medicine' && r.medicine
    const main = isMedicine ? medicineName(r.medicine!, language, true) : r.reason
    const amount = isMedicine ? medicineQuantity(r.medicine!, r.quantity ?? 1, language) : null
    const sub = r.priority === 'urgent' ? [t('priority.urgent'), amount] : [amount, staffName(r.created_by, language)]
    return <Cell main={main} sub={sub.filter(Boolean).join(' · ')} weight="strong" />
  }

  const columns: Column<Request>[] = [
    { key: 'state', title: t('worklist.col.state'), width: '170px', cell: (r) => <RequestStatus request={r} /> },
    { key: 'from', title: t('inbox.col.from'), width: '130px', cell: (r) => <Cell main={t(`department.${r.from}`)} sub={<span className="data">{formatTime(new Date(r.created_at))}</span>} weight="strong" /> },
    { key: 'patient', title: t('worklist.col.patient'), width: '180px', cell: (r) => <Cell main={r.patient_name} sub={ageAndSex(r.patient)} weight="strong" /> },
    { key: 'what', title: t('worklist.col.request'), width: 'minmax(0, 1fr)', cell: what },
  ]

  return (
    <div className={listStyles.screen} data-pane={pane}>
      {selected && pane === 'detail' && <BackToList onBack={back} />}
      <div className={listStyles.wideDetail}>
        <section className={`${styles.list} ${listStyles.listPane}`} aria-labelledby="inbox">
          <SectionLabel number="01" title={t('inbox.received')} count={rows.length} id="inbox" />
          <p className={styles.hint}>{t(hint)}</p>
          <WorkList
            variant="inbox"
            label={t('inbox.received')}
            rows={rows}
            columns={columns}
            rowKey={(r) => r.id}
            selected={selected?.id ?? null}
            onSelect={select}
            onOpen={open}
            empty={inbox.isPending ? '' : t('inbox.empty')}
          />
        </section>
        <div className={listStyles.detailPane}>
          {selected ? detail(selected, byId.get(selected.patient)) : <aside className={styles.detail} />}
        </div>
      </div>
    </div>
  )
}
