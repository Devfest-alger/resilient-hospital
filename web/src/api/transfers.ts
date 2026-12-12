import { call } from './client'

// Transfers between hospitals (#45): internal/transfer, served by the
// gateway. Shapes as transfer.go sends them.

export type TransferState = 'asked' | 'agreed' | 'refused' | 'confirmed' | 'arrived' | 'to_check'
export type Urgency = 'urgent' | 'very_urgent' | 'life_threatening'

export interface TransferRequest {
  reason: string
  condition: string
  needs: string
  urgency: Urgency
  sex?: string
  age?: number
  asked_by: string
  asked_at: string
  specialty?: string
}

export interface Agreement {
  how: 'screen' | 'phone' | 'none'
  who?: string
  number?: string
  at: string
  note?: string
}

export interface TransferStep {
  what: string
  by: string
  at: string
  agreement?: Agreement
  note?: string
}

export interface Transfer {
  id: string
  direction: 'out' | 'in'
  peer: string
  patient?: string
  file_id?: string
  state: TransferState
  request: TransferRequest
  steps: TransferStep[]
  updated_at: string
  agreement?: Agreement
}

export interface AskIn {
  patient: string
  to: string
  reason: string
  condition: string
  needs: string
  urgency: Urgency
  specialty?: string
}

const at = (direction: 'in' | 'out', id: string) => `/api/transfers/${direction}/${encodeURIComponent(id)}`

export const listTransfers = (): Promise<Transfer[]> => call<Transfer[]>('GET', '/api/transfers')
export const getTransfer = (direction: 'in' | 'out', id: string): Promise<Transfer> => call<Transfer>('GET', at(direction, id))
export const askTransfer = (body: AskIn): Promise<Transfer> => call<Transfer>('POST', '/api/transfers', body)
export const recordPhone = (id: string, body: { who?: string; number?: string; at?: string; emergency?: string }): Promise<Transfer> =>
  call<Transfer>('POST', `${at('out', id)}/phone`, body)
export const confirmTransfer = (id: string): Promise<Transfer> => call<Transfer>('POST', `${at('out', id)}/confirm`)
export const answerTransfer = (id: string, agreed: boolean, note: string): Promise<Transfer> =>
  call<Transfer>('POST', `${at('in', id)}/answer`, { agreed, note })
export const arriveTransfer = (id: string, body: { matches: boolean; nin?: string; department: string; state?: string }): Promise<Transfer> =>
  call<Transfer>('POST', `${at('in', id)}/arrive`, body)
