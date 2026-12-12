import type { AgreementStatus, Hospital } from '../../api/network'

// The agreement section of S9: an entry is agreed when a majority of the
// voting hospitals has written it (Raft, #39). This hospital always counts
// itself as reachable.
export interface AgreementSummary {
  reachable: number
  majority: number
  canAgree: boolean
}

export function agreementSummary(status: AgreementStatus, others: readonly Hospital[]): AgreementSummary {
  const reachable = 1 + others.filter((h) => h.reachable).length
  const majority = Math.floor(status.voters.length / 2) + 1
  return { reachable, majority, canAgree: reachable >= majority }
}
