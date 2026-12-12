import { useState } from 'react'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { useLanguage } from '../../i18n/i18n'
import styles from './Inbox.module.css'

// "Refuser…": a refusal always says why. The button stays disabled until a
// reason is typed, and nothing shows as refused before the node answers.
type Props = { busy: boolean; onDecline: (reason: string) => void; onCancel: () => void }

export function DeclineForm({ busy, onDecline, onCancel }: Props) {
  const { t } = useLanguage()
  const [reason, setReason] = useState('')
  const trimmed = reason.trim()
  return (
    <form
      className={styles.decline}
      onSubmit={(e) => {
        e.preventDefault()
        if (trimmed) onDecline(trimmed)
      }}
    >
      <Field id="decline-reason" label={t('inbox.decline.reason')} value={reason} onChange={(e) => setReason(e.target.value)} autoFocus />
      <div className={styles.actions}>
        <Button type="submit" kind="danger" disabled={!trimmed || busy}>
          {t('inbox.decline.confirm')}
        </Button>
        <Button kind="ghost" onClick={onCancel}>
          {t('inbox.decline.cancel')}
        </Button>
      </div>
      {!trimmed && <p className={styles.note}>{t('inbox.decline.why')}</p>}
    </form>
  )
}
