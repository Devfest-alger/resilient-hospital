import type { BirthIn, Department, ImageRef, LabValue, PatientIn, ReadinessItem, Reply, RequestIn, Step, StockLine } from '../types'
import { READINESS, STEPS } from '../types'
import * as read from './read'
import { Invalid, type Here } from './read'
import { LIFE, ago, seed, source, ulid } from './seed'
import { sharedReply } from './shared'
import type { PatientRow, RequestRow, StayRow } from './tables'

// The hospital routes for VITE_MOCK=all. Every route reads and writes the
// rows of tables.ts, and answers through read.ts, as a node does from
// node.db. It checks what a screen must show; the node checks the rest.

type Body = Record<string, unknown>
type Signed = { id: string; department: Department }
type Handler = (match: string[], body: Body, query: URLSearchParams, who: Signed) => Reply<unknown>

export const db = seed()
let seq = Math.max(0, ...db.request_events.map((e) => e.seq))

const ok = (data: unknown): Reply<unknown> => ({ data, error: null })
const fail = (code: string, message: string, data: unknown = null): Reply<unknown> => ({ data, error: { code, message } })
const invalid = (message: string) => fail('invalid', `invalid: ${message}`)
const notFound = fail('not_found', 'Not found.')
const now = () => ago(0)
const here = (who: Signed): Here => ({ departments: [who.department], source: source(who.department), now: new Date() })

const OPEN = ['requested', 'accepted', 'in_progress']
const TARGET: Record<string, Department> = { lab: 'laboratory', medicine: 'pharmacy', imaging: 'radiology', surgery: 'surgery' }

// --- requests: an event, then the row it changes ---

function requestEvent(r: RequestRow, type: string, who: Signed, data: object = {}) {
  db.request_events.push({
    id: ulid(now()), request: r.id, type, department: who.department, life: LIFE, seq: ++seq,
    source: source(who.department), at: now(), by: who.id, data: JSON.stringify({ department: who.department, ...data }),
  })
}

function details(r: RequestRow): Record<string, unknown> {
  return JSON.parse(r.details) as Record<string, unknown>
}

function setDetails(r: RequestRow, extra: Record<string, unknown>) {
  r.details = JSON.stringify({ ...details(r), ...extra })
}

const answer = (r: RequestRow, who: Signed) => ok(read.request(db, here(who), r.id))

// Steps only go forward. The last step makes the request done.
function toStep(r: RequestRow, step: Step, who: Signed, data: object = {}): Reply<unknown> {
  if (!['accepted', 'in_progress'].includes(r.state)) return invalid(`not possible from ${r.state}`)
  const steps: readonly string[] = STEPS[r.kind as keyof typeof STEPS]
  if (steps.indexOf(step) <= steps.indexOf(r.step)) return invalid(`${step} is not ahead`)
  requestEvent(r, 'request.step', who, { step, ...data })
  Object.assign(r, { state: step === steps[steps.length - 1] ? 'done' : 'in_progress', step, worker_by: who.id, worker_at: now() })
  return answer(r, who)
}

// Takes up to quantity of a medicine from a place, oldest usable batches
// first, as moves out to a patient. Returns what was taken.
function take(from: string, medicine: string, quantity: number, who: Signed, patient: string, request = ''): StockLine[] {
  const today = now().slice(0, 10)
  const taken: StockLine[] = []
  for (const line of read.stockLines(db, from, medicine)) {
    if (quantity === 0) break
    if (line.expiry < today) continue
    const n = Math.min(line.quantity, quantity)
    quantity -= n
    taken.push({ ...line, quantity: n, expired: false })
    db.stock_moves.push({
      id: ulid(now()), kind: 'move', from_loc: from, to_loc: '', medicine, batch: line.batch, expiry: line.expiry,
      quantity: n, patient, request, reason: '', at: now(), by: who.id,
    })
  }
  return taken
}

function requestAction(r: RequestRow, action: string, body: Body, who: Signed): Reply<unknown> {
  switch (action) {
    case 'accept':
      if (r.state !== 'requested') return invalid(`not possible from ${r.state}`)
      requestEvent(r, 'request.accepted', who)
      Object.assign(r, { state: 'accepted', worker_by: who.id, worker_at: now() })
      return answer(r, who)
    case 'decline':
      if (!body.reason) return invalid('a reason is needed')
      requestEvent(r, 'request.declined', who, { reason: body.reason })
      Object.assign(r, { state: 'declined', decline_reason: String(body.reason), worker_by: who.id, worker_at: now() })
      return answer(r, who)
    case 'done':
      requestEvent(r, 'request.done', who)
      Object.assign(r, { state: 'done', worker_by: who.id, worker_at: now() })
      return answer(r, who)
    case 'step':
      return toStep(r, body.step as Step, who)
    case 'cancel':
      if (r.cancel_asked || !OPEN.includes(r.state)) return invalid('cannot cancel now')
      requestEvent(r, 'request.cancel_asked', who)
      r.cancel_asked = 1
      if (r.state !== 'in_progress') r.state = 'cancelled'
      return answer(r, who)
    case 'specimen':
      setDetails(r, { specimen: body })
      if (r.state === 'requested') {
        requestEvent(r, 'request.step', who, { step: 'collected' })
        Object.assign(r, { state: 'in_progress', step: 'collected', worker_by: who.id, worker_at: now() })
        return answer(r, who)
      }
      return toStep(r, 'collected', who)
    case 'result':
      db.lab_drafts.push({
        id: ulid(now()), request: r.id, at: now(), by: who.id,
        data: JSON.stringify({ values: body.values as LabValue[], entered_by: who.id, entered_at: now() }),
      })
      return toStep(r, 'entered', who)
    case 'release': {
      const draft = db.lab_drafts.filter((d) => d.request === r.id).pop()
      if (!draft) return invalid('no result was entered')
      if (body.one_person && !body.reason) return invalid('a reason is needed')
      const entered = JSON.parse(draft.data) as object
      setDetails(r, {
        result: {
          ...entered, verified_by: who.id, verified_at: now(), verified_by_one_person: Boolean(body.one_person),
          ...(body.one_person ? { one_person_reason: String(body.reason) } : {}),
        },
      })
      return toStep(r, 'released', who)
    }
    case 'dispense': {
      const d = details(r)
      const taken = take('pharmacy', String(d.medicine), Number(d.quantity ?? 0), who, r.patient, r.id)
      const dispensed = taken.reduce((n, l) => n + l.quantity, 0)
      setDetails(r, { dispensed })
      return toStep(r, 'dispensed', who, { dispensed })
    }
    case 'schedule':
      setDetails(r, { slot: body })
      if (r.state === 'requested') {
        requestEvent(r, 'request.step', who, { step: 'scheduled' })
        Object.assign(r, { state: 'in_progress', step: 'scheduled', worker_by: who.id, worker_at: now() })
        return answer(r, who)
      }
      return toStep(r, 'scheduled', who)
    case 'readiness':
    case 'start': {
      const checked = (body.checked ?? null) as ReadinessItem[] | null
      const missing = READINESS.filter((item) => !checked?.includes(item))
      if (action === 'start' && missing.length && !body.reason) return invalid('say why it starts with items missing')
      setDetails(r, { readiness: { checked, missing }, ...(action === 'start' ? { start_reason: String(body.reason ?? '') } : {}) })
      return toStep(r, action === 'start' ? 'started' : 'ready', who, action === 'start' ? { reason: body.reason } : {})
    }
    case 'report':
      db.imaging_drafts.push({ id: ulid(now()), request: r.id, conclusion: String(body.conclusion), at: now(), by: who.id })
      return ok(reportDraft(r.id))
    default: {
      const draft = reportDraft(r.id)
      if (!draft) return invalid('no report was written')
      setDetails(r, { report: { ...draft, released_by: who.id, released_at: now() } })
      return toStep(r, 'released', who)
    }
  }
}

// The report as written, with its image, until it is released.
function reportDraft(request: string) {
  const d = db.imaging_drafts.filter((x) => x.request === request).pop()
  if (!d) return undefined
  const part = db.image_parts.filter((p) => p.request === request).pop()
  const image: ImageRef | undefined = part
    ? { sha256: part.sha256, type: part.type as ImageRef['type'], size: part.size, parts: part.parts }
    : undefined
  return { conclusion: d.conclusion, written_by: d.by, written_at: d.at, ...(image ? { image } : {}) }
}

function createRequest(input: RequestIn, who: Signed): Reply<unknown> {
  const p = db.patients.find((x) => x.id === input.patient)
  if (!p) return notFound
  if (!input.reason) return invalid('a reason is needed')
  const from = input.from ?? who.department
  const to = input.kind === 'handover' ? input.to : TARGET[input.kind]
  if (!to) return invalid('a handover needs "to"')
  const extra: Record<string, unknown> = {}
  if (input.medicine) Object.assign(extra, { medicine: input.medicine, quantity: input.quantity })
  if (input.handover) extra.handover = input.handover
  const r: RequestRow = {
    id: 'R' + ulid(now()), patient: p.id, kind: input.kind, from_dept: from, to_dept: to, priority: input.priority,
    reason: input.reason, created_at: now(), created_by: who.id, created_source: source(from), created_seq: 0,
    state: 'requested', step: '', cancel_asked: 0, worker_by: '', worker_at: '', decline_reason: '',
    details: JSON.stringify(extra),
  }
  requestEvent(r, 'request.created', who, { patient: p.id, kind: r.kind, to, priority: r.priority, reason: r.reason, ...extra })
  r.created_seq = seq
  db.requests.push(r)
  // In the mock, every department that is up reads the feed at once.
  for (const ack of db.acks) if (ack.source === r.created_source && ack.reader === to && to !== 'pharmacy') ack.after = seq
  return answer(r, who)
}

// --- patients ---

function patientRow(identity: Omit<PatientIn, 'provisional'>, who: Signed, confirmed: boolean): PatientRow {
  const birthYear = identity.birth_date
    ? Number(identity.birth_date.slice(0, 4))
    : identity.approx_age !== undefined ? new Date().getFullYear() - identity.approx_age : 0
  const name_fr = identity.name_fr ?? ''
  const name_ar = identity.name_ar ?? ''
  return {
    id: 'P' + ulid(now()), name_fr, name_ar, norm_fr: read.normalize(name_fr), norm_ar: read.normalize(name_ar),
    sex: identity.sex, birth_date: identity.birth_date ?? '', birth_year: birthYear, nin: identity.nin ?? '',
    hospital_number: identity.hospital_number ?? '', confirmed: confirmed ? 1 : 0,
    registered_at: now(), registered_by: who.id, registered_in: who.department,
  }
}

function registerPatient(input: PatientIn, who: Signed): Reply<unknown> {
  const { provisional, ...identity } = input
  const same = identity.nin ? db.patients.find((p) => p.nin === identity.nin) : undefined
  if (same) return fail('exists', 'A patient with this NIN exists.', read.toPatient(same))
  const row = patientRow(identity, who, !provisional)
  db.patients.push(row)
  return ok(read.toPatient(row))
}

function link(id: string, other: string, linked: boolean, who: Signed): Reply<unknown> {
  if (!db.patients.some((p) => p.id === other) || id === other) return notFound
  const [a, b] = id < other ? [id, other] : [other, id]
  const row = db.patient_links.find((l) => l.a === a && l.b === b)
  if (row) Object.assign(row, { linked: linked ? 1 : 0, at: now(), by: who.id })
  else db.patient_links.push({ a, b, linked: linked ? 1 : 0, at: now(), by: who.id })
  return ok(read.detail(db, id))
}

// --- care ---

function addCare(id: string, body: Body, who: Signed): Reply<unknown> {
  const entry = (type: string, data: object) =>
    db.care_entries.push({
      id: ulid(now()), patient: id, type, department: who.department, at: now(), by: who.id,
      data: JSON.stringify({ department: who.department, ...data }),
    })
  if (body.kind === 'arrival') {
    const arrival = { ...body }
    delete arrival.kind
    entry('care.vitals', arrival)
    return ok(read.careView(db, id).entries.at(-1))
  }
  if (body.kind === 'medicine') {
    const medicine = String(body.medicine)
    const quantity = Number(body.quantity)
    const usable = read
      .stockLines(db, who.department, medicine)
      .filter((l) => l.expiry >= now().slice(0, 10))
      .reduce((n, l) => n + l.quantity, 0)
    if (usable < quantity) return invalid(`only ${usable} usable here`)
    const given = { medicine, quantity, batches: take(who.department, medicine, quantity, who, id) }
    entry('care.medicine_given', { medicine: given })
    return ok(given)
  }
  if (body.kind === 'birth') {
    const children = (body.children as BirthIn[]).map((c) => {
      const row = patientRow({ sex: c.sex, birth_date: c.born_at.slice(0, 10) }, who, false)
      db.patients.push(row)
      db.newborns.push({ child: row.id, mother: id, born_at: c.born_at, sex: c.sex, weight_grams: c.weight_grams })
      return { ...c, patient: row.id }
    })
    entry('care.birth', { children })
    return ok(children.map((c) => c.patient))
  }
  return invalid('kind is arrival, medicine or birth')
}

// --- stays and beds ---

function openStay(body: Body, who: Signed): Reply<unknown> {
  const p = db.patients.find((x) => x.id === body.patient)
  if (!p) return notFound
  if (db.stays.some((s) => s.patient === p.id && s.open === 1)) return invalid('already has an open stay')
  const stay: StayRow = {
    id: 'S' + ulid(now()), patient: p.id, reason: String(body.reason), opened_in: who.department,
    responsible: String(body.department), opened_at: now(), opened_by: who.id, open: 1, closed_at: '', closed_by: '',
  }
  db.stays.push(stay)
  db.stay_events.push({
    id: ulid(now()), stay: stay.id, type: 'stay.opened', department: who.department, at: now(), by: who.id,
    data: JSON.stringify({ department: who.department, patient: p.id, reason: stay.reason, responsible: stay.responsible }),
  })
  return ok(read.toStay(db, stay))
}

function discharge(stay: StayRow, body: Body, who: Signed): Reply<unknown> {
  const decisions = (body.decisions ?? {}) as Record<string, string>
  const pending = db.requests.filter((r) => r.patient === stay.patient && OPEN.includes(r.state) && !decisions[r.id])
  if (pending.length) return fail('decide', 'Decide for each open request.', pending.map((r) => read.request(db, here(who), r.id)))
  for (const r of db.requests) {
    if (decisions[r.id] === 'cancel' && OPEN.includes(r.state)) {
      requestEvent(r, 'request.cancelled', who)
      r.state = 'cancelled'
    }
  }
  for (const b of db.beds) {
    if (b.stay === stay.id) Object.assign(b, { state: 'to_clean', patient: '', stay: '', at: now() })
  }
  Object.assign(stay, { open: 0, closed_at: now(), closed_by: who.id })
  db.stay_events.push({
    id: ulid(now()), stay: stay.id, type: 'stay.closed', department: who.department, at: now(), by: who.id,
    data: JSON.stringify({ department: who.department, decisions }),
  })
  return ok(read.toStay(db, stay))
}

function bedAction(id: string, action: string, body: Body): Reply<unknown> {
  const bed = db.beds.find((b) => b.id === id)
  if (!bed) return notFound
  if (action === 'assign') {
    const stay = db.stays.find((s) => s.id === body.stay)
    if (bed.state !== 'free' || stay?.open !== 1) return invalid('the bed is not free or the stay is closed')
    Object.assign(bed, { state: 'used', patient: stay.patient, stay: stay.id, at: now() })
    return ok(bed)
  }
  if (bed.state === 'used' && body.state !== 'to_clean') return invalid('a used bed can only go to cleaning')
  Object.assign(bed, { state: body.state, patient: '', stay: '', at: now() })
  return ok(bed)
}

// --- stock ---

function correctStock(body: Body, who: Signed): Reply<unknown> {
  const location = String(body.location)
  const delta = Number(body.delta)
  const line = read.stockLines(db, location, String(body.medicine)).find((l) => l.batch === body.batch)
  if (delta === 0) return invalid('a correction changes the count')
  if ((line?.quantity ?? 0) + delta < 0) return invalid('the stock would go below zero')
  db.stock_moves.push({
    id: ulid(now()), kind: 'correction', from_loc: delta < 0 ? location : '', to_loc: delta > 0 ? location : '',
    medicine: String(body.medicine), batch: String(body.batch), expiry: String(body.expiry), quantity: Math.abs(delta),
    patient: '', request: '', reason: String(body.reason ?? ''), at: now(), by: who.id,
  })
  return ok(read.stockLines(db, location, String(body.medicine)).find((l) => l.batch === body.batch) ?? null)
}

// A refill: from the pharmacy to a cupboard, oldest usable batches first.
function moveStock(body: Body, who: Signed): Reply<unknown> {
  const to = String(body.to)
  const medicine = String(body.medicine)
  let quantity = Number(body.quantity)
  const today = now().slice(0, 10)
  const usable = read.stockLines(db, 'pharmacy', medicine).filter((l) => l.expiry >= today)
  if (usable.reduce((n, l) => n + l.quantity, 0) < quantity) return invalid('not enough usable in the pharmacy')
  const moved: StockLine[] = []
  for (const line of usable) {
    if (quantity === 0) break
    const n = Math.min(line.quantity, quantity)
    quantity -= n
    moved.push({ ...line, quantity: n })
    db.stock_moves.push({
      id: ulid(now()), kind: 'move', from_loc: 'pharmacy', to_loc: to, medicine, batch: line.batch, expiry: line.expiry,
      quantity: n, patient: '', request: '', reason: '', at: now(), by: who.id,
    })
  }
  return ok(moved)
}

// --- staff ---

function saveAccount(body: Body): Reply<unknown> {
  const found = db.staff.find((a) => a.id === body.id)
  if (found?.disabled && !body.enable) return fail('conflict', 'staff: the account is disabled')
  const row = {
    id: String(body.id), name: String(body.name), roles: JSON.stringify(body.roles ?? []), disabled: 0,
    // The node keeps an Argon2id hash of the password; the mock keeps an invented one.
    hash: body.password ? '$argon2id$v=19$m=65536,t=3,p=2$bW9jay1zYWx0$bmV3LW1vY2staGFzaA' : (found?.hash ?? ''),
  }
  if (found) Object.assign(found, row)
  else db.staff.push(row)
  return ok('ok')
}

// --- routes ---

const DEPARTMENTS = ['admission', 'maternity', 'laboratory', 'pharmacy', 'radiology', 'surgery'] as const
const ACTIONS = 'accept|decline|done|step|cancel|specimen|result|release|dispense|schedule|readiness|start|report|report/release'

// Readers throw Invalid where the node answers 400.
function guard(handle: Handler): Handler {
  return (...args) => {
    try {
      return handle(...args)
    } catch (e) {
      if (e instanceof Invalid) return invalid(e.message)
      throw e
    }
  }
}

const routes: [string, RegExp, Handler][] = [
  ['GET', /^\/api\/patients$/, (_, __, q) => ok(read.search(db, q.get('q') ?? ''))],
  ['GET', /^\/api\/patients\/([^/]+)$/, ([id]) => {
    const d = read.detail(db, id)
    return d ? ok(d) : notFound
  }],
  ['POST', /^\/api\/patients$/, (_, body, __, who) => registerPatient(body as unknown as PatientIn, who)],
  ['POST', /^\/api\/patients\/([^/]+)\/confirm$/, ([id], body) => {
    const p = db.patients.find((x) => x.id === id)
    if (!p) return notFound
    if (p.confirmed) return invalid('already confirmed')
    const identity = body as Omit<PatientIn, 'provisional'>
    Object.assign(p, {
      name_fr: identity.name_fr ?? '', name_ar: identity.name_ar ?? '', sex: identity.sex,
      birth_date: identity.birth_date ?? '', nin: identity.nin ?? '', hospital_number: identity.hospital_number ?? '', confirmed: 1,
    })
    Object.assign(p, { norm_fr: read.normalize(p.name_fr), norm_ar: read.normalize(p.name_ar) })
    if (p.birth_date) p.birth_year = Number(p.birth_date.slice(0, 4))
    return ok(read.toPatient(p))
  }],
  ['POST', /^\/api\/patients\/([^/]+)\/(link|unlink)$/, ([id, action], body, _, who) =>
    db.patients.some((p) => p.id === id) ? link(id, String(body.other), action === 'link', who) : notFound],
  ['GET', /^\/api\/patients\/([^/]+)\/care$/, ([id]) => (db.patients.some((p) => p.id === id) ? ok(read.careView(db, id)) : notFound)],
  ['POST', /^\/api\/patients\/([^/]+)\/care$/, ([id], body, _, who) =>
    db.patients.some((p) => p.id === id) ? addCare(id, body, who) : notFound],

  ['GET', /^\/api\/requests$/, (_, __, q, who) => ok(read.box(db, here(who), q.get('department') ?? who.department, q.get('box') ?? ''))],
  ['GET', /^\/api\/requests\/([^/]+)$/, ([id], _, __, who) => {
    const r = read.request(db, here(who), id)
    return r ? ok(r) : notFound
  }],
  ['POST', /^\/api\/requests$/, (_, body, __, who) => createRequest(body as unknown as RequestIn, who)],
  ['POST', new RegExp(`^/api/requests/([^/]+)/(${ACTIONS})$`), ([id, action], body, _, who) => {
    const r = db.requests.find((x) => x.id === id)
    return r ? requestAction(r, action, body, who) : notFound
  }],
  ['PUT', /^\/api\/requests\/([^/]+)\/report\/image$/, ([id]) => {
    const image: ImageRef = { sha256: '0'.repeat(64), type: 'image/png', size: 182_340, parts: 1 }
    db.image_parts.push({ request: id, sha256: image.sha256, part: 0, parts: 1, type: image.type, size: image.size, data: '', at: now() })
    return ok(image)
  }],
  ['GET', /^\/api\/requests\/([^/]+)\/result$/, ([id], _, __, who) => {
    const r = read.request(db, here(who), id)
    if (!r) return notFound
    const draft = db.lab_drafts.filter((d) => d.request === id).pop()
    return ok({ released: r.result ?? null, ...(draft && who.department === 'laboratory' ? { draft: JSON.parse(draft.data) } : {}) })
  }],
  ['GET', /^\/api\/requests\/([^/]+)\/report$/, ([id], _, __, who) => {
    const r = read.request(db, here(who), id)
    if (!r) return notFound
    const draft = reportDraft(id)
    return ok({ released: r.report ?? null, ...(draft && who.department === 'radiology' ? { draft } : {}) })
  }],

  ['GET', /^\/api\/beds$/, (_, __, ___, who) => ok({
    beds: read.beds(db),
    departments: DEPARTMENTS.map((name) => ({
      name,
      here: name === who.department,
      last_heard: name === who.department ? null : name === 'pharmacy' ? ago(4) : now(),
    })),
  })],
  ['POST', /^\/api\/beds$/, (_, body) => {
    const department = String(body.department)
    const label = String(body.label)
    const id = `${department}-${label}`
    if (db.beds.some((b) => b.id === id)) return invalid(`bed ${id} exists`)
    const bed = { id, department, label, state: 'free' as const, patient: '', stay: '', at: now() }
    db.beds.push(bed)
    return ok(bed)
  }],
  ['POST', /^\/api\/beds\/([^/]+)\/(assign|state)$/, ([id, action], body) => bedAction(id, action, body)],

  ['GET', /^\/api\/rooms$/, (_, __, q, who) => ok(read.rooms(db, here(who), q.get('department') ?? 'surgery'))],
  ['POST', /^\/api\/rooms$/, (_, body, __, who) => {
    const department = String(body.department)
    const label = String(body.label)
    if (db.rooms.some((r) => r.department === department && r.label === label)) return invalid('this room exists')
    db.rooms.push({ department, label, at: now(), by: who.id })
    return ok(read.room(db, here(who), department, label))
  }],
  ['POST', /^\/api\/rooms\/([^/]+)\/clean$/, ([label], _, __, who) => {
    const room = db.rooms.find((r) => r.label === label)
    if (!room) return notFound
    db.room_cleanings.push({ id: ulid(now()), department: room.department, label, at: now(), by: who.id })
    return ok(read.room(db, here(who), room.department, label))
  }],

  ['GET', /^\/api\/stays$/, (_, __, q, who) => ok(read.stays(db, q.get('department') ?? who.department))],
  ['POST', /^\/api\/stays$/, (_, body, __, who) => openStay(body, who)],
  ['POST', /^\/api\/stays\/([^/]+)\/discharge$/, ([id], body, _, who) => {
    const stay = db.stays.find((s) => s.id === id)
    if (!stay) return notFound
    return stay.open ? discharge(stay, body, who) : invalid('the stay is closed')
  }],

  ['GET', /^\/api\/stock$/, (_, __, q, who) => {
    const location = q.get('location') ?? ''
    if (!(DEPARTMENTS as readonly string[]).includes(location)) return invalid('unknown place')
    return ok(read.stockView(db, here(who), location))
  }],
  ['POST', /^\/api\/stock\/corrections$/, (_, body, __, who) => correctStock(body, who)],
  ['POST', /^\/api\/stock\/moves$/, (_, body, __, who) => moveStock(body, who)],

  ['GET', /^\/api\/staff$/, () => ok(db.staff.map(read.toAccount))],
  ['POST', /^\/api\/staff$/, (_, body) => saveAccount(body)],
  ['POST', /^\/api\/staff\/([^/]+)\/disable$/, ([id]) => {
    const found = db.staff.find((a) => a.id === id)
    if (!found) return fail('not_found', 'staff: no such account')
    found.disabled = 1
    return ok('ok')
  }],
]

export function hospitalReply(method: string, url: string, body: unknown, who: Signed): Reply<unknown> {
  const [path, search = ''] = url.split('?')
  // The shared file lives on the gateway, not in node.db (#43).
  const shared = sharedReply(db, method, path, (body ?? {}) as Body, who.id)
  if (shared) return shared
  for (const [verb, pattern, handle] of routes) {
    const match = verb === method ? pattern.exec(path) : null
    if (match) {
      return guard(handle)(match.slice(1).map(decodeURIComponent), (body ?? {}) as Body, new URLSearchParams(search), who)
    }
  }
  return fail('not_found', `no mock for ${method} ${path}`)
}
