import { useSyncExternalStore } from 'react'
import { isMockAll } from '../../api/client'
import { mockSources } from '../../api/mock/node'
import { useLanguage } from '../../i18n/i18n'
import styles from './MockTag.module.css'

// Not in Figma: says the page shows invented data where the API has no route
// yet. "?mock=off" hides it for screenshots.
export function MockTag() {
  const { t } = useLanguage()
  const sources = useSyncExternalStore(mockSources.subscribe, mockSources.get)
  const isHidden = new URLSearchParams(location.search).get('mock') === 'off'
  if (isHidden || (!isMockAll && sources.length === 0)) return null
  const detail = isMockAll ? 'VITE_MOCK=all' : sources.join(', ')
  return (
    <p className={styles.tag} title={detail}>
      {t('mock.tag')}
    </p>
  )
}
