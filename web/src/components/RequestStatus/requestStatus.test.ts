import { describe, expect, it } from 'vitest'
import type { Request } from '../../api/types'
import { requestStatus } from './requestStatus'

const base: Request = {
  id: 'R1',
  patient: 'P1',
  patient_name: 'Patiente test',
  identity_confirmed: true,
  kind: 'lab',
  from: 'maternity',
  to: 'laboratory',
  priority: 'normal',
  reason: 'Bilan',
  created_at: '2026-12-11T13:00:00Z',
  created_by: 'staff-011',
  state: 'requested',
  step: '',
  cancel_asked: false,
  worker_by: '',
  worker_at: '',
  decline_reason: '',
  received: false,
  call_them: false,
}
const make = (extra: Partial<Request>): Request => ({ ...base, ...extra })

describe('requestStatus', () => {
  it('is Demandée while the department has not received it', () => {
    expect(requestStatus(make({}))).toEqual({ status: 'requested', cancelAsked: false })
  })

  it('is Reçue once the department has it', () => {
    expect(requestStatus(make({ received: true })).status).toBe('received')
  })

  it('asks to call when an urgent request is not received after a minute', () => {
    expect(requestStatus(make({ priority: 'urgent', call_them: true })).status).toBe('not_received')
  })

  it('is Acceptée when accepted', () => {
    expect(requestStatus(make({ state: 'accepted', received: true })).status).toBe('accepted')
  })

  it('names the step of a request in progress, by kind', () => {
    expect(requestStatus(make({ state: 'in_progress', step: 'received' }))).toEqual({
      status: 'in_progress',
      step: 'step.lab.received',
      cancelAsked: false,
    })
    expect(requestStatus(make({ kind: 'surgery', state: 'in_progress', step: 'scheduled' })).step).toBe(
      'step.surgery.scheduled',
    )
  })

  it('is Terminée when done', () => {
    expect(requestStatus(make({ state: 'done', step: 'released' })).status).toBe('done')
  })

  it('is Refusée with the reason', () => {
    expect(requestStatus(make({ state: 'declined', decline_reason: 'Tube hémolysé' }))).toEqual({
      status: 'declined',
      reason: 'Tube hémolysé',
      cancelAsked: false,
    })
  })

  it('is Annulée when cancelled, without the cancel asked note', () => {
    expect(requestStatus(make({ state: 'cancelled', cancel_asked: true }))).toEqual({
      status: 'cancelled',
      cancelAsked: false,
    })
  })

  it('adds the cancel asked note to a request still open', () => {
    expect(requestStatus(make({ state: 'in_progress', step: 'collected', cancel_asked: true })).cancelAsked).toBe(true)
  })

  it('shows how much was dispensed when the pharmacy gave less than asked', () => {
    const short = make({ kind: 'medicine', state: 'done', step: 'dispensed', quantity: 4, dispensed: 3 })
    expect(requestStatus(short).dispensed).toEqual({ dispensed: 3, quantity: 4 })
    const full = make({ kind: 'medicine', state: 'done', step: 'dispensed', quantity: 4, dispensed: 4 })
    expect(requestStatus(full).dispensed).toBeUndefined()
  })
})
