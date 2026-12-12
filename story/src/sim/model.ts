// The sandbox's network (#164): machines, links, and what travels between
// them. Plain data; engine.ts moves it forward in time with the rules of the
// real system (spec.md §5).

export type NodeKind = 'department' | 'switch' | 'gateway'
export type LinkType = 'lan' | 'internet'

// Department codes from the Figma identity page: a square, a short code.
export const DEPARTMENTS = ['MAT', 'PHA', 'LAB', 'URG', 'RAD', 'BLO', 'ADM'] as const
export type DepartmentCode = (typeof DEPARTMENTS)[number]

export interface SimNode {
  id: string
  kind: NodeKind
  hospital: string // "A", "B"…
  code: string // MAT, PHA… for a department; the hospital's letter for a gateway; "LAN" for a switch
  x: number
  y: number
  up: boolean
}

export interface SimLink {
  id: string
  a: string
  b: string
  type: LinkType
  up: boolean
}

// Something sent: a request between two departments, its answer, or a copy
// of a shared entry from one hospital's gateway to another's.
export interface Packet {
  id: string // unique: a second copy with the same id would be a duplicate
  number: number // the sender's numbering, as in a department's feed
  kind: 'request' | 'answer' | 'entry'
  from: string
  to: string
  urgent: boolean
  entry: string | null
  created: number // simulated ms
  path: string[] | null // while moving
  hop: number
  t: number // 0 to 1 along the current hop
  // moving: on a link; waiting: kept by its sender, no way leads there;
  // queued: arrived beside a stopped department, in its queue
  state: 'moving' | 'waiting' | 'queued'
  tries: number
  nextTry: number
  called: boolean // urgent and not received after a minute: "call them"
  queuedAt: number
}

// A shared entry and the hospitals that stored it.
export interface Entry {
  id: string
  author: string // hospital letter
  number: number
  stored: string[]
  agreed: boolean
}

export interface LogLine {
  at: number
  kind: 'ok' | 'wait' | 'alarm' | 'info' | 'agreed'
  key: string // a key of the sandbox texts
  params: Record<string, string>
}

export interface SimState {
  nodes: SimNode[]
  links: SimLink[]
  packets: Packet[]
  entries: Entry[]
  received: Record<string, string[]> // node id → packet ids it stored
  logs: Record<string, string[]> // hospital → the entries in its copy of the shared record
  time: number // simulated ms since 14:00:00
  counter: number // for ids
  numbers: Record<string, number> // each sender's last number
  delivered: number
  duplicates: number
  log: LogLine[]
  auto: boolean
  nextAuto: number
  nextSync: number
}

export const HOP_MS = 700 // simulated time to cross one link
export const CALL_AFTER_MS = 60_000 // "Non reçue · appelez" after 1 minute (urgent)
export const AUTO_EVERY_MS = 4_000
export const SYNC_MS = 500 // gateways copy each other's record this often
export const DRAIN_MS = 450 // a queue goes in one item at a time
export const LOG_MAX = 120

// Retries after 1, 2, 4… seconds, at most 30 s apart (docs/messages.md).
export function backoff(tries: number): number {
  return Math.min(30_000, 1000 * 2 ** Math.max(0, tries - 1))
}

export function label(node: SimNode): string {
  return node.kind === 'department' ? `${node.code} ${node.hospital}` : node.code
}

export function empty(): SimState {
  return {
    nodes: [],
    links: [],
    packets: [],
    entries: [],
    received: {},
    logs: {},
    time: 0,
    counter: 0,
    numbers: {},
    delivered: 0,
    duplicates: 0,
    log: [],
    auto: false,
    nextAuto: AUTO_EVERY_MS,
    nextSync: 0,
  }
}

// --- building the network --------------------------------------------------

export function nextId(state: SimState, prefix: string): [SimState, string] {
  const counter = state.counter + 1
  return [{ ...state, counter }, `${prefix}${counter}`]
}

export function addNode(state: SimState, node: Omit<SimNode, 'id' | 'up'>): SimState {
  const [s, id] = nextId(state, 'n')
  return { ...s, nodes: [...s.nodes, { ...node, id, up: true }] }
}

export type LinkRefusal = 'same' | 'exists' | 'deptOutside' | 'switchOutside'

// The perimeter of the real system: inside a hospital, its own network; between
// hospitals, only gateways, over the internet (spec.md §5, deny by default).
export function linkType(a: SimNode, b: SimNode): LinkType | LinkRefusal {
  if (a.id === b.id) return 'same'
  if (a.hospital === b.hospital) return 'lan'
  if (a.kind === 'gateway' && b.kind === 'gateway') return 'internet'
  return a.kind === 'department' || b.kind === 'department' ? 'deptOutside' : 'switchOutside'
}

export function addLink(state: SimState, a: string, b: string): SimState | LinkRefusal {
  const na = state.nodes.find((n) => n.id === a)
  const nb = state.nodes.find((n) => n.id === b)
  if (!na || !nb) return 'same'
  const type = linkType(na, nb)
  if (type !== 'lan' && type !== 'internet') return type
  if (state.links.some((l) => (l.a === a && l.b === b) || (l.a === b && l.b === a))) return 'exists'
  const [s, id] = nextId(state, 'l')
  return { ...s, links: [...s.links, { id, a, b, type, up: true }] }
}

export function remove(state: SimState, id: string): SimState {
  const links = state.links.filter((l) => l.id !== id && l.a !== id && l.b !== id)
  const nodes = state.nodes.filter((n) => n.id !== id)
  const packets = state.packets.filter((p) => p.from !== id && p.to !== id)
  return { ...state, nodes, links, packets }
}

export function hospitals(state: SimState): string[] {
  return [...new Set(state.nodes.filter((n) => n.kind === 'gateway').map((n) => n.hospital))].sort()
}

export function freeLetter(state: SimState): string {
  const used = new Set(state.nodes.map((n) => n.hospital))
  for (const letter of 'ABCDEFGHJK') if (!used.has(letter)) return letter
  return 'Z'
}

// --- routing ------------------------------------------------------------------

// The shortest way over links and machines that are up, for a request inside
// a hospital. `toStopped`: the destination itself may be stopped, its queue
// takes the item. An internet link only leads straight to the destination.
export function route(state: SimState, from: string, to: string, toStopped = false): string[] | null {
  const up = new Set(state.nodes.filter((n) => n.up).map((n) => n.id))
  if (toStopped && state.nodes.some((n) => n.id === to)) up.add(to)
  if (!up.has(from) || !up.has(to)) return null
  const next = new Map<string, { n: string; internet: boolean }[]>()
  for (const l of state.links) {
    if (!l.up) continue
    const internet = l.type === 'internet'
    next.set(l.a, [...(next.get(l.a) ?? []), { n: l.b, internet }])
    next.set(l.b, [...(next.get(l.b) ?? []), { n: l.a, internet }])
  }
  const seen = new Map<string, string | null>([[from, null]])
  const queue = [from]
  while (queue.length) {
    const at = queue.shift()!
    if (at === to) break
    for (const { n, internet } of next.get(at) ?? []) {
      // An internet link only ever leads straight to the destination.
      if (seen.has(n) || !up.has(n) || (internet && n !== to)) continue
      seen.set(n, at)
      queue.push(n)
    }
  }
  if (!seen.has(to)) return null
  const path = [to]
  while (path[0] !== from) path.unshift(seen.get(path[0])!)
  return path
}

export function linkBetween(state: SimState, a: string, b: string): SimLink | undefined {
  return state.links.find((l) => (l.a === a && l.b === b) || (l.a === b && l.b === a))
}
