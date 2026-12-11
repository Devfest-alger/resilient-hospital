import type { ButtonHTMLAttributes } from 'react'
import styles from './Button.module.css'

// Figma "Button" (47:533): Primary = ink, Secondary = ink outline,
// Danger = signal red, Ghost = underlined text.
type Props = ButtonHTMLAttributes<HTMLButtonElement> & {
  kind?: 'primary' | 'secondary' | 'danger' | 'ghost'
  isWide?: boolean
}

export function Button({ kind = 'primary', isWide = false, className, type = 'button', ...rest }: Props) {
  const classes = [styles.button, styles[kind], isWide && styles.wide, className].filter(Boolean).join(' ')
  return <button type={type} className={classes} {...rest} />
}
