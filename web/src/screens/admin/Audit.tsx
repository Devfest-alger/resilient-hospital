import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { getAudit, type AuditAction } from '../../api/audit'
import { staffName } from '../../api/directory'
import { Field } from '../../components/Field/Field'
import { SelectField } from '../../components/Field/SelectField'
import { StateGlyph } from '../../components/StateGlyph/StateGlyph'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { formatNin } from '../../i18n/patient'
import { filterAudit, type AuditFilter } from './audit'
import styles from './Admin.module.css'

// S10a (Figma 156:2694): the audit log, for the administrator. Who, role,
// action, patient (a NIN only: nothing medical), decision. Invented until the
// node has a read route (api/audit.ts).

const ACTIONS: AuditAction[] = ['read_denied', 'message_sent', 'sign_in_denied', 'sign_in', 'account_disabled', 'held_linked']

export function Audit() {
  const { t, language } = useLanguage()
  const audit = useQuery({ queryKey: ['audit'], queryFn: getAudit })
  const [filter, setFilter] = useState<AuditFilter>({ nin: '', who: '', action: '', decision: '' })

  const lines = audit.data?.lines ?? []
  const shown = filterAudit(lines, filter)
  const refused = shown.filter((l) => !l.allowed).length
  const people = [...new Set(lines.map((l) => l.who))]
  const name = (who: string, role: string) => (role === 'hospital' ? t('audit.hospital', { h: who }) : role === 'none' ? who : staffName(who, language))
  const today = audit.data?.checked ?? '' // the day the log covers

  return (
    <div className={styles.audit}>
      <div className={styles.filters}>
        <Field id="audit-nin" label={t('audit.patient')} placeholder={t('audit.all')} inputMode="numeric" value={filter.nin} onChange={(e) => setFilter({ ...filter, nin: e.target.value })} />
        <SelectField
          id="audit-who"
          label={t('audit.person')}
          value={filter.who}
          onChange={(e) => setFilter({ ...filter, who: e.target.value })}
          options={[{ value: '', label: t('audit.all') }, ...people.map((p) => ({ value: p, label: p }))]}
        />
        <SelectField
          id="audit-action"
          label={t('audit.action')}
          value={filter.action}
          onChange={(e) => setFilter({ ...filter, action: e.target.value })}
          options={[{ value: '', label: t('audit.all') }, ...ACTIONS.map((a) => ({ value: a, label: t(`audit.a.${a}` as TextKey, { to: '', from: '', account: '', post: '' }) }))]}
        />
        <SelectField
          id="audit-decision"
          label={t('audit.decision')}
          value={filter.decision}
          onChange={(e) => setFilter({ ...filter, decision: e.target.value as AuditFilter['decision'] })}
          options={[
            { value: '', label: t('audit.allDecisions') },
            { value: 'allowed', label: t('audit.allowed') },
            { value: 'denied', label: t('audit.denied') },
          ]}
        />
        <SelectField id="audit-date" label={t('audit.date')} value="today" onChange={() => {}} options={[{ value: 'today', label: today ? today.slice(0, 10).split('-').reverse().join('-') : '—' }]} />
      </div>

      <div className={styles.summaryLine}>
        <p className={styles.strong}>{t('audit.counts', { n: shown.length, refused })}</p>
        <p className={styles.sub}>{audit.data && t('audit.chain', { time: formatTime(new Date(audit.data.checked)) })}</p>
      </div>

      <ol className={styles.lines}>
        {shown.map((l, i) => (
          <li key={`${l.at}-${i}`} className={styles.line}>
            <p className="data">{formatTime(new Date(l.at))}</p>
            <div>
              <p className={styles.strong}>{name(l.who, l.role)}</p>
              <p className={styles.sub}>{l.role === 'hospital' ? t('audit.hospitalRole') : l.role === 'none' ? t('audit.noRole') : t(`role.${l.role}` as TextKey)}</p>
            </div>
            <div>
              <p className={styles.strong}>{t(`audit.a.${l.action}` as TextKey, { to: t('audit.hospital', { h: l.detail.to ?? '' }), from: t('audit.hospital', { h: l.detail.from ?? '' }), account: l.detail.account ?? '', post: l.detail.post ? t(`department.${l.detail.post}` as TextKey) : '' })}</p>
              <p className={styles.sub}>{t(`audit.d.${l.action}` as TextKey, { to: l.detail.to ?? '', from: t('audit.hospital', { h: l.detail.from ?? '' }), account: l.detail.account ?? '', post: l.detail.post ? t(`department.${l.detail.post}` as TextKey) : '' })}</p>
            </div>
            <p className="data">{l.patient ? formatNin(l.patient) : '—'}</p>
            <p className={styles.decision}>
              <StateGlyph glyph={l.allowed ? 'delivered' : 'declined'} />
              <span>{l.allowed ? t('audit.allowed') : t('audit.denied')}</span>
            </p>
          </li>
        ))}
      </ol>
      {shown.length === 0 && <p className={styles.sub}>{t('audit.empty')}</p>}
    </div>
  )
}
