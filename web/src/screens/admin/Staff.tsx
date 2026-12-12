import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '../../api/client'
import { disableAccount, listStaff, saveAccount } from '../../api/staff'
import type { Account, Department, Role } from '../../api/types'
import { Button } from '../../components/Button/Button'
import { Field } from '../../components/Field/Field'
import { SelectField } from '../../components/Field/SelectField'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import { Cell, WorkList, type Column } from '../../components/WorkList/WorkList'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { actionError } from '../inbox/actionError'
import beds from '../beds/Beds.module.css'
import list from '../work-list/WorkListScreen.module.css'
import { initials, ROLES, DEPARTMENTS, STAFF_ID } from './staff'
import styles from './Admin.module.css'

// S10b (Figma 156:2723): the staff accounts, for the administrator at the
// gateway. GET /api/staff, POST /api/staff (create or change: an empty
// password keeps the old one; a disabled account needs enable), POST
// /api/staff/{id}/disable. The node checks every rule: an administrator has no
// other role, the last one cannot be disabled; 409 conflict asks to reload.

type Draft = { id: string; name: string; role: Role; department: Department; password: string }
const blank: Draft = { id: '', name: '', role: 'nurse', department: 'maternity', password: '' }

export function Staff() {
  const { t } = useLanguage()
  const client = useQueryClient()
  const staff = useQuery({ queryKey: ['staff'], queryFn: listStaff })
  const [selected, setSelected] = useState<string | null>(null)
  const [draft, setDraft] = useState<Draft>(blank)
  const [tried, setTried] = useState(false)

  const accounts = staff.data ?? []
  const editing = accounts.find((a) => a.id === selected) ?? null
  const disabledCount = accounts.filter((a) => a.disabled).length

  const pick = (id: string) => {
    const a = accounts.find((x) => x.id === id)
    setSelected(id)
    setTried(false)
    if (a) setDraft({ id: a.id, name: a.name, role: a.roles[0]?.role ?? 'nurse', department: a.roles[0]?.department ?? 'maternity', password: '' })
  }
  const fresh = () => {
    setSelected(null)
    setDraft(blank)
    setTried(false)
    save.reset()
  }

  const done = () => client.invalidateQueries({ queryKey: ['staff'] })
  const save = useMutation({
    mutationFn: (enable: boolean) =>
      saveAccount({ id: draft.id.trim(), name: draft.name.trim(), password: draft.password, roles: [{ role: draft.role, department: draft.department }], enable }),
    onSuccess: () => {
      done()
      if (!editing) setSelected(draft.id.trim())
      setDraft((d) => ({ ...d, password: '' }))
    },
  })
  const disable = useMutation({ mutationFn: (id: string) => disableAccount(id), onSuccess: done })

  const errors = {
    id: !editing && !STAFF_ID.test(draft.id.trim()) ? t('staff.idBad') : undefined,
    name: !draft.name.trim() ? t('staff.nameRequired') : undefined,
    password: (!editing && draft.password.length < 10) || (editing && draft.password !== '' && draft.password.length < 10) ? t('staff.passwordShort') : undefined,
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setTried(true)
    if (!Object.values(errors).some(Boolean)) save.mutate(Boolean(editing?.disabled))
  }

  const failure = save.error ?? disable.error
  const failureText =
    failure instanceof ApiError && failure.code === 'conflict'
      ? t('staff.conflict')
      : failure instanceof ApiError && failure.code === 'invalid'
        ? failure.message
        : failure
          ? t(actionError(failure))
          : ''

  const columns: Column<Account>[] = [
    { key: 'name', title: t('staff.col.name'), width: '210px', cell: (a) => <Cell main={a.name} sub={a.id} weight="strong" /> },
    { key: 'role', title: t('staff.col.role'), width: '190px', cell: (a) => <Cell main={a.roles.map((r) => t(`role.${r.role}` as TextKey)).join(', ')} weight="strong" /> },
    { key: 'dept', title: t('staff.col.department'), width: 'minmax(0, 1fr)', cell: (a) => <Cell main={a.roles.map((r) => t(`department.${r.department}` as TextKey)).join(', ')} /> },
    { key: 'state', title: t('staff.col.state'), width: '120px', cell: (a) => <Cell main={t(a.disabled ? 'staff.disabled' : 'staff.active')} weight="strong" /> },
  ]

  return (
    <div className={list.screen}>
      <div className={styles.body}>
        <section className={list.list} aria-labelledby="accounts">
          <div className={styles.head}>
            <SectionLabel number="01" id="accounts" title={t('staff.title')} count={disabledCount ? t('staff.counts', { n: accounts.length, off: disabledCount }) : String(accounts.length)} />
            <Button onClick={fresh}>{t('staff.new')}</Button>
          </div>
          <WorkList label={t('staff.title')} rows={accounts} columns={columns} rowKey={(a) => a.id} selected={selected} onSelect={pick} empty={staff.isPending ? '' : t('staff.empty')} />
        </section>

        <aside className={beds.detail} aria-labelledby="account">
          <SectionLabel number="02" id="account" title={editing ? t('staff.edit') : t('staff.new')} />
          <div className={styles.summary}>
            <p className={beds.strong}>
              {draft.id || 'staff-…'} · {draft.name ? initials(draft.name) : '…'}
            </p>
            <p className={beds.sub}>
              {t(`role.${draft.role}` as TextKey)} · {t(`department.${draft.department}` as TextKey)}
            </p>
            <p className={beds.sub}>{t('staff.oneRoleNote')}</p>
          </div>
          <form className={styles.form} onSubmit={submit} noValidate>
            <div className={beds.row}>
              <Field id="staff-id" label={t('staff.col.id')} value={draft.id} disabled={Boolean(editing)} placeholder="staff-040" onChange={(e) => setDraft({ ...draft, id: e.target.value })} error={tried ? errors.id : undefined} />
              <Field id="staff-name" label={t('staff.col.name')} value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} error={tried ? errors.name : undefined} />
            </div>
            <div className={beds.row}>
              <SelectField id="staff-role" label={t('staff.col.role')} value={draft.role} onChange={(e) => setDraft({ ...draft, role: e.target.value as Role })} options={ROLES.map((r) => ({ value: r, label: t(`role.${r}` as TextKey) }))} />
              <SelectField
                id="staff-department"
                label={t('staff.col.department')}
                value={draft.department}
                onChange={(e) => setDraft({ ...draft, department: e.target.value as Department })}
                options={DEPARTMENTS.map((d) => ({ value: d, label: t(`department.${d}` as TextKey) }))}
              />
            </div>
            <Field
              id="staff-password"
              type="password"
              autoComplete="new-password"
              label={editing ? t('staff.passwordKeep') : t('staff.password')}
              value={draft.password}
              onChange={(e) => setDraft({ ...draft, password: e.target.value })}
              error={tried ? errors.password : undefined}
            />
            {failureText && (
              <p className={beds.error} role="alert">
                {failureText}
              </p>
            )}
            <div className={beds.actions}>
              <Button type="submit" kind={editing ? 'primary' : 'secondary'} disabled={save.isPending}>
                {editing ? (editing.disabled ? t('staff.reactivate') : t('staff.save')) : t('staff.create')}
              </Button>
              {editing && !editing.disabled && (
                <Button type="button" kind="danger" disabled={disable.isPending} onClick={() => disable.mutate(editing.id)}>
                  {t('staff.disable')}
                </Button>
              )}
            </div>
          </form>
          <p className={beds.sub}>{t('staff.note')}</p>
        </aside>
      </div>
    </div>
  )
}
