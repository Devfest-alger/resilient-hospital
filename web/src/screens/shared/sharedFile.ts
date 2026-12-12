import type { CareEntry } from '../../api/types'
import type { SharedEntry, SharedLabel } from '../../api/shared'
import type { Glyph } from '../../components/StateGlyph/StateGlyph'

// Helpers of S6 (#43): Figma 169:4305. What this hospital can share from its
// own record, and where each item stands in the shared file.

// "Dans cet hôpital seulement" is everything never shared (docs/shared-file.md).
export type ItemState = SharedLabel | 'local'

export const STATE_GLYPH: Record<ItemState, Glyph> = {
  local: 'draft', // a ring: here only
  waiting: 'queued', // half disc, blue: sent, waiting
  agreed: 'accepted', // full disc, green
  to_check: 'failed', // triangle: to check
  rejected: 'declined', // cross: refused
}

export interface Candidate {
  key: string
  kind: 'arrival' | 'medicine'
  at: string
  text: string // exactly what is shared: the same text finds it in the file again
}

type Words = {
  arrival: (time: string, reason: string, vitals: string, urgency: string, allergies: string) => string
  medicine: (time: string, what: string, batches: string) => string
}

// The care entries a doctor can put in the shared file. A birth is not one:
// the newborn has her own record, linked to her mother.
export function candidates(entries: CareEntry[], words: Words, time: (iso: string) => string, vitals: (e: NonNullable<CareEntry['arrival']>) => string, medicine: (e: NonNullable<CareEntry['medicine']>) => string): Candidate[] {
  const out: Candidate[] = []
  for (const e of [...entries].sort((a, b) => b.at.localeCompare(a.at))) {
    if (e.arrival) {
      const a = e.arrival
      const allergies = a.allergies.status === 'known' ? (a.allergies.items ?? []).join(', ') : a.allergies.status
      out.push({ key: `arrival-${e.at}`, kind: 'arrival', at: e.at, text: words.arrival(time(e.at), a.reason, vitals(a), a.urgency, allergies) })
    } else if (e.medicine) {
      out.push({ key: `medicine-${e.at}`, kind: 'medicine', at: e.at, text: words.medicine(time(e.at), medicine(e.medicine), e.medicine.batches.map((b) => b.batch).join(', ')) })
    }
  }
  return out
}

// Where an item stands: the shared entry with the same text, if any.
export function stateOf(text: string, file: SharedEntry[]): ItemState {
  const found = [...file].reverse().find((e) => e.text === text)
  return found ? found.label : 'local'
}

// The file's entries a person reads: newest first; a replaced version stays
// readable ("historique"); the opening and access entries are the file's own
// bookkeeping, shown in the access line instead.
export function readable(file: SharedEntry[]): SharedEntry[] {
  return file.filter((e) => e.type !== 'opening' && e.type !== 'access_grant').sort((a, b) => b.created_at - a.created_at)
}
