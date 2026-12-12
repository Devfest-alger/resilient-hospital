import type { StockLine } from '../../api/types'

// Helpers of S11 (#38): Figma 168:3122. The batch that expires first leaves
// first; an expired batch stays on the list but never leaves.

export type StockRow = StockLine & {
  note: { kind: 'first' } | { kind: 'after'; batch: string } | { kind: 'expired' } | { kind: 'only' }
}

export function stockRows(lines: StockLine[]): StockRow[] {
  const sorted = [...lines].sort((a, b) => a.medicine.localeCompare(b.medicine) || a.expiry.localeCompare(b.expiry) || a.batch.localeCompare(b.batch))
  const rows: StockRow[] = []
  for (const line of sorted) {
    if (line.expired) {
      rows.push({ ...line, note: { kind: 'expired' } })
      continue
    }
    const before = rows.filter((r) => r.medicine === line.medicine && r.note.kind !== 'expired')
    const usable = sorted.filter((l) => l.medicine === line.medicine && !l.expired)
    if (usable.length === 1) rows.push({ ...line, note: { kind: 'only' } })
    else if (before.length === 0) rows.push({ ...line, note: { kind: 'first' } })
    else rows.push({ ...line, note: { kind: 'after', batch: before[before.length - 1].batch } })
  }
  return rows
}

export function counts(lines: StockLine[]): { batches: number; expired: number } {
  return { batches: lines.length, expired: lines.filter((l) => l.expired).length }
}
