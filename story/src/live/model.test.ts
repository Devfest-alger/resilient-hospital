import { describe, expect, it } from 'vitest'
import { applyEvent, buildMap, heldAt, leaderOf, letterOf, recordAt, type LiveEvent, type SetupHospital } from './model'

// The Live tab's map, from the simulator's setup and events (#121). The
// shapes are those of internal/simulator (api.go setup, hub.go Event).

const departments = ['admission', 'gateway', 'laboratory', 'maternity', 'pharmacy', 'radiology', 'surgery']
const setup: SetupHospital[] = [
  { name: 'A', nebula: 'a-nebula', nodes: departments.map((name) => ({ name, container: `a-${name}`, state: 'running' })), volumes: [] },
  { name: 'B', nebula: 'b-nebula', nodes: [{ name: 'gateway', container: 'b-gateway', state: 'running' }], volumes: [] },
  { name: 'C', nebula: 'c-nebula', nodes: [{ name: 'gateway', container: 'c-gateway', state: 'running' }], volumes: [] },
]
const at = (type: string, fields: Partial<LiveEvent>): LiveEvent => ({ time: '2026-12-12T14:05:00Z', type, ...fields })
const node = (s: ReturnType<typeof buildMap>, id: string) => s.map.nodes.find((n) => n.id === id)!
const link = (s: ReturnType<typeof buildMap>, id: string) => s.map.links.find((l) => l.id === id)!

describe('the live map', () => {
  it('draws A open with its six departments and the hospital network, B and C as gateways, all joined by the internet', () => {
    const s = buildMap(setup)
    expect(s.map.nodes.filter((n) => n.kind === 'department').map((n) => n.code).sort()).toEqual(['ADM', 'BLO', 'LAB', 'MAT', 'PHA', 'RAD'])
    expect(s.map.nodes.filter((n) => n.kind === 'gateway').map((n) => n.hospital)).toEqual(['A', 'B', 'C'])
    expect(s.map.links.filter((l) => l.type === 'internet').map((l) => l.id).sort()).toEqual(['net/A-B', 'net/A-C', 'net/B-C'])
    expect(s.map.links.filter((l) => l.type === 'lan')).toHaveLength(7) // six departments and the gateway
  })

  it('a stopped pharmacy container shows the pharmacy down', () => {
    let s = buildMap(setup)
    s = applyEvent(s, at('node', { hospital: 'A', node: 'pharmacy', state: 'exited' }))
    expect(node(s, 'A/pharmacy').up).toBe(false)
    s = applyEvent(s, at('node', { hospital: 'A', node: 'pharmacy', state: 'running' }))
    expect(node(s, 'A/pharmacy').up).toBe(true)
  })

  it('A cut from B: the A–B link turns red and A\'s waiting messages show', () => {
    let s = buildMap(setup)
    s = applyEvent(s, at('reachability', { hospital: 'A', peer: 'B', state: 'unreachable' }))
    s = applyEvent(s, at('queue', { hospital: 'A', peer: 'B', value: '3', text: '3 messages waiting' }))
    expect(link(s, 'net/A-B').up).toBe(false)
    expect(link(s, 'net/A-C').up).toBe(true)
    expect(heldAt(s, 'A')).toBe(3)
    s = applyEvent(s, at('reachability', { hospital: 'A', peer: 'B', state: 'reachable' }))
    s = applyEvent(s, at('queue', { hospital: 'A', peer: 'B', value: '0' }))
    expect(link(s, 'net/A-B').up).toBe(true)
    expect(heldAt(s, 'A')).toBe(0)
  })

  it('a department its gateway cannot reach, while it runs, has its cable cut', () => {
    let s = buildMap(setup)
    s = applyEvent(s, at('department', { hospital: 'A', node: 'pharmacy', state: 'unreachable', text: 'seen from the gateway' }))
    expect(link(s, 'A/pharmacy~lan').up).toBe(false)
    expect(node(s, 'A/pharmacy').up).toBe(true)
  })

  it('reads the leader and how far behind each hospital is in the shared record', () => {
    let s = buildMap(setup)
    s = applyEvent(s, at('leader', { hospital: 'A', value: 'B' }))
    s = applyEvent(s, at('leader', { hospital: 'B', value: 'B' }))
    s = applyEvent(s, at('agreement', { hospital: 'A', value: '410', state: 'catching up' }))
    s = applyEvent(s, at('agreement', { hospital: 'B', value: '412' }))
    expect(leaderOf(s)).toBe('B')
    expect(recordAt(s, 'A')).toEqual({ held: 410, behind: 2 })
    expect(recordAt(s, 'B')).toEqual({ held: 412, behind: 0 })
  })

  it('keeps received text as it came, for the timeline to show as text', () => {
    let s = buildMap(setup)
    s = applyEvent(s, at('message', { hospital: 'B', text: '<script>alert(1)</script>' }))
    expect(s.events[0].text).toBe('<script>alert(1)</script>')
  })

  it('names peers by their hospital letter', () => {
    expect(letterOf('B', ['A', 'B', 'C'])).toBe('B')
    expect(letterOf('hospital-c', ['A', 'B', 'C'])).toBe('C')
  })
})
