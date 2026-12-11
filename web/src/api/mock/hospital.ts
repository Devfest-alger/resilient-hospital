import type {
  BirthIn,
  CareEntry,
  Child,
  Department,
  Given,
  ImageRef,
  LabValue,
  Patient,
  PatientIn,
  ReadinessItem,
  Reply,
  Request,
  RequestIn,
  Slot,
  Specimen,
  Step,
  Stay,
} from '../types'
import { READINESS, STEPS } from '../types'
import { ago, seed } from './store'

// The hospital routes for VITE_MOCK=all. Checks only what a screen must show; the node checks the rest.

type Body = Record<string, unknown>
type Signed = { id: string; department: Department }
type Handler = (match: string[], body: Body, query: URLSearchParams, who: Signed) => Reply<unknown>

const db = seed()
const drafts: Record<string, { values: LabValue[]; entered_by: string; entered_at: string }> = {}
const reports: Record<string, { conclusion: string; written_by: string; written_at: string; image?: ImageRef }> = {}
let serial = 100

const ok = (data: unknown): Reply<unknown> => ({ data, error: null })
const fail = (code: string, message: string, data: unknown = null): Reply<unknown> => ({
  data,
  error: { code, message },
})
const newId = (prefix: string) => `${prefix}01MOCK${++serial}`
const now = () => ago(0)

const patient = (id: string) => db.patients.find((p) => p.id === id)
const request = (id: string) => db.requests.find((r) => r.id === id)
const open = (r: Request) => ['requested', 'accepted', 'in_progress'].includes(r.state)

// P01JX4B and P01JX4C are the same woman, registered twice.
function detail(p: Patient) {
  const twin = p.possible_duplicate ? db.patients.filter((o) => o.id === 'P01JX4C' && o.id !== p.id) : []
  return { ...p, linked: [], possible_duplicates: twin }
}

function careView(id: string) {
  return (db.care[id] ??= { patient: id, allergies: { status: 'unknown' }, entries: [], children: [] })
}

// Move a request to a later step, as the node does: steps only go forward.
function toStep(r: Request, step: Step, who: Signed): Reply<unknown> {
  if (!['accepted', 'in_progress'].includes(r.state)) return fail('invalid', `invalid: not possible from ${r.state}`)
  const steps: readonly string[] = STEPS[r.kind]
  if (steps.indexOf(step) <= steps.indexOf(r.step)) return fail('invalid', `invalid: ${step} is not ahead`)
  Object.assign(r, { state: 'in_progress', step, worker_by: who.id, worker_at: now() })
  if (step === steps[steps.length - 1]) r.state = 'done'
  return ok(r)
}

function addCare(id: string, body: Body, who: Signed): Reply<unknown> {
  const view = careView(id)
  const entry = { department: who.department as CareEntry['department'], at: now(), by: who.id }
  if (body.kind === 'arrival') {
    const arrival = { ...body } as unknown as CareEntry['arrival'] & { kind?: string }
    delete arrival.kind
    const made: CareEntry = { ...entry, type: 'care.vitals', arrival }
    view.entries.push(made)
    view.allergies = { ...arrival.allergies, by: who.id, at: now() }
    return ok(made)
  }
  if (body.kind === 'medicine') {
    const given: Given = { medicine: String(body.medicine), quantity: Number(body.quantity), batches: [] }
    view.entries.push({ ...entry, type: 'care.medicine_given', medicine: given })
    return ok(given)
  }
  if (body.kind === 'birth') {
    const children: Child[] = (body.children as BirthIn[]).map((c) => {
      const child: Patient = {
        id: newId('P'),
        sex: c.sex,
        identity_confirmed: false,
        registered_at: now(),
        registered_by: who.id,
        registered_in: 'maternity',
        possible_duplicate: false,
      }
      db.patients.push(child)
      careView(child.id).mother = id
      return { ...c, patient: child.id }
    })
    view.children.push(...children)
    view.entries.push({ ...entry, type: 'care.birth', birth: children })
    return ok(children.map((c) => c.patient))
  }
  return fail('invalid', 'invalid: kind is arrival, medicine or birth')
}

function discharge(stay: Stay, body: Body, who: Signed): Reply<unknown> {
  const decisions = (body.decisions ?? {}) as Record<string, string>
  const pending = db.requests.filter((r) => r.patient === stay.patient && open(r) && !decisions[r.id])
  if (pending.length) return fail('decide', 'Decide for each open request.', pending)
  for (const r of db.requests) if (decisions[r.id] === 'cancel') r.state = 'cancelled'
  for (const b of db.beds) if (b.patient === stay.patient) Object.assign(b, { state: 'to_clean', patient: '', stay: '' })
  return ok(Object.assign(stay, { open: false, closed_at: now(), closed_by: who.id }))
}

function requestAction(r: Request, action: string, body: Body, who: Signed): Reply<unknown> {
  const stamp = { worker_by: who.id, worker_at: now() }
  switch (action) {
    case 'accept':
      if (r.state !== 'requested') return fail('invalid', `invalid: not possible from ${r.state}`)
      return ok(Object.assign(r, { state: 'accepted' }, stamp))
    case 'decline':
      if (!body.reason) return fail('invalid', 'invalid: a reason is needed')
      return ok(Object.assign(r, { state: 'declined', decline_reason: String(body.reason) }, stamp))
    case 'done':
      return ok(Object.assign(r, { state: 'done' }, stamp))
    case 'step':
      return toStep(r, body.step as Step, who)
    case 'cancel':
      if (r.cancel_asked || !open(r)) return fail('invalid', 'invalid: cannot cancel now')
      return ok(Object.assign(r, { cancel_asked: true }, r.state === 'in_progress' ? {} : { state: 'cancelled' }))
    case 'specimen':
      r.specimen = body as unknown as Specimen
      if (r.state === 'requested') return ok(Object.assign(r, { state: 'in_progress', step: 'collected' }, stamp))
      return toStep(r, 'collected', who)
    case 'result':
      drafts[r.id] = { values: body.values as LabValue[], entered_by: who.id, entered_at: now() }
      return toStep(r, 'entered', who)
    case 'release': {
      const draft = drafts[r.id]
      if (!draft) return fail('invalid', 'invalid: no result was entered')
      if (body.one_person && !body.reason) return fail('invalid', 'invalid: a reason is needed')
      r.result = {
        ...draft,
        verified_by: who.id,
        verified_at: now(),
        verified_by_one_person: Boolean(body.one_person),
        one_person_reason: String(body.reason ?? ''),
      }
      return toStep(r, 'released', who)
    }
    case 'dispense':
      r.dispensed = Math.min(r.quantity ?? 0, 3)
      return toStep(r, 'dispensed', who)
    case 'schedule':
      r.slot = body as unknown as Slot
      if (r.state === 'requested') return ok(Object.assign(r, { state: 'in_progress', step: 'scheduled' }, stamp))
      return toStep(r, 'scheduled', who)
    case 'readiness':
    case 'start': {
      const checked = (body.checked ?? null) as ReadinessItem[] | null
      const missing = READINESS.filter((item) => !checked?.includes(item))
      if (action === 'start' && missing.length && !body.reason) {
        return fail('invalid', 'invalid: say why it starts with items missing')
      }
      r.readiness = { checked, missing }
      if (action === 'start') r.start_reason = String(body.reason ?? '')
      return toStep(r, action === 'start' ? 'started' : 'ready', who)
    }
    case 'report':
      reports[r.id] = { ...reports[r.id], conclusion: String(body.conclusion), written_by: who.id, written_at: now() }
      return ok(reports[r.id])
    default: {
      const report = reports[r.id]
      if (!report) return fail('invalid', 'invalid: no report was written')
      r.report = { ...report, released_by: who.id, released_at: now() }
      return toStep(r, 'released', who)
    }
  }
}

function createRequest(input: RequestIn, who: Signed): Reply<unknown> {
  const p = patient(input.patient)
  if (!p) return fail('not_found', 'Not found.')
  if (!input.reason) return fail('invalid', 'invalid: a reason is needed')
  const target: Record<string, Department> = {
    lab: 'laboratory',
    medicine: 'pharmacy',
    imaging: 'radiology',
    surgery: 'surgery',
  }
  const made: Request = {
    ...input,
    id: newId('R'),
    patient: p.id,
    patient_name: p.name_fr ?? p.name_ar ?? '',
    identity_confirmed: p.identity_confirmed,
    created_at: now(),
    created_by: who.id,
    state: 'requested',
    step: '',
    cancel_asked: false,
    worker_by: '',
    worker_at: '',
    decline_reason: '',
    received: true,
    call_them: false,
    from: input.from ?? who.department,
    to: input.to ?? target[input.kind],
    ...(input.kind === 'medicine' ? { allergies: careView(p.id).allergies } : {}),
  }
  db.requests.push(made)
  return ok(made)
}

function listRequests(query: URLSearchParams, who: Signed): Reply<unknown> {
  const department = (query.get('department') ?? who.department) as Department
  const urgentFirst = (a: Request, b: Request) =>
    Number(b.priority === 'urgent') - Number(a.priority === 'urgent') || a.created_at.localeCompare(b.created_at)
  switch (query.get('box')) {
    case 'in':
      return ok(db.requests.filter((r) => r.to === department && open(r)).sort(urgentFirst))
    case 'out':
      return ok(db.requests.filter((r) => r.from === department).sort((a, b) => b.created_at.localeCompare(a.created_at)))
    default:
      return fail('invalid', 'invalid: box is in or out')
  }
}

function registerPatient(input: PatientIn, who: Signed): Reply<unknown> {
  const { provisional, approx_age, ...identity } = input
  const same = identity.nin && db.patients.find((p) => p.nin === identity.nin)
  if (same) return fail('exists', 'A patient with this NIN exists.', same)
  const made: Patient = {
    ...identity,
    id: newId('P'),
    approx_birth_year: approx_age === undefined ? undefined : new Date().getFullYear() - approx_age,
    identity_confirmed: !provisional,
    registered_at: now(),
    registered_by: who.id,
    registered_in: who.department,
    possible_duplicate: false,
  }
  db.patients.push(made)
  return ok(made)
}

function openStay(body: Body, who: Signed): Reply<unknown> {
  const p = patient(String(body.patient))
  if (!p) return fail('not_found', 'Not found.')
  if (db.stays.some((s) => s.patient === p.id && s.open)) return fail('invalid', 'invalid: already has an open stay')
  const stay: Stay = {
    id: newId('S'),
    patient: p.id,
    patient_name: p.name_fr ?? p.name_ar ?? '',
    reason: String(body.reason),
    opened_in: who.department,
    responsible: body.department as Department,
    opened_at: now(),
    opened_by: who.id,
    open: true,
    closed_at: '',
    closed_by: '',
  }
  db.stays.push(stay)
  return ok(stay)
}

function bedAction(id: string, action: string, body: Body): Reply<unknown> {
  const bed = db.beds.find((b) => b.id === id)
  if (!bed) return fail('not_found', 'Not found.')
  if (action === 'assign') {
    const stay = db.stays.find((s) => s.id === body.stay)
    if (bed.state !== 'free' || !stay?.open) return fail('invalid', 'invalid: the bed is not free or the stay is closed')
    return ok(Object.assign(bed, { state: 'used', patient: stay.patient, stay: stay.id, at: now() }))
  }
  if (bed.state === 'used' && body.state !== 'to_clean') return fail('invalid', 'invalid: a used bed can only go to cleaning')
  return ok(Object.assign(bed, { state: body.state, patient: '', stay: '', at: now() }))
}

function correctStock(body: Body): Reply<unknown> {
  const lines = (db.stock[String(body.location)] ??= [])
  let line = lines.find((l) => l.medicine === body.medicine && l.batch === body.batch)
  if (!line) {
    line = { medicine: String(body.medicine), batch: String(body.batch), expiry: String(body.expiry), quantity: 0, expired: false }
    lines.push(line)
  }
  if (line.quantity + Number(body.delta) < 0) return fail('invalid', 'invalid: the stock would go below zero')
  line.quantity += Number(body.delta)
  return ok(line)
}

function moveStock(body: Body): Reply<unknown> {
  const quantity = Number(body.quantity)
  const from = db.stock.pharmacy.find((l) => l.medicine === body.medicine && !l.expired && l.quantity >= quantity)
  if (!from) return fail('invalid', 'invalid: not enough usable in the pharmacy')
  from.quantity -= quantity
  const moved = { ...from, quantity }
  ;(db.stock[String(body.to)] ??= []).push(moved)
  return ok([moved])
}

function saveAccount(body: Body): Reply<unknown> {
  const found = db.staff.find((a) => a.id === body.id)
  if (found?.disabled && !body.enable) return fail('conflict', 'staff: the account is disabled')
  const account = { id: String(body.id), name: String(body.name), roles: body.roles as never, disabled: false }
  if (found) Object.assign(found, account)
  else db.staff.push(account)
  return ok('ok')
}

const notFound = fail('not_found', 'Not found.')
const DEPARTMENTS = ['admission', 'maternity', 'laboratory', 'pharmacy', 'radiology', 'surgery'] as const
const ACTIONS = 'accept|decline|done|step|cancel|specimen|result|release|dispense|schedule|readiness|start|report|report/release'

const routes: [string, RegExp, Handler][] = [
  ['GET', /^\/api\/patients$/, (_, __, q) => {
    const text = (q.get('q') ?? '').trim().toLowerCase()
    if (text.length < 2) return fail('invalid', 'invalid: type at least 2 letters')
    const fields = (p: Patient) => [p.name_fr, p.name_ar, p.nin, p.hospital_number, p.birth_date]
    return ok(db.patients.filter((p) => fields(p).some((v) => v?.toLowerCase().includes(text))).slice(0, 50))
  }],
  ['GET', /^\/api\/patients\/([^/]+)$/, ([id]) => (patient(id) ? ok(detail(patient(id)!)) : notFound)],
  ['POST', /^\/api\/patients$/, (_, body, __, who) => registerPatient(body as unknown as PatientIn, who)],
  ['POST', /^\/api\/patients\/([^/]+)\/confirm$/, ([id], body) => {
    const p = patient(id)
    if (!p) return notFound
    if (p.identity_confirmed) return fail('invalid', 'invalid: already confirmed')
    return ok(Object.assign(p, body, { identity_confirmed: true, possible_duplicate: false }))
  }],
  ['POST', /^\/api\/patients\/([^/]+)\/(link|unlink)$/, ([id]) => {
    const p = patient(id)
    if (!p) return notFound
    p.possible_duplicate = false
    return ok(detail(p))
  }],
  ['GET', /^\/api\/patients\/([^/]+)\/care$/, ([id]) => (patient(id) ? ok(careView(id)) : notFound)],
  ['POST', /^\/api\/patients\/([^/]+)\/care$/, ([id], body, _, who) => (patient(id) ? addCare(id, body, who) : notFound)],

  ['GET', /^\/api\/requests$/, (_, __, q, who) => listRequests(q, who)],
  ['GET', /^\/api\/requests\/([^/]+)$/, ([id]) => (request(id) ? ok(request(id)) : notFound)],
  ['POST', /^\/api\/requests$/, (_, body, __, who) => createRequest(body as unknown as RequestIn, who)],
  ['POST', new RegExp(`^/api/requests/([^/]+)/(${ACTIONS})$`), ([id, action], body, _, who) => {
    const r = request(id)
    return r ? requestAction(r, action, body, who) : notFound
  }],
  ['PUT', /^\/api\/requests\/([^/]+)\/report\/image$/, ([id]) => {
    const image: ImageRef = { sha256: '0'.repeat(64), type: 'image/png', size: 182_340, parts: 1 }
    reports[id] = { ...(reports[id] ?? { conclusion: '', written_by: '', written_at: now() }), image }
    return ok(image)
  }],
  ['GET', /^\/api\/requests\/([^/]+)\/result$/, ([id]) => ok({ released: request(id)?.result ?? null, draft: drafts[id] })],
  ['GET', /^\/api\/requests\/([^/]+)\/report$/, ([id]) => ok({ released: request(id)?.report ?? null, draft: reports[id] })],

  ['GET', /^\/api\/beds$/, () => ok({
    beds: db.beds,
    departments: DEPARTMENTS.map((name) => ({
      name,
      here: name === 'maternity',
      last_heard: name === 'pharmacy' ? ago(4) : now(),
    })),
  })],
  ['POST', /^\/api\/beds$/, (_, body) => {
    const department = body.department as Department
    const label = String(body.label)
    const bed = { id: `${department}-${label}`, department, label, state: 'free' as const, patient: '', stay: '', at: now() }
    if (db.beds.some((b) => b.id === bed.id)) return fail('invalid', 'invalid: this bed exists')
    db.beds.push(bed)
    return ok(bed)
  }],
  ['POST', /^\/api\/beds\/([^/]+)\/(assign|state)$/, ([id, action], body) => bedAction(id, action, body)],

  ['GET', /^\/api\/rooms$/, (_, __, q) => ok(db.rooms.filter((r) => r.department === q.get('department')))],
  ['POST', /^\/api\/rooms$/, (_, body) => {
    const room = { department: body.department as Department, label: String(body.label), state: 'free' as const }
    db.rooms.push(room)
    return ok(room)
  }],
  ['POST', /^\/api\/rooms\/([^/]+)\/clean$/, ([label]) => {
    const room = db.rooms.find((r) => r.label === label)
    return room ? ok(Object.assign(room, { state: 'free', request: undefined })) : notFound
  }],

  ['GET', /^\/api\/stays$/, (_, __, q) => ok(db.stays.filter((s) => s.open && s.responsible === q.get('department')))],
  ['POST', /^\/api\/stays$/, (_, body, __, who) => openStay(body, who)],
  ['POST', /^\/api\/stays\/([^/]+)\/discharge$/, ([id], body, _, who) => {
    const stay = db.stays.find((s) => s.id === id)
    if (!stay) return notFound
    return stay.open ? discharge(stay, body, who) : fail('invalid', 'invalid: the stay is closed')
  }],

  ['GET', /^\/api\/stock$/, (_, __, q) => {
    const location = q.get('location') as Department
    const lines = db.stock[location]
    if (!lines) return fail('invalid', 'invalid: unknown place')
    const sorted = [...lines].sort((a, b) => a.expiry.localeCompare(b.expiry))
    return ok({ location, lines: sorted, used: [{ medicine: 'oxytocin-5iu', used: 12 }] })
  }],
  ['POST', /^\/api\/stock\/corrections$/, (_, body) => correctStock(body)],
  ['POST', /^\/api\/stock\/moves$/, (_, body) => moveStock(body)],

  ['GET', /^\/api\/staff$/, () => ok(db.staff)],
  ['POST', /^\/api\/staff$/, (_, body) => saveAccount(body)],
  ['POST', /^\/api\/staff\/([^/]+)\/disable$/, ([id]) => {
    const found = db.staff.find((a) => a.id === id)
    if (!found) return fail('not_found', 'staff: no such account')
    found.disabled = true
    return ok('ok')
  }],
]

export function hospitalReply(method: string, url: string, body: unknown, who: Signed): Reply<unknown> {
  const [path, search = ''] = url.split('?')
  for (const [verb, pattern, handle] of routes) {
    const match = verb === method ? pattern.exec(path) : null
    if (match) {
      return handle(match.slice(1).map(decodeURIComponent), (body ?? {}) as Body, new URLSearchParams(search), who)
    }
  }
  return fail('not_found', `no mock for ${method} ${path}`)
}
