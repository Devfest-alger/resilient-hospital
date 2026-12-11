import { useState, type FormEvent } from 'react'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { formatTime } from '../../i18n/dates'
import { errorKey } from '../../i18n/errors'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { shortName } from '../../session/person'
import { useSession } from '../../session/SessionProvider'
import styles from './SignIn.module.css'
import { Station } from './Station'

// Figma S1b "Écran verrouillé" (159:2784).
export function LockScreen() {
  const { t } = useLanguage()
  const session = useSession()
  const [error, setError] = useState<TextKey | null>(null)
  const [isBusy, setIsBusy] = useState(false)
  if (!session.person) return null
  const name = shortName(session.person.name)

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const input = event.currentTarget.elements.namedItem('password') as HTMLInputElement
    setError(null)
    setIsBusy(true)
    try {
      await session.unlock(input.value)
    } catch (failure) {
      input.value = ''
      const key = errorKey(failure)
      setError(key === 'error.wrong' ? 'error.wrong.unlock' : key)
    } finally {
      setIsBusy(false)
    }
  }

  return (
    <div className={styles.locked}>
      <Station>
        <form className={styles.signIn} onSubmit={handleSubmit}>
          <h2 className={styles.heading}>{t('lock.title')}</h2>
          <Field id="lock-id" label={t('signin.id')} value={`${session.person.id} · ${name}`} disabled readOnly />
          <Field
            id="lock-password"
            name="password"
            type="password"
            label={t('signin.password')}
            autoComplete="current-password"
            autoFocus
            required
            error={error ? t(error) : undefined}
          />
          <Button type="submit" isWide disabled={isBusy}>
            {t('lock.unlock')}
          </Button>
          {session.lockedAt && (
            <p className={styles.small}>{t('lock.when', { time: formatTime(session.lockedAt), name })}</p>
          )}
          <hr className={styles.rule} />
          <p className={styles.small}>
            {t('lock.other')}{' '}
            <button type="button" className={styles.switch} onClick={() => session.switchPerson()}>
              {t('lock.switch')}
            </button>
            {t('lock.switch.effect', { name })}
          </p>
        </form>
      </Station>
    </div>
  )
}
