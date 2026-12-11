import { Outlet } from 'react-router'
import { getNodeInfo } from '../api/node'
import type { Person } from '../api/types'
import { ConnectionBanner } from '../components/ConnectionBanner/ConnectionBanner'
import { useConnectionBanner } from '../components/ConnectionBanner/useConnectionBanner'
import { TopBar } from '../components/TopBar/TopBar'
import type { TextKey } from '../i18n/fr'
import { useLanguage } from '../i18n/i18n'
import { LockScreen } from '../screens/sign-in/LockScreen'
import { shortName } from '../session/person'
import { useSession } from '../session/SessionProvider'
import styles from './Shell.module.css'

// "Salima Haddad", nurse in maternity → "S. Haddad, sage-femme"
function personLabel(person: Person, t: (key: TextKey) => string): string {
  const name = shortName(person.name)
  const first = person.roles[0]
  if (!first) return name
  const key = first.role === 'nurse' && first.department === 'maternity' ? 'role.nurse.maternity' : `role.${first.role}`
  return `${name}, ${t(key as TextKey)}`
}

export function Shell() {
  const { t } = useLanguage()
  const { person, status } = useSession()
  const banner = useConnectionBanner()
  if (!person) return null
  const node = getNodeInfo(person)
  const isLocked = status === 'locked'

  return (
    <>
      <div className={isLocked ? styles.locked : styles.page}>
        <TopBar
          hospital={node.hospital}
          department={t(`department.${node.department}`)}
          post={node.post}
          person={personLabel(person, t)}
        />
        <ConnectionBanner state={banner.state} onAcknowledge={banner.acknowledge} />
        <Outlet />
      </div>
      {isLocked && <LockScreen />}
    </>
  )
}
