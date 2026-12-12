import { toggleLink, toggleNode } from './engine'
import { addLink, addNode, empty, type SimState } from './model'

// Ready-made networks to start from (#164). Each is built with the same
// actions a person uses on the canvas, so a template is never a special case.

export type TemplateId = 'three' | 'pharmacyDown' | 'internetCut' | 'one' | 'empty'
export const TEMPLATES: TemplateId[] = ['three', 'pharmacyDown', 'internetCut', 'one', 'empty']

function must(state: SimState | string): SimState {
  if (typeof state === 'string') throw new Error(`template link refused: ${state}`)
  return state
}

const idOf = (s: SimState, hospital: string, code: string) => s.nodes.find((n) => n.hospital === hospital && n.code === code)!.id

// Hospital A: its network (a switch), maternity, pharmacy, laboratory and
// the gateway, at the given offset.
function hospitalA(state: SimState, x = 0, y = 0): SimState {
  let s = state
  s = addNode(s, { kind: 'switch', hospital: 'A', code: 'LAN', x: x + 300, y: y + 360 })
  s = addNode(s, { kind: 'department', hospital: 'A', code: 'MAT', x: x + 120, y: y + 360 })
  s = addNode(s, { kind: 'department', hospital: 'A', code: 'PHA', x: x + 300, y: y + 190 })
  s = addNode(s, { kind: 'department', hospital: 'A', code: 'LAB', x: x + 300, y: y + 530 })
  s = addNode(s, { kind: 'gateway', hospital: 'A', code: 'A', x: x + 500, y: y + 360 })
  for (const code of ['MAT', 'PHA', 'LAB', 'A']) s = must(addLink(s, idOf(s, 'A', 'LAN'), idOf(s, 'A', code)))
  return s
}

function three(): SimState {
  let s = hospitalA(empty())
  s = addNode(s, { kind: 'gateway', hospital: 'B', code: 'B', x: 880, y: 170 })
  s = addNode(s, { kind: 'gateway', hospital: 'C', code: 'C', x: 880, y: 550 })
  s = must(addLink(s, idOf(s, 'A', 'A'), idOf(s, 'B', 'B')))
  s = must(addLink(s, idOf(s, 'A', 'A'), idOf(s, 'C', 'C')))
  s = must(addLink(s, idOf(s, 'B', 'B'), idOf(s, 'C', 'C')))
  return s
}

export function template(id: TemplateId): SimState {
  switch (id) {
    case 'three':
      return three()
    case 'pharmacyDown': {
      const s = three()
      return { ...toggleNode(s, idOf(s, 'A', 'PHA')), auto: true, log: [] }
    }
    case 'internetCut': {
      let s = three()
      for (const l of s.links.filter((l) => l.type === 'internet' && (l.a === idOf(s, 'A', 'A') || l.b === idOf(s, 'A', 'A')))) s = toggleLink(s, l.id)
      return { ...s, auto: true, log: [] }
    }
    case 'one':
      return hospitalA(empty(), 150, 0)
    case 'empty':
      return empty()
  }
}
