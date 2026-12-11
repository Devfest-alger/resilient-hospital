import { useLanguage } from '../i18n/i18n'
import { useSession } from '../session/SessionProvider'
import { MaternityWorkList } from './work-list/MaternityWorkList'
import styles from './Home.module.css'

// "#/": each post opens on its own work. Care departments see what they sent
// (S2a, S2d in Arabic). Other departments get their screens in their issues.
export function Home() {
  const { t } = useLanguage()
  const { person } = useSession()
  const department = person?.roles[0]?.department
  if (department === 'maternity' || department === 'surgery') return <MaternityWorkList />
  return <p className={styles.soon}>{t('home.soon')}</p>
}
