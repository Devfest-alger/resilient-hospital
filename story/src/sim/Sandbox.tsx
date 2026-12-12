import { useState } from 'react'
import accepted from '../../../web/src/assets/glyphs/accepted.svg'
import declined from '../../../web/src/assets/glyphs/declined.svg'
import draft from '../../../web/src/assets/glyphs/draft.svg'
import failed from '../../../web/src/assets/glyphs/failed.svg'
import queued from '../../../web/src/assets/glyphs/queued.svg'
import type { Language } from '../text'
import { Canvas, type Selection, type Tool } from './Canvas'
import { heldBy, queueFor, recordOf, sendRequest, shareEntry, toggleLink, toggleNode } from './engine'
import { addLink, addNode, DEPARTMENTS, freeLetter, hospitals, label, remove, type LinkRefusal, type SimState } from './model'
import { TEMPLATES, template, type TemplateId } from './templates'
import { fill, SIM_TEXT, type SimWord } from './text'
import { useSimulation } from './useSimulation'
import styles from './Sandbox.module.css'

// The sandbox (#164): build a network of hospitals, break it, and watch what
// the real system does. Everything happens in this page; nothing is sent.

const TEMPLATE_WORD: Record<TemplateId, SimWord> = {
  three: 'tplThree',
  pharmacyDown: 'tplPharmacyDown',
  internetCut: 'tplInternetCut',
  one: 'tplOne',
  empty: 'tplEmpty',
}

const REFUSAL_WORD: Record<LinkRefusal, SimWord> = {
  same: 'refusedSame',
  exists: 'refusedExists',
  deptOutside: 'refusedDeptOutside',
  switchOutside: 'refusedSwitchOutside',
}

const SPEEDS = [1, 5, 20]

function clock(ms: number): string {
  const total = 14 * 3600 + Math.floor(ms / 1000) // the story starts at 14:00
  const h = Math.floor(total / 3600) % 24
  const m = Math.floor(total / 60) % 60
  const s = total % 60
  return [h, m, s].map((v) => String(v).padStart(2, '0')).join(':')
}

export function Sandbox({ language }: { language: Language }) {
  const words = SIM_TEXT[language]
  const { state, setState, playing, setPlaying, speed, setSpeed } = useSimulation()
  const [tool, setTool] = useState<Tool>('select')
  const [chosenTemplate, setChosenTemplate] = useState<TemplateId>('three')
  const [paletteHospital, setPaletteHospital] = useState('A')
  const [paletteCode, setPaletteCode] = useState<string>('URG')
  const [linkFrom, setLinkFrom] = useState<string | null>(null)
  const [selected, setSelected] = useState<Selection>(null)
  const [notice, setNotice] = useState<{ text: string; refused: boolean } | null>(null)
  const [target, setTarget] = useState<string>('')
  const [urgent, setUrgent] = useState(false)

  const letters = [...new Set(state.nodes.map((n) => n.hospital))].sort()
  const hospitalChoice = letters.includes(paletteHospital) ? paletteHospital : (letters[0] ?? 'A')
  const update = (f: (s: SimState) => SimState) => setState((s) => f(s))

  const chooseTool = (t: Tool) => {
    setTool(t)
    setLinkFrom(null)
    setNotice(null)
  }

  const onCanvas = (x: number, y: number) => {
    setNotice(null)
    if (tool === 'department') update((s) => addNode(s, { kind: 'department', hospital: hospitalChoice, code: paletteCode, x, y }))
    else if (tool === 'switch') update((s) => addNode(s, { kind: 'switch', hospital: hospitalChoice, code: 'LAN', x, y }))
    else if (tool === 'gateway')
      update((s) => {
        const letter = freeLetter(s)
        return addNode(s, { kind: 'gateway', hospital: letter, code: letter, x, y })
      })
    else {
      setSelected(null)
      setLinkFrom(null)
    }
  }

  const onNode = (id: string) => {
    if (tool !== 'link') {
      setSelected({ type: 'node', id })
      setTarget('')
      return
    }
    if (!linkFrom) {
      setLinkFrom(id)
      setNotice({ text: words.linkFirst, refused: false })
      return
    }
    const result = addLink(state, linkFrom, id)
    if (typeof result === 'string') setNotice({ text: words[REFUSAL_WORD[result]], refused: true })
    else {
      setState(result)
      setNotice(null)
    }
    setLinkFrom(null)
  }

  const load = () => {
    setState(template(chosenTemplate))
    setSelected(null)
    setLinkFrom(null)
    setNotice(null)
  }

  const node = selected?.type === 'node' ? state.nodes.find((n) => n.id === selected.id) : undefined
  const link = selected?.type === 'link' ? state.links.find((l) => l.id === selected.id) : undefined
  const waiting = state.packets.filter((p) => p.kind !== 'entry' && p.state !== 'moving').length
  const voters = hospitals(state).length

  return (
    <div className={styles.sandbox}>
      <div className={styles.toolbar}>
        <div className={styles.group}>
          <label className={styles.field}>
            <span className="overline">{words.template}</span>
            <select value={chosenTemplate} onChange={(e) => setChosenTemplate(e.target.value as TemplateId)}>
              {TEMPLATES.map((t) => (
                <option key={t} value={t}>
                  {words[TEMPLATE_WORD[t]]}
                </option>
              ))}
            </select>
          </label>
          <button type="button" className={styles.secondary} onClick={load}>
            {words.load}
          </button>
        </div>

        <div className={styles.group} role="toolbar">
          {(['select', 'department', 'switch', 'gateway', 'link'] as Tool[]).map((t) => (
            <button key={t} type="button" className={tool === t ? styles.toolOn : styles.tool} aria-pressed={tool === t} onClick={() => chooseTool(t)}>
              {words[`tool${t[0].toUpperCase()}${t.slice(1)}` as SimWord]}
            </button>
          ))}
          {(tool === 'department' || tool === 'switch') && (
            <>
              <label className={styles.field}>
                <span className="overline">{words.hospital}</span>
                <select value={hospitalChoice} onChange={(e) => setPaletteHospital(e.target.value)}>
                  {(letters.length ? letters : ['A']).map((h) => (
                    <option key={h}>{h}</option>
                  ))}
                </select>
              </label>
              {tool === 'department' && (
                <label className={styles.field}>
                  <span className="overline">{words.code}</span>
                  <select value={paletteCode} onChange={(e) => setPaletteCode(e.target.value)}>
                    {DEPARTMENTS.map((c) => (
                      <option key={c}>{c}</option>
                    ))}
                  </select>
                </label>
              )}
            </>
          )}
        </div>

        <div className={styles.group}>
          <button type="button" className={styles.primary} onClick={() => setPlaying(!playing)}>
            {playing ? words.pause : words.play}
          </button>
          <span className="overline">{words.speed}</span>
          {SPEEDS.map((v) => (
            <button key={v} type="button" className={speed === v ? styles.toolOn : styles.tool} aria-pressed={speed === v} onClick={() => setSpeed(v)}>
              <span className="data">×{v}</span>
            </button>
          ))}
          <label className={styles.check}>
            <input type="checkbox" checked={state.auto} onChange={(e) => update((s) => ({ ...s, auto: e.target.checked, nextAuto: s.time }))} />
            {words.auto}
          </label>
          <span className={`data ${styles.clock}`}>{clock(state.time)}</span>
        </div>
      </div>

      {notice && (
        <p className={notice.refused ? styles.noticeRefused : styles.notice} role="status">
          <img src={notice.refused ? declined : draft} width={14} height={14} alt="" />
          {notice.text}
        </p>
      )}

      <div className={styles.body}>
        <div className={styles.canvasSlot}>
          <Canvas
            state={state}
            words={words}
            tool={tool}
            linkFrom={linkFrom}
            selected={selected}
            onCanvas={onCanvas}
            onNode={onNode}
            onLink={(id) => setSelected({ type: 'link', id })}
            onMove={(id, x, y) => update((s) => ({ ...s, nodes: s.nodes.map((n) => (n.id === id ? { ...n, x, y } : n)) }))}
          />
        </div>

        <aside className={styles.side}>
          <section className={styles.panel}>
            {node ? (
              <NodeInspector
                state={state}
                words={words}
                id={node.id}
                target={target}
                setTarget={setTarget}
                urgent={urgent}
                setUrgent={setUrgent}
                update={update}
                onRemove={() => {
                  update((s) => remove(s, node.id))
                  setSelected(null)
                }}
              />
            ) : link ? (
              <>
                <h3 className={styles.title}>{link.type === 'internet' ? words.linkInternet : words.linkLan}</h3>
                <p className={styles.sub}>
                  {label(state.nodes.find((n) => n.id === link.a)!)} — {label(state.nodes.find((n) => n.id === link.b)!)}
                </p>
                <p className={styles.state}>
                  <img src={link.up ? accepted : declined} width={14} height={14} alt="" />
                  {link.up ? words.linkUp : words.linkDown}
                </p>
                <div className={styles.actions}>
                  <button type="button" className={link.up ? styles.danger : styles.primary} onClick={() => update((s) => toggleLink(s, link.id))}>
                    {link.up ? words.cut : words.restore}
                  </button>
                  <button
                    type="button"
                    className={styles.ghost}
                    onClick={() => {
                      update((s) => remove(s, link.id))
                      setSelected(null)
                    }}
                  >
                    {words.remove}
                  </button>
                </div>
              </>
            ) : (
              <>
                <h3 className={styles.title}>{words.helpTitle}</h3>
                <ol className={styles.help}>
                  <li>{words.help1}</li>
                  <li>{words.help2}</li>
                  <li>{words.help3}</li>
                  <li>{words.help4}</li>
                  <li>{words.help5}</li>
                </ol>
              </>
            )}
          </section>

          <section className={styles.counters}>
            <p>
              <span>{words.delivered}</span>
              <strong className="data">{state.delivered}</strong>
            </p>
            <p>
              <span>{words.waiting}</span>
              <strong className="data">{waiting}</strong>
            </p>
            <p>
              <span>{words.lost}</span>
              <strong className={`data ${styles.zero}`}>0</strong>
            </p>
            <p>
              <span>{words.duplicates}</span>
              <strong className={`data ${styles.zero}`}>{state.duplicates}</strong>
            </p>
          </section>

          <section className={styles.panel}>
            <h3 className={`overline ${styles.panelTitle}`}>{words.entries}</h3>
            {state.entries.length === 0 && <p className={styles.sub}>{words.entriesEmpty}</p>}
            <ul className={styles.list}>
              {state.entries.slice(0, 6).map((e) => (
                <li key={e.id} className={styles.entry}>
                  <img src={e.agreed ? accepted : e.stored.length > 1 ? queued : draft} width={14} height={14} alt="" />
                  <span className="data">
                    {e.author} n°{e.number}
                  </span>
                  <span className={styles.entryState}>{e.agreed ? words.agreed : e.stored.length > 1 || voters > 1 ? words.pending : words.local}</span>
                  <span className={`data ${styles.voters}`}>
                    {e.stored.length}/{voters}
                  </span>
                </li>
              ))}
            </ul>
          </section>

          <section className={`${styles.panel} ${styles.logPanel}`}>
            <h3 className={`overline ${styles.panelTitle}`}>{words.log}</h3>
            {state.log.length === 0 && <p className={styles.sub}>{words.logEmpty}</p>}
            <ol className={styles.log}>
              {state.log.slice(0, 40).map((l, i) => (
                <li key={`${l.at}-${i}`} className={styles[`log_${l.kind}`]}>
                  <span className="data">{clock(l.at)}</span>
                  <span>{fill(words[l.key as SimWord] ?? l.key, l.params)}</span>
                </li>
              ))}
            </ol>
          </section>
        </aside>
      </div>
    </div>
  )
}

type InspectorProps = {
  state: SimState
  words: (typeof SIM_TEXT)['fr']
  id: string
  target: string
  setTarget: (id: string) => void
  urgent: boolean
  setUrgent: (v: boolean) => void
  update: (f: (s: SimState) => SimState) => void
  onRemove: () => void
}

function NodeInspector({ state, words, id, target, setTarget, urgent, setUrgent, update, onRemove }: InspectorProps) {
  const node = state.nodes.find((n) => n.id === id)!
  const queue = queueFor(state, id)
  const held = heldBy(state, id)
  const record = node.kind === 'gateway' ? recordOf(state, node.hospital) : null
  const others = state.nodes.filter((n) => n.kind === 'department' && n.hospital === node.hospital && n.id !== id)
  const to = others.some((n) => n.id === target) ? target : (others[0]?.id ?? '')
  const kindWord = node.kind === 'department' ? words.kindDepartment : node.kind === 'switch' ? words.kindSwitch : words.kindGateway

  return (
    <>
      <h3 className={styles.title}>
        {node.kind === 'switch' ? kindWord : label(node)}
      </h3>
      <p className={styles.sub}>
        {kindWord} · {words.hospital} {node.hospital}
      </p>
      <p className={styles.state}>
        <img src={node.up ? accepted : failed} width={14} height={14} alt="" />
        {node.up ? words.stateUp : words.stateDown}
      </p>

      {node.kind === 'department' && (
        <div className={styles.form}>
          <span className="overline">{words.sendTo}</span>
          {others.length === 0 ? (
            <p className={styles.sub}>{words.noTarget}</p>
          ) : (
            <>
              <select value={to} onChange={(e) => setTarget(e.target.value)}>
                {others.map((o) => (
                  <option key={o.id} value={o.id}>
                    {label(o)}
                  </option>
                ))}
              </select>
              <label className={styles.check}>
                <input type="checkbox" checked={urgent} onChange={(e) => setUrgent(e.target.checked)} />
                {words.urgent}
              </label>
              <button type="button" className={styles.primary} disabled={!node.up} onClick={() => update((s) => sendRequest(s, id, to, urgent))}>
                {words.send}
              </button>
            </>
          )}
        </div>
      )}

      {node.kind === 'gateway' && record && (
        <div className={styles.form}>
          <button type="button" className={styles.primary} disabled={!node.up} onClick={() => update((s) => shareEntry(s, id))}>
            {words.share}
          </button>
          <p className={styles.sub}>{words.shareNote}</p>
          <span className="overline">{words.recordTitle}</span>
          <p className={styles.state}>
            <img src={record.behind ? queued : accepted} width={14} height={14} alt="" />
            {fill(words.record, { n: String(record.held) })} · {record.behind ? fill(words.behind, { n: String(record.behind) }) : words.upToDate}
          </p>
        </div>
      )}

      <div className={styles.form}>
        <span className="overline">
          {words.queue} · <span className="data">{queue.length}</span>
        </span>
        {queue.length === 0 ? (
          <p className={styles.sub}>{words.queueEmpty}</p>
        ) : (
          <ol className={styles.queueList}>
            {queue.slice(0, 8).map((p) => (
              <li key={p.id} className={p.called ? styles.queueAlarm : undefined}>
                <img src={p.called ? failed : queued} width={12} height={12} alt="" />
                <span className="data">n°{p.number}</span>
                <span>{label(state.nodes.find((n) => n.id === p.from) ?? node)}</span>
                {p.urgent && <span>· {words.urgent}</span>}
              </li>
            ))}
          </ol>
        )}
        {held.length > 0 && (
          <>
            <span className="overline">
              {words.held} · <span className="data">{held.length}</span>
            </span>
            <ol className={styles.queueList}>
              {held.slice(0, 5).map((p) => (
                <li key={p.id}>
                  <img src={queued} width={12} height={12} alt="" />
                  <span className="data">n°{p.number}</span>
                  <span>→ {label(state.nodes.find((n) => n.id === p.to) ?? node)}</span>
                </li>
              ))}
            </ol>
          </>
        )}
        <p className={styles.sub}>
          {words.received} · <span className="data">{(state.received[id] ?? []).length}</span>
        </p>
      </div>

      <div className={styles.actions}>
        <button type="button" className={node.up ? styles.danger : styles.primary} onClick={() => update((s) => toggleNode(s, id))}>
          {node.up ? words.stop : words.start}
        </button>
        <button type="button" className={styles.ghost} onClick={onRemove}>
          {words.remove}
        </button>
      </div>
    </>
  )
}
