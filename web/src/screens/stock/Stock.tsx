import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { medicineName, medicineQuantity } from '../../api/directory'
import { correctStock, getStock, moveStock } from '../../api/places'
import { BackToList } from '../../components/BackToList/BackToList'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { SelectField } from '../../components/Field/SelectField'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { StateGlyph } from '../../components/StateGlyph/StateGlyph'
import { Cell, WorkList, type Column } from '../../components/WorkList/WorkList'
import { useLanguage } from '../../i18n/i18n'
import { actionError } from '../inbox/actionError'
import { expiryMonth } from '../inbox/pharmacy'
import { formatDate } from '../patients/patients'
import { usePane } from '../work-list/pane'
import list from '../work-list/WorkListScreen.module.css'
import beds from '../beds/Beds.module.css'
import { counts, stockRows, type StockRow } from './stock'

// S11 (Figma 168:3122): the pharmacy's stock, batch by batch. GET
// /api/stock?location=pharmacy; a delivery in and a correction are POST
// /api/stock/corrections with a reason; refilling a cupboard is POST
// /api/stock/moves. The stock never goes below zero; an expired batch stays
// on the list but is never given nor moved (the node refuses it).

type Mode = 'none' | 'in' | 'fix' | 'move'

export function Stock() {
  const { t, language } = useLanguage()
  const client = useQueryClient()
  const { params, pane, select, open, back } = usePane()
  const stock = useQuery({ queryKey: ['stock', 'pharmacy'], queryFn: () => getStock('pharmacy'), refetchInterval: 5000 })
  const [mode, setMode] = useState<Mode>('none')
  const [form, setForm] = useState({ medicine: '', batch: '', expiry: '', quantity: '', delta: '', reason: '', to: 'maternity' })
  const [tried, setTried] = useState(false)

  const rows = stockRows(stock.data?.lines ?? [])
  const n = counts(stock.data?.lines ?? [])
  const selected = rows.find((r) => r.batch === params.get('r')) ?? rows[0] ?? null
  const medicines = [...new Set(rows.map((r) => r.medicine))]

  const set = (k: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [k]: e.target.value })
  const choose = (m: Mode) => {
    setMode(mode === m ? 'none' : m)
    setTried(false)
    setForm({ medicine: selected?.medicine ?? medicines[0] ?? '', batch: '', expiry: '', quantity: '', delta: '', reason: '', to: 'maternity' })
  }

  const done = () => {
    client.invalidateQueries({ queryKey: ['stock'] })
    setMode('none')
    setTried(false)
  }
  const save = useMutation({
    mutationFn: async () => {
      if (mode === 'in') {
        return correctStock({ location: 'pharmacy', medicine: form.medicine, batch: form.batch.trim(), expiry: form.expiry, delta: Number(form.quantity), reason: form.reason.trim() })
      }
      if (mode === 'fix' && selected) {
        return correctStock({ location: 'pharmacy', medicine: selected.medicine, batch: selected.batch, expiry: selected.expiry, delta: Number(form.delta), reason: form.reason.trim() })
      }
      if (mode === 'move' && selected) return moveStock({ to: form.to as 'maternity' | 'surgery', medicine: selected.medicine, quantity: Number(form.quantity) })
    },
    onSuccess: done,
  })

  const whole = (v: string) => /^\d+$/.test(v.trim()) && Number(v) > 0
  const errors = {
    batch: mode === 'in' && !form.batch.trim() ? t('stock.required') : undefined,
    expiry: mode === 'in' && !form.expiry ? t('stock.required') : undefined,
    quantity: (mode === 'in' || mode === 'move') && !whole(form.quantity) ? t('stock.wholeNumber') : undefined,
    delta: mode === 'fix' && !/^-?\d+$/.test(form.delta.trim()) ? t('stock.signedNumber') : mode === 'fix' && Number(form.delta) === 0 ? t('stock.signedNumber') : undefined,
    reason: (mode === 'in' || mode === 'fix') && !form.reason.trim() ? t('stock.reasonRequired') : undefined,
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setTried(true)
    if (!Object.values(errors).some(Boolean)) save.mutate()
  }

  const note = (r: StockRow) =>
    r.note.kind === 'first' ? t('stock.first') : r.note.kind === 'after' ? t('stock.after', { batch: r.note.batch }) : r.note.kind === 'expired' ? t('stock.expiredNote', { date: formatDate(r.expiry).slice(0, 5) }) : t('stock.only')

  const columns: Column<StockRow>[] = [
    {
      key: 'state',
      title: t('beds.col.state'),
      width: '180px',
      cell: (r) => (
        <p className={beds.state}>
          <StateGlyph glyph={r.expired ? 'declined' : 'admitted'} />
          <span>{t(r.expired ? 'stock.expired' : 'stock.available')}</span>
        </p>
      ),
    },
    { key: 'batch', title: t('stock.col.batch'), width: '84px', cell: (r) => <Cell main={r.batch} data /> },
    { key: 'medicine', title: t('stock.col.medicine'), width: '236px', cell: (r) => <Cell main={medicineName(r.medicine, language)} sub={r.medicine} weight="strong" /> },
    { key: 'expiry', title: t('stock.col.expiry'), width: 'minmax(0, 1fr)', cell: (r) => <Cell main={expiryMonth(r.expiry)} sub={note(r)} data /> },
    { key: 'quantity', title: t('stock.col.quantity'), width: '90px', cell: (r) => <Cell main={String(r.quantity)} weight="strong" data /> },
  ]

  return (
    <div className={list.screen} data-pane={pane}>
      {selected && pane === 'detail' && <BackToList onBack={back} />}
      <div className={beds.body}>
        <section className={`${list.list} ${list.listPane}`} aria-labelledby="stock">
          <SectionLabel number="01" id="stock" title={t('stock.title')} count={t('stock.counts', { batches: n.batches, expired: n.expired })} />
          <WorkList label={t('stock.title')} rows={rows} columns={columns} rowKey={(r) => r.batch} selected={selected?.batch ?? null} onSelect={select} onOpen={open} empty={stock.isPending ? '' : t('stock.empty')} />
        </section>

        <div className={list.detailPane}>
          <aside className={beds.detail} aria-labelledby="batch">
            {selected && (
              <>
                <SectionLabel number="02" title={t('stock.selected')} id="batch" />
                <h2 className={beds.head}>{t('stock.batch', { batch: selected.batch })}</h2>
                <p className={beds.body15}>
                  {t('stock.text', {
                    quantity: medicineQuantity(selected.medicine, selected.quantity, language),
                    medicine: medicineName(selected.medicine, language),
                    id: selected.medicine,
                    date: formatDate(selected.expiry),
                  })}
                </p>
                <div className={beds.actions}>
                  <Button onClick={() => choose('in')}>{t('stock.in')}</Button>
                  <Button kind="secondary" onClick={() => choose('fix')}>
                    {t('stock.fix')}
                  </Button>
                  <Button kind="secondary" disabled={selected.expired} onClick={() => choose('move')}>
                    {t('stock.move')}
                  </Button>
                </div>
                {selected.expired && <p className={beds.sub}>{t('stock.expiredNoMove')}</p>}

                {mode !== 'none' && (
                  <form className={beds.form} onSubmit={submit} noValidate>
                    {mode === 'in' && (
                      <>
                        <SelectField id="in-medicine" label={t('stock.col.medicine')} value={form.medicine} onChange={set('medicine')} options={medicines.map((m) => ({ value: m, label: medicineName(m, language) }))} />
                        <div className={beds.row}>
                          <Field id="in-batch" label={t('stock.col.batch')} value={form.batch} onChange={set('batch')} error={tried ? errors.batch : undefined} />
                          <Field id="in-expiry" type="date" label={t('stock.col.expiry')} value={form.expiry} onChange={set('expiry')} error={tried ? errors.expiry : undefined} />
                        </div>
                        <Field id="in-quantity" inputMode="numeric" label={t('stock.col.quantity')} value={form.quantity} onChange={set('quantity')} error={tried ? errors.quantity : undefined} />
                      </>
                    )}
                    {mode === 'fix' && <Field id="fix-delta" inputMode="numeric" label={t('stock.delta')} placeholder="-2" value={form.delta} onChange={set('delta')} error={tried ? errors.delta : undefined} />}
                    {mode === 'move' && (
                      <div className={beds.row}>
                        <SelectField
                          id="move-to"
                          label={t('stock.to')}
                          value={form.to}
                          onChange={set('to')}
                          options={(['maternity', 'surgery'] as const).map((d) => ({ value: d, label: t(`department.${d}`) }))}
                        />
                        <Field id="move-quantity" inputMode="numeric" label={t('stock.col.quantity')} value={form.quantity} onChange={set('quantity')} error={tried ? errors.quantity : undefined} />
                      </div>
                    )}
                    {mode !== 'move' && <Field id="stock-reason" label={t('stock.reason')} value={form.reason} onChange={set('reason')} error={tried ? errors.reason : undefined} />}
                    {save.isError && (
                      <p className={beds.error} role="alert">
                        {t(actionError(save.error))}
                      </p>
                    )}
                    <div className={beds.actions}>
                      <Button type="submit" disabled={save.isPending}>
                        {t('stock.save')}
                      </Button>
                      <Button type="button" kind="ghost" onClick={() => setMode('none')}>
                        {t('arrival.cancel')}
                      </Button>
                    </div>
                  </form>
                )}
              </>
            )}

            <SectionLabel number="03" title={t('stock.used')} />
            <div className={beds.outList}>
              {(stock.data?.used ?? []).map((u) => (
                <p key={u.medicine} className={beds.out}>
                  <span>{medicineName(u.medicine, language)}</span>
                  <span className="data">{u.used}</span>
                </p>
              ))}
            </div>
            <p className={beds.sub}>{t('stock.note')}</p>
          </aside>
        </div>
      </div>
    </div>
  )
}
