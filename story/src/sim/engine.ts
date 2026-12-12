import {
  AUTO_EVERY_MS,
  backoff,
  CALL_AFTER_MS,
  HOP_MS,
  hospitals,
  label,
  linkBetween,
  LOG_MAX,
  nextId,
  route,
  type Entry,
  type LogLine,
  type Packet,
  type SimState,
} from './model'

// The sandbox's rules (#164), as the real system behaves (spec.md §5,
// docs/messages.md, docs/requests.md):
// - a sender keeps what it sends until it is delivered, and tries again after
//   1, 2, 4… seconds, at most 30 s apart;
// - the receiver stores each item once, by its id: a second copy changes
//   nothing (counted as a duplicate, which never happens here);
// - an urgent request not received after a minute says "call them";
// - a shared entry is agreed when a majority of hospitals stored it.

function log(state: SimState, kind: LogLine['kind'], key: string, params: Record<string, string> = {}): SimState {
  const line = { at: state.time, kind, key, params }
  return { ...state, log: [line, ...state.log].slice(0, LOG_MAX) }
}

function name(state: SimState, id: string): string {
  const n = state.nodes.find((x) => x.id === id)
  return n ? label(n) : '?'
}

function newPacket(state: SimState, p: Pick<Packet, 'kind' | 'from' | 'to' | 'urgent' | 'entry'>): [SimState, Packet] {
  const [s, id] = nextId(state, 'p')
  const number = (s.numbers[p.from] ?? 40) + 1 // feeds already had 40 items: "after 41?"
  const packet: Packet = {
    ...p,
    id,
    number,
    created: s.time,
    path: null,
    hop: 0,
    t: 0,
    state: 'waiting',
    tries: 0,
    nextTry: s.time, // try at once
    called: false,
  }
  return [{ ...s, numbers: { ...s.numbers, [p.from]: number }, packets: [...s.packets, packet] }, packet]
}

// --- actions --------------------------------------------------------------------

export function sendRequest(state: SimState, from: string, to: string, urgent: boolean): SimState {
  const [s, p] = newPacket(state, { kind: 'request', from, to, urgent, entry: null })
  return log(s, 'info', urgent ? 'logSentUrgent' : 'logSent', { from: name(s, from), to: name(s, to), n: String(p.number) })
}

// A gateway shares an entry in a shared file: stored here, sent to every other
// hospital's gateway.
export function shareEntry(state: SimState, gateway: string): SimState {
  const g = state.nodes.find((n) => n.id === gateway)
  if (!g) return state
  let [s, id] = nextId(state, 'e')
  const number = (s.numbers[`entry-${g.hospital}`] ?? 107) + 1
  s = { ...s, numbers: { ...s.numbers, [`entry-${g.hospital}`]: number } }
  const entry: Entry = { id, author: g.hospital, number, stored: [g.hospital], agreed: false }
  s = { ...s, entries: [entry, ...s.entries] }
  for (const other of s.nodes.filter((n) => n.kind === 'gateway' && n.hospital !== g.hospital)) {
    ;[s] = newPacket(s, { kind: 'entry', from: gateway, to: other.id, urgent: false, entry: id })
  }
  s = log(s, 'info', 'logShared', { h: g.hospital, n: String(number) })
  return agree(s, id)
}

export function toggleNode(state: SimState, id: string): SimState {
  const node = state.nodes.find((n) => n.id === id)
  if (!node) return state
  const up = !node.up
  let s = { ...state, nodes: state.nodes.map((n) => (n.id === id ? { ...n, up } : n)) }
  // A machine that starts again asks at once for what came after its last item.
  if (up) s = { ...s, packets: s.packets.map((p) => (p.state === 'waiting' && (p.to === id || p.from === id) ? { ...p, nextTry: Math.min(p.nextTry, s.time) } : p)) }
  return log(s, up ? 'ok' : 'alarm', up ? 'logNodeUp' : 'logNodeDown', { n: label(node) })
}

export function toggleLink(state: SimState, id: string): SimState {
  const link = state.links.find((l) => l.id === id)
  if (!link) return state
  const up = !link.up
  let s = { ...state, links: state.links.map((l) => (l.id === id ? { ...l, up } : l)) }
  // Gateways check each other every 10 s; departments ask again as soon as
  // their network answers. Either way the next try comes within seconds.
  if (up) {
    const soon = link.type === 'internet' ? 10_000 : 1000
    s = { ...s, packets: s.packets.map((p) => (p.state === 'waiting' ? { ...p, nextTry: Math.min(p.nextTry, s.time + soon) } : p)) }
  }
  return log(s, up ? 'ok' : 'alarm', up ? 'logLinkUp' : 'logLinkDown', { a: name(s, link.a), b: name(s, link.b) })
}

// --- time -----------------------------------------------------------------------

function agree(state: SimState, entryId: string): SimState {
  const entry = state.entries.find((e) => e.id === entryId)
  const voters = hospitals(state).length
  if (!entry || entry.agreed || entry.stored.length < Math.floor(voters / 2) + 1) return state
  const s = { ...state, entries: state.entries.map((e) => (e.id === entryId ? { ...e, agreed: true } : e)) }
  return log(s, 'agreed', 'logAgreed', { h: entry.author, n: String(entry.number), count: String(entry.stored.length), of: String(voters) })
}

function deliver(state: SimState, p: Packet): SimState {
  const already = state.received[p.to] ?? []
  let s: SimState = { ...state, packets: state.packets.filter((x) => x.id !== p.id) }
  if (already.includes(p.id)) return { ...s, duplicates: s.duplicates + 1 }
  s = { ...s, received: { ...s.received, [p.to]: [...already, p.id] }, delivered: s.delivered + 1 }
  const late = p.tries > 0
  if (p.kind === 'request') {
    s = log(s, 'ok', late ? 'logReceivedLate' : 'logReceived', { to: name(s, p.to), from: name(s, p.from), n: String(p.number) })
    ;[s] = newPacket(s, { kind: 'answer', from: p.to, to: p.from, urgent: false, entry: null })
  } else if (p.kind === 'answer') {
    s = log(s, 'ok', 'logAnswered', { to: name(s, p.to), from: name(s, p.from) })
  } else if (p.entry) {
    const target = s.nodes.find((n) => n.id === p.to)
    if (target) {
      s = { ...s, entries: s.entries.map((e) => (e.id === p.entry && !e.stored.includes(target.hospital) ? { ...e, stored: [...e.stored, target.hospital] } : e)) }
      s = log(s, 'ok', 'logStored', { h: target.hospital, n: String(s.entries.find((e) => e.id === p.entry)?.number ?? '') })
      s = agree(s, p.entry)
    }
  }
  return s
}

function autoTraffic(state: SimState): SimState {
  let s = { ...state, nextAuto: state.time + AUTO_EVERY_MS }
  const departments = s.nodes.filter((n) => n.kind === 'department' && n.up)
  const pairs = departments.flatMap((a) => departments.filter((b) => b.hospital === a.hospital && b.id !== a.id).map((b) => [a, b] as const))
  const roll = Math.random()
  if (pairs.length && roll < 0.8) {
    const [a, b] = pairs[Math.floor(Math.random() * pairs.length)]
    s = sendRequest(s, a.id, b.id, Math.random() < 0.2)
  } else {
    const gateways = s.nodes.filter((n) => n.kind === 'gateway' && n.up)
    if (gateways.length > 1) s = shareEntry(s, gateways[Math.floor(Math.random() * gateways.length)].id)
  }
  return s
}

export function step(state: SimState, dt: number): SimState {
  let s: SimState = { ...state, time: state.time + dt }
  if (s.auto && s.time >= s.nextAuto) s = autoTraffic(s)

  for (const original of s.packets) {
    let p = s.packets.find((x) => x.id === original.id)
    if (!p) continue

    if (p.state === 'waiting') {
      if (p.kind === 'request' && p.urgent && !p.called && s.time - p.created >= CALL_AFTER_MS) {
        p = { ...p, called: true }
        s = log(s, 'alarm', 'logCall', { from: name(s, p.from), to: name(s, p.to), n: String(p.number) })
      }
      if (s.time >= p.nextTry) {
        const path = route(s, p.from, p.to)
        if (path) {
          p = { ...p, state: 'moving', path, hop: 0, t: 0 }
        } else {
          const tries = p.tries + 1
          p = { ...p, tries, nextTry: s.time + backoff(tries) }
          if (tries === 1) s = log(s, 'wait', 'logWaiting', { from: name(s, p.from), to: name(s, p.to), n: String(p.number) })
        }
      }
    } else if (p.path) {
      const moving: Packet = p
      const path: string[] = p.path
      let t = moving.t + dt / HOP_MS
      let hop = moving.hop
      let result: Packet | undefined = moving
      while (t >= 1) {
        t -= 1
        hop += 1
        if (hop >= path.length - 1) {
          s = deliver(s, { ...moving, hop, t: 0 })
          result = undefined
          break
        }
        // Before the next hop: is the next link, and the next machine, still up?
        const link = linkBetween(s, path[hop], path[hop + 1])
        const next = s.nodes.find((n) => n.id === path[hop + 1])
        if (!link?.up || !next?.up) {
          const tries: number = moving.tries + 1
          result = { ...moving, state: 'waiting', path: null, hop: 0, t: 0, tries, nextTry: s.time + backoff(tries) }
          if (tries === 1) s = log(s, 'wait', 'logWaiting', { from: name(s, moving.from), to: name(s, moving.to), n: String(moving.number) })
          break
        }
      }
      p = result && result.state === 'moving' ? { ...result, hop, t } : result
    }
    if (p) s = { ...s, packets: s.packets.map((x) => (x.id === p!.id ? p! : x)) }
  }
  return s
}

// What waits for a machine, in the order it was sent: the queue beside it.
export function queueFor(state: SimState, id: string): Packet[] {
  return state.packets.filter((p) => p.to === id && p.state === 'waiting').sort((a, b) => a.created - b.created)
}
