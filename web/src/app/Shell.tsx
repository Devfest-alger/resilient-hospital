import { useState } from 'react'
import { Outlet } from 'react-router'
import { getNodeInfo } from '../api/node'
import type { Person } from '../api/types'
import { ConnectionBanner } from '../components/ConnectionBanner/ConnectionBanner'
import { useConnectionBanner } from '../components/ConnectionBanner/useConnectionBanner'
import { TopBar } from '../components/TopBar/TopBar'
import type { TextKey } from '../i18n/fr'
import { useLanguage } from '../i18n/i18n'
import { isolate } from '../i18n/isolate'
import { LockScreen } from '../screens/sign-in/LockScreen'
import { shortName } from '../session/person'
import { useSession } from '../session/SessionProvider'
import { BannerActionContext, type BannerAction } from './bannerAction'
import { Nav } from './Nav'
import styles from './Shell.module.css'

// "Salima Haddad", nurse in maternity → "S. Haddad, sage-femme"
function personLabel(person: Person, t: (key: TextKey, params?: Record<string, string>) => string): string {
  const name = isolate(shortName(person.name))
  const first = person.roles[0]
  if (!first) return name
  const key = first.role === 'nurse' && first.department === 'maternity' ? 'role.nurse.maternity' : `role.${first.role}`
  return t('person.label', { name, role: t(key as TextKey) })
}

export function Shell() {
  const { t, language } = useLanguage()
  const { person, status } = useSession()
  // Only the gateway talks to the other hospitals: only it says they are cut.
  const banner = useConnectionBanner(person?.roles[0]?.department === 'gateway')
  const [action, setAction] = useState<BannerAction | null>(null)
  if (!person) return null
  const node = getNodeInfo(person, language)
  const isLocked = status === 'locked'

  return (
    <BannerActionContext.Provider value={setAction}>
      <div className={isLocked ? styles.locked : styles.page}>
        <TopBar
          hospital={node.hospital}
          department={t(`department.${node.department}`)}
          post={node.post}
          person={personLabel(person, t)}
        />
        <ConnectionBanner state={banner.state} onAcknowledge={banner.acknowledge} action={action ?? undefined} />
        <Nav />
        <main className={styles.main}>
          <Outlet />
        </main>
      </div>
      {isLocked && <LockScreen />}
    </BannerActionContext.Provider>
  )
}
