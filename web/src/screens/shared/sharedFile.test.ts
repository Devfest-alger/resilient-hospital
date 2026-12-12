import { describe, expect, it } from 'vitest'
import type { SharedEntry } from '../../api/shared'
import type { CareEntry } from '../../api/types'
import { candidates, readable, stateOf } from './sharedFile'

const words = {
  arrival: (time: string, reason: string, vitals: string, urgency: string, allergies: string) => `Arrivée ${time} : ${reason} · ${vitals} · ${urgency} · ${allergies}`,
  medicine: (time: string, what: string, batches: string) => `${what} ${time}, lot ${batches}`,
}
const care: CareEntry[] = [
  { type: 'care.vitals', department: 'maternity', at: '2026-12-12T13:20:00Z', by: 'staff-017', arrival: { reason: 'Travail à terme', systolic: 125, diastolic: 80, pulse: 88, urgency: 'urgent', allergies: { status: 'known', items: ['pénicilline'] } } },
  { type: 'care.medicine_given', department: 'maternity', at: '2026-12-12T14:02:00Z', by: 'staff-017', medicine: { medicine: 'oxytocin-5iu', quantity: 2, batches: [{ medicine: 'oxytocin-5iu', batch: 'OX2604', expiry: '2027-09-30', quantity: 3, expired: false }] } },
  { type: 'care.birth', department: 'maternity', at: '2026-12-12T13:41:00Z', by: 'staff-017', birth: [{ born_at: '2026-12-12T13:41:00Z', sex: 'M', weight_grams: 3250, patient: 'P2' }] },
]
const time = (iso: string) => iso.slice(11, 16)
const items = candidates(care, words, time, (a) => `TA ${a.systolic}/${a.diastolic}`, (m) => `Oxytocine × ${m.quantity}`)

const shared = (text: string, label: SharedEntry['label'], created_at = 1): SharedEntry => ({
  position: created_at,
  entry_id: `E${created_at}`,
  type: 'care_event',
  hospital: 'A',
  author: 'staff-011',
  created_at,
  version: 1,
  receivers: ['A', 'C'],
  answer: label === 'agreed' ? 'accepted' : 'waiting',
  label,
  readable: true,
  text,
})

describe('S6 what can be shared', () => {
  it('offers the arrival and the medicine, newest first, never the birth', () => {
    expect(items.map((i) => i.kind)).toEqual(['medicine', 'arrival'])
    expect(items[1].text).toBe('Arrivée 13:20 : Travail à terme · TA 125/80 · urgent · pénicilline')
  })

  it('says where each stands: here only until shared, then the file\'s label', () => {
    expect(stateOf(items[0].text, [])).toBe('local')
    expect(stateOf(items[0].text, [shared(items[0].text, 'waiting')])).toBe('waiting')
    expect(stateOf(items[0].text, [shared(items[0].text, 'waiting', 1), shared(items[0].text, 'agreed', 2)])).toBe('agreed')
  })

  it('reads the file newest first, without its bookkeeping entries', () => {
    const file = [{ ...shared('', 'agreed', 1), type: 'opening' }, shared('a', 'agreed', 2), shared('b', 'waiting', 3), { ...shared('B', 'agreed', 4), type: 'access_grant' }]
    expect(readable(file).map((e) => e.text)).toEqual(['b', 'a'])
  })
})
