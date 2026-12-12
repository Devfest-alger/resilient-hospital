import { StateGlyph, type Glyph } from '../StateGlyph/StateGlyph'
import styles from './Timeline.module.css'

// The "Suivi" of a request (S2a) and the laboratory steps (S2b): one row per
// step, its glyph, its word, and when. A step not reached yet is faded and
// shows "—".
export interface TimelineStep {
  key: string
  glyph: Glyph
  label: string
  detail?: string
  reached: boolean
  current?: boolean
}

export function Timeline({ title, steps }: { title?: string; steps: TimelineStep[] }) {
  return (
    <div className={styles.timeline}>
      {title && <p className={`overline ${styles.title}`}>{title}</p>}
      <ol className={styles.steps}>
        {steps.map((step) => (
          <li key={step.key} className={step.reached ? styles.step : styles.pending}>
            <StateGlyph glyph={step.glyph} faded={!step.reached} />
            <span className={step.current ? styles.current : styles.label}>{step.label}</span>
            <span className={styles.detail}>{step.reached ? (step.detail ?? '') : '—'}</span>
          </li>
        ))}
      </ol>
    </div>
  )
}
