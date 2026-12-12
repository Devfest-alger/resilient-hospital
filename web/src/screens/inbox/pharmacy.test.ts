import { describe, expect, it } from 'vitest'
import type { StockLine } from '../../api/types'
import { expiryMonth, stockForRequest } from './pharmacy'

const line = (batch: string, expiry: string, quantity: number, expired = false): StockLine => ({
  medicine: 'tranexamic-acid-1g', batch, expiry, quantity, expired,
})

describe('the S2c stock lines', () => {
  it('gives the batch that expires first, never an expired one', () => {
    const s = stockForRequest([line('LATE', '2028-01-31', 30), line('TX2611', '2027-03-31', 14), line('OLD', '2026-11-30', 6, true)], 'tranexamic-acid-1g', 2)
    expect(s.first?.batch).toBe('TX2611')
    expect(s.usable).toBe(44)
    expect(s.after).toBe(42)
    expect(s.short).toBe(0)
  })

  it('gives what remains when the stock is short ("1 sur 2"), never below zero', () => {
    const s = stockForRequest([line('TX2611', '2027-03-31', 1)], 'tranexamic-acid-1g', 2)
    expect([s.given, s.after, s.short]).toEqual([1, 0, 1])
  })

  it('has no batch when everything is expired', () => {
    const s = stockForRequest([line('OLD', '2026-11-30', 6, true)], 'tranexamic-acid-1g', 2)
    expect(s.first).toBeNull()
    expect(s.given).toBe(0)
  })

  it('writes the expiry as month-year', () => {
    expect(expiryMonth('2027-03-31')).toBe('03-2027')
  })
})
