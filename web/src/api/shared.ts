import { call } from './client'
import { bloodGroup } from './directory'
import { markMock } from './mock/node'

// A patient's shared file (#41, #42, screens #43): internal/network/shared,
// served by the gateway (docs/shared-file.md). Shapes as http.go and
// shared.go send them.

export type SharedType = 'opening' | 'summary' | 'care_event' | 'transfer' | 'remark' | 'lab' | 'imaging' | 'access_grant' | string
// What a person is told about an entry.
export type SharedLabel = 'agreed' | 'waiting' | 'to_check' | 'rejected'

export interface SharedEntry {
  position: number
  entry_id: string
  type: SharedType
  hospital: string
  author: string
  created_at: number // Unix seconds
  version: number
  replaces?: string[]
  receivers: string[]
  answer: string // accepted, disputed, rejected, or waiting
  reason?: string
  label: SharedLabel
  state?: 'current' | 'replaced' | 'disputed'
  readable: boolean
  text?: string
}

export interface SharedAllergy {
  name: string
  entry_id: string
  hospital: string
  disputed: boolean
}

export interface SharedView {
  file_id: string
  access: string[]
  allergies: SharedAllergy[]
  disputed: boolean
  last_confirmed_at?: number
  entries: SharedEntry[]
}

export interface ShareIn {
  type: 'summary' | 'care_event' | 'remark' | 'transfer' | 'lab' | 'imaging'
  text?: string
  source?: string // lab, imaging: the request
  replaces?: string[]
  allergies?: string[]
}

export interface ShareResult {
  entry_id: string
  position: number
  answer: string
  reason?: string
}

export interface QueuedEntry {
  entry_id: string
  file_id: string
  type: SharedType
  queued_at: number
  tries: number
  last_error?: string
  sent_at?: number
}

export interface QueueView {
  waiting: number
  last_confirmed_at?: number
  last_round?: { started: string; finished?: string; agreed: number; to_check: number; rejected: number }
  entries: QueuedEntry[]
}

const at = (patient: string) => `/api/shared/${encodeURIComponent(patient)}`

export const getSharedFile = (patient: string): Promise<SharedView> => call<SharedView>('GET', at(patient))
export const shareInFile = (patient: string, entry: ShareIn): Promise<ShareResult> => call<ShareResult>('POST', `${at(patient)}/entries`, entry)
export const grantAccess = (patient: string, hospital: string): Promise<ShareResult> => call<ShareResult>('POST', `${at(patient)}/access`, { hospital })
export const settleSummary = (patient: string, text: string, allergies: string[]): Promise<ShareResult> =>
  call<ShareResult>('POST', `${at(patient)}/settle`, { text, allergies })
export const getNetworkQueue = (): Promise<QueueView> => call<QueueView>('GET', '/api/network/queue')

// --- S4's entry from another hospital, still invented (#38) -------------------

export interface OtherHospitalEntry {
  id: string
  kind: 'blood_group'
  value: string
  hospital: string
  written: string
  received: string
  agreed: boolean
}

export function getSharedEntries(patient: string): OtherHospitalEntry[] {
  markMock('shared-file')
  return [
    {
      id: `shared-${patient}`,
      kind: 'blood_group',
      value: bloodGroup(patient),
      hospital: 'C',
      written: '2024',
      received: new Date(Date.now() - 45 * 60_000).toISOString(),
      agreed: true,
    },
  ]
}
