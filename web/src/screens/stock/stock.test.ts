import { describe, expect, it } from 'vitest'
import type { StockLine } from '../../api/types'
import { counts, stockRows } from './stock'

const line = (medicine: string, batch: string, expiry: string, expired = false): StockLine => ({ medicine, batch, expiry, quantity: 5, expired })

describe('S11 stock', () => {
  it('says which batch leaves first, which after which, and which never leaves', () => {
    const rows = stockRows([
      line('tranexamic-acid-1g', 'TX2702', '2028-02-29'),
      line('cefazolin-2g', 'CF2512', '2026-11-30', true),
      line('tranexamic-acid-1g', 'TX2611', '2027-03-31'),
      line('oxytocin-5iu', 'OX2604', '2027-09-30'),
    ])
    expect(rows.map((r) => [r.batch, r.note.kind])).toEqual([
      ['CF2512', 'expired'],
      ['OX2604', 'only'],
      ['TX2611', 'first'],
      ['TX2702', 'after'],
    ])
    expect(rows[3].note).toEqual({ kind: 'after', batch: 'TX2611' })
  })

  it('counts batches and expired ones', () => {
    expect(counts([line('a', '1', '2027-01-01'), line('a', '2', '2026-01-01', true)])).toEqual({ batches: 2, expired: 1 })
  })
})
