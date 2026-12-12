import { useRef, type PointerEvent } from 'react'
import { heldBy, queueFor, recordOf } from './engine'
import type { SimNode, SimState } from './model'
import { fill, type SIM_TEXT } from './text'
import styles from './Canvas.module.css'

// The sandbox's canvas (#164). Figma identity: a circle is a hospital (its
// gateway), a square is a department; the hospital's own network is a bar.
// Ink lines inside a hospital, dashed lines for the internet, red when cut.
// Never mirrored in Arabic: it is a picture of places.

export type Tool = 'select' | 'department' | 'switch' | 'gateway' | 'link'
export type Selection = { type: 'node' | 'link'; id: string } | null
type Words = (typeof SIM_TEXT)['fr']

type Props = {
  state: SimState
  words: Words
  tool: Tool
  linkFrom: string | null
  selected: Selection
  onCanvas: (x: number, y: number) => void
  onNode: (id: string) => void
  onLink: (id: string) => void
  onMove: (id: string, x: number, y: number) => void
  // The Live tab (#121): what the real system reports, instead of the
  // sandbox's own packets. Absent in the sandbox.
  live?: LiveOverlay
}

export interface LiveOverlay {
  held: (hospital: string) => number // messages waiting in a gateway's outbox
  record: (hospital: string) => { held: number; behind: number } | undefined
  leader: string // the hospital most see as the Raft leader
  leaderWord: string
  queueUnknown: string // a stopped department's queue: not given by the simulator yet
}

export const WIDTH = 1100
export const HEIGHT = 720
const QUEUE_SHOWN = 7

export function Canvas({ state, words, tool, linkFrom, selected, onCanvas, onNode, onLink, onMove, live }: Props) {
  const svg = useRef<SVGSVGElement>(null)
  const drag = useRef<{ id: string; dx: number; dy: number; moved: boolean } | null>(null)
  const at = new Map(state.nodes.map((n) => [n.id, n]))

  const point = (e: PointerEvent) => {
    const el = svg.current!
    const p = el.createSVGPoint()
    p.x = e.clientX
    p.y = e.clientY
    const m = el.getScreenCTM()
    return m ? p.matrixTransform(m.inverse()) : { x: 0, y: 0 }
  }

  const downOnNode = (e: PointerEvent, node: SimNode) => {
    e.stopPropagation()
    if (tool === 'link') return onNode(node.id)
    const p = point(e)
    drag.current = { id: node.id, dx: p.x - node.x, dy: p.y - node.y, moved: false }
    svg.current?.setPointerCapture(e.pointerId)
  }

  const move = (e: PointerEvent) => {
    const d = drag.current
    if (!d) return
    const p = point(e)
    const x = Math.max(40, Math.min(WIDTH - 40, p.x - d.dx))
    const y = Math.max(40, Math.min(HEIGHT - 40, p.y - d.dy))
    d.moved = true
    onMove(d.id, x, y)
  }

  const up = () => {
    const d = drag.current
    drag.current = null
    if (d && !d.moved) onNode(d.id)
  }

  const background = (e: PointerEvent) => {
    const p = point(e)
    onCanvas(p.x, p.y)
  }

  // A hospital is drawn around its machines.
  const regions = [...new Set(state.nodes.map((n) => n.hospital))].sort().map((h) => {
    const ns = state.nodes.filter((n) => n.hospital === h)
    const xs = ns.map((n) => n.x)
    const ys = ns.map((n) => n.y)
    const pad = 70
    const below = 100 // room for a gateway's name and its copy of the record
    return { h, x: Math.min(...xs) - pad, y: Math.min(...ys) - pad, w: Math.max(...xs) - Math.min(...xs) + pad * 2, hgt: Math.max(...ys) - Math.min(...ys) + pad + below }
  })

  return (
    <svg
      ref={svg}
      className={`${styles.canvas} ${tool !== 'select' ? styles.placing : ''}`}
      viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
      onPointerDown={background}
      onPointerMove={move}
      onPointerUp={up}
      role="application"
      aria-label={words.tabSandbox}
    >
      {regions.map((r) => (
        <rect key={r.h} className={styles.region} x={r.x} y={r.y} width={r.w} height={r.hgt} />
      ))}

      {state.links.map((l) => {
        const a = at.get(l.a)
        const b = at.get(l.b)
        if (!a || !b) return null
        const isSelected = selected?.type === 'link' && selected.id === l.id
        const cls = [l.type === 'internet' ? styles.internet : styles.lan, l.up ? '' : styles.cut, isSelected ? styles.selectedLink : '']
        const mx = (a.x + b.x) / 2
        const my = (a.y + b.y) / 2
        return (
          <g key={l.id}>
            <line className={cls.join(' ')} x1={a.x} y1={a.y} x2={b.x} y2={b.y} />
            {!l.up && (
              <g className={styles.cutMark} transform={`translate(${mx} ${my})`}>
                <circle r={12} />
                <path d="M -5 -5 L 5 5 M 5 -5 L -5 5" />
              </g>
            )}
            <line
              className={styles.hit}
              x1={a.x}
              y1={a.y}
              x2={b.x}
              y2={b.y}
              onPointerDown={(e) => {
                e.stopPropagation()
                onLink(l.id)
              }}
            />
          </g>
        )
      })}

      {/* Hospital names over the links, with a paper halo so a line never hides them. */}
      {regions.map((r) => (
        <text key={r.h} className={`overline ${styles.regionLabel}`} x={r.x + 12} y={r.y + 20}>
          {`${words.hospital} ${r.h}`}
        </text>
      ))}

      {state.packets
        .filter((p) => p.state === 'moving' && p.path)
        .map((p) => {
          const a = at.get(p.path![p.hop])
          const b = at.get(p.path![p.hop + 1])
          if (!a || !b) return null
          return <circle key={p.id} className={styles[p.kind]} r={7} cx={a.x + (b.x - a.x) * p.t} cy={a.y + (b.y - a.y) * p.t} />
        })}

      {state.nodes.map((n) => {
        const isSelected = (selected?.type === 'node' && selected.id === n.id) || linkFrom === n.id
        const queue = queueFor(state, n.id)
        const held = live ? (n.kind === 'gateway' ? live.held(n.hospital) : 0) : heldBy(state, n.id).length
        const record = n.kind === 'gateway' ? (live ? live.record(n.hospital) : recordOf(state, n.hospital)) : null
        // A stopped department always shows its queue, even empty: it is where
        // its requests go while it is stopped.
        const showQueue = n.kind === 'department' && (!n.up || queue.length > 0)
        const cls = [styles.node, n.up ? '' : styles.down, isSelected ? styles.selected : '']
        return (
          <g key={n.id} className={cls.join(' ')} transform={`translate(${n.x} ${n.y})`} onPointerDown={(e) => downOnNode(e, n)}>
            {n.kind === 'gateway' && <circle className={styles.shape} r={30} />}
            {n.kind === 'department' && <rect className={styles.shape} x={-30} y={-30} width={60} height={60} />}
            {n.kind === 'switch' && <rect className={styles.switch} x={-52} y={-15} width={104} height={30} />}
            {isSelected && (n.kind === 'gateway' ? <circle className={styles.ring} r={38} /> : <rect className={styles.ring} x={n.kind === 'switch' ? -60 : -38} y={n.kind === 'switch' ? -23 : -38} width={n.kind === 'switch' ? 120 : 76} height={n.kind === 'switch' ? 46 : 76} />)}
            <text className={n.kind === 'gateway' ? styles.letter : n.kind === 'switch' ? styles.switchText : styles.code} y={n.kind === 'switch' ? 4 : 6}>
              {n.kind === 'switch' ? words.switchShort : n.code}
            </text>
            {n.kind === 'gateway' && (
              <text className={styles.under} y={50}>
                {n.up ? (live?.leader === n.hospital ? `★ ${live.leaderWord}` : words.kindGateway) : words.stateDown}
              </text>
            )}
            {n.kind === 'department' && !n.up && (
              <text className={styles.under} y={50}>
                {words.stateDown}
              </text>
            )}

            {/* The queue beside a stopped department: its requests arrive and
                wait there, in order; it takes them in when it is back. */}
            {showQueue && (
              <g className={styles.queueBox} transform="translate(46 -34)">
                <line className={styles.queueLink} x1={-16} y1={20} x2={0} y2={20} />
                <line className={styles.queueLink} x1={-16} y1={48} x2={0} y2={48} />
                <rect className={styles.queueFrame} x={0} y={0} width={62} height={68} />
                {queue.slice(0, QUEUE_SHOWN).map((p, i) => (
                  <rect key={p.id} className={p.called ? styles.queueAlarm : styles[`queue_${p.kind}`]} x={6} y={58 - i * 8.5} width={50} height={6.5} />
                ))}
                <text className={styles.queueCount} x={31} y={-6}>
                  {live ? live.queueUnknown : fill(words.queueBox, { n: String(queue.length) })}
                </text>
              </g>
            )}

            {/* Kept by this machine: no way leads to the receiver (a cut link). */}
            {held > 0 && (
              <text className={styles.held} x={-36} y={-38}>
                {fill(words.heldShort, { n: String(held) })}
              </text>
            )}

            {/* A hospital's copy of the shared record, and how far behind it is. */}
            {record && (
              <>
                <text className={styles.record} y={66}>
                  {fill(words.record, { n: String(record.held) })}
                </text>
                <text className={record.behind ? styles.behind : styles.upToDate} y={81}>
                  {record.behind ? fill(words.behind, { n: String(record.behind) }) : words.upToDate}
                </text>
              </>
            )}
          </g>
        )
      })}
    </svg>
  )
}
