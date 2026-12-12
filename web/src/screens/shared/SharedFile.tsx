import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams } from 'react-router'
import { ApiError } from '../../api/client'
import { bloodGroup, medicineName, staffName } from '../../api/directory'
import { getHospitals } from '../../api/network'
import { getCare, getPatient } from '../../api/patients'
import { getSharedFile, grantAccess, settleSummary, shareInFile, type SharedEntry } from '../../api/shared'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { SelectField } from '../../components/Field/SelectField'
import { PatientStrip } from '../../components/PatientStrip/PatientStrip'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { StateGlyph } from '../../components/StateGlyph/StateGlyph'
import { formatTime } from '../../i18n/dates'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { ageOf, formatNin } from '../../i18n/patient'
import { actionError } from '../inbox/actionError'
import page from '../patients/PatientPage.module.css'
import { candidates, readable, STATE_GLYPH, stateOf, type ItemState } from './sharedFile'
import styles from './SharedFile.module.css'

// S6 (Figma 169:4305): the patient's shared file (#43). On the left, the file
// as this hospital sees it: who, which hospital, when, which version, and its
// answer. On the right, what this hospital can share from its own record,
// each with where it stands; nothing leaves without a person pressing share
// (docs/shared-file.md). Nothing shows as agreed before the hospitals agreed:
// every label comes from the gateway.

const at = (secs: number) => new Date(secs * 1000)

export function SharedFile() {
  const { t, language } = useLanguage()
  const { id = '' } = useParams()
  const client = useQueryClient()
  const patient = useQuery({ queryKey: ['patient', id], queryFn: () => getPatient(id) })
  const care = useQuery({ queryKey: ['care', id], queryFn: () => getCare(id) })
  const file = useQuery({ queryKey: ['shared', id], queryFn: () => getSharedFile(id), refetchInterval: 5000, retry: false })
  const hospitals = useQuery({ queryKey: ['hospitals'], queryFn: getHospitals, refetchInterval: 15_000 })
  const [chosen, setChosen] = useState<Set<string>>(new Set())
  const [summary, setSummary] = useState('')
  const [allergies, setAllergies] = useState('')
  const [settle, setSettle] = useState('')
  const [access, setAccess] = useState('')

  const notHere = file.error instanceof ApiError && file.error.code === 'not_here'
  const noFile = file.error instanceof ApiError && file.error.code === 'not_found'
  const entries = file.data?.entries ?? []
  const items = candidates(
    care.data?.entries ?? [],
    {
      arrival: (time, reason, vitals, urgency, all) => t('shared.text.arrival', { time, reason, vitals, urgency: t(`urgency.${urgency}` as TextKey), allergies: all }),
      medicine: (time, what, batches) => t('shared.text.medicine', { time, what, batches }),
    },
    (iso) => formatTime(new Date(iso)),
    (a) => [a.systolic ? `TA ${a.systolic}/${a.diastolic ?? ''}` : '', a.pulse ? t('entry.pulse', { n: a.pulse }) : ''].filter(Boolean).join(' · '),
    (m) => `${medicineName(m.medicine, language)} × ${m.quantity}`,
  )
  const states = new Map(items.map((i) => [i.key, stateOf(i.text, entries)] as const))
  const toShare = items.filter((i) => chosen.has(i.key) && states.get(i.key) === 'local')
  const count = toShare.length + (summary.trim() ? 1 : 0)

  const refresh = () => client.invalidateQueries({ queryKey: ['shared', id] })
  const share = useMutation({
    mutationFn: async () => {
      for (const item of toShare) await shareInFile(id, { type: 'care_event', text: item.text })
      if (summary.trim()) {
        const list = allergies.split(',').map((s) => s.trim()).filter(Boolean)
        await shareInFile(id, { type: 'summary', text: summary.trim(), allergies: list.length ? list : undefined })
      }
    },
    onSuccess: () => {
      setChosen(new Set())
      setSummary('')
      setAllergies('')
      refresh()
    },
  })
  const give = useMutation({ mutationFn: (h: string) => grantAccess(id, h), onSuccess: refresh })
  const solve = useMutation({
    mutationFn: () => settleSummary(id, settle.trim(), (file.data?.allergies ?? []).filter((a) => !a.disputed).map((a) => a.name)),
    onSuccess: () => {
      setSettle('')
      refresh()
    },
  })
  const failure = share.error ?? give.error ?? solve.error

  if (!patient.data) return null
  const p = patient.data
  const age = ageOf(p)
  const shown = readable(entries)
  const hospitalsIn = new Set(entries.map((e) => e.hospital))
  const others = (hospitals.data ?? []).filter((h) => !(file.data?.access ?? []).includes(h.letter))
  const away = (hospitals.data ?? []).length > 0 && (hospitals.data ?? []).every((h) => !h.reachable)
  const since = hospitals.data?.find((h) => h.unreachable_since)?.unreachable_since
  const word = (s: ItemState) => t(`shared.state.${s}` as TextKey)
  const who = (e: SharedEntry) => (e.hospital === 'A' && e.author.startsWith('staff-') ? staffName(e.author, language) : e.author)

  return (
    <div className={page.screen}>
      <PatientStrip
        number="01"
        title={t('patient.selected')}
        allergies={care.data?.allergies}
        fields={[
          { label: t('strip.name'), value: p.name_fr || p.name_ar || '—', kind: 'name' },
          { label: t('strip.age'), value: age === null ? '—' : t('patient.age', { n: age }) },
          { label: t('strip.sex'), value: t(`sex.short.${p.sex}` as TextKey) },
          { label: t('strip.group'), value: <bdi>{bloodGroup(id)}</bdi> },
          { label: t('strip.nin'), value: p.nin ? formatNin(p.nin) : '—', kind: 'data' },
        ]}
      />

      <div className={page.body}>
        <section className={page.entries} aria-labelledby="file">
          <SectionLabel number="02" id="file" title={t('shared.file')} count={file.data ? t('shared.count', { n: shown.length, hospitals: hospitalsIn.size }) : undefined} />
          {notHere && <p className={styles.notice}>{t('shared.notHere')}</p>}
          {noFile && <p className={page.sub}>{t('shared.noFile')}</p>}

          {file.data?.disputed && (
            <div className={styles.dispute}>
              <p className={page.title}>
                <StateGlyph glyph="failed" /> {t('shared.disputed')}
              </p>
              <ul className={styles.allergies}>
                {file.data.allergies.map((a) => (
                  <li key={`${a.entry_id}-${a.name}`}>
                    <span className={page.title}>{a.name}</span>
                    <span className={page.sub}>{t('shared.fromHospital', { h: a.hospital })}{a.disputed ? ` · ${t('shared.state.to_check')}` : ''}</span>
                  </li>
                ))}
              </ul>
              <Field id="settle-text" label={t('shared.settleText')} value={settle} onChange={(e) => setSettle(e.target.value)} />
              <Button disabled={!settle.trim() || solve.isPending} onClick={() => solve.mutate()}>
                {t('shared.settle')}
              </Button>
            </div>
          )}

          <ol className={page.list}>
            {shown.map((e) => (
              <li key={e.entry_id} className={page.entry}>
                <div className={page.when}>
                  <p className="overline">{t(`shared.type.${e.type}` as TextKey)}</p>
                  <p className="data">{formatTime(at(e.created_at))}</p>
                </div>
                <div className={page.what}>
                  <p className={page.title}>{e.readable ? e.text || '—' : t('shared.locked')}</p>
                  <p className={page.sub}>{t('shared.by', { who: who(e), h: e.hospital, time: formatTime(at(e.created_at)) })}</p>
                  {e.reason && <p className={page.sub}>{t('shared.reason', { reason: e.reason })}</p>}
                </div>
                <div className={styles.answer}>
                  <p className={page.version}>
                    v{e.version}
                    {e.state === 'replaced' ? ` · ${t('shared.history')}` : ''}
                  </p>
                  <p className={styles.label}>
                    <StateGlyph glyph={STATE_GLYPH[e.label]} />
                    <span>{word(e.label)}</span>
                  </p>
                </div>
              </li>
            ))}
          </ol>
          <Link className={page.back} to={`/patients/${id}`}>
            {t('shared.back')}
          </Link>
        </section>

        <aside className={page.requests} aria-labelledby="share">
          <SectionLabel number="03" id="share" title={t('shared.share')} />
          <ul className={styles.items}>
            {items.map((i) => {
              const state = states.get(i.key) ?? 'local'
              return (
                <li key={i.key}>
                  <label className={styles.item}>
                    <input
                      type="checkbox"
                      disabled={state !== 'local' || notHere}
                      checked={chosen.has(i.key)}
                      onChange={(e) => {
                        const next = new Set(chosen)
                        if (e.target.checked) next.add(i.key)
                        else next.delete(i.key)
                        setChosen(next)
                      }}
                    />
                    <span className={styles.itemText}>
                      <span className={page.title}>{t(`shared.item.${i.kind}` as TextKey, { time: formatTime(new Date(i.at)) })}</span>
                      <span className={page.sub}>{t(`shared.item.${i.kind}.sub` as TextKey)}</span>
                    </span>
                    <span className={styles.label}>
                      <StateGlyph glyph={STATE_GLYPH[state]} />
                      <span>{word(state)}</span>
                    </span>
                  </label>
                </li>
              )
            })}
          </ul>
          <Field id="share-summary" label={t('shared.summary')} value={summary} disabled={notHere} onChange={(e) => setSummary(e.target.value)} />
          {summary.trim() && <Field id="share-allergies" label={t('shared.summaryAllergies')} value={allergies} onChange={(e) => setAllergies(e.target.value)} />}
          <Button disabled={count === 0 || share.isPending || notHere} onClick={() => share.mutate()}>
            {t('shared.shareN', { n: count })}
          </Button>
          <p className={page.sub}>{away ? t('shared.away', { time: since ? formatTime(new Date(since)) : '—' }) : t('shared.present')}</p>

          <div className={styles.access}>
            <SectionLabel number="04" title={t('shared.access')} count={(file.data?.access ?? []).join(', ') || '—'} />
            {others.length > 0 && (
              <div className={styles.accessRow}>
                <SelectField
                  id="share-access"
                  label={t('shared.giveTo')}
                  value={access || others[0].letter}
                  onChange={(e) => setAccess(e.target.value)}
                  options={others.map((h) => ({ value: h.letter, label: h.name[language] }))}
                />
                <Button kind="secondary" disabled={give.isPending || notHere || !file.data} onClick={() => give.mutate(access || others[0].letter)}>
                  {t('shared.give')}
                </Button>
              </div>
            )}
            <p className={page.sub}>{t('shared.accessNote')}</p>
          </div>

          {failure && (
            <p className={styles.notice} role="alert">
              {t(actionError(failure))}
            </p>
          )}
        </aside>
      </div>
    </div>
  )
}
