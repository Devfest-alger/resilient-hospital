import type { Patient } from '../../api/types'

// Helpers of S3 and S4 (#38), kept apart so they are tested.

// "85/50", "85 / 50": the blood pressure as typed at the arrival desk.
// Anything else is not a pressure: the screen says so under the field.
export function parsePressure(text: string): { systolic: number; diastolic: number } | null | 'empty' {
  const t = text.trim()
  if (!t) return 'empty'
  const m = t.match(/^(\d{2,3})\s*\/\s*(\d{2,3})$/)
  if (!m) return null
  const systolic = Number(m[1])
  const diastolic = Number(m[2])
  if (systolic < 40 || systolic > 300 || diastolic < 20 || diastolic > 200 || diastolic >= systolic) return null
  return { systolic, diastolic }
}

// "BENAMAR Yasmina": the family name in capitals first, as on paper records.
export function arrivalName(family: string, given: string): string {
  return [family.trim().toLocaleUpperCase('fr'), given.trim()].filter(Boolean).join(' ')
}

// "2026-03-12" → "12-03-2026", the screens' date format (Figma).
export function formatDate(iso: string): string {
  const m = iso.match(/^(\d{4})-(\d{2})-(\d{2})/)
  return m ? `${m[3]}-${m[2]}-${m[1]}` : ''
}

// The name a list shows: French first, Arabic when only it was typed.
export function displayName(p: Pick<Patient, 'name_fr' | 'name_ar' | 'id'>): string {
  return p.name_fr || p.name_ar || p.id
}
