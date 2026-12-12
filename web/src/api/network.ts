import { markMock } from './mock/node'
import { mockAgreement, mockHeld, mockHospitals, mockQueue, mockWaiting } from './mock/network'

// What S9 shows about other hospitals and the agreement between them. None
// of it has a route yet: each call marks the page "Données simulées" and
// names the issue it waits for. When the backend has a route, only this file
// changes.

export type { AgreementStatus, HeldEntry, Hospital, QueuedEntry } from './mock/network'

// Other hospitals: reachable, last heard, entries waiting for them (#9).
export async function getHospitals() {
  markMock('hospitals')
  return mockHospitals()
}

// Incoming entries held for a person to decide (#14).
export async function getHeld() {
  markMock('held')
  return mockHeld()
}

// Entries signed here, waiting for the hospitals' agreement (#42).
export async function getAgreementQueue() {
  markMock('agreement-queue')
  return mockQueue()
}

// Who votes, the leader, the last agreed entry (#39, gap 10 of #84).
export async function getAgreement() {
  markMock('agreement')
  return mockAgreement()
}

// Requests still waiting for each department of this hospital (#84).
export async function getWaiting() {
  markMock('waiting')
  return mockWaiting()
}
