import { useEffect, useState } from 'react'
import logo from '../../assets/logo/wasl-logo.svg'
import { formatDay, formatTime } from '../../i18n/dates'
import { useLanguage } from '../../i18n/i18n'
import { LanguageSwitch } from '../LanguageSwitch/LanguageSwitch'
import styles from './TopBar.module.css'

// Figma "Top bar" (49:502, as used in screen 01 at 117:108).
type Props = {
  hospital: string
  department: string
  post: string
  person: string
}

function useMinute(): Date {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const id = setInterval(() => setNow(new Date()), 10_000)
    return () => clearInterval(id)
  }, [])
  return now
}

export function TopBar({ hospital, department, post, person }: Props) {
  const { language } = useLanguage()
  const now = useMinute()
  return (
    <header className={styles.bar}>
      <div className={styles.place}>
        <img className={styles.logo} src={logo} width={64} height={24} alt="وصل" />
        <p className={styles.hospital}>{hospital}</p>
        <p className={styles.department}>{department}</p>
        <p className={`${styles.small} ${styles.post}`}>{post}</p>
      </div>
      <div className={styles.now}>
        <p className={`${styles.small} ${styles.day}`}>{formatDay(now, language)}</p>
        <time className={`data ${styles.time}`} dateTime={now.toISOString()}>
          {formatTime(now)}
        </time>
        <p className={styles.person}>{person}</p>
        <LanguageSwitch />
      </div>
    </header>
  )
}
