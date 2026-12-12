import { useEffect, useState } from 'react'
import accepted from '../../../web/src/assets/glyphs/accepted.svg'
import declined from '../../../web/src/assets/glyphs/declined.svg'
import draft from '../../../web/src/assets/glyphs/draft.svg'
import failed from '../../../web/src/assets/glyphs/failed.svg'
import queued from '../../../web/src/assets/glyphs/queued.svg'
import { Canvas, type Selection } from '../sim/Canvas'
import { label } from '../sim/model'
import sandbox from '../sim/Sandbox.module.css'
import { fill, SIM_TEXT } from '../sim/text'
import type { Language } from '../text'
import { applyEvent, buildMap, FILTERS, heldAt, leaderOf, recordAt, type Filter, type LiveEvent, type LiveState, type SetupHospital } from './model'
import { LIVE_TEXT, type LiveWord } from './text'
import styles from './Live.module.css'

// The Live tab (#121): the real demo, through the simulator (#120). The map
// is the sandbox's; what it shows comes from GET /api/setup and the event
// stream; the buttons call the simulator, which acts on the real containers.
// Paths are relative: the simulator serves this page and its API together.

const TYPES = ['node', 'reachability', 'queue', 'leader', 'agreement', 'department', 'refusal', 'message', 'audit', 'log', 'action']
const FILTER_WORD: Record<Filter, LiveWord> = {
  all: 'filterAll',
  machines: 'filterMachines',
  links: 'filterLinks',
  queues: 'filterQueues',
  agreement: 'filterAgreement',
  refusals: 'filterRefusals',
  audit: 'filterAudit',
  actions: 'filterActions',
}

type Status = 'connecting' | 'connected' | 'lost' | 'missing'

const time = (iso: string) => {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : d.toTimeString().slice(0, 8)
}

const summary = (e: LiveEvent) => e.text || [e.node, e.peer, e.state, e.value].filter(Boolean).join(' · ')

export function Live({ language }: { language: Language }) {
  const words = SIM_TEXT[language]
  const lw = LIVE_TEXT[language]
  const [state, setState] = useState<LiveState | null>(null)
  const [status, setStatus] = useState<Status>('connecting')
  const [selected, setSelected] = useState<Selection>(null)
  const [filter, setFilter] = useState<Filter>('all')
  const [open, setOpen] = useState<number | null>(null)
  const [notice, setNotice] = useState<{ text: string; refused: boolean } | null>(null)
  const [busy, setBusy] = useState(false)
  const [other, setOther] = useState('')

  // The setup, then the stream. Without the simulator: try again every 5 s.
  useEffect(() => {
    let stream: EventSource | null = null
    let retry = 0
    let stopped = false
    const connect = async () => {
      try {
        const reply = await fetch('api/setup', { cache: 'no-store' })
        const body = (await reply.json()) as { data: SetupHospital[] | null }
        if (!reply.ok || !body.data) throw new Error('setup')
        if (stopped) return
        setState(buildMap(body.data))
        stream = new EventSource('api/events')
        stream.onopen = () => setStatus('connected')
        stream.onerror = () => setStatus('lost')
        for (const type of TYPES) {
          stream.addEventListener(type, (m) => {
            const e = JSON.parse((m as MessageEvent<string>).data) as LiveEvent
            setState((s) => (s ? applyEvent(s, e) : s))
          })
        }
      } catch {
        if (stopped) return
        setStatus('missing')
        retry = window.setTimeout(connect, 5000)
      }
    }
    connect()
    return () => {
      stopped = true
      window.clearTimeout(retry)
      stream?.close()
    }
  }, [])

  const act = async (path: string, what: string, body?: object) => {
    setBusy(true)
    setNotice({ text: lw.busy, refused: false })
    try {
      const reply = await fetch(path, {
        method: 'POST',
        headers: body ? { 'Content-Type': 'application/json' } : undefined,
        body: body ? JSON.stringify(body) : undefined,
      })
      const answer = (await reply.json()) as { error: { message: string } | null }
      setNotice(answer.error ? { text: fill(lw.failed, { why: answer.error.message }), refused: true } : { text: fill(lw.done, { what }), refused: false })
    } catch (err) {
      setNotice({ text: fill(lw.failed, { why: String(err) }), refused: true })
    } finally {
      setBusy(false)
    }
  }

  if (!state) {
    return (
      <div className={styles.missing}>
        <section className={sandbox.panel}>
          <h3 className={sandbox.title}>{status === 'missing' ? lw.missingTitle : lw.connecting}</h3>
          {status === 'missing' && (
            <>
              <p className={sandbox.sub}>{lw.missing1}</p>
              <pre className={styles.code}>
                {'make up\ncd story && npm run build && cd ..\ngo run ./cmd/simulator -config demo/simulator/simulator.yaml'}
              </pre>
              <p className={sandbox.sub}>{lw.missing2}</p>
              <p className={sandbox.sub}>{lw.missing3}</p>
            </>
          )}
        </section>
      </div>
    )
  }

  const map = state.map
  const node = selected?.type === 'node' ? map.nodes.find((n) => n.id === selected.id) : undefined
  const link = selected?.type === 'link' ? map.links.find((l) => l.id === selected.id) : undefined
  const leader = leaderOf(state)
  const shown = state.events.filter((e) => filter === 'all' || FILTERS[filter].includes(e.type)).slice(0, 80)
  const nameOf = (id: string) => id.split('/')[1]

  return (
    <div className={sandbox.sandbox}>
      <div className={styles.status}>
        <p className={status === 'connected' ? styles.on : styles.off}>
          <img src={status === 'connected' ? accepted : status === 'lost' ? failed : queued} width={14} height={14} alt="" />
          {status === 'connected' ? lw.connected : status === 'lost' ? lw.lost : lw.connecting}
        </p>
        {leader && (
          <p className={styles.small}>
            {lw.leader} · <span className="data">{leader}</span>
          </p>
        )}
        <p className={styles.small}>
          {lw.events} · <span className="data">{state.seq}</span>
        </p>
      </div>

      {notice && (
        <p className={notice.refused ? sandbox.noticeRefused : sandbox.notice} role="status">
          <img src={notice.refused ? declined : draft} width={14} height={14} alt="" />
          {notice.text}
        </p>
      )}

      <div className={sandbox.body}>
        <div className={sandbox.canvasSlot}>
          <Canvas
            state={map}
            words={words}
            tool="select"
            linkFrom={null}
            selected={selected}
            onCanvas={() => setSelected(null)}
            onNode={(id) => setSelected({ type: 'node', id })}
            onLink={(id) => setSelected({ type: 'link', id })}
            onMove={(id, x, y) => setState((s) => (s ? { ...s, map: { ...s.map, nodes: s.map.nodes.map((n) => (n.id === id ? { ...n, x, y } : n)) } } : s))}
            live={{
              held: (h) => heldAt(state, h),
              record: (h) => recordAt(state, h),
              leader,
              leaderWord: lw.leader,
              queueUnknown: lw.queueUnknown,
            }}
          />
        </div>

        <aside className={sandbox.side}>
          <section className={sandbox.panel}>
            {node && node.kind !== 'switch' ? (
              <>
                <h3 className={sandbox.title}>{label(node)}</h3>
                <p className={sandbox.sub}>
                  {lw.container} · {state.containers[node.id] || '—'}
                  {node.kind === 'department' && state.seen[node.id] && ` · ${lw.seenFromGateway} : ${state.seen[node.id] === 'reachable' ? lw.reachable : lw.unreachable}`}
                </p>
                <p className={sandbox.state}>
                  <img src={node.up ? accepted : failed} width={14} height={14} alt="" />
                  {node.up ? lw.running : lw.stopped}
                </p>
                <div className={sandbox.actions}>
                  <button
                    type="button"
                    disabled={busy}
                    className={node.up ? sandbox.danger : sandbox.primary}
                    onClick={() => act(`api/hospitals/${node.hospital}/nodes/${nameOf(node.id)}/${node.up ? 'stop' : 'start'}`, `${node.up ? lw.stop : lw.start} ${label(node)}`)}
                  >
                    {node.up ? lw.stop : lw.start}
                  </button>
                  {node.up && (
                    <button
                      type="button"
                      disabled={busy}
                      className={sandbox.secondary}
                      onClick={() => window.confirm(fill(lw.powerCutConfirm, { n: label(node) })) && act(`api/hospitals/${node.hospital}/nodes/${nameOf(node.id)}/power-cut`, `${lw.powerCut} ${label(node)}`)}
                    >
                      {lw.powerCut}
                    </button>
                  )}
                </div>

                {node.kind === 'department' && (
                  <div className={sandbox.form}>
                    <span className="overline">{lw.cutFrom}</span>
                    <select value={other} onChange={(e) => setOther(e.target.value)}>
                      <option value="">—</option>
                      {map.nodes
                        .filter((n) => n.hospital === node.hospital && n.id !== node.id && n.kind !== 'switch')
                        .map((n) => (
                          <option key={n.id} value={nameOf(n.id)}>
                            {label(n)}
                          </option>
                        ))}
                    </select>
                    <div className={sandbox.actions}>
                      {(['cut', 'restore'] as const).map((a) => (
                        <button
                          key={a}
                          type="button"
                          disabled={busy || !other}
                          className={a === 'cut' ? sandbox.danger : sandbox.primary}
                          onClick={() => act(`api/hospitals/${node.hospital}/links/${nameOf(node.id)}/${other}/${a}`, `${a === 'cut' ? lw.cut : lw.restore} ${label(node)} — ${other}`)}
                        >
                          {a === 'cut' ? lw.cut : lw.restore}
                        </button>
                      ))}
                    </div>
                  </div>
                )}

                {node.kind === 'gateway' && (
                  <div className={sandbox.form}>
                    {Object.entries(state.outbox)
                      .filter(([k]) => k.startsWith(`${node.hospital}>`))
                      .map(([k, v]) => (
                        <p key={k} className={sandbox.state}>
                          <img src={v ? queued : accepted} width={14} height={14} alt="" />
                          {fill(lw.outboxTo, { p: k.split('>')[1] })} · <span className="data">{v}</span>
                        </p>
                      ))}
                    {state.position[node.hospital] && (
                      <p className={sandbox.sub}>
                        {lw.position} · <span className="data">{state.position[node.hospital].value}</span>
                        {state.position[node.hospital].catching && ` · ${lw.catchingUp}`}
                      </p>
                    )}
                    <div className={sandbox.actions}>
                      <button
                        type="button"
                        disabled={busy}
                        className={sandbox.danger}
                        onClick={() => window.confirm(fill(lw.stopHospitalConfirm, { h: node.hospital })) && act(`api/hospitals/${node.hospital}/stop`, lw.stopHospital)}
                      >
                        {lw.stopHospital}
                      </button>
                      <button type="button" disabled={busy} className={sandbox.secondary} onClick={() => act(`api/hospitals/${node.hospital}/start`, lw.startHospital)}>
                        {lw.startHospital}
                      </button>
                    </div>
                  </div>
                )}
              </>
            ) : link && link.type === 'internet' ? (
              <>
                <h3 className={sandbox.title}>{words.linkInternet}</h3>
                <p className={sandbox.sub}>{link.id.slice(4).replace('-', ' — ')}</p>
                <p className={sandbox.state}>
                  <img src={link.up ? accepted : declined} width={14} height={14} alt="" />
                  {link.up ? words.linkUp : words.linkDown}
                </p>
                <div className={styles.buttons}>
                  {(
                    [
                      ['cut', lw.cut, sandbox.danger, undefined],
                      ['restore', lw.restore, sandbox.primary, undefined],
                      ['loss', lw.loss, sandbox.secondary, { percent: 30 }],
                      ['delay', lw.delay, sandbox.secondary, { milliseconds: 250 }],
                    ] as const
                  ).map(([a, text, cls, body]) => {
                    const [x, y] = link.id.slice(4).split('-')
                    return (
                      <button key={a} type="button" disabled={busy} className={cls} onClick={() => act(`api/links/${x}/${y}/${a}`, `${text} ${x} — ${y}`, body)}>
                        {text}
                      </button>
                    )
                  })}
                </div>
              </>
            ) : link ? (
              <p className={sandbox.sub}>{lw.lanInfo}</p>
            ) : (
              <>
                <h3 className={sandbox.title}>{lw.notYet}</h3>
                <p className={sandbox.sub}>{lw.notYetText}</p>
              </>
            )}
          </section>

          <section className={`${sandbox.panel} ${sandbox.logPanel}`}>
            <h3 className={`overline ${sandbox.panelTitle}`}>{lw.events}</h3>
            <div className={styles.filters} role="toolbar">
              {(Object.keys(FILTERS) as Filter[]).map((f) => (
                <button key={f} type="button" aria-pressed={filter === f} className={filter === f ? styles.chipOn : styles.chip} onClick={() => setFilter(f)}>
                  {lw[FILTER_WORD[f]]}
                </button>
              ))}
            </div>
            {shown.length === 0 && <p className={sandbox.sub}>{lw.eventsEmpty}</p>}
            <ol className={styles.events}>
              {shown.map((e) => (
                <li key={e.seq} className={styles[`type_${e.type}`] ?? undefined}>
                  <button type="button" className={styles.event} aria-expanded={open === e.seq} onClick={() => setOpen(open === e.seq ? null : e.seq)}>
                    <span className="data">{time(e.time)}</span>
                    <span className={styles.kind}>{e.type}</span>
                    <span className={styles.what}>
                      {e.hospital && <span className="data">{e.hospital} </span>}
                      {summary(e)}
                    </span>
                  </button>
                  {open === e.seq && (
                    <dl className={styles.detail}>
                      {Object.entries(e)
                        .filter(([k, v]) => k !== 'seq' && v !== '' && v !== undefined)
                        .map(([k, v]) => (
                          <div key={k}>
                            <dt>{k}</dt>
                            <dd>{String(v)}</dd>
                          </div>
                        ))}
                    </dl>
                  )}
                </li>
              ))}
            </ol>
          </section>
        </aside>
      </div>
    </div>
  )
}
