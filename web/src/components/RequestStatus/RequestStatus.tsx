import type { Request } from '../../api/types'
import { useLanguage } from '../../i18n/i18n'
import { StateGlyph } from '../StateGlyph/StateGlyph'
import { STATUS_GLYPH, requestStatus } from './requestStatus'
import styles from './RequestStatus.module.css'

// Figma "Request status" (156:1199): glyph then word, never colour alone.
export function RequestStatus({ request }: { request: Request }) {
  const { t } = useLanguage()
  const view = requestStatus(request)
  const parts = [t(`status.${view.status}`)]
  if (view.step) parts.push(t(view.step))
  if (view.dispensed) parts.push(t('step.dispensed_of', view.dispensed))
  if (view.cancelAsked) parts.push(t('status.cancel_asked'))
  return (
    <span className={styles.status}>
      <StateGlyph glyph={STATUS_GLYPH[view.status]} />
      {parts.join(' · ')}
    </span>
  )
}
