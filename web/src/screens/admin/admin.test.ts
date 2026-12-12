import { describe, expect, it } from 'vitest'
import type { AuditLine } from '../../api/audit'
import { filterAudit } from './audit'
import { initials, STAFF_ID } from './staff'

const line = (who: string, action: AuditLine['action'], allowed: boolean, patient = ''): AuditLine => ({ at: '', who, role: 'doctor', action, detail: {}, patient, allowed })

describe('S10a audit filters', () => {
  const lines = [line('staff-002', 'read_denied', false), line('staff-011', 'sign_in', true), line('staff-001', 'held_linked', true, '000000194031200170')]

  it('keeps everything without a filter', () => {
    expect(filterAudit(lines, { nin: '', who: '', action: '', decision: '' })).toHaveLength(3)
  })

  it('finds a patient by NIN, spaces ignored', () => {
    expect(filterAudit(lines, { nin: '0000 0019 4031', who: '', action: '', decision: '' }).map((l) => l.who)).toEqual(['staff-001'])
  })

  it('filters by person, action and decision', () => {
    expect(filterAudit(lines, { nin: '', who: 'staff-011', action: '', decision: '' })).toHaveLength(1)
    expect(filterAudit(lines, { nin: '', who: '', action: 'read_denied', decision: '' })).toHaveLength(1)
    expect(filterAudit(lines, { nin: '', who: '', action: '', decision: 'denied' }).map((l) => l.who)).toEqual(['staff-002'])
  })
})

describe('S10b accounts', () => {
  it('accepts staff numbers as the node does', () => {
    expect(STAFF_ID.test('staff-040')).toBe(true)
    expect(STAFF_ID.test('Staff-040')).toBe(false)
    expect(STAFF_ID.test('s')).toBe(false)
  })

  it('names a person with an initial', () => {
    expect(initials('Nadia Cherif')).toBe('N. Cherif')
    expect(initials('Nadia')).toBe('Nadia')
  })
})
