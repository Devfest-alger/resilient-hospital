import circleX from '../../assets/icons/circle-x.svg'
import wifi from '../../assets/icons/wifi.svg'
import offline from '../../assets/icons/offline-link.svg'
import { formatTime } from '../../i18n/dates'
import { useLanguage } from '../../i18n/i18n'
import { Button } from '../Button/Button'
import type { BannerState } from './bannerState'
import styles from './ConnectionBanner.module.css'

// Figma "Connection banner · r5" (104:909). Never dismissed by a timer.
type Props = {
  state: BannerState
  onAcknowledge: () => void
  body?: string
  action?: { label: string; onClick: () => void }
}

export function ConnectionBanner({ state, onAcknowledge, body, action }: Props) {
  const { t } = useLanguage()
  if (state.kind === 'none') return null

  const icon = { offline, nosave: circleX, back: wifi }[state.kind]
  const time = formatTime(state.kind === 'back' ? state.at : state.since)
  const when = state.kind === 'back' ? t('banner.at', { time }) : t('banner.since', { time })

  let title: string
  let text: string
  if (state.kind === 'offline' && !state.isAlone) {
    const [first] = state.down
    title =
      state.down.length === 1
        ? t('banner.department.title', { name: t(`department.${first}`) })
        : t('banner.departments.title', { count: state.down.length })
    text = t('banner.department.body')
  } else {
    const key = state.kind === 'offline' ? 'offline' : state.kind
    title = t(`banner.${key}.title`)
    text = t(`banner.${key}.body`)
  }

  return (
    <section className={`${styles.banner} ${styles[state.kind]}`} role={state.kind === 'nosave' ? 'alert' : 'status'}>
      <span className={styles.icon}>
        <img src={icon} alt="" />
      </span>
      <div className={styles.text}>
        <p className={styles.title}>
          <span>{title}</span>
          <bdi>{when}</bdi>
        </p>
        <p>{body ?? text}</p>
      </div>
      {state.kind === 'offline' && action && <Button onClick={action.onClick}>{action.label}</Button>}
      {state.kind === 'back' && (
        <Button kind="secondary" onClick={onAcknowledge}>
          {t('banner.back.action')}
        </Button>
      )}
    </section>
  )
}
