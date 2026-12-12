import accepted from '../../web/src/assets/glyphs/accepted.svg'
import admitted from '../../web/src/assets/glyphs/admitted.svg'
import declined from '../../web/src/assets/glyphs/declined.svg'
import delivered from '../../web/src/assets/glyphs/delivered.svg'
import draft from '../../web/src/assets/glyphs/draft.svg'
import failed from '../../web/src/assets/glyphs/failed.svg'
import queued from '../../web/src/assets/glyphs/queued.svg'
import type { Flow, Glyph, LinkId, NodeId, Scene } from './scenes'
import type { TEXT } from './text'
import styles from './Map.module.css'

// The map of the story (#164). Identity rules from Figma: a circle is a
// hospital, a square is a department; ink lines for the hospital's own
// network, dashed lines for the internet. The map never mirrors in Arabic:
// it is a picture of places, only its words change.

const GLYPHS: Record<Glyph, string> = { accepted, admitted, declined, delivered, draft, failed, queued }

const AT: Record<NodeId, { x: number; y: number }> = {
  mat: { x: 110, y: 265 },
  pha: { x: 250, y: 135 },
  lab: { x: 250, y: 395 },
  gw: { x: 390, y: 265 },
  b: { x: 630, y: 110 },
  c: { x: 630, y: 420 },
}

const LINKS: Record<LinkId, [NodeId, NodeId]> = {
  'mat-pha': ['mat', 'pha'],
  'mat-lab': ['mat', 'lab'],
  'mat-gw': ['mat', 'gw'],
  'a-b': ['gw', 'b'],
  'a-c': ['gw', 'c'],
  'b-c': ['b', 'c'],
}

const INTERNET: LinkId[] = ['a-b', 'a-c', 'b-c']

// Where each state label sits (its centre): beside the departments that have
// a link under them, under the others, clear of links and names.
const TAG_AT: Record<NodeId, { x: number; y: number }> = {
  mat: { x: 105, y: 338 },
  pha: { x: 375, y: 135 },
  lab: { x: 375, y: 395 },
  gw: { x: 390, y: 338 },
  b: { x: 630, y: 168 },
  c: { x: 630, y: 478 },
}

type Words = (typeof TEXT)['fr']['ui']

function path(link: LinkId, back = false): string {
  const [from, to] = LINKS[link]
  const [a, b] = back ? [AT[to], AT[from]] : [AT[from], AT[to]]
  return `M ${a.x} ${a.y} L ${b.x} ${b.y}`
}

function Dot({ flow, reduced }: { flow: Flow; reduced: boolean }) {
  const [from, to] = LINKS[flow.link]
  const [a, b] = flow.back ? [AT[to], AT[from]] : [AT[from], AT[to]]
  if (reduced) {
    // No motion: a still arrow in the middle of the link says the direction.
    const m = { x: a.x + (b.x - a.x) * 0.42, y: a.y + (b.y - a.y) * 0.42 }
    const n = { x: a.x + (b.x - a.x) * 0.58, y: a.y + (b.y - a.y) * 0.58 }
    return <line className={styles[flow.kind]} x1={m.x} y1={m.y} x2={n.x} y2={n.y} markerEnd={`url(#arrow-${flow.kind})`} />
  }
  return (
    <circle className={styles[flow.kind]} r={6}>
      <animateMotion dur="1.8s" begin={`${flow.delay ?? 0}s`} repeatCount="indefinite" path={path(flow.link, flow.back)} />
    </circle>
  )
}

export function Map({ scene, words, reduced }: { scene: Scene; words: Words; reduced: boolean }) {
  const isDown = (n: NodeId) => scene.down.includes(n)
  const isCut = (l: LinkId) => scene.cut.includes(l)
  const dim = (l: LinkId) =>
    (scene.focus === 'a' && INTERNET.includes(l)) || (scene.focus === 'between' && !INTERNET.includes(l) && l !== 'mat-gw')
  const outside = scene.focus === 'a'

  const name: Record<NodeId, string> = {
    mat: words.maternity,
    pha: words.pharmacy,
    lab: words.laboratory,
    gw: words.gateway,
    b: words.hospitalB,
    c: words.hospitalC,
  }
  const code: Record<NodeId, string> = { mat: 'MAT', pha: 'PHA', lab: 'LAB', gw: 'A', b: 'B', c: 'C' }

  return (
    <svg className={styles.map} viewBox="0 0 740 520" role="img" aria-label={`${words.hospitalA}, ${words.hospitalB}, ${words.hospitalC}`}>
      <defs>
        {(['request', 'answer', 'entry'] as const).map((k) => (
          <marker key={k} id={`arrow-${k}`} viewBox="0 0 10 10" refX="5" refY="5" markerWidth="5" markerHeight="5" orient="auto">
            <path className={styles[`${k}Fill`]} d="M 0 0 L 10 5 L 0 10 z" />
          </marker>
        ))}
      </defs>

      {/* Hospital A and its own network */}
      <rect className={scene.focus === 'a' ? styles.regionFocus : styles.region} x={20} y={30} width={440} height={460} />
      <text className={`${styles.regionLabel} overline`} x={36} y={54}>
        {words.hospitalA}
      </text>
      <text className={styles.regionNote} x={36} y={474}>
        {words.hospitalNetwork}
      </text>
      {/* Below the courier's way (scene 08), between the two links to A. */}
      <text className={`${styles.internetLabel} ${outside ? styles.dimmed : ''}`} x={535} y={305}>
        {words.internet}
      </text>

      {/* Links */}
      {(Object.keys(LINKS) as LinkId[]).map((l) => {
        const [from, to] = LINKS[l]
        const a = AT[from]
        const b = AT[to]
        const cls = [INTERNET.includes(l) ? styles.internet : styles.lan, isCut(l) ? styles.cut : '', dim(l) ? styles.dimmed : '']
        return (
          <g key={l}>
            <line className={cls.join(' ')} x1={a.x} y1={a.y} x2={b.x} y2={b.y} />
            {isCut(l) && (
              <g className={styles.cutMark} transform={`translate(${a.x + (b.x - a.x) * 0.4} ${a.y + (b.y - a.y) * 0.4})`}>
                <circle r={13} />
                <path d="M -5 -5 L 5 5 M 5 -5 L -5 5" />
              </g>
            )}
          </g>
        )
      })}

      {/* Messages on the move */}
      {scene.flows.map((f, i) => (
        <Dot key={`${f.link}-${i}`} flow={f} reduced={reduced} />
      ))}

      {/* The courier: a sealed bundle carried by hand from A to B */}
      {scene.courier && (
        <g className={styles.courier}>
          <path className={styles.courierPath} d="M 390 265 Q 560 330 630 110" />
          {/* Reduce motion: the key stays on the way, halfway. */}
          <g transform={reduced ? 'translate(560 255)' : undefined}>
            <rect x={-14} y={-9} width={28} height={18} />
            <rect className={styles.courierPlug} x={14} y={-5} width={7} height={10} />
            {!reduced && <animateMotion dur="4s" repeatCount="indefinite" path="M 390 265 Q 560 330 630 110" />}
          </g>
        </g>
      )}

      {/* Machines */}
      {(Object.keys(AT) as NodeId[]).map((n) => {
        const p = AT[n]
        const hospital = n === 'gw' || n === 'b' || n === 'c'
        const faded = (scene.focus === 'a' && (n === 'b' || n === 'c')) || (scene.focus === 'between' && (n === 'pha' || n === 'lab'))
        const cls = [hospital ? styles.hospital : styles.department, isDown(n) ? styles.down : '', faded ? styles.dimmed : '']
        return (
          <g key={n} className={cls.join(' ')} transform={`translate(${p.x} ${p.y})`}>
            {hospital ? <circle r={30} /> : <rect x={-32} y={-32} width={64} height={64} />}
            <text className={styles.code} y={6}>
              {code[n]}
            </text>
            {n === 'b' || n === 'c' ? (
              <text className={styles.nameSide} x={42} y={5}>
                {name[n]}
              </text>
            ) : (
              <text className={styles.name} y={hospital ? 50 : 52}>
                {isDown(n) ? `${name[n]} · ${words.down}` : name[n]}
              </text>
            )}
          </g>
        )
      })}

      {/* State labels: a shape and a word, never a colour alone */}
      {(Object.entries(scene.tags) as [NodeId, NonNullable<Scene['tags'][NodeId]>][]).map(([n, tag]) => (
        <foreignObject key={n} x={TAG_AT[n].x - 110} y={TAG_AT[n].y - 14} width={220} height={28}>
          <p className={styles.tag}>
            <img src={GLYPHS[tag.glyph]} width={14} height={14} alt="" />
            <span>{words[tag.text]}</span>
          </p>
        </foreignObject>
      ))}
    </svg>
  )
}
