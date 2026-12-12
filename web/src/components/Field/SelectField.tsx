import type { SelectHTMLAttributes } from 'react'
import declined from '../../assets/glyphs/declined.svg'
import styles from './Field.module.css'

// Figma "Field" (47:593) with its chevron: a list to choose from. Same label,
// box and error as Field.
type Props = SelectHTMLAttributes<HTMLSelectElement> & {
  id: string
  label: string
  error?: string
  options: { value: string; label: string }[]
}

export function SelectField({ label, id, error, options, ...rest }: Props) {
  const errorId = `${id}-error`
  return (
    <div className={styles.field}>
      <label className={`overline ${styles.label}`} htmlFor={id}>
        {label}
      </label>
      <select
        id={id}
        className={`${styles.box} ${styles.select}`}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? errorId : undefined}
        {...rest}
      >
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
      {error && (
        <p id={errorId} role="alert" className={styles.error}>
          <img src={declined} width={14} height={14} alt="" />
          {error}
        </p>
      )}
    </div>
  )
}
