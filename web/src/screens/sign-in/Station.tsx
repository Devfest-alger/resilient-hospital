import type { ReactNode } from 'react'
import { getNodeInfo } from '../../api/node'
import logo from '../../assets/logo/wasl-logo.svg'
import { ConnectionBanner } from '../../components/ConnectionBanner/ConnectionBanner'
import { useConnectionBanner } from '../../components/ConnectionBanner/useConnectionBanner'
import { useLanguage } from '../../i18n/i18n'
import styles from './SignIn.module.css'

// The layout S1 and S1b share: this post on the left, the form on the right.
export function Station({ children }: { children: ReactNode }) {
  const { t, language, setLanguage } = useLanguage()
  const banner = useConnectionBanner()
  const node = getNodeInfo(null, language)

  return (
    <div className={styles.screen}>
      <ConnectionBanner state={banner.state} onAcknowledge={banner.acknowledge} body={t('banner.signin.body')} />
      <main className={styles.body}>
        <section className={styles.place}>
          <img src={logo} width={245} height={92} alt="وصل" className={styles.logo} />
          <p className={`overline ${styles.secondary}`}>{t('signin.place')}</p>
          <h1 className={styles.display}>
            {node.hospital} · {t(`department.${node.department}`)}
          </h1>
          <p className={styles.post}>{node.post}</p>
          <p className={styles.note}>{t('signin.place.body')}</p>
          <div className={styles.spacer} />
          <div className={styles.languages} role="group" aria-label="Langue · اللغة">
            <button
              type="button"
              lang="fr"
              className={styles.language}
              aria-pressed={language === 'fr'}
              onClick={() => setLanguage('fr')}
            >
              {t('language.fr')}
            </button>
            <span aria-hidden="true">·</span>
            <button
              type="button"
              lang="ar"
              className={`${styles.language} ${styles.arabic}`}
              aria-pressed={language === 'ar'}
              onClick={() => setLanguage('ar')}
            >
              {t('language.ar')}
            </button>
          </div>
        </section>
        {children}
      </main>
    </div>
  )
}
