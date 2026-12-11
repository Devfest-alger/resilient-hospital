import { useState, type FormEvent } from 'react'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { errorKey } from '../../i18n/errors'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { useSession } from '../../session/SessionProvider'
import styles from './SignIn.module.css'
import { Station } from './Station'

// Figma S1 "Connexion" (156:2533).
export function SignIn() {
  const { t } = useLanguage()
  const session = useSession()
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
    <Station>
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
          error={error ? t(error) : undefined}
        />
        <Button type="submit" isWide disabled={isBusy}>
          {t('signin.submit')}
        </Button>
        <p className={styles.small}>{t('signin.role')}</p>
        <hr className={styles.rule} />
        <p className={styles.small}>{t('signin.forgot')}</p>
      </form>
    </Station>
  )
}
