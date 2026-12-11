import type { InputHTMLAttributes } from 'react'
import declined from '../../assets/glyphs/declined.svg'
import styles from './Field.module.css'

// Figma "Field" (47:593): overline label, 40 px box, 2 px ink border when focused,
// 2 px red border and a message under the box on error.
type Props = InputHTMLAttributes<HTMLInputElement> & { id: string; label: string; error?: string }

export function Field({ label, id, error, ...rest }: Props) {
  const errorId = `${id}-error`
  return (
    <div className={styles.field}>
      <label className={`overline ${styles.label}`} htmlFor={id}>
        {label}
      </label>
      <input
        id={id}
        className={styles.box}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? errorId : undefined}
        {...rest}
      />
      {error && (
        <p id={errorId} role="alert" className={styles.error}>
          <img src={declined} width={14} height={14} alt="" />
          {error}
        </p>
      )}
    </div>
  )
}
