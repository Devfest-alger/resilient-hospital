import { describe, expect, it } from 'vitest'
import { arrivalName, displayName, formatDate, parsePressure } from './patients'

describe('S3 arrival form', () => {
  it('reads a blood pressure as typed', () => {
    expect(parsePressure('85/50')).toEqual({ systolic: 85, diastolic: 50 })
    expect(parsePressure(' 125 / 80 ')).toEqual({ systolic: 125, diastolic: 80 })
    expect(parsePressure('')).toBe('empty')
  })

  it('refuses what is not a pressure', () => {
    expect(parsePressure('85')).toBeNull()
    expect(parsePressure('50/85')).toBeNull() // the higher number comes first
    expect(parsePressure('900/50')).toBeNull()
    expect(parsePressure('abc')).toBeNull()
  })

  it('writes the family name in capitals first', () => {
    expect(arrivalName('Benamar', 'Yasmina')).toBe('BENAMAR Yasmina')
    expect(arrivalName('', 'Yasmina')).toBe('Yasmina')
    expect(arrivalName('  ', '')).toBe('')
  })

  it('writes dates as on the screens, and names French first', () => {
    expect(formatDate('1988-03-12')).toBe('12-03-1988')
    expect(formatDate('')).toBe('')
    expect(displayName({ id: 'P1', name_fr: '', name_ar: 'أمينة' })).toBe('أمينة')
    expect(displayName({ id: 'P1', name_fr: undefined, name_ar: undefined })).toBe('P1')
  })
})
