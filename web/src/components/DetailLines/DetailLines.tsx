import type { ReactNode } from 'react'
import styles from './DetailLines.module.css'

// Rows of a detail panel: a name with a small line under it, and a value at
// the ending side. The pharmacy's medicine, batch and stock (S2c), and the
// laboratory's values (Figma "Value row" 133:1149, S2b).
export interface DetailLine {
  key: string
  main: ReactNode
  sub?: ReactNode
  value: ReactNode
  unit?: ReactNode
}

export function DetailLines({ lines, compact = false }: { lines: DetailLine[]; compact?: boolean }) {
  return (
    <dl className={styles.lines}>
      {lines.map((l) => (
        <div key={l.key} className={compact ? styles.compact : styles.line}>
          <dt className={styles.name}>
            <span className={compact ? styles.label : styles.strong}>{l.main}</span>
            {l.sub !== undefined && <span className={styles.sub}>{l.sub}</span>}
          </dt>
          <dd className={compact ? styles.valueCell : styles.value}>
            <span className={compact ? 'data' : undefined}>{l.value}</span>
            {l.unit !== undefined && <span className={styles.unit}>{l.unit}</span>}
          </dd>
        </div>
      ))}
    </dl>
  )
}
