import { empty, type SimLink, type SimNode, type SimState } from '../sim/model'

// The Live tab (#121): the real demo, read from the simulator (#120), drawn
// with the sandbox's map. Plain functions: the simulator's setup becomes the
// map, and each event changes it (docs/simulator.md).

// GET /api/setup
export interface SetupHospital {
  name: string
  nebula?: string
  nodes: { name: string; container: string; state: string }[]
  volumes: string[]
}

// GET /api/events, one server-sent event
export interface LiveEvent {
  time: string
  type: string // node, reachability, queue, leader, agreement, department, refusal, message, audit, log, action
  hospital?: string
  node?: string
  peer?: string
  state?: string
  value?: string
  text?: string
}

export interface LiveState {
  map: SimState
  containers: Record<string, string> // node id → podman state
  seen: Record<string, string> // node id → reachable / unreachable, as its gateway sees it
  reach: Record<string, string> // "A>B" → reachable / unreachable
  outbox: Record<string, number> // "A>B" → messages waiting
  leader: Record<string, string> // hospital → the leader it sees
  position: Record<string, { value: number; catching: boolean }>
  events: (LiveEvent & { seq: number })[]
  seq: number
}

export const EVENTS_KEPT = 400

// Department names of the node (internal/config) → the Figma codes.
const CODES: Record<string, string> = {
  admission: 'ADM',
  maternity: 'MAT',
  laboratory: 'LAB',
  pharmacy: 'PHA',
  radiology: 'RAD',
  surgery: 'BLO',
  emergency: 'URG',
}

export const nodeId = (hospital: string, node: string) => `${hospital}/${node}`
const switchId = (hospital: string) => `${hospital}/lan`
const netId = (x: string, y: string) => `net/${[x, y].sort().join('-')}`

// A peer's name in "hospital peers" may be the letter or a longer name such
// as hospital-b: keep the hospital's letter.
export function letterOf(name: string, hospitals: string[]): string {
  if (hospitals.includes(name)) return name
  const last = name.split(/[-_ ]/).pop()?.toUpperCase() ?? name
  return hospitals.find((h) => h.toUpperCase() === last) ?? name
}

const running = (state: string | undefined) => state === 'running'

// The map: the first hospital with departments is drawn open (its network in
// the middle, its departments around it, its gateway on the right); the other
// hospitals are circles in a column on the right, all joined by the internet.
export function buildMap(setup: SetupHospital[]): LiveState {
  const nodes: SimNode[] = []
  const links: SimLink[] = []
  const containers: Record<string, string> = {}
  const open = setup.find((h) => h.nodes.some((n) => n.name !== 'gateway'))
  const others = setup.filter((h) => h !== open)

  if (open) {
    const H = open.name
    const departments = open.nodes.filter((n) => n.name !== 'gateway')
    const centre = { x: 290, y: 360 }
    nodes.push({ id: switchId(H), kind: 'switch', hospital: H, code: 'LAN', x: centre.x, y: centre.y, up: true })
    // On a half-circle on the left of the network, from top to bottom:
    // angles from 100° to 260°, the gateway alone on the right.
    const radius = 200
    departments.forEach((d, i) => {
      const angle = ((100 + (160 * (i + 0.5)) / departments.length) * Math.PI) / 180
      const id = nodeId(H, d.name)
      nodes.push({
        id,
        kind: 'department',
        hospital: H,
        code: CODES[d.name] ?? d.name.slice(0, 3).toUpperCase(),
        x: Math.round(centre.x + radius * Math.cos(angle)),
        y: Math.round(centre.y - radius * Math.sin(angle)),
        up: running(d.state),
      })
      containers[id] = d.state
      links.push({ id: `${id}~lan`, a: id, b: switchId(H), type: 'lan', up: true })
    })
    const gw = open.nodes.find((n) => n.name === 'gateway')
    if (gw) {
      const id = nodeId(H, 'gateway')
      nodes.push({ id, kind: 'gateway', hospital: H, code: H, x: 520, y: centre.y, up: running(gw.state) })
      containers[id] = gw.state
      links.push({ id: `${id}~lan`, a: id, b: switchId(H), type: 'lan', up: true })
    }
  }

  others.forEach((h, i) => {
    const gw = h.nodes.find((n) => n.name === 'gateway') ?? h.nodes[0]
    if (!gw) return
    const id = nodeId(h.name, gw.name)
    const y = others.length === 1 ? 360 : Math.round(160 + (400 * i) / (others.length - 1))
    nodes.push({ id, kind: 'gateway', hospital: h.name, code: h.name, x: 880, y, up: running(gw.state) })
    containers[id] = gw.state
  })

  const gateways = nodes.filter((n) => n.kind === 'gateway')
  for (let i = 0; i < gateways.length; i++) {
    for (let j = i + 1; j < gateways.length; j++) {
      const [x, y] = [gateways[i], gateways[j]]
      links.push({ id: netId(x.hospital, y.hospital), a: x.id, b: y.id, type: 'internet', up: x.up && y.up })
    }
  }

  return {
    map: { ...empty(), nodes, links },
    containers,
    seen: {},
    reach: {},
    outbox: {},
    leader: {},
    position: {},
    events: [],
    seq: 0,
  }
}

// What every machine and link shows, from what was last heard.
function redraw(s: LiveState): LiveState {
  const nodes = s.map.nodes.map((n) => (n.kind === 'switch' ? n : { ...n, up: running(s.containers[n.id]) }))
  const up = new Map(nodes.map((n) => [n.id, n.up]))
  const links = s.map.links.map((l) => {
    if (l.type === 'internet') {
      const [x, y] = l.id.slice(4).split('-')
      const cut = s.reach[`${x}>${y}`] === 'unreachable' || s.reach[`${y}>${x}`] === 'unreachable'
      return { ...l, up: !cut && Boolean(up.get(l.a)) && Boolean(up.get(l.b)) }
    }
    // A department its gateway cannot reach, while its container runs: its
    // cable is cut.
    const dept = l.a.endsWith('/lan') ? l.b : l.a
    const cut = s.seen[dept] === 'unreachable' && Boolean(up.get(dept))
    return { ...l, up: !cut }
  })
  return { ...s, map: { ...s.map, nodes, links } }
}

export function applyEvent(state: LiveState, e: LiveEvent): LiveState {
  const hospitals = [...new Set(state.map.nodes.map((n) => n.hospital))]
  const seq = state.seq + 1
  let s: LiveState = { ...state, seq, events: [{ ...e, seq }, ...state.events].slice(0, EVENTS_KEPT) }
  const h = e.hospital ?? ''
  switch (e.type) {
    case 'node':
      if (e.node) s = { ...s, containers: { ...s.containers, [nodeId(h, e.node)]: e.state ?? '' } }
      break
    case 'department':
      if (e.node && e.node !== 'gateway') s = { ...s, seen: { ...s.seen, [nodeId(h, e.node)]: e.state ?? '' } }
      break
    case 'reachability':
      if (e.peer) s = { ...s, reach: { ...s.reach, [`${h}>${letterOf(e.peer, hospitals)}`]: e.state ?? '' } }
      break
    case 'queue':
      if (e.peer) s = { ...s, outbox: { ...s.outbox, [`${h}>${letterOf(e.peer, hospitals)}`]: Number(e.value) || 0 } }
      break
    case 'leader':
      s = { ...s, leader: { ...s.leader, [h]: e.value === 'nobody' ? '' : letterOf(e.value ?? '', hospitals) } }
      break
    case 'agreement':
      if (e.value && /^\d+$/.test(e.value)) {
        s = { ...s, position: { ...s.position, [h]: { value: Number(e.value), catching: (e.state ?? '').includes('catching') } } }
      }
      break
  }
  return redraw(s)
}

// --- what the map shows beside the machines ------------------------------------

// Messages waiting in a hospital's outbox, for all other hospitals together.
export function heldAt(s: LiveState, hospital: string): number {
  return Object.entries(s.outbox)
    .filter(([k]) => k.startsWith(`${hospital}>`))
    .reduce((n, [, v]) => n + v, 0)
}

// A hospital's place in the shared record, and how far behind the furthest
// hospital it is.
export function recordAt(s: LiveState, hospital: string): { held: number; behind: number } | undefined {
  const p = s.position[hospital]
  if (!p) return undefined
  const furthest = Math.max(...Object.values(s.position).map((x) => x.value))
  return { held: p.value, behind: p.catching ? Math.max(1, furthest - p.value) : furthest - p.value }
}

// The leader most hospitals see, if any.
export function leaderOf(s: LiveState): string {
  const counts = new Map<string, number>()
  for (const l of Object.values(s.leader)) if (l) counts.set(l, (counts.get(l) ?? 0) + 1)
  return [...counts.entries()].sort((a, b) => b[1] - a[1])[0]?.[0] ?? ''
}

// The event filters of the timeline.
export const FILTERS = {
  all: [] as string[],
  machines: ['node', 'department'],
  links: ['reachability'],
  queues: ['queue'],
  agreement: ['leader', 'agreement'],
  refusals: ['refusal'],
  audit: ['audit', 'message'],
  actions: ['action', 'log'],
}
export type Filter = keyof typeof FILTERS
