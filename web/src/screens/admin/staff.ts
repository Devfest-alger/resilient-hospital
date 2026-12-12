import type { Department, Role } from '../../api/types'

// Helpers of S10b (#38). The node checks the rules (internal/staff); these
// only help typing.

// A staff number as the node accepts it: internal/staff/staff.go staffID.
export const STAFF_ID = /^[a-z][a-z0-9-]{1,31}$/

export const ROLES: Role[] = ['nurse', 'doctor', 'admission_clerk', 'lab_technician', 'lab_doctor', 'pharmacist', 'radiology_staff', 'guard_director', 'administrator']
export const DEPARTMENTS: Department[] = ['maternity', 'surgery', 'admission', 'laboratory', 'pharmacy', 'radiology', 'gateway']

// "Nadia Cherif" → "N. Cherif", as staff are named on the screens.
export function initials(name: string): string {
  const parts = name.trim().split(/\s+/)
  if (parts.length < 2) return name.trim()
  return `${parts[0][0]}. ${parts.slice(1).join(' ')}`
}
