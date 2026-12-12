import { useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { getAgreement, getAgreementQueue, getHeld, getHospitals, getWaiting } from '../../api/network'
import { getDepartmentsStatus } from '../../api/node'
import type { Department } from '../../api/types'
import { useBannerAction } from '../../app/bannerAction'
import { Button } from '../../components/Button/Button'
import { heard } from '../../components/LastHeard/heard'
import { LastHeard } from '../../components/LastHeard/LastHeard'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { StateGlyph, type Glyph } from '../../components/StateGlyph/StateGlyph'
import { formatTime } from '../../i18n/dates'
import { useLanguage } from '../../i18n/i18n'
import { useSession } from '../../session/SessionProvider'
import { agreementSummary } from './network'
import styles from './NetworkScreen.module.css'

// S9 (Figma 156:2488): what this post hears from the departments and the
// other hospitals, what it holds back, and what waits for the hospitals'
// agreement. Departments are real (GET /api/departments/status); everything
// about other hospitals is mocked until #9, #14, #39 and #42.
export function NetworkScreen() {
  const { t, language } = useLanguage()
  const { person } = useSession()
  const self = person?.roles[0]?.department ?? 'gateway'
  const departments = useQuery({ queryKey: ['departments-status'], queryFn: getDepartmentsStatus, refetchInterval: 5000 })
  const hospitals = useQuery({ queryKey: ['hospitals'], queryFn: getHospitals, refetchInterval: 15_000 })
  const waiting = useQuery({ queryKey: ['waiting'], queryFn: getWaiting, refetchInterval: 5000 })
  const held = useQuery({ queryKey: ['held'], queryFn: getHeld })
  const queue = useQuery({ queryKey: ['agreement-queue'], queryFn: getAgreementQueue })
  const agreement = useQuery({ queryKey: ['agreement'], queryFn: getAgreement, refetchInterval: 15_000 })

  const pending = queue.data ?? []
  useBannerAction(
    pending.length
      ? {
          label: t('network.pending.action', { count: pending.length }),
          onClick: () => document.getElementById('pending')?.scrollIntoView({ block: 'start' }),
        }
      : null,
  )

  const peers = departments.data ?? []
  const others = hospitals.data ?? []
  const count = 1 + peers.length + others.length
  const summary = agreement.data && agreementSummary(agreement.data, others)
  const time = (iso: string) => formatTime(new Date(iso))

  return (
    <div className={styles.screen}>
      <section className={styles.facilities} aria-labelledby="facilities">
        <SectionLabel id="facilities" number="01" title={t('network.facilities')} count={count} />
        <ul className={styles.peers}>
          <Peer name={t(`department.${self}`)} kind={t('network.this_post')} state={<p className={styles.quiet}>{t('network.in_service')}</p>}>
            <span className={styles.quiet}>—</span>
          </Peer>
          {peers.map((d) => {
            const n = waiting.data?.[d.name as Department] ?? 0
            return (
              <Peer
                key={d.name}
                name={t(`department.${d.name}`)}
                kind={t('network.department')}
                state={<LastHeard state={heard(d.reachable, d.last_heard, d.unreachable_since)} />}
              >
                <span className={n > 0 ? styles.strong : styles.quiet}>{n > 0 ? t('network.waiting', { count: n }) : '0'}</span>
              </Peer>
            )
          })}
          {others.map((h) => (
            <Peer
              key={h.name.fr}
              name={h.name[language]}
              kind={h.kind[language]}
              state={<LastHeard state={heard(h.reachable, h.last_heard, h.unreachable_since)} />}
            >
              <span className={h.waiting > 0 ? styles.strong : styles.quiet}>
                {h.waiting > 0 ? t('network.waiting', { count: h.waiting }) : '0'}
              </span>
            </Peer>
          ))}
        </ul>

        {agreement.data && summary && (
          <div className={styles.agreement}>
            <SectionLabel
              number="04"
              title={t('network.agreement')}
              count={t('network.reachable_of', { n: summary.reachable, total: agreement.data.voters.length })}
            />
            <dl className={styles.facts}>
              <Fact label={t('network.voters')}>{agreement.data.voters.join(', ')}</Fact>
              <Fact label={t('network.leader')} glyph={agreement.data.leader ? 'accepted' : 'failed'}>
                {agreement.data.leader
                  ? agreement.data.leader
                  : t('network.leader.none', { self: 'A', time: time(agreement.data.alone_since ?? agreement.data.last_at) })}
              </Fact>
              <Fact label={t('network.last_agreed')}>
                {t('network.last_agreed.value', { n: String(agreement.data.last_position), time: time(agreement.data.last_at) })}
              </Fact>
              <Fact label={t('network.this_post')} glyph={agreement.data.this_post === 'up_to_date' ? 'accepted' : 'queued'}>
                {t(`network.this_post.${agreement.data.this_post}`)}
              </Fact>
            </dl>
            <p className={styles.note}>
              {t(summary.canAgree ? 'network.agreement.note_ok' : 'network.agreement.note_alone', { need: summary.majority, total: agreement.data.voters.length })}
            </p>
          </div>
        )}
      </section>

      <section className={styles.outbox} aria-labelledby="held">
        <SectionLabel id="held" number="02" title={t('network.held')} count={held.data?.length ?? 0} />
        {held.data?.length === 0 && <p className={styles.empty}>{t('network.held.empty')}</p>}
        <ul className={styles.items}>
          {held.data?.map((h) => (
            <Item key={h.id} glyph="failed" state={t('network.held.state')} title={h.title[language]} sub={h.why[language]} kind="secondary">
              {t('network.held.more')}
            </Item>
          ))}
        </ul>

        <div className={styles.gap} />
        <SectionLabel
          id="pending"
          number="03"
          title={t('network.pending')}
          count={agreement.data ? t('network.pending.count', { count: pending.length, time: time(agreement.data.last_at) }) : pending.length}
        />
        {pending.length === 0 && <p className={styles.empty}>{t('network.pending.empty')}</p>}
        <ul className={styles.items}>
          {pending.map((q) => (
            <Item key={q.id} glyph="queued" state={t('network.pending.state')} title={q.title[language]} sub={q.detail[language]} kind="ghost">
              {t('network.pending.more')}
            </Item>
          ))}
        </ul>
      </section>
    </div>
  )
}

function Peer({ name, kind, state, children }: { name: string; kind: string; state: ReactNode; children: ReactNode }) {
  return (
    <li className={styles.peer}>
      <p className={styles.facility}>
        <span className={styles.name}>{name}</span>
        <span className={styles.quiet}>{kind}</span>
      </p>
      {state}
      <span className={styles.spacer} />
      {children}
    </li>
  )
}

function Fact({ label, glyph, children }: { label: string; glyph?: Glyph; children: ReactNode }) {
  return (
    <div className={styles.fact}>
      <dt>{label}</dt>
      <dd>
        {glyph && <StateGlyph glyph={glyph} />}
        <span>{children}</span>
      </dd>
    </div>
  )
}

// Figma "Queue item" (107:1057). "Voir" opens what will happen to the entry.
function Item(props: { glyph: Glyph; state: string; title: string; sub: string; kind: 'secondary' | 'ghost'; children: string }) {
  const { t } = useLanguage()
  const [open, setOpen] = useState(false)
  return (
    <li className={styles.item}>
      <div className={styles.itemRow}>
        <p className={styles.state}>
          <StateGlyph glyph={props.glyph} />
          <span>{props.state}</span>
        </p>
        <div className={styles.body}>
          <p className={styles.name}>{props.title}</p>
          <p className={styles.quiet}>{props.sub}</p>
        </div>
        <Button kind={props.kind} aria-expanded={open} onClick={() => setOpen(!open)}>
          {t('network.see')}
        </Button>
      </div>
      {open && <p className={styles.more}>{props.children}</p>}
    </li>
  )
}
