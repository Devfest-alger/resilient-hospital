import styles from './SectionLabel.module.css'

// Figma "Section label" (46:536): a number and a title in capitals, like a
// paper form, in reading order. An optional count follows ("02 DEMANDES 5").
type Props = { number: string; title: string; count?: number | string; id?: string }

export function SectionLabel({ number, title, count, id }: Props) {
  return (
    <h2 className={`overline ${styles.label}`} id={id}>
      <span className="data">{number}</span>
      <span className={styles.title}>{title}</span>
      {count !== undefined && <span className={`data ${styles.count}`}>{count}</span>}
    </h2>
  )
}
