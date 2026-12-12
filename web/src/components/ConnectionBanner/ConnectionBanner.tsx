import error from '../../assets/icons/error.svg'
import offline from '../../assets/icons/offline-link.svg'
import online from '../../assets/icons/online.svg'
import { formatTime } from '../../i18n/dates'
import { useLanguage } from '../../i18n/i18n'
import { Button } from '../Button/Button'
import type { BannerState } from './bannerState'
import styles from './ConnectionBanner.module.css'

// Figma "Connection banner" (104:909). Never dismissed by a timer.
type Props = {
  state: BannerState
  onAcknowledge: () => void
  body?: string
  action?: { label: string; onClick: () => void }
}

const icons = { department: offline, gateway: offline, hospitals: offline, nosave: error, back: online }

export function ConnectionBanner({ state, onAcknowledge, body, action }: Props) {
  const { t } = useLanguage()
  if (state.kind === 'none') return null

  const time = formatTime(state.kind === 'back' ? state.at : state.since)
  const when = state.kind === 'back' ? t('banner.at', { time }) : t('banner.since', { time })

  let title: string
  if (state.kind !== 'department') {
    title = t(`banner.${state.kind}.title`)
  } else if (state.down.length === 1) {
    title = t('banner.department.title', { name: t(`department.${state.down[0]}`) })
  } else {
    title = t('banner.departments.title', { count: state.down.length })
  }

  return (
    <section className={`${styles.banner} ${styles[state.kind]}`} role={state.kind === 'nosave' ? 'alert' : 'status'}>
      <span className={styles.icon}>
        <img src={icons[state.kind]} alt="" />
      </span>
      <div className={styles.text}>
        <p className={styles.title}>
          <span>{title}</span>
          <bdi>{when}</bdi>
        </p>
        <p>
          {body ??
            (state.kind === 'hospitals' && state.lastAgreed
              ? t('banner.hospitals.body_agreed', { time: formatTime(state.lastAgreed) })
              : t(`banner.${state.kind}.body`))}
        </p>
      </div>
      {(state.kind === 'department' || state.kind === 'hospitals') && action && (
        <Button onClick={action.onClick}>{action.label}</Button>
      )}
      {state.kind === 'back' && (
        <Button kind="secondary" onClick={onAcknowledge}>
          {t('banner.back.action')}
        </Button>
      )}
    </section>
  )
}
