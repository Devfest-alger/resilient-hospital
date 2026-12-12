import { STEPS, type Department, type Request } from '../../api/types'
import type { TimelineStep } from '../../components/Timeline/Timeline'
import type { TextKey } from '../../i18n/fr'

type T = (key: TextKey, params?: Record<string, string | number>) => string
type Name = (staff: string) => string
type Time = (iso: string) => string

const OPEN = ['requested', 'accepted', 'in_progress']
const CALL_AFTER_MS = 60_000 // requests.go callAfter

const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

// Sent requests still waiting for a department that does not answer: what
// "Demandes en attente (n)" on the banner counts.
export function waitingFor(requests: Request[], down: readonly Department[]): Request[] {
  return requests.filter((r) => r.state === 'requested' && !r.received && down.includes(r.to))
}

// The "Suivi" of a request: asked, received or not, accepted, each step of
// its kind, then done. Times are known for when it was asked, for "call
// them" (a minute later), and for the worker's last change.
export function timeline(r: Request, t: T, name: Name, time: Time): TimelineStep[] {
  const steps: TimelineStep[] = [
    { key: 'requested', glyph: 'delivered', label: t('status.requested'), detail: `${time(r.created_at)} · ${name(r.created_by)}`, reached: true },
  ]
  if (r.call_them) {
    const since = new Date(Date.parse(r.created_at) + CALL_AFTER_MS).toISOString()
    steps.push({ key: 'not_received', glyph: 'failed', label: t('status.not_received'), detail: t('timeline.since', { time: time(since) }), reached: true, current: true })
  }
  if (r.state === 'declined' || r.state === 'cancelled') {
    const detail = r.worker_at ? time(r.worker_at) : ''
    steps.push({ key: r.state, glyph: r.state === 'declined' ? 'declined' : 'draft', label: t(`status.${r.state}`), detail, reached: true, current: true })
    return steps
  }
  const kindSteps: readonly string[] = STEPS[r.kind]
  const at = r.state === 'done' ? kindSteps.length - 1 : kindSteps.indexOf(r.step)
  const accepted = r.state !== 'requested'
  const worker = r.worker_at ? `${time(r.worker_at)} · ${name(r.worker_by)}` : ''
  steps.push({
    key: 'accepted', glyph: 'delivered', label: t('status.accepted'), reached: accepted,
    detail: r.state === 'accepted' ? worker : '', current: r.state === 'accepted',
  })
  kindSteps.forEach((step, i) => {
    steps.push({
      key: step, glyph: 'accepted', label: capital(t(`step.${r.kind}.${step}` as TextKey)), reached: accepted && i <= at,
      detail: r.state === 'in_progress' && i === at ? worker : '', current: r.state === 'in_progress' && i === at,
    })
  })
  steps.push({ key: 'done', glyph: 'admitted', label: t('status.done'), reached: r.state === 'done', detail: r.state === 'done' ? worker : '' })
  return steps
}

// The small line under a request in the list: "Urgent · pharmacie injoignable",
// "Urgent · prélevé à 14:06", "Refusé : bloc occupé".
export function requestSub(r: Request, down: readonly Department[], t: T, name: Name, time: Time): string {
  const parts: string[] = []
  if (r.priority === 'urgent') parts.push(t('priority.urgent'))
  if (r.state === 'declined') return [...parts, t('sub.declined', { reason: r.decline_reason })].join(' · ')
  if (r.state === 'cancelled') return [...parts, t('status.cancelled')].join(' · ')
  if (r.state === 'requested' && !r.received && down.includes(r.to)) parts.push(t(`department.down.${r.to}` as TextKey))
  else if (r.state === 'requested') parts.push(t(r.received ? 'sub.received' : 'sub.waiting'))
  else if (r.state === 'accepted') parts.push(t('sub.accepted_by', { who: name(r.worker_by) }))
  else if (r.state === 'in_progress' && r.specimen && r.step === 'collected') parts.push(t('sub.collected_at', { time: time(r.specimen.collected_at) }))
  else if (r.state === 'in_progress') parts.push(t('sub.step_at', { step: t(`step.${r.kind}.${r.step}` as TextKey), time: time(r.worker_at) }))
  else if (r.state === 'done') parts.push(t(r.kind === 'lab' ? 'sub.released_at' : 'sub.done_at', { time: time(r.worker_at) }))
  return parts.join(' · ')
}

export const isOpen = (r: Request) => OPEN.includes(r.state)
