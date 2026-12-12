import type { Language } from '../i18n/dates'
import { mockBloodGroup, mockMedicineName, mockMedicineUnit, mockPhone, mockStaffName } from './mock/directory'
import { markMock } from './mock/node'
import type { Department } from './types'

// What the screens show and the backend does not give yet (#84). Each call
// marks the page "Données simulées" and names what it waits for. When the
// backend has a route, only this file changes.

// Staff are known by number on a department's node; names need a route.
export function staffName(id: string, language: Language): string {
  markMock('staff-names')
  return mockStaffName(id, language)
}

// The patient record has no blood group yet (#84, #45).
export function bloodGroup(patient: string): string {
  markMock('blood-group')
  return mockBloodGroup(patient)
}

// Requests carry medicine ids such as oxytocin-5iu, with no name or unit.
// `short`: the name without its dose, for a list.
export function medicineName(id: string, language: Language, short = false): string {
  markMock('medicine-names')
  return mockMedicineName(id, language, short)
}

// "2 ampoules", "1 flacon"; `short`: "2 amp.", "1 fl.".
export function medicineQuantity(id: string, quantity: number, language: Language, short = false): string {
  markMock('medicine-names')
  return mockMedicineUnit(id, quantity, language, short)
}

// The extension to call a department on, for "Non reçue · appelez".
export function departmentPhone(department: Department): string {
  markMock('phones')
  return mockPhone(department)
}
