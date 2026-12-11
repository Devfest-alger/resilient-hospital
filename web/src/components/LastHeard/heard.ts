// What "Last heard" (Figma 107:869) shows for a department or a hospital:
// quiet while fresh; after 15 minutes, a warning and the time; unreachable, a
// warning and since when.
export const STALE_MS = 15 * 60_000

export type Heard =
  | { kind: 'fresh'; at: Date | null }
  | { kind: 'stale'; at: Date }
  | { kind: 'unreachable'; since: Date }

export function heard(reachable: boolean, lastHeard: string | null, unreachableSince: string | null, now = new Date()): Heard {
  if (!reachable) return { kind: 'unreachable', since: new Date(unreachableSince ?? lastHeard ?? now) }
  const at = lastHeard ? new Date(lastHeard) : null
  if (at && now.getTime() - at.getTime() > STALE_MS) return { kind: 'stale', at }
  return { kind: 'fresh', at }
}
