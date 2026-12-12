import type { AllergyState } from '../../api/types'
import { formatTime } from '../../i18n/dates'
import { useLanguage } from '../../i18n/i18n'
import styles from './Allergy.module.css'

// Figma "Allergy" (112:952): states that never look alike. Known is a solid
// red block; none and not recorded stay quiet but say so in words. The source
// (recorded at arrival, and when) is written under it.
export function Allergy({ allergies }: { allergies: AllergyState | undefined }) {
  const { t } = useLanguage()
  const state = allergies?.status ?? 'unknown'
  const source = allergies?.at ? t('allergy.source', { time: formatTime(new Date(allergies.at)) }) : t('allergy.no_source')
  return (
    <section className={styles[state]} aria-label={t('allergy.title')}>
      <p className="overline">{t('allergy.title')}</p>
      <p className={styles.value}>{state === 'known' ? (allergies?.items ?? []).join(', ') : t(`allergy.${state}`)}</p>
      <p className={styles.source}>{state === 'unknown' ? t('allergy.ask') : source}</p>
    </section>
  )
}
