import type { Request } from '../../api/types'
import accepted from '../../assets/glyphs/accepted.svg'
import admitted from '../../assets/glyphs/admitted.svg'
import declined from '../../assets/glyphs/declined.svg'
import delivered from '../../assets/glyphs/delivered.svg'
import draft from '../../assets/glyphs/draft.svg'
import failed from '../../assets/glyphs/failed.svg'
import queued from '../../assets/glyphs/queued.svg'
import { useLanguage } from '../../i18n/i18n'
import { requestStatus, type Status } from './requestStatus'
import styles from './RequestStatus.module.css'

// Figma "Request status" (156:1199): glyph then word, never colour alone.
const GLYPHS: Record<Status, { src: string; width: number }> = {
  requested: { src: queued, width: 14 },
  received: { src: delivered, width: 14.5219 },
  not_received: { src: failed, width: 14 },
  accepted: { src: accepted, width: 14 },
  in_progress: { src: accepted, width: 14 },
  done: { src: admitted, width: 14 },
  declined: { src: declined, width: 14 },
  cancelled: { src: draft, width: 14 },
}

export function RequestStatus({ request }: { request: Request }) {
  const { t } = useLanguage()
  const view = requestStatus(request)
  const glyph = GLYPHS[view.status]
  const parts = [t(`status.${view.status}`)]
  if (view.step) parts.push(t(view.step))
  if (view.dispensed) parts.push(t('step.dispensed_of', view.dispensed))
  if (view.reason) parts.push(view.reason)
  if (view.cancelAsked) parts.push(t('status.cancel_asked'))
  return (
    <span className={styles.status}>
      <img src={glyph.src} width={glyph.width} height={14} alt="" />
      {parts.join(' · ')}
    </span>
  )
}
