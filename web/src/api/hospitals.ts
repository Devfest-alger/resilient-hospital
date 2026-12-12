import { call } from './client'

// Gateway node only, for the administrator (#182). cmd/hospital/hospitals.go.

export type JoinState = 'pending' | 'proposed' | 'stale' | 'refused'

export interface JoinRequest {
  id: string
  at: string // the hospital whose join door holds it
  name: string
  address: string
  range: string
  fingerprint: string
  signed_by: string[]
  need: number
  signers: string[]
  state: JoinState
  answer?: string
  reason?: string
  position?: number
}

export interface HospitalsView {
  version: number
  hospitals: string[]
  here: string
  requests: JoinRequest[]
}

export interface Invitation {
  name: string
  code: string
  expires: number // Unix seconds
}

// Its own cache key: ['hospitals'] holds the network status, another shape (getHospitals).
export const HOSPITAL_LIST_KEY = ['hospital-list']

export const listHospitals = (): Promise<HospitalsView> => call<HospitalsView>('GET', '/api/hospitals')

export const inviteHospital = (name: string): Promise<Invitation> => call<Invitation>('POST', '/api/hospitals/invitations', { name })

const path = (r: JoinRequest) => `/api/hospitals/requests/${encodeURIComponent(r.at)}/${encodeURIComponent(r.id)}`

// 409 `refused`: another fingerprint, or the draft is not our list plus one hospital.
export const approveRequest = (r: JoinRequest): Promise<JoinRequest> => call<JoinRequest>('POST', `${path(r)}/approve`, { fingerprint: r.fingerprint })

export const refuseRequest = (r: JoinRequest): Promise<JoinRequest> => call<JoinRequest>('POST', `${path(r)}/refuse`)
