import { useState, type FormEvent } from 'react'
import { getNodeInfo } from '../../api/node'
import logo from '../../assets/logo/wasl-logo.svg'
import { Button } from '../../components/Button/Button'
import { ConnectionBanner } from '../../components/ConnectionBanner/ConnectionBanner'
import { useConnectionBanner } from '../../components/ConnectionBanner/useConnectionBanner'
import { Field } from '../../components/Field/Field'
import { errorKey } from '../../i18n/errors'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { useSession } from '../../session/SessionProvider'
import styles from './SignIn.module.css'

// Figma screen 05 "Connexion" (128:2032).
export function SignIn() {
  const { t, language, setLanguage } = useLanguage()
  const session = useSession()
  const banner = useConnectionBanner()
  const node = getNodeInfo(null)
  const [error, setError] = useState<TextKey | null>(null)
  const [isBusy, setIsBusy] = useState(false)

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    setError(null)
    setIsBusy(true)
    try {
      await session.signIn(String(data.get('id')), String(data.get('password')))
    } catch (failure) {
      setError(errorKey(failure))
      ;(form.elements.namedItem('password') as HTMLInputElement).value = ''
    } finally {
      setIsBusy(false)
    }
  }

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
        <form className={styles.signIn} onSubmit={handleSubmit}>
          <h2 className={styles.heading}>{t('signin.title')}</h2>
          <Field id="id" name="id" label={t('signin.id')} autoComplete="username" required />
          <Field
            id="password"
            name="password"
            type="password"
            label={t('signin.password')}
            autoComplete="current-password"
            required
          />
          <Button type="submit" isWide disabled={isBusy}>
            {t('signin.submit')}
          </Button>
          {error && (
            <p role="alert" className={styles.error}>
              {t(error)}
            </p>
          )}
          <p className={styles.small}>{t('signin.role')}</p>
          <hr className={styles.rule} />
          <p className={styles.small}>{t('signin.forgot')}</p>
        </form>
      </main>
    </div>
  )
}
