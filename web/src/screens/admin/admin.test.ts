import { describe, expect, it } from 'vitest'
import type { AuditLine } from '../../api/audit'
import { filterAudit } from './audit'
import { HOSPITAL_LIST_KEY } from '../../api/hospitals'
import { groupFingerprint, HOSPITAL_NAME, matchesSpoken, minutesLeft } from './hospitals'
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

describe('#182 new hospitals', () => {
  it('accepts names as the gateway does', () => {
    expect(HOSPITAL_NAME.test('D')).toBe(true)
    expect(HOSPITAL_NAME.test('hopital-oran-2')).toBe(true)
    expect(HOSPITAL_NAME.test('../D')).toBe(false)
    expect(HOSPITAL_NAME.test('D E')).toBe(false)
    expect(HOSPITAL_NAME.test('')).toBe(false)
  })

  it('groups a fingerprint by four, to read aloud', () => {
    expect(groupFingerprint('8e0ed4b957e9')).toBe('8e0e d4b9 57e9')
  })

  it('approves only once the fingerprint read by phone matches', () => {
    const fp = '8e0ed4b957e99d65be4a3bfd7cc112f1471b3618cb33f2b87f9fb8b6f3d577e4'
    expect(matchesSpoken(fp, '8E0E D4B9')).toBe(true)
    expect(matchesSpoken(fp, '8e0ed4b957')).toBe(true)
    expect(matchesSpoken(fp, '8e0e d4b')).toBe(false) // too short
    expect(matchesSpoken(fp, '8e0e d4b8')).toBe(false) // another list
    expect(matchesSpoken(fp, '')).toBe(false)
  })

  it('counts the minutes left, never below zero', () => {
    const now = new Date('2026-12-12T10:00:00Z')
    expect(minutesLeft(now.getTime() / 1000 + 30 * 60, now)).toBe(30)
    expect(minutesLeft(now.getTime() / 1000 - 60, now)).toBe(0)
  })
})

describe('the hospital list cache', () => {
  it('does not share the key of the network status, which has another shape', () => {
    expect(HOSPITAL_LIST_KEY).not.toEqual(['hospitals'])
  })
})
