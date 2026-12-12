import { useDeferredValue, useState, type FormEvent } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useNavigate } from 'react-router'
import { ApiError } from '../../api/client'
import { addCare, registerPatient, searchPatients } from '../../api/patients'
import { openStay } from '../../api/places'
import type { AllergyStatus, Department, Patient, Sex, Urgency } from '../../api/types'
import { Allergy } from '../../components/Allergy/Allergy'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { SelectField } from '../../components/Field/SelectField'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { isolate } from '../../i18n/isolate'
import { ageOf, formatNin } from '../../i18n/patient'
import { useSession } from '../../session/SessionProvider'
import { shortName } from '../../session/person'
import { actionError } from '../inbox/actionError'
import { arrivalName, displayName, formatDate, parsePressure } from './patients'
import styles from './Patients.module.css'

// S3 (Figma 156:2558): find a patient, or register an urgent arrival without
// waiting for her identity. GET /api/patients?q= (50 at most, never picks one
// on its own); then POST /api/patients {provisional}, the arrival as a care
// entry, and an open stay.

const MAX = 50

function ResultRow({ patient, onOpen }: { patient: Patient; onOpen: () => void }) {
  const { t } = useLanguage()
  const age = ageOf(patient)
  const born = patient.birth_date
    ? t(`find.born.${patient.sex}` as TextKey, { date: formatDate(patient.birth_date) })
    : age !== null
      ? t('patient.age', { n: age })
      : '—'
  return (
    <li className={styles.result}>
      <div className={styles.identity}>
        <p className={styles.strong}>{displayName(patient)}</p>
        <p className={styles.sub}>
          {born} · {t(`sex.short.${patient.sex}` as TextKey)}
          {!patient.identity_confirmed && ` · ${t('patient.unconfirmed')}`}
        </p>
      </div>
      <p className={`data ${styles.nin}`}>{patient.nin ? formatNin(patient.nin) : '—'}</p>
      <div className={styles.last}>
        <p className={styles.sub}>{t('find.registered')}</p>
        <p className="data">{formatDate(patient.registered_at)}</p>
      </div>
      <Button kind="secondary" className={styles.open} onClick={onOpen}>
        {t('find.open')}
      </Button>
    </li>
  )
}

export function FindPatient() {
  const { t } = useLanguage()
  const { person } = useSession()
  const navigate = useNavigate()
  const [query, setQuery] = useState('')
  const asked = useDeferredValue(query.trim())
  const found = useQuery({ queryKey: ['patients', asked], queryFn: () => searchPatients(asked), enabled: asked.length >= 2 })

  // The arrival form
  const [family, setFamily] = useState('')
  const [given, setGiven] = useState('')
  const [age, setAge] = useState('')
  const [sex, setSex] = useState<Sex>('F')
  const [reason, setReason] = useState('')
  const [pressure, setPressure] = useState('')
  const [pulse, setPulse] = useState('')
  const [urgency, setUrgency] = useState<Urgency>('urgent')
  const [allergy, setAllergy] = useState<AllergyStatus>('unknown')
  const [items, setItems] = useState('')
  const [tried, setTried] = useState(false)

  const bp = parsePressure(pressure)
  const ageN = age.trim() ? Number(age) : null
  const pulseN = pulse.trim() ? Number(pulse) : null
  const errors = {
    reason: !reason.trim() ? t('arrival.reason.required') : undefined,
    pressure: bp === null ? t('arrival.pressure.bad') : undefined,
    age: ageN !== null && !(Number.isInteger(ageN) && ageN >= 0 && ageN <= 120) ? t('arrival.age.bad') : undefined,
    pulse: pulseN !== null && !(Number.isInteger(pulseN) && pulseN >= 20 && pulseN <= 250) ? t('arrival.pulse.bad') : undefined,
    items: allergy === 'known' && !items.trim() ? t('arrival.items.required') : undefined,
  }
  const valid = !Object.values(errors).some(Boolean)

  // The department that takes her: this post's, a care department.
  const here = person?.roles[0]?.department
  const department: Department = here === 'surgery' ? 'surgery' : 'maternity'

  const register = useMutation({
    mutationFn: async () => {
      const patient = await registerPatient({
        provisional: true,
        sex,
        approx_age: ageN ?? undefined,
        name_fr: arrivalName(family, given) || undefined,
      })
      await addCare(patient.id, {
        kind: 'arrival',
        reason: reason.trim(),
        systolic: bp && bp !== 'empty' ? bp.systolic : undefined,
        diastolic: bp && bp !== 'empty' ? bp.diastolic : undefined,
        pulse: pulseN ?? undefined,
        urgency,
        allergies: allergy === 'known' ? { status: 'known', items: items.split(',').map((s) => s.trim()).filter(Boolean) } : { status: allergy },
      })
      await openStay({ patient: patient.id, reason: reason.trim(), department })
      return patient
    },
    onSuccess: (patient) => navigate(`/patients/${patient.id}`),
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    setTried(true)
    if (valid) register.mutate()
  }

  const reset = () => {
    for (const set of [setFamily, setGiven, setAge, setReason, setPressure, setPulse, setItems]) set('')
    setSex('F')
    setUrgency('urgent')
    setAllergy('unknown')
    setTried(false)
    register.reset()
  }

  const results = found.data ?? []
  const exists = register.error instanceof ApiError && register.error.code === 'exists' ? (register.error.data as Patient | null) : null
  const who = person ? `${isolate(shortName(person.name))}` : ''

  return (
    <div className={styles.screen}>
      <section className={styles.search} aria-labelledby="find">
        <SectionLabel number="01" title={t('find.section')} id="find" />
        <Field
          id="find-query"
          label={t('find.field')}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          autoFocus
          autoComplete="off"
        />
        <p className={styles.sub} aria-live="polite">
          {asked.length < 2
            ? t('find.short')
            : found.isPending
              ? ''
              : results.length === 0
                ? t('find.none')
                : results.length >= MAX
                  ? t('find.more')
                  : results.length === 1
                    ? t('find.one')
                    : t('find.count', { n: results.length })}
        </p>
        {results.length > 0 && (
          <ul className={styles.results}>
            {results.map((p) => (
              <ResultRow key={p.id} patient={p} onOpen={() => navigate(`/patients/${p.id}`)} />
            ))}
          </ul>
        )}
        <p className={styles.notHer}>{t('find.notHer')}</p>
      </section>

      <form className={styles.register} onSubmit={submit} aria-labelledby="arrival" noValidate>
        <SectionLabel number="02" title={t('arrival.section')} id="arrival" />
        <div className={styles.row}>
          <Field id="arrival-family" label={t('arrival.family')} value={family} onChange={(e) => setFamily(e.target.value)} autoComplete="off" />
          <Field id="arrival-given" label={t('arrival.given')} value={given} onChange={(e) => setGiven(e.target.value)} autoComplete="off" />
        </div>
        <div className={styles.row}>
          <Field id="arrival-age" label={t('arrival.age')} inputMode="numeric" value={age} onChange={(e) => setAge(e.target.value)} error={tried ? errors.age : undefined} />
          <SelectField
            id="arrival-sex"
            label={t('arrival.sex')}
            value={sex}
            onChange={(e) => setSex(e.target.value as Sex)}
            options={(['F', 'M', 'U'] as Sex[]).map((s) => ({ value: s, label: t(`sex.short.${s}` as TextKey) }))}
          />
        </div>
        <Field id="arrival-reason" label={t('arrival.reason')} value={reason} onChange={(e) => setReason(e.target.value)} error={tried ? errors.reason : undefined} required />
        <div className={styles.row3}>
          <Field id="arrival-pressure" label={t('arrival.pressure')} value={pressure} placeholder="120/80" onChange={(e) => setPressure(e.target.value)} error={tried ? errors.pressure : undefined} />
          <Field id="arrival-pulse" label={t('arrival.pulse')} inputMode="numeric" value={pulse} onChange={(e) => setPulse(e.target.value)} error={tried ? errors.pulse : undefined} />
          <SelectField
            id="arrival-urgency"
            label={t('arrival.urgency')}
            value={urgency}
            onChange={(e) => setUrgency(e.target.value as Urgency)}
            options={(['very_urgent', 'urgent', 'normal'] as Urgency[]).map((u) => ({ value: u, label: t(`urgency.${u}` as TextKey) }))}
          />
        </div>

        <Allergy allergies={allergy === 'known' ? { status: 'known', items: items.split(',').map((s) => s.trim()).filter(Boolean) } : { status: allergy }} />
        <div className={styles.row}>
          <SelectField
            id="arrival-allergy"
            label={t('arrival.allergies')}
            value={allergy}
            onChange={(e) => setAllergy(e.target.value as AllergyStatus)}
            options={(['unknown', 'none', 'known'] as AllergyStatus[]).map((a) => ({ value: a, label: t(`arrival.allergy.${a}` as TextKey) }))}
          />
          {allergy === 'known' && (
            <Field id="arrival-items" label={t('arrival.items')} value={items} onChange={(e) => setItems(e.target.value)} error={tried ? errors.items : undefined} />
          )}
        </div>

        <div className={styles.temporary}>
          <p className={styles.strong}>{t('arrival.temp.title')}</p>
          <p className={styles.sub}>{t('arrival.temp.text', { who })}</p>
        </div>

        {register.isError && (
          <p className={styles.error} role="alert">
            {exists ? t('arrival.exists') : t(actionError(register.error))}
            {exists && (
              <Button kind="ghost" type="button" onClick={() => navigate(`/patients/${exists.id}`)}>
                {t('find.open')}
              </Button>
            )}
          </p>
        )}

        <div className={styles.actions}>
          <Button type="submit" disabled={register.isPending}>
            {register.isPending ? t('arrival.saving') : t('arrival.save')}
          </Button>
          <Button type="button" kind="ghost" onClick={reset}>
            {t('arrival.cancel')}
          </Button>
        </div>
      </form>
    </div>
  )
}
