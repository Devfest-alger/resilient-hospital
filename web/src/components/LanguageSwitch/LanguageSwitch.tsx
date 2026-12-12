import { useLanguage } from '../../i18n/i18n'
import styles from './LanguageSwitch.module.css'

// Switches between French and Arabic anywhere in the app. It names the other
// language in that language ("العربية", "Français"). The page keeps its
// state: the selection is in the URL, and nothing remounts.
export function LanguageSwitch() {
  const { language, setLanguage, t } = useLanguage()
  const other = language === 'fr' ? 'ar' : 'fr'
  return (
    <button type="button" lang={other} className={styles[other]} onClick={() => setLanguage(other)}>
      {t(`language.${other}`)}
    </button>
  )
}
