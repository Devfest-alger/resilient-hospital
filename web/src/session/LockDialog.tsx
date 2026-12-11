import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Button } from '../components/Button/Button'
import { Field } from '../components/Field/Field'
import { errorKey } from '../i18n/errors'
import type { TextKey } from '../i18n/fr'
import { useLanguage } from '../i18n/i18n'
import { useSession } from './SessionProvider'
import styles from './LockDialog.module.css'

// No Figma frame yet. The page stays underneath, hidden, so nothing typed is lost.
export function LockDialog() {
  const { t } = useLanguage()
  const session = useSession()
  const dialog = useRef<HTMLDialogElement>(null)
  const [error, setError] = useState<TextKey | null>(null)

  useEffect(() => {
    dialog.current?.showModal()
  }, [])

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const input = event.currentTarget.elements.namedItem('password') as HTMLInputElement
    setError(null)
    try {
      await session.unlock(input.value)
    } catch (failure) {
      input.value = ''
      setError(errorKey(failure))
    }
  }

  return (
    <dialog ref={dialog} className={styles.dialog} onCancel={(event) => event.preventDefault()}>
      <form className={styles.form} onSubmit={handleSubmit}>
        <h2 className={styles.heading}>{t('lock.title')}</h2>
        <p>{t('lock.body')}</p>
        <p className={`data ${styles.person}`}>{session.person?.id}</p>
        <Field
          id="lock-password"
          name="password"
          type="password"
          label={t('signin.password')}
          autoComplete="current-password"
          autoFocus
          required
        />
        <Button type="submit" isWide>
          {t('lock.unlock')}
        </Button>
        {error && (
          <p role="alert" className={styles.error}>
            {t(error)}
          </p>
        )}
        <Button kind="ghost" onClick={() => session.switchPerson()}>
          {t('lock.switch')}
        </Button>
      </form>
    </dialog>
  )
}
