import type { Patient } from '../api/types'

// Age in whole years from the birth date, or from the approximate birth year
// when only an age was known. Null when nothing is known.
export function ageOf(patient: Pick<Patient, 'birth_date' | 'approx_birth_year'>, now = new Date()): number | null {
  if (patient.birth_date) {
    const [y, m, d] = patient.birth_date.split('-').map(Number)
    let age = now.getFullYear() - y
    if (now.getMonth() + 1 < m || (now.getMonth() + 1 === m && now.getDate() < d)) age--
    return age
  }
  if (patient.approx_birth_year) return now.getFullYear() - patient.approx_birth_year
  return null
}

// "109901234567890123" → "1099 0123 4567 8901 23", as on the Figma strip.
export function formatNin(nin: string): string {
  return nin.replace(/\s+/g, '').replace(/(\d{4})(?=\d)/g, '$1 ')
}
