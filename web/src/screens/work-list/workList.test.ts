import { describe, expect, it } from 'vitest'
import type { Request } from '../../api/types'
import { fr, type TextKey } from '../../i18n/fr'
import { ageOf, formatNin } from '../../i18n/patient'
import { requestSub, timeline, waitingFor } from './workList'

const t = (key: TextKey, params?: Record<string, string | number>) =>
  (fr[key] as string).replace(/\{(\w+)\}/g, (_, n: string) => String(params?.[n] ?? ''))
const name = (id: string) => (id === 'staff-011' ? 'Dr K. Benali' : id)
const time = (iso: string) => (iso ? iso.slice(11, 16) : '')

const base: Request = {
  id: 'R1', patient: 'P1', patient_name: 'Amina Belkacem', identity_confirmed: true, kind: 'medicine',
  from: 'maternity', to: 'pharmacy', priority: 'urgent', reason: 'Hémorragie', created_at: '2026-12-11T14:07:00Z',
  created_by: 'staff-011', state: 'requested', step: '', cancel_asked: false, worker_by: '', worker_at: '',
  decline_reason: '', received: false, call_them: true, medicine: 'tranexamic-acid-1g', quantity: 2,
}

describe('the S2a work list', () => {
  it('counts what waits for a department that is down', () => {
    const received = { ...base, id: 'R2', received: true, call_them: false }
    const lab = { ...base, id: 'R3', to: 'laboratory' as const }
    expect(waitingFor([base, received, lab], ['pharmacy']).map((r) => r.id)).toEqual(['R1'])
    expect(waitingFor([base], [])).toEqual([])
  })

  it('shows "call them" in the Suivi, a minute after it was asked', () => {
    const steps = timeline(base, t, name, time)
    expect(steps.map((s) => [s.label, s.reached])).toEqual([
      ['Demandée', true],
      ['Non reçue · appelez', true],
      ['Acceptée', false],
      ['Préparé', false],
      ['Délivré', false],
      ['Terminée', false],
    ])
    expect(steps[0].detail).toBe('14:07 · Dr K. Benali')
    expect(steps[1].detail).toBe('depuis 14:08')
  })

  it('marks the steps reached up to the current one', () => {
    const lab: Request = {
      ...base, kind: 'lab', to: 'laboratory', state: 'in_progress', step: 'received', call_them: false,
      received: true, worker_by: 'staff-031', worker_at: '2026-12-11T14:09:00Z',
    }
    const steps = timeline(lab, t, name, time)
    expect(steps.filter((s) => s.reached).map((s) => s.key)).toEqual(['requested', 'accepted', 'collected', 'received'])
    expect(steps.find((s) => s.current)?.key).toBe('received')
  })

  it('ends the Suivi at a refusal', () => {
    const declined: Request = { ...base, state: 'declined', decline_reason: 'rupture', call_them: false, worker_at: '2026-12-11T14:20:00Z' }
    expect(timeline(declined, t, name, time).map((s) => s.key)).toEqual(['requested', 'declined'])
  })

  it('writes the line under a request', () => {
    expect(requestSub(base, ['pharmacy'], t, name, time)).toBe('Urgent · pharmacie injoignable')
    expect(requestSub({ ...base, priority: 'normal', state: 'declined', decline_reason: 'bloc occupé' }, [], t, name, time)).toBe(
      'Refusé : bloc occupé',
    )
    const collected: Request = {
      ...base, kind: 'lab', state: 'in_progress', step: 'collected',
      specimen: { number: 'L-1', collected_at: '2026-12-11T14:06:00Z', collector: 'staff-017' },
    }
    expect(requestSub(collected, [], t, name, time)).toBe('Urgent · prélevé à 14:06')
  })
})

describe('patient fields', () => {
  it('works out the age from the birth date, or the approximate year', () => {
    const now = new Date('2026-12-11T12:00:00Z')
    expect(ageOf({ birth_date: '1997-12-12' }, now)).toBe(28)
    expect(ageOf({ birth_date: '1997-12-11' }, now)).toBe(29)
    expect(ageOf({ approx_birth_year: 1996 }, now)).toBe(30)
    expect(ageOf({}, now)).toBeNull()
  })

  it('groups the national number by four', () => {
    expect(formatNin('109901234567890123')).toBe('1099 0123 4567 8901 23')
  })
})
