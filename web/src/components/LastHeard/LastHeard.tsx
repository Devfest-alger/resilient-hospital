import { formatTime } from '../../i18n/dates'
import { useLanguage } from '../../i18n/i18n'
import { StateGlyph } from '../StateGlyph/StateGlyph'
import type { Heard } from './heard'
import styles from './LastHeard.module.css'

// Figma "Last heard" (107:869). `name`: "Pharmacie" → "Pharmacie injoignable
// depuis 14:05". Without a name, only the state.
export function LastHeard({ state, name }: { state: Heard; name?: string }) {
  const { t } = useLanguage()
  if (state.kind === 'unreachable') {
    const time = formatTime(state.since)
    return (
      <p className={styles.warning}>
        <StateGlyph glyph="failed" />
        <span>{name ? t('heard.name_unreachable', { name, time }) : t('heard.unreachable', { time })}</span>
      </p>
    )
  }
  if (state.kind === 'stale') {
    return (
      <p className={styles.warning}>
        <StateGlyph glyph="failed" />
        <span>{t('heard.last', { time: formatTime(state.at) })}</span>
      </p>
    )
  }
  return <p className={styles.fresh}>{state.at ? t('heard.last', { time: formatTime(state.at) }) : t('heard.now')}</p>
}
