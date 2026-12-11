import type { NodeReach } from '../../api/client'
import type { Department, SiblingState } from '../../api/types'

// "Hospitals unreachable" waits for the network status of other hospitals (#9).
export type BannerState =
  | { kind: 'none' }
  | { kind: 'nosave'; since: Date }
  | { kind: 'gateway'; since: Date }
  | { kind: 'department'; since: Date; down: Department[] }
  | { kind: 'back'; at: Date }

const sinceOf = (s: SiblingState): number => (s.unreachable_since ? Date.parse(s.unreachable_since) : Date.now())

// What is wrong right now. "Back online" depends on what came before, so the
// hook adds it.
export function currentBanner(node: NodeReach, siblings: readonly SiblingState[] | undefined): BannerState {
  if (!node.reachable) return { kind: 'nosave', since: node.since ?? new Date() }
  const down = (siblings ?? []).filter((s) => !s.reachable)
  if (down.length === 0) return { kind: 'none' }
  // Without the gateway nothing leaves the hospital: that matters more than any one department.
  const gateway = down.find((s) => s.name === 'gateway')
  if (gateway) return { kind: 'gateway', since: new Date(sinceOf(gateway)) }
  return {
    kind: 'department',
    since: new Date(Math.min(...down.map(sinceOf))),
    down: down.map((s) => s.name),
  }
}
