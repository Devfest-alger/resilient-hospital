import { describe, expect, it } from 'vitest'
import { queueFor, sendRequest, shareEntry, step, toggleLink, toggleNode } from './engine'
import { addLink, type SimState } from './model'
import { template } from './templates'

// The Done-when of #164, on the model alone.

const id = (s: SimState, hospital: string, code: string) => s.nodes.find((n) => n.hospital === hospital && n.code === code)!.id

function run(s: SimState, ms: number, tick = 50): SimState {
  for (let t = 0; t < ms; t += tick) s = step(s, tick)
  return s
}

describe('the sandbox follows the real rules', () => {
  it('delivers a request inside hospital A and brings the answer back', () => {
    let s = template('three')
    s = sendRequest(s, id(s, 'A', 'MAT'), id(s, 'A', 'PHA'), false)
    s = run(s, 5000)
    expect(s.packets).toHaveLength(0)
    expect(s.delivered).toBe(2) // the request, then the answer
  })

  it('queues what is sent to a stopped pharmacy, then empties the queue once, in order', () => {
    let s = template('three')
    const pha = id(s, 'A', 'PHA')
    s = toggleNode(s, pha)
    for (let i = 0; i < 3; i++) s = sendRequest(s, id(s, 'A', 'MAT'), pha, false)
    s = run(s, 5000)
    const queue = queueFor(s, pha)
    expect(queue.map((p) => p.number)).toEqual([41, 42, 43])

    s = toggleNode(s, pha)
    s = run(s, 10_000)
    expect(queueFor(s, pha)).toHaveLength(0)
    expect(s.received[pha]).toHaveLength(3)
    expect(s.duplicates).toBe(0)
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

  it('keeps A\'s entry waiting while A is cut off, as B and C still agree, then delivers each once', () => {
    let s = template('three')
    const a = id(s, 'A', 'A')
    for (const l of s.links.filter((l) => l.type === 'internet' && (l.a === a || l.b === a))) s = toggleLink(s, l.id)

    s = shareEntry(s, a)
    s = shareEntry(s, id(s, 'B', 'B'))
    s = run(s, 10_000)
    const fromA = s.entries.find((e) => e.author === 'A')!
    const fromB = s.entries.find((e) => e.author === 'B')!
    expect(fromA.agreed).toBe(false)
    expect(fromB.agreed).toBe(true) // B and C are two of three

    for (const l of s.links.filter((l) => !l.up)) s = toggleLink(s, l.id)
    s = run(s, 40_000)
    expect(s.entries.find((e) => e.author === 'A')!.agreed).toBe(true)
    expect(s.duplicates).toBe(0)
    expect(s.packets).toHaveLength(0)
  })

  it('never routes an entry from A to B through C', () => {
    let s = template('three')
    const ab = s.links.find((l) => l.type === 'internet' && [l.a, l.b].includes(id(s, 'A', 'A')) && [l.a, l.b].includes(id(s, 'B', 'B')))!
    s = toggleLink(s, ab.id)
    s = shareEntry(s, id(s, 'A', 'A'))
    s = run(s, 5000)
    const entry = s.entries[0]
    expect(entry.stored.sort()).toEqual(['A', 'C'])
    expect(queueFor(s, id(s, 'B', 'B'))).toHaveLength(1)
  })

  it('refuses a link from a department to another hospital, and says why', () => {
    const s = template('three')
    expect(addLink(s, id(s, 'A', 'PHA'), id(s, 'B', 'B'))).toBe('deptOutside')
    expect(addLink(s, id(s, 'A', 'LAN'), id(s, 'B', 'B'))).toBe('switchOutside')
  })
})
