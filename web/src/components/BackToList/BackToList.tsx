import { useLanguage } from '../../i18n/i18n'
import styles from './BackToList.module.css'

// Under 900 px (#146): above a detail pane, the way back to the list. Hidden on
// wider screens, where the list stays beside the detail.
export function BackToList({ onBack }: { onBack: () => void }) {
  const { t } = useLanguage()
  return (
    <button type="button" className={styles.back} onClick={onBack}>
      <span aria-hidden="true" className={styles.arrow}>
        ←
      </span>
      {t('pane.back')}
    </button>
  )
}
