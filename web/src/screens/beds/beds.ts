import type { Bed, BedState, Department, Stay } from '../../api/types'
import type { Glyph } from '../../components/StateGlyph/StateGlyph'

// Helpers of S5 (#38): Figma 167:3372.

// A shape for each state, as on the frame: occupied a ring, free a check in a
// disc, to clean a half disc, closed a cross.
export const BED_GLYPH: Record<BedState, Glyph> = {
  used: 'draft',
  free: 'admitted',
  to_clean: 'queued',
  closed: 'declined',
}

// "12 lits · 3 libres · 1 à nettoyer · 1 fermé": the counts of a department.
export function bedCounts(beds: Bed[]): Record<BedState | 'all', number> {
  const counts = { all: beds.length, free: 0, used: 0, to_clean: 0, closed: 0 }
  for (const b of beds) counts[b.state]++
  return counts
}

// The order of the list: free first (what one looks for), then to clean,
// occupied, closed; by label inside each.
const ORDER: Record<BedState, number> = { free: 0, to_clean: 1, used: 2, closed: 3 }
export function sortBeds(beds: Bed[]): Bed[] {
  return [...beds].sort((a, b) => ORDER[a.state] - ORDER[b.state] || a.label.localeCompare(b.label, 'fr', { numeric: true }))
}

// Open stays of the department that have no bed yet: who a free bed can go to.
export function staysWithoutBed(stays: Stay[], beds: Bed[], department: Department): Stay[] {
  const inBed = new Set(beds.filter((b) => b.stay).map((b) => b.stay))
  return stays.filter((s) => s.open && s.responsible === department && !inBed.has(s.id))
}
