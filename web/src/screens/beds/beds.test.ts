import { describe, expect, it } from 'vitest'
import type { Bed, Stay } from '../../api/types'
import { bedCounts, sortBeds, staysWithoutBed } from './beds'

const bed = (label: string, state: Bed['state'], stay = ''): Bed => ({ id: `maternity-${label}`, department: 'maternity', label, state, patient: stay ? 'P1' : '', stay, at: '' })
const stay = (id: string, open = true, responsible: Stay['responsible'] = 'maternity'): Stay => ({
  id,
  patient: `P-${id}`,
  patient_name: id,
  reason: '',
  opened_in: responsible,
  responsible,
  opened_at: '',
  opened_by: '',
  open,
  closed_at: '',
  closed_by: '',
})

describe('S5 beds', () => {
  it('counts the beds by state', () => {
    const beds = [bed('M-1', 'free'), bed('M-2', 'free'), bed('M-3', 'used', 'S1'), bed('M-4', 'to_clean'), bed('M-5', 'closed')]
    expect(bedCounts(beds)).toEqual({ all: 5, free: 2, used: 1, to_clean: 1, closed: 1 })
  })

  it('lists free beds first, then to clean, occupied, closed, by label', () => {
    const beds = [bed('M-10', 'used', 'S1'), bed('M-2', 'free'), bed('M-11', 'closed'), bed('M-9', 'free'), bed('M-5', 'to_clean')]
    expect(sortBeds(beds).map((b) => b.label)).toEqual(['M-2', 'M-9', 'M-5', 'M-10', 'M-11'])
  })

  it('offers a free bed only to open stays of the department that have none', () => {
    const beds = [bed('M-1', 'used', 'S1')]
    const stays = [stay('S1'), stay('S2'), stay('S3', false), stay('S4', true, 'surgery')]
    expect(staysWithoutBed(stays, beds, 'maternity').map((s) => s.id)).toEqual(['S2'])
  })
})
