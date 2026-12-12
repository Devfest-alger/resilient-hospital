import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '../../api/client'
import { departmentPhone, staffName } from '../../api/directory'
import { cancelRequest } from '../../api/requests'
import type { Department, Request, SiblingState } from '../../api/types'
import { Button } from '../../components/Button/Button'
import { heard } from '../../components/LastHeard/heard'
import { LastHeard } from '../../components/LastHeard/LastHeard'
import { requestStatus } from '../../components/RequestStatus/requestStatus'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { Timeline } from '../../components/Timeline/Timeline'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { isOpen, timeline } from './workList'
import styles from './WorkListScreen.module.css'

type Props = { request: Request; down: Department[]; siblings: SiblingState[] }

// Section 03 of S2a: the selected request, what it waits for, and its "Suivi".
export function RequestDetail({ request: r, down, siblings }: Props) {
  const { t, language } = useLanguage()
  const queryClient = useQueryClient()
  const [showPhone, setShowPhone] = useState(false)
  const cancel = useMutation({
    mutationFn: () => cancelRequest(r.id),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ['requests'] }),
  })

  const name = (id: string) => staffName(id, language)
  const time = (iso: string) => (iso ? formatTime(new Date(iso)) : '')
  const view = requestStatus(r)
  const target = siblings.find((s) => s.name === r.to)
  const isDown = down.includes(r.to)
  const phone = departmentPhone(r.to)

  let body: string
  if (view.status === 'not_received' && isDown && target?.unreachable_since) {
    body = t('detail.body.down', { the: t(`department.the.${r.to}` as TextKey), time: time(target.unreachable_since), phone })
  } else if (view.status === 'not_received') {
    body = t('detail.body.not_received', { the: t(`department.the.${r.to}` as TextKey), phone })
  } else if (view.status === 'declined') {
    body = t('detail.body.declined', { who: name(r.worker_by), reason: r.decline_reason })
  } else if (view.status === 'accepted' || view.status === 'in_progress' || view.status === 'done') {
    body = t(`detail.body.${view.status}`, { who: name(r.worker_by), time: time(r.worker_at) })
  } else {
    body = t(`detail.body.${view.status}`)
  }

  return (
    <aside className={styles.detail} aria-labelledby="detail">
      <SectionLabel number="03" title={t(`detail.to.${r.to}` as TextKey)} id="detail" />
      <p className={styles.head}>{t(`detail.head.${view.status}`)}</p>
      <p className={styles.body15}>{body}</p>
      {r.cancel_asked && isOpen(r) && <p className={styles.small}>{t('detail.cancel_asked')}</p>}
      <Timeline title={t('timeline.title')} steps={timeline(r, t, name, time)} />
      {target && !target.reachable && <LastHeard state={heard(false, target.last_heard, target.unreachable_since)} name={t(`department.${r.to}`)} />}
      <div className={styles.actions}>
        <Button kind="ghost" onClick={() => setShowPhone(true)} aria-expanded={showPhone}>
          {t(`detail.call.${r.to}` as TextKey)}
        </Button>
        {showPhone && <span className={`data ${styles.title}`}>{t('detail.phone', { phone })}</span>}
        {isOpen(r) && !r.cancel_asked && (
          <Button kind="ghost" onClick={() => cancel.mutate()} disabled={cancel.isPending}>
            {t('detail.cancel')}
          </Button>
        )}
      </div>
      {cancel.error && (
        <p role="alert" className={styles.note}>
          {cancel.error instanceof ApiError && cancel.error.code === 'no_access' ? t('error.no_access') : t('error.unknown')}
        </p>
      )}
    </aside>
  )
}
