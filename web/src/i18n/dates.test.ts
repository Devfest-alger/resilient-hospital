import { describe, expect, it } from 'vitest'
import { formatDay, formatTime } from './dates'

// 13:05 UTC is 14:05 in Algiers (UTC+1, no summer time).
const moment = new Date('2026-12-11T13:05:00Z')

describe('dates', () => {
  it('writes the time in Algiers, on 24 hours', () => {
    expect(formatTime(moment)).toBe('14:05')
  })

  it('writes the day in French with a capital', () => {
    expect(formatDay(moment, 'fr')).toBe('Vendredi 11 décembre')
  })

  it('writes the day in Arabic with Western digits', () => {
    const day = formatDay(moment, 'ar')
    expect(day).toContain('11')
    expect(day).toContain('ديسمبر')
    expect(day).not.toMatch(/[٠-٩]/)
  })
})
