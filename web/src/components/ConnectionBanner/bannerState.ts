import type { NodeReach } from '../../api/client'
import type { Department, SiblingState } from '../../api/types'

export type BannerState =
  | { kind: 'none' }
  | { kind: 'nosave'; since: Date }
  | { kind: 'offline'; since: Date; down: Department[]; isAlone: boolean }
  | { kind: 'back'; at: Date }

// What is wrong right now. "Back online" depends on what came before, so the
// hook adds it.
export function currentBanner(node: NodeReach, siblings: readonly SiblingState[] | undefined): BannerState {
  if (!node.reachable) return { kind: 'nosave', since: node.since ?? new Date() }
  const down = (siblings ?? []).filter((s) => !s.reachable)
  if (down.length === 0) return { kind: 'none' }
  const times = down.map((s) => (s.unreachable_since ? Date.parse(s.unreachable_since) : Date.now()))
  return {
    kind: 'offline',
    since: new Date(Math.min(...times)),
    down: down.map((s) => s.name),
    isAlone: down.length === siblings?.length,
  }
}
