import type { Request } from '../../api/types'
import type { TextKey } from '../../i18n/fr'

export type Status =
  | 'requested'
  | 'received'
  | 'not_received'
  | 'accepted'
  | 'in_progress'
  | 'done'
  | 'declined'
  | 'cancelled'

export interface RequestStatusView {
  status: Status
  step?: TextKey
  reason?: string
  dispensed?: { dispensed: number; quantity: number }
  cancelAsked: boolean
}

// docs/screens.md §8: what a request's backend fields mean on screen.
export function requestStatus(request: Request): RequestStatusView {
  const view: RequestStatusView = {
    status: request.state === 'requested' ? requestedStatus(request) : request.state,
    cancelAsked: request.cancel_asked && ['requested', 'accepted', 'in_progress'].includes(request.state),
  }
  if (request.state === 'in_progress' && request.step) {
    view.step = `step.${request.kind}.${request.step}` as TextKey
  }
  if (request.state === 'declined') view.reason = request.decline_reason
  const { dispensed, quantity } = request
  if (dispensed !== undefined && quantity !== undefined && dispensed < quantity) {
    view.dispensed = { dispensed, quantity }
  }
  return view
}

function requestedStatus(request: Request): Status {
  if (request.call_them) return 'not_received'
  return request.received ? 'received' : 'requested'
}
