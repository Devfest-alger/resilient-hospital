import { NavLink } from 'react-router'
import { useLanguage } from '../i18n/i18n'
import { useSession } from '../session/SessionProvider'
import { tabsFor } from './nav'
import styles from './Nav.module.css'

// The tabs under the top bar (Figma S10a, S10b): plain words, an ink rule
// under the one shown. Nothing when the post has one screen.
export function Nav() {
  const { t } = useLanguage()
  const { person } = useSession()
  const tabs = tabsFor(person)
  if (tabs.length < 2) return null
  return (
    <nav className={styles.nav} aria-label={t('nav.label')}>
      {tabs.map((tab) => (
        <NavLink key={tab.to} to={tab.to} end={tab.to === '/'} className={({ isActive }) => (isActive ? styles.on : styles.tab)}>
          {t(tab.label)}
        </NavLink>
      ))}
    </nav>
  )
}
