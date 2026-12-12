import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link, useSearchParams } from 'react-router'
import { ApiError } from '../../api/client'
import { getPatient } from '../../api/patients'
import {
  answerTransfer,
  arriveTransfer,
  askTransfer,
  confirmTransfer,
  listTransfers,
  recordPhone,
  type Transfer,
  type Urgency,
} from '../../api/transfers'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { useSession } from '../../session/SessionProvider'
import { formatDate } from '../patients/patients'
import styles from './Transfers.module.css'

// M4-01 to M4-03 (#45): the register of transfers sent and received, as the
// official procedure asks both hospitals to keep, with each step's action
// for the person whose role allows it. The node checks every right again.

const urgencies: Urgency[] = ['urgent', 'very_urgent', 'life_threatening']

const when = (at: string) => `${formatDate(at)} ${formatTime(new Date(at))}`

export function Transfers() {
  const { t } = useLanguage()
  const [params] = useSearchParams()
  const patient = params.get('patient') ?? ''
  const list = useQuery({ queryKey: ['transfers'], queryFn: listTransfers, refetchInterval: 5000 })
  const out = (list.data ?? []).filter((x) => x.direction === 'out')
  const incoming = (list.data ?? []).filter((x) => x.direction === 'in')

  return (
    <div className={styles.screen}>
      {patient && <AskForm patient={patient} />}
      <section className={styles.column} aria-labelledby="in">
        <SectionLabel number="01" id="in" title={t('transfer.received')} count={incoming.length} />
        {incoming.map((x) => (
          <Row key={x.id} transfer={x} />
        ))}
        {incoming.length === 0 && <p className={styles.sub}>{t('transfer.none')}</p>}
      </section>
      <section className={styles.column} aria-labelledby="out">
        <SectionLabel number="02" id="out" title={t('transfer.sent')} count={out.length} />
        {out.map((x) => (
          <Row key={x.id} transfer={x} />
        ))}
        {out.length === 0 && <p className={styles.sub}>{t('transfer.none')}</p>}
        {list.error instanceof ApiError && <p className={styles.error}>{list.error.message}</p>}
      </section>
    </div>
  )
}

function AskForm({ patient }: { patient: string }) {
  const { t } = useLanguage()
  const qc = useQueryClient()
  const p = useQuery({ queryKey: ['patient', patient], queryFn: () => getPatient(patient) })
  const [form, setForm] = useState({ to: '', reason: '', condition: '', needs: '', urgency: 'very_urgent' as Urgency, specialty: '' })
  const ask = useMutation({
    mutationFn: () => askTransfer({ patient, ...form }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['transfers'] }),
  })
  const set = (k: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [k]: e.target.value })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    ask.mutate()
  }
  return (
    <form className={styles.ask} onSubmit={submit} aria-labelledby="ask">
      <SectionLabel number="00" id="ask" title={t('transfer.ask', { name: p.data?.name_fr || p.data?.name_ar || patient })} />
      <Field id="to" label={t('transfer.to')} value={form.to} onChange={set('to')} required maxLength={32} placeholder="B" />
      <Field id="reason" label={t('transfer.reason')} value={form.reason} onChange={set('reason')} required maxLength={1000} />
      <Field id="condition" label={t('transfer.condition')} value={form.condition} onChange={set('condition')} required maxLength={1000} />
      <Field id="needs" label={t('transfer.needs')} value={form.needs} onChange={set('needs')} maxLength={1000} />
      <Field id="specialty" label={t('transfer.specialty')} value={form.specialty} onChange={set('specialty')} maxLength={100} />
      <fieldset className={styles.urgency}>
        <legend className="overline">{t('transfer.urgency')}</legend>
        {urgencies.map((u) => (
          <label key={u}>
            <input type="radio" name="urgency" value={u} checked={form.urgency === u} onChange={set('urgency')} />{' '}
            {t(`transfer.urgency.${u}` as TextKey)}
          </label>
        ))}
      </fieldset>
      <Button type="submit" disabled={ask.isPending}>
        {t('transfer.send')}
      </Button>
      {ask.isSuccess && <p className={styles.sub}>{t('transfer.sentHint')}</p>}
      {ask.error && <p className={styles.error}>{ask.error.message}</p>}
    </form>
  )
}

function Row({ transfer: x }: { transfer: Transfer }) {
  const { t } = useLanguage()
  const { person } = useSession()
  const roles = new Set(person?.roles.map((r) => r.role))
  const r = x.request
  const a = x.agreement
  return (
    <article className={styles.row}>
      <header className={styles.head}>
        <p className={styles.title}>
          {x.direction === 'out' ? t('transfer.toHospital', { h: x.peer }) : t('transfer.fromHospital', { h: x.peer })} ·{' '}
          {t(`transfer.urgency.${r.urgency}` as TextKey)}
        </p>
        <p className={`${styles.state} ${styles[`state_${x.state}`] ?? ''}`}>{t(`transfer.state.${x.state}` as TextKey)}</p>
      </header>
      <dl className={styles.lines}>
        <dt>{t('transfer.reason')}</dt>
        <dd>{r.reason}</dd>
        <dt>{t('transfer.condition')}</dt>
        <dd>{r.condition}</dd>
        {r.needs && (
          <>
            <dt>{t('transfer.needs')}</dt>
            <dd>{r.needs}</dd>
          </>
        )}
        <dt>{t('transfer.patient')}</dt>
        <dd>
          {[r.sex ? t(`sex.short.${r.sex}` as TextKey) : '', r.age ? t('patient.age', { n: r.age }) : ''].filter(Boolean).join(' · ') || '—'}
          {x.patient && (
            <>
              {' · '}
              <Link to={`/patients/${x.patient}`}>{t('transfer.openPatient')}</Link>
            </>
          )}
        </dd>
        <dt>{t('transfer.asked')}</dt>
        <dd className="data">
          {r.asked_by} · {when(r.asked_at)}
        </dd>
        {a && (
          <>
            <dt>{t('transfer.agreement')}</dt>
            <dd>
              {t(`transfer.how.${a.how}` as TextKey)}
              {a.who ? ` · ${a.who}` : ''}
              {a.number ? ` · ${a.number}` : ''} · <span className="data">{when(a.at)}</span>
              {a.note ? ` · ${a.note}` : ''}
            </dd>
          </>
        )}
      </dl>
      <ol className={styles.steps}>
        {x.steps.map((s, i) => (
          <li key={i}>
            <span className="data">{when(s.at)}</span> {t(`transfer.step.${s.what}` as TextKey)} · {s.by}
            {s.note ? ` · ${s.note}` : ''}
          </li>
        ))}
      </ol>
      {x.direction === 'out' && (x.state === 'asked' || x.state === 'refused') && roles.has('doctor') && <PhoneForm transfer={x} />}
      {x.direction === 'out' && x.state === 'agreed' && roles.has('guard_director') && <ConfirmButton transfer={x} />}
      {x.direction === 'out' && (
        <Link className={styles.link} to={`/transfers/out/${x.id}/form`}>
          {t('transfer.form')}
        </Link>
      )}
      {x.direction === 'in' && x.state === 'asked' && roles.has('doctor') && <AnswerForm transfer={x} />}
      {x.direction === 'in' && x.state === 'confirmed' && roles.has('nurse') && <ArriveForm transfer={x} />}
      {x.direction === 'in' && x.state === 'asked' && <p className={styles.sub}>{t('transfer.noIdentityYet')}</p>}
    </article>
  )
}

function useStep<T>(fn: (v: T) => Promise<Transfer>) {
  const qc = useQueryClient()
  return useMutation({ mutationFn: fn, onSuccess: () => qc.invalidateQueries({ queryKey: ['transfers'] }) })
}

function PhoneForm({ transfer: x }: { transfer: Transfer }) {
  const { t } = useLanguage()
  const [who, setWho] = useState('')
  const [number, setNumber] = useState('')
  const [emergency, setEmergency] = useState('')
  const phone = useStep((body: { who?: string; number?: string; emergency?: string }) => recordPhone(x.id, body))
  return (
    <div className={styles.action}>
      <p className="overline">{t('transfer.phoneTitle')}</p>
      <Field id={`who-${x.id}`} label={t('transfer.phoneWho')} value={who} onChange={(e) => setWho(e.target.value)} maxLength={120} />
      <Field
        id={`number-${x.id}`}
        label={t('transfer.phoneNumber')}
        value={number}
        onChange={(e) => setNumber(e.target.value)}
        inputMode="tel"
        maxLength={20}
      />
      <Button kind="secondary" disabled={phone.isPending || !who || !number} onClick={() => phone.mutate({ who, number })}>
        {t('transfer.phoneSave')}
      </Button>
      {x.request.urgency === 'life_threatening' && (
        <>
          <Field
            id={`emergency-${x.id}`}
            label={t('transfer.emergency')}
            value={emergency}
            onChange={(e) => setEmergency(e.target.value)}
            maxLength={500}
          />
          <Button kind="danger" disabled={phone.isPending || !emergency} onClick={() => phone.mutate({ emergency })}>
            {t('transfer.emergencySave')}
          </Button>
        </>
      )}
      {phone.error && <p className={styles.error}>{phone.error.message}</p>}
    </div>
  )
}

function ConfirmButton({ transfer: x }: { transfer: Transfer }) {
  const { t } = useLanguage()
  const confirm = useStep(() => confirmTransfer(x.id))
  return (
    <div className={styles.action}>
      <p className={styles.sub}>{t('transfer.confirmHint', { h: x.peer })}</p>
      <Button disabled={confirm.isPending} onClick={() => confirm.mutate(undefined)}>
        {t('transfer.confirm')}
      </Button>
      {confirm.error && <p className={styles.error}>{confirm.error.message}</p>}
    </div>
  )
}

function AnswerForm({ transfer: x }: { transfer: Transfer }) {
  const { t } = useLanguage()
  const [note, setNote] = useState('')
  const answer = useStep((agreed: boolean) => answerTransfer(x.id, agreed, note))
  return (
    <div className={styles.action}>
      <Field id={`note-${x.id}`} label={t('transfer.answerNote')} value={note} onChange={(e) => setNote(e.target.value)} maxLength={500} />
      <div className={styles.buttons}>
        <Button disabled={answer.isPending} onClick={() => answer.mutate(true)}>
          {t('transfer.agree')}
        </Button>
        <Button kind="secondary" disabled={answer.isPending || !note} onClick={() => answer.mutate(false)}>
          {t('transfer.refuse')}
        </Button>
      </div>
      {answer.error && <p className={styles.error}>{answer.error.message}</p>}
    </div>
  )
}

function ArriveForm({ transfer: x }: { transfer: Transfer }) {
  const { t } = useLanguage()
  const [nin, setNin] = useState('')
  const [state, setState] = useState('')
  const [department, setDepartment] = useState('maternity')
  const arrive = useStep((matches: boolean) => arriveTransfer(x.id, { matches, nin, department, state }))
  return (
    <div className={styles.action}>
      <p className="overline">{t('transfer.arriveTitle')}</p>
      <p className={styles.recheck}>{t('entry.recheck')}</p>
      <label className={styles.select}>
        <span className="overline">{t('transfer.department')}</span>
        <select value={department} onChange={(e) => setDepartment(e.target.value)}>
          <option value="maternity">{t('department.maternity')}</option>
          <option value="surgery">{t('department.surgery')}</option>
        </select>
      </label>
      <Field id={`nin-${x.id}`} label={t('transfer.nin')} value={nin} onChange={(e) => setNin(e.target.value)} inputMode="numeric" maxLength={18} />
      <Field
        id={`state-${x.id}`}
        label={t('transfer.stateOnArrival')}
        value={state}
        onChange={(e) => setState(e.target.value)}
        maxLength={500}
      />
      <div className={styles.buttons}>
        <Button disabled={arrive.isPending} onClick={() => arrive.mutate(true)}>
          {t('transfer.identityMatches')}
        </Button>
        <Button kind="secondary" disabled={arrive.isPending} onClick={() => arrive.mutate(false)}>
          {t('transfer.identityDiffers')}
        </Button>
      </div>
      {arrive.error && <p className={styles.error}>{arrive.error.message}</p>}
    </div>
  )
}
