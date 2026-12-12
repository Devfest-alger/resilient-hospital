import type { NodeReach } from '../../api/client'
import type { Department, SiblingState } from '../../api/types'

// "Hospitals unreachable" comes from a mock until the network status of other
// hospitals exists (#9).
export type BannerState =
  | { kind: 'none' }
  | { kind: 'nosave'; since: Date }
  | { kind: 'gateway'; since: Date }
  | { kind: 'department'; since: Date; down: Department[] }
  | { kind: 'hospitals'; since: Date; lastAgreed: Date | null }
  | { kind: 'back'; at: Date }

// Other hospitals, as the gateway sees them.
export interface HospitalsReach {
  reachable: boolean[]
  since: string | null
  lastAgreed: string | null
}

const sinceOf = (s: SiblingState): number => (s.unreachable_since ? Date.parse(s.unreachable_since) : Date.now())

// What is wrong right now. "Back online" depends on what came before, so the
// hook adds it.
export function currentBanner(
  node: NodeReach,
  siblings: readonly SiblingState[] | undefined,
  hospitals?: HospitalsReach,
): BannerState {
  if (!node.reachable) return { kind: 'nosave', since: node.since ?? new Date() }
  const down = (siblings ?? []).filter((s) => !s.reachable)
  if (down.length === 0) {
    // Inside the hospital all is well: are the other hospitals cut off?
    if (hospitals && hospitals.reachable.length > 0 && hospitals.reachable.every((r) => !r)) {
      return {
        kind: 'hospitals',
        since: new Date(hospitals.since ?? Date.now()),
        lastAgreed: hospitals.lastAgreed ? new Date(hospitals.lastAgreed) : null,
      }
    }
    return { kind: 'none' }
  }
  // Without the gateway nothing leaves the hospital: that matters more than any one department.
  const gateway = down.find((s) => s.name === 'gateway')
  if (gateway) return { kind: 'gateway', since: new Date(sinceOf(gateway)) }
  return {
    kind: 'department',
    since: new Date(Math.min(...down.map(sinceOf))),
    down: down.map((s) => s.name),
  }
}
