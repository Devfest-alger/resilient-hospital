import { useRef, type CSSProperties, type KeyboardEvent, type ReactNode } from 'react'
import styles from './WorkList.module.css'

// Figma "Work list header" (117:1327) and "Work list row" (115:1045): fixed
// columns, rows of 64 px; Default, Hover, Selected (a 4 px bar on the
// starting side). Mirrors by itself in Arabic.
//
// The "inbox" variant (Figma "Inbox row" 133:1125) has no header, rows
// centred, 20 px between cells: incoming requests at the pharmacy and lab.
//
// Keyboard: the list is one tab stop. Up and Down (Home, End) move the
// selection; the selected row keeps the focus ring. A click or Enter also
// "opens" the row: on a phone, that shows its detail (#146).
//
// Narrower than 600 px (a tablet's list column, a phone), each row becomes a
// card: the first two cells on one line, the others two by two under them.
export interface Column<T> {
  key: string
  title: string
  width: string // a CSS grid track: "180px", "1fr"
  cell: (row: T) => ReactNode
}

type Props<T> = {
  label: string
  rows: T[]
  columns: Column<T>[]
  rowKey: (row: T) => string
  selected: string | null
  onSelect: (key: string) => void
  onOpen?: (key: string) => void
  empty: string
  variant?: 'worklist' | 'inbox'
}

export function WorkList<T>({ label, rows, columns, rowKey, selected, onSelect, onOpen = onSelect, empty, variant = 'worklist' }: Props<T>) {
  const list = useRef<HTMLDivElement>(null)
  const template = { '--columns': columns.map((c) => c.width).join(' ') } as CSSProperties
  const keys = rows.map(rowKey)
  const at = selected ? keys.indexOf(selected) : -1

  const move = (index: number) => {
    const key = keys[Math.max(0, Math.min(keys.length - 1, index))]
    if (!key) return
    onSelect(key)
    list.current?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`)?.focus()
  }

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'Enter' && at >= 0) {
      event.preventDefault()
      onOpen(keys[at])
      return
    }
    const next = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: keys.length - 1 }[event.key]
    if (next === undefined) return
    event.preventDefault()
    move(next)
  }

  return (
    <div className={variant === 'inbox' ? styles.inbox : styles.table} style={template}>
      {variant === 'worklist' && (
        <div className={`overline ${styles.header}`} aria-hidden="true">
          {columns.map((c) => (
            <span key={c.key}>{c.title}</span>
          ))}
        </div>
      )}
      {rows.length === 0 ? (
        <p className={styles.empty}>{empty}</p>
      ) : (
        <div ref={list} role="listbox" aria-label={label} className={styles.rows} onKeyDown={onKeyDown}>
          {rows.map((row, i) => {
            const key = keys[i]
            const isSelected = key === selected
            return (
              <div
                key={key}
                data-key={key}
                role="option"
                aria-selected={isSelected}
                tabIndex={isSelected || (at === -1 && i === 0) ? 0 : -1}
                className={isSelected ? styles.selected : styles.row}
                onClick={() => onOpen(key)}
              >
                {columns.map((c) => (
                  <div key={c.key} className={styles.cell}>
                    {c.cell(row)}
                  </div>
                ))}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

// The two lines of a cell: the main text, and a small muted line under it.
export function Cell({ main, sub, weight = 'medium', data = false }: { main: ReactNode; sub?: ReactNode; weight?: 'medium' | 'strong'; data?: boolean }) {
  return (
    <div className={styles.twoLines}>
      <span className={`${weight === 'strong' ? styles.strong : styles.main} ${data ? 'data' : ''}`}>{main}</span>
      {sub !== undefined && <span className={styles.sub}>{sub}</span>}
    </div>
  )
}
