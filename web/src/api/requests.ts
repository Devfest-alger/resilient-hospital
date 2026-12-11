import { call } from './client'
import type {
  Department,
  ImageRef,
  LabValue,
  ReadinessItem,
  ReportDraft,
  ReportView,
  Request,
  RequestIn,
  ResultView,
  Slot,
  Specimen,
  Step,
} from './types'

const at = (id: string) => `/api/requests/${encodeURIComponent(id)}`

// `in`: open requests to the department, urgent first. `out`: all it sent, newest first.
// `department` is needed only when the person works in several departments on this node.
export function listRequests(box: 'in' | 'out', department?: Department): Promise<Request[]> {
  const query = new URLSearchParams({ box })
  if (department) query.set('department', department)
  return call<Request[]>('GET', `/api/requests?${query}`)
}

export const getRequest = (id: string): Promise<Request> => call<Request>('GET', at(id))

export const createRequest = (request: RequestIn): Promise<Request> => call<Request>('POST', '/api/requests', request)

export const cancelRequest = (id: string): Promise<Request> => call<Request>('POST', `${at(id)}/cancel`, {})

export const acceptRequest = (id: string): Promise<Request> => call<Request>('POST', `${at(id)}/accept`, {})

export const declineRequest = (id: string, reason: string): Promise<Request> =>
  call<Request>('POST', `${at(id)}/decline`, { reason })

export const finishRequest = (id: string): Promise<Request> => call<Request>('POST', `${at(id)}/done`, {})

// Only steps that carry no data: lab received; medicine prepared; imaging arrived, performed; surgery finished.
export const stepRequest = (id: string, step: Step): Promise<Request> =>
  call<Request>('POST', `${at(id)}/step`, { step })

export const recordSpecimen = (id: string, specimen: Specimen): Promise<Request> =>
  call<Request>('POST', `${at(id)}/specimen`, specimen)

export const enterResult = (id: string, values: LabValue[]): Promise<Request> =>
  call<Request>('POST', `${at(id)}/result`, { values })

// One person releasing alone must give a reason.
export const releaseResult = (id: string, onePerson = false, reason = ''): Promise<Request> =>
  call<Request>('POST', `${at(id)}/release`, { one_person: onePerson, reason })

export const getResult = (id: string): Promise<ResultView> => call<ResultView>('GET', `${at(id)}/result`)

export const dispense = (id: string): Promise<Request> => call<Request>('POST', `${at(id)}/dispense`, {})

export const schedule = (id: string, slot: Slot): Promise<Request> => call<Request>('POST', `${at(id)}/schedule`, slot)

export const checkReadiness = (id: string, checked: ReadinessItem[]): Promise<Request> =>
  call<Request>('POST', `${at(id)}/readiness`, { checked })

// A reason is required when a readiness item is missing.
export const startSurgery = (id: string, checked: ReadinessItem[], reason = ''): Promise<Request> =>
  call<Request>('POST', `${at(id)}/start`, { checked, reason })

export const writeReport = (id: string, conclusion: string): Promise<ReportDraft> =>
  call<ReportDraft>('POST', `${at(id)}/report`, { conclusion })

// One PNG or JPEG, 2 MiB and 4096 px at most; 413 `too_large` otherwise.
export const attachReportImage = (id: string, image: Blob): Promise<ImageRef> =>
  call<ImageRef>('PUT', `${at(id)}/report/image`, image)

export const releaseReport = (id: string): Promise<Request> => call<Request>('POST', `${at(id)}/report/release`, {})

export const getReport = (id: string): Promise<ReportView> => call<ReportView>('GET', `${at(id)}/report`)

// The image comes back as raw bytes: use this as an <img src>.
export const reportImageUrl = (id: string): string => `${at(id)}/report/image`
