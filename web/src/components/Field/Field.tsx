import type { InputHTMLAttributes } from 'react'
import styles from './Field.module.css'

// Figma "Field" (47:593): overline label, 40 px box, 2 px ink border when focused.
type Props = InputHTMLAttributes<HTMLInputElement> & { label: string }

export function Field({ label, id, ...rest }: Props) {
  return (
    <div className={styles.field}>
      <label className={`overline ${styles.label}`} htmlFor={id}>
        {label}
      </label>
      <input id={id} className={styles.box} {...rest} />
    </div>
  )
}
