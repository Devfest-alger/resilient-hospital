import { call } from './client'
import type { CareEntry, CareIn, CareView, Given, Identity, Patient, PatientDetail, PatientIn } from './types'

const at = (id: string) => `/api/patients/${encodeURIComponent(id)}`

// At least two letters; at most 50 results, never picked for the user.
export const searchPatients = (q: string): Promise<Patient[]> =>
  call<Patient[]>('GET', `/api/patients?q=${encodeURIComponent(q)}`)

export const getPatient = (id: string): Promise<PatientDetail> => call<PatientDetail>('GET', at(id))

// 409 `exists`: ApiError.data is the patient who already has this NIN.
export const registerPatient = (patient: PatientIn): Promise<Patient> => call<Patient>('POST', '/api/patients', patient)

export const confirmIdentity = (id: string, identity: Identity): Promise<Patient> =>
  call<Patient>('POST', `${at(id)}/confirm`, identity)

export const linkPatients = (id: string, other: string): Promise<PatientDetail> =>
  call<PatientDetail>('POST', `${at(id)}/link`, { other })

export const unlinkPatients = (id: string, other: string): Promise<PatientDetail> =>
  call<PatientDetail>('POST', `${at(id)}/unlink`, { other })

export const getCare = (id: string): Promise<CareView> => call<CareView>('GET', `${at(id)}/care`)

export function addCare(id: string, care: Extract<CareIn, { kind: 'arrival' }>): Promise<CareEntry>
export function addCare(id: string, care: Extract<CareIn, { kind: 'medicine' }>): Promise<Given>
export function addCare(id: string, care: Extract<CareIn, { kind: 'birth' }>): Promise<string[]>
export function addCare(id: string, care: CareIn): Promise<CareEntry | Given | string[]> {
  return call('POST', `${at(id)}/care`, care)
}
