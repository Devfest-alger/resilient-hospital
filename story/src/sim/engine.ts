import {
  AUTO_EVERY_MS,
  backoff,
  CALL_AFTER_MS,
  DRAIN_MS,
  HOP_MS,
  hospitals,
  label,
  linkBetween,
  LOG_MAX,
  nextId,
  route,
  SYNC_MS,
  type Entry,
  type LogLine,
  type Packet,
  type SimNode,
  type SimState,
} from './model'

// The sandbox's rules (#164), as the real system behaves (spec.md §5,
// docs/messages.md, docs/requests.md, docs/agreement.md).
//
// Inside a hospital:
// - a request travels over the hospital's network. If the department it is
//   for is stopped, it still arrives and waits in a queue beside it; when the
//   department starts again, the queue goes in, in order, each item once;
// - if no way leads there (a cut link), the sender keeps it and tries again
//   after 1, 2, 4… seconds, at most 30 s apart;
// - an urgent request not received after a minute says "call them".
//
// Between hospitals:
// - shared entries live in one agreed record (Raft's log), a copy in each
//   hospital. Every gateway copies what the hospitals it reaches have and it
//   lacks. Cut from B but not from C, A still gets B's entries, through C's
//   copy: C cannot read or change them, they are locked and signed by B;
// - an entry is agreed when a majority of hospitals hold it;
// - each item is stored once, by its id: a second copy changes nothing.

function log(state: SimState, kind: LogLine['kind'], key: string, params: Record<string, string> = {}): SimState {
  const line = { at: state.time, kind, key, params }
  return { ...state, log: [line, ...state.log].slice(0, LOG_MAX) }
}

function name(state: SimState, id: string): string {
  const n = state.nodes.find((x) => x.id === id)
  return n ? label(n) : '?'
}

function node(state: SimState, id: string): SimNode | undefined {
  return state.nodes.find((n) => n.id === id)
}

function newPacket(state: SimState, p: Pick<Packet, 'kind' | 'from' | 'to' | 'urgent' | 'entry'>, numbered = true): [SimState, Packet] {
  const [s, id] = nextId(state, 'p')
  const number = numbered ? (s.numbers[p.from] ?? 40) + 1 : 0 // feeds already hold 40 items: "after 41?"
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
    queuedAt: 0,
  }
  const numbers = numbered ? { ...s.numbers, [p.from]: number } : s.numbers
  return [{ ...s, numbers, packets: [...s.packets, packet] }, packet]
}

// --- actions --------------------------------------------------------------------

export function sendRequest(state: SimState, from: string, to: string, urgent: boolean): SimState {
  const [s, p] = newPacket(state, { kind: 'request', from, to, urgent, entry: null })
  return log(s, 'info', urgent ? 'logSentUrgent' : 'logSent', { from: name(s, from), to: name(s, to), n: String(p.number) })
}

// A gateway writes an entry in the shared record: it is in its own copy at
// once; the other hospitals copy it from there, or from each other.
export function shareEntry(state: SimState, gateway: string): SimState {
  const g = node(state, gateway)
  if (!g) return state
  const [s0, id] = nextId(state, 'e')
  const number = (s0.numbers[`entry-${g.hospital}`] ?? 107) + 1
  const entry: Entry = { id, author: g.hospital, number, stored: [g.hospital], agreed: false }
  let s: SimState = {
    ...s0,
    numbers: { ...s0.numbers, [`entry-${g.hospital}`]: number },
    entries: [entry, ...s0.entries],
    logs: { ...s0.logs, [g.hospital]: [...(s0.logs[g.hospital] ?? []), id] },
  }
  s = log(s, 'info', 'logShared', { h: g.hospital, n: String(number) })
  return agree(s, id)
}

export function toggleNode(state: SimState, id: string): SimState {
  const target = node(state, id)
  if (!target) return state
  const up = !target.up
  let s: SimState = { ...state, nodes: state.nodes.map((n) => (n.id === id ? { ...n, up } : n)) }
  if (up) {
    // Back: its queue goes in, in order, one after the other; what senders
    // still hold for it, or it holds for others, is tried again at once.
    const queue = queueFor(s, id)
    const order = new Map(queue.map((p, i) => [p.id, i]))
    s = {
      ...s,
      packets: s.packets.map((p) => {
        if (order.has(p.id)) return { ...p, nextTry: s.time + (order.get(p.id)! + 1) * DRAIN_MS }
        if (p.state === 'waiting' && (p.to === id || p.from === id)) return { ...p, nextTry: Math.min(p.nextTry, s.time) }
        return p
      }),
    }
  }
  return log(s, up ? 'ok' : 'alarm', up ? 'logNodeUp' : 'logNodeDown', { n: label(target) })
}

export function toggleLink(state: SimState, id: string): SimState {
  const link = state.links.find((l) => l.id === id)
  if (!link) return state
  const up = !link.up
  let s: SimState = { ...state, links: state.links.map((l) => (l.id === id ? { ...l, up } : l)) }
  if (up) s = { ...s, packets: s.packets.map((p) => (p.state === 'waiting' ? { ...p, nextTry: Math.min(p.nextTry, s.time + 1000) } : p)) }
  return log(s, up ? 'ok' : 'alarm', up ? 'logLinkUp' : 'logLinkDown', { a: name(s, link.a), b: name(s, link.b) })
}

// --- the shared record between hospitals ----------------------------------------

function agree(state: SimState, entryId: string): SimState {
  const entry = state.entries.find((e) => e.id === entryId)
  const voters = hospitals(state).length
  if (!entry || entry.agreed || entry.stored.length < Math.floor(voters / 2) + 1) return state
  const s = { ...state, entries: state.entries.map((e) => (e.id === entryId ? { ...e, agreed: true } : e)) }
  return log(s, 'agreed', 'logAgreed', { h: entry.author, n: String(entry.number), count: String(entry.stored.length), of: String(voters) })
}

// Every gateway sends what it holds to each hospital it reaches directly and
// that lacks it. A copy cut on the way is simply dropped: the record still
// holds the entry, and the next round sends it again.
function replicate(state: SimState): SimState {
  let s: SimState = { ...state, nextSync: state.time + SYNC_MS }
  for (const l of s.links) {
    if (!l.up || l.type !== 'internet') continue
    for (const [fromId, toId] of [
      [l.a, l.b],
      [l.b, l.a],
    ]) {
      const from = node(s, fromId)
      const to = node(s, toId)
      if (!from?.up || !to?.up || from.kind !== 'gateway' || to.kind !== 'gateway') continue
      const theirs = new Set(s.logs[to.hospital] ?? [])
      const flying = new Set(s.packets.filter((p) => p.kind === 'entry' && p.to === to.id).map((p) => p.entry))
      for (const e of (s.logs[from.hospital] ?? []).filter((e) => !theirs.has(e) && !flying.has(e)).slice(0, 3)) {
        let p: Packet
        ;[s, p] = newPacket(s, { kind: 'entry', from: from.id, to: to.id, urgent: false, entry: e }, false)
        s = { ...s, packets: s.packets.map((x) => (x.id === p.id ? { ...x, state: 'moving', path: [from.id, to.id] } : x)) }
      }
    }
  }
  return s
}

function receiveEntry(state: SimState, p: Packet): SimState {
  const to = node(state, p.to)
  const from = node(state, p.from)
  const entry = state.entries.find((e) => e.id === p.entry)
  let s: SimState = { ...state, packets: state.packets.filter((x) => x.id !== p.id) }
  if (!to || !from || !entry) return s
  const held = s.logs[to.hospital] ?? []
  if (held.includes(entry.id)) return { ...s, duplicates: s.duplicates + 1 }
  s = {
    ...s,
    logs: { ...s.logs, [to.hospital]: [...held, entry.id] },
    entries: s.entries.map((e) => (e.id === entry.id ? { ...e, stored: [...e.stored, to.hospital] } : e)),
    delivered: s.delivered + 1,
  }
  // Through a third hospital's copy: say so.
  const via = from.hospital !== entry.author
  s = log(s, 'ok', via ? 'logRelayed' : 'logStored', { h: to.hospital, n: String(entry.number), author: entry.author, via: from.hospital })
  return agree(s, entry.id)
}

// --- inside a hospital ---------------------------------------------------------

function deliver(state: SimState, p: Packet, fromQueue: boolean): SimState {
  const already = state.received[p.to] ?? []
  let s: SimState = { ...state, packets: state.packets.filter((x) => x.id !== p.id) }
  if (already.includes(p.id)) return { ...s, duplicates: s.duplicates + 1 }
  s = { ...s, received: { ...s.received, [p.to]: [...already, p.id] }, delivered: s.delivered + 1 }
  if (p.kind === 'request') {
    const key = fromQueue ? 'logDrained' : p.tries > 0 ? 'logReceivedLate' : 'logReceived'
    s = log(s, 'ok', key, { to: name(s, p.to), from: name(s, p.from), n: String(p.number) })
    ;[s] = newPacket(s, { kind: 'answer', from: p.to, to: p.from, urgent: false, entry: null })
  } else {
    s = log(s, 'ok', fromQueue ? 'logDrainedAnswer' : 'logAnswered', { to: name(s, p.to), from: name(s, p.from) })
  }
  return s
}

// Automatic traffic: a running department asks another department of its
// hospital, running or stopped. A stopped one still gets its requests: they
// wait in its queue, as in real life where the others do not know it is down.
function autoTraffic(state: SimState): SimState {
  let s = { ...state, nextAuto: state.time + AUTO_EVERY_MS }
  const departments = s.nodes.filter((n) => n.kind === 'department')
  const senders = departments.filter((n) => n.up)
  const pairs = senders.flatMap((a) => departments.filter((b) => b.hospital === a.hospital && b.id !== a.id).map((b) => [a, b] as const))
  if (pairs.length && Math.random() < 0.75) {
    const [a, b] = pairs[Math.floor(Math.random() * pairs.length)]
    s = sendRequest(s, a.id, b.id, Math.random() < 0.2)
  } else {
    const gateways = s.nodes.filter((n) => n.kind === 'gateway' && n.up)
    if (gateways.length > 1) s = shareEntry(s, gateways[Math.floor(Math.random() * gateways.length)].id)
  }
  return s
}

function holdAtSender(s: SimState, p: Packet): [SimState, Packet] {
  const tries = p.tries + 1
  const held: Packet = { ...p, state: 'waiting', path: null, hop: 0, t: 0, tries, nextTry: s.time + backoff(tries) }
  if (tries === 1) s = log(s, 'wait', 'logWaiting', { from: name(s, p.from), to: name(s, p.to), n: String(p.number) })
  return [s, held]
}

export function step(state: SimState, dt: number): SimState {
  let s: SimState = { ...state, time: state.time + dt }
  if (s.auto && s.time >= s.nextAuto) s = autoTraffic(s)
  if (s.time >= s.nextSync) s = replicate(s)

  for (const original of s.packets) {
    let p: Packet | undefined = s.packets.find((x) => x.id === original.id)
    if (!p) continue

    // An urgent request still not received after a minute: call them.
    if (p.kind === 'request' && p.urgent && !p.called && p.state !== 'moving' && s.time - p.created >= CALL_AFTER_MS) {
      p = { ...p, called: true }
      s = log(s, 'alarm', 'logCall', { from: name(s, p.from), to: name(s, p.to), n: String(p.number) })
    }

    if (p.state === 'queued') {
      // In the queue beside a stopped department: goes in once it is back.
      if (node(s, p.to)?.up && s.time >= p.nextTry) {
        s = deliver(s, p, true)
        continue
      }
    } else if (p.state === 'waiting') {
      if (s.time >= p.nextTry) {
        // The way to the department; the department itself may be stopped.
        const path = route(s, p.from, p.to, true)
        if (path) p = { ...p, state: 'moving', path, hop: 0, t: 0 }
        else [s, p] = holdAtSender(s, p)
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
          const target = node(s, moving.to)
          if (moving.kind === 'entry') s = receiveEntry(s, moving)
          else if (target?.up) s = deliver(s, moving, false)
          else {
            // Arrived, but the department is stopped: into its queue.
            s = log(s, 'wait', 'logQueued', { to: name(s, moving.to), from: name(s, moving.from), n: String(moving.number) })
            s = { ...s, packets: s.packets.map((x) => (x.id === moving.id ? { ...moving, state: 'queued', path: null, hop: 0, t: 0, queuedAt: s.time } : x)) }
          }
          result = undefined
          break
        }
        // Before the next hop: is the next link up, and the next machine? The
        // last one may be stopped: its queue takes the item.
        const link = linkBetween(s, path[hop], path[hop + 1])
        const next = node(s, path[hop + 1])
        const last = hop + 1 === path.length - 1
        if (!link?.up || !next || (!next.up && !(last && moving.kind !== 'entry'))) {
          if (moving.kind === 'entry') {
            s = { ...s, packets: s.packets.filter((x) => x.id !== moving.id) } // the record still has it
            result = undefined
          } else {
            ;[s, result] = holdAtSender(s, moving)
          }
          break
        }
      }
      if (result === undefined) continue
      p = result.state === 'moving' ? { ...result, hop, t } : result
    }
    const updated = p
    s = { ...s, packets: s.packets.map((x) => (x.id === updated.id ? updated : x)) }
  }
  return s
}

// --- what the diagram shows ------------------------------------------------------

// The queue beside a stopped department: what arrived and waits, in order.
export function queueFor(state: SimState, id: string): Packet[] {
  return state.packets.filter((p) => p.to === id && p.state === 'queued').sort((a, b) => a.queuedAt - b.queuedAt || a.created - b.created)
}

// What a machine holds because no way leads to its receiver (a cut link).
export function heldBy(state: SimState, id: string): Packet[] {
  return state.packets.filter((p) => p.from === id && p.state === 'waiting' && p.kind !== 'entry')
}

// A hospital's copy of the shared record, and how many entries it lacks.
export function recordOf(state: SimState, hospital: string): { held: number; behind: number } {
  const held = new Set(state.logs[hospital] ?? [])
  const all = state.entries.length
  return { held: held.size, behind: all - held.size }
}
