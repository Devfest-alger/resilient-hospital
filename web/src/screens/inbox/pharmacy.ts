import type { StockLine } from '../../api/types'

// What the pharmacy panel shows about stock (S2c): the batch that leaves
// first, and what remains after giving what was asked. Expired batches,
// marked by the node, never leave. The node gives the oldest usable batches
// first and never goes below zero: a short stock gives what remains
// ("1 sur 2").
export interface StockForRequest {
  first: StockLine | null // the batch that leaves first
  usable: number // all usable units of this medicine here
  given: number // what dispensing now would give
  after: number // what remains after
  short: number // how many are missing
}

export function stockForRequest(lines: StockLine[], medicine: string, asked: number): StockForRequest {
  const usable = lines
    .filter((l) => l.medicine === medicine && !l.expired && l.quantity > 0)
    .sort((a, b) => a.expiry.localeCompare(b.expiry) || a.batch.localeCompare(b.batch))
  const total = usable.reduce((n, l) => n + l.quantity, 0)
  const given = Math.min(asked, total)
  return { first: usable[0] ?? null, usable: total, given, after: total - given, short: asked - given }
}

// "2027-03-31" → "03-2027", as on the Figma panel.
export const expiryMonth = (expiry: string): string => `${expiry.slice(5, 7)}-${expiry.slice(0, 4)}`
