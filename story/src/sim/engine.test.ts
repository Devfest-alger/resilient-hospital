import { describe, expect, it } from 'vitest'
import { heldBy, queueFor, recordOf, sendRequest, shareEntry, step, toggleLink, toggleNode } from './engine'
import { addLink, type SimState } from './model'
import { template } from './templates'

// The Done-when of #164, on the model alone.

const id = (s: SimState, hospital: string, code: string) => s.nodes.find((n) => n.hospital === hospital && n.code === code)!.id
const internet = (s: SimState, x: string, y: string) =>
  s.links.find((l) => l.type === 'internet' && [l.a, l.b].includes(id(s, x, x)) && [l.a, l.b].includes(id(s, y, y)))!

function run(s: SimState, ms: number, tick = 50): SimState {
  for (let t = 0; t < ms; t += tick) s = step(s, tick)
  return s
}

describe('inside a hospital', () => {
  it('delivers a request and brings the answer back', () => {
    let s = template('three')
    s = sendRequest(s, id(s, 'A', 'MAT'), id(s, 'A', 'PHA'), false)
    s = run(s, 5000)
    expect(s.packets).toHaveLength(0)
    expect(s.delivered).toBe(2) // the request, then the answer
  })

  it('a stopped pharmacy still gets its requests: they wait in a queue beside it', () => {
    let s = template('three')
    const pha = id(s, 'A', 'PHA')
    s = toggleNode(s, pha)
    for (let i = 0; i < 3; i++) s = sendRequest(s, id(s, 'A', 'MAT'), pha, false)
    s = run(s, 5000)
    expect(queueFor(s, pha).map((p) => p.number)).toEqual([41, 42, 43])
    expect(heldBy(s, id(s, 'A', 'MAT'))).toHaveLength(0) // nothing stays with the sender
  })

  it('when the pharmacy starts again, its queue goes in, in order, each once', () => {
    let s = template('three')
    const pha = id(s, 'A', 'PHA')
    s = toggleNode(s, pha)
    for (let i = 0; i < 3; i++) s = sendRequest(s, id(s, 'A', 'MAT'), pha, false)
    s = run(s, 5000)
    s = toggleNode(s, pha)
    s = run(s, 10_000)
    expect(queueFor(s, pha)).toHaveLength(0)
    expect(s.received[pha]).toHaveLength(3)
    expect(s.log.filter((l) => l.key === 'logDrained').map((l) => l.params.n).reverse()).toEqual(['41', '42', '43'])
    expect(s.duplicates).toBe(0)
    expect(s.packets).toHaveLength(0) // the answers came back too
  })

  it('automatic traffic still sends to a stopped pharmacy: its queue fills', () => {
    let s = template('pharmacyDown') // the pharmacy stopped, automatic traffic on
    const pha = id(s, 'A', 'PHA')
    s = run(s, 120_000, 100)
    expect(queueFor(s, pha).length).toBeGreaterThan(0)
    expect(s.received[pha] ?? []).toHaveLength(0) // nothing went in while it was stopped
  })

  it('a cut cable: the sender keeps the request and tries again', () => {
    let s = template('three')
    const pha = id(s, 'A', 'PHA')
    const cable = s.links.find((l) => [l.a, l.b].includes(pha))!
    s = toggleLink(s, cable.id)
    s = sendRequest(s, id(s, 'A', 'MAT'), pha, false)
    s = run(s, 3000)
    expect(heldBy(s, id(s, 'A', 'MAT'))).toHaveLength(1)
    s = toggleLink(s, cable.id)
    s = run(s, 35_000)
    expect(s.received[pha]).toHaveLength(1)
  })

  it('says "call them" when an urgent request is not received after a minute', () => {
    let s = template('three')
    s = toggleNode(s, id(s, 'A', 'PHA'))
    s = sendRequest(s, id(s, 'A', 'MAT'), id(s, 'A', 'PHA'), true)
    s = run(s, 59_000, 500)
    expect(s.log.some((l) => l.key === 'logCall')).toBe(false)
    s = run(s, 2000, 500)
    expect(s.log.some((l) => l.key === 'logCall')).toBe(true)
  })
})

describe('between hospitals: one shared record, a copy in each', () => {
  it('cut from B, A still gets B\'s entry through C\'s copy, live', () => {
    let s = template('three')
    s = toggleLink(s, internet(s, 'A', 'B').id)
    s = shareEntry(s, id(s, 'B', 'B'))
    s = run(s, 4000)
    expect(s.logs.A).toEqual(s.logs.B)
    expect(s.log.some((l) => l.key === 'logRelayed' && l.params.h === 'A' && l.params.via === 'C')).toBe(true)
    expect(s.entries[0].agreed).toBe(true)
  })

  it('A cut from both: its entry waits, B and C still agree, then A catches up from their copies', () => {
    let s = template('three')
    s = toggleLink(s, internet(s, 'A', 'B').id)
    s = toggleLink(s, internet(s, 'A', 'C').id)
    s = shareEntry(s, id(s, 'A', 'A'))
    s = shareEntry(s, id(s, 'B', 'B'))
    s = run(s, 4000)
    expect(s.entries.find((e) => e.author === 'A')!.agreed).toBe(false)
    expect(s.entries.find((e) => e.author === 'B')!.agreed).toBe(true)
    expect(recordOf(s, 'A').behind).toBe(1)

    s = toggleLink(s, internet(s, 'A', 'C').id) // one link back is enough
    s = run(s, 4000)
    expect(recordOf(s, 'A').behind).toBe(0)
    expect(recordOf(s, 'B').behind).toBe(0) // B gets A's entry through C
    expect(s.entries.every((e) => e.agreed)).toBe(true)
    expect(s.duplicates).toBe(0)
    expect(s.packets).toHaveLength(0)
  })

  it('refuses a link from a department to another hospital, and says why', () => {
    const s = template('three')
    expect(addLink(s, id(s, 'A', 'PHA'), id(s, 'B', 'B'))).toBe('deptOutside')
    expect(addLink(s, id(s, 'A', 'LAN'), id(s, 'B', 'B'))).toBe('switchOutside')
  })
})
