import type {
  Account,
  Allergies,
  AllergyState,
  Bed,
  CareEntry,
  CareView,
  Department,
  Patient,
  PatientDetail,
  Person,
  Request,
  Room,
  RoleIn,
  Stay,
  StockLine,
  StockView,
  Used,
} from '../types'
import type { PatientRow, RequestRow, StaffRow, StayRow, Tables } from './tables'

// Builds every answer from the rows of tables.ts, as internal/hospital does
// from node.db. Each function names the Go code it follows.

// The node answering: the departments it runs, its own feed, and the time.
export interface Here {
  departments: Department[]
  source: string // this node's feed, such as A.maternity.1376936013
  now: Date
}

const MAX_RESULTS = 50 // patients.go maxResults
const MAX_LISTED = 200 // requests.go maxListed
const CALL_AFTER_MS = 60_000 // requests.go callAfter
const CALL_THEM = 'Not received. Call them.'

// --- patients.go ---

const FOLD: Record<string, string> = {
  'أ': 'ا', 'إ': 'ا', 'آ': 'ا', 'ٱ': 'ا', 'ى': 'ي', 'ئ': 'ي', 'ؤ': 'و', 'ة': 'ه',
  'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e', 'à': 'a', 'â': 'a', 'ä': 'a', 'î': 'i', 'ï': 'i',
  'ô': 'o', 'ö': 'o', 'ù': 'u', 'û': 'u', 'ü': 'u', 'ç': 'c',
}

// normalize: lower case, no Arabic short vowels or tatweel, common letter
// variants folded, one space between words.
export function normalize(s: string): string {
  let out = ''
  let space = false
  for (let c of s.toLowerCase()) {
    const code = c.codePointAt(0)!
    if ((code >= 0x064b && code <= 0x0652) || code === 0x0640 || code === 0x0670) continue
    c = FOLD[c] ?? c
    if (/\s/.test(c) || c === '-' || c === "'" || c === '.') {
      space = out.length > 0
      continue
    }
    if (space) {
      out += ' '
      space = false
    }
    out += c
  }
  return out
}

// scan: the JSON of a patient. Empty strings and a zero year are left out
// (omitempty), as Go does.
export function toPatient(row: PatientRow): Patient {
  const p: Patient = {
    id: row.id,
    sex: row.sex,
    identity_confirmed: row.confirmed === 1,
    registered_at: row.registered_at,
    registered_by: row.registered_by,
    registered_in: row.registered_in as Department,
    possible_duplicate: false,
  }
  if (row.name_fr) p.name_fr = row.name_fr
  if (row.name_ar) p.name_ar = row.name_ar
  if (row.birth_date) p.birth_date = row.birth_date
  if (row.birth_year) p.approx_birth_year = row.birth_year
  if (row.nin) p.nin = row.nin
  if (row.hospital_number) p.hospital_number = row.hospital_number
  return p
}

function linkedTo(t: Tables, id: string): string[] {
  return t.patient_links
    .filter((l) => l.linked === 1 && (l.a === id || l.b === id))
    .map((l) => (l.a === id ? l.b : l.a))
}

// duplicates: other records, not linked, with the same national number, or
// the same name with a compatible sex and a birth year at most two apart.
export function duplicates(t: Tables, p: PatientRow): PatientRow[] {
  const fr = normalize(p.name_fr)
  const ar = normalize(p.name_ar)
  const linked = linkedTo(t, p.id)
  return t.patients
    .filter(
      (c) =>
        c.id !== p.id &&
        ((c.nin !== '' && c.nin === p.nin) || (c.norm_fr !== '' && c.norm_fr === fr) || (c.norm_ar !== '' && c.norm_ar === ar)) &&
        !linked.includes(c.id),
    )
    .sort((a, b) => a.id.localeCompare(b.id))
    .slice(0, MAX_RESULTS)
    .filter((c) => {
      const sameNIN = p.nin !== '' && c.nin === p.nin
      const sex = c.sex === p.sex || c.sex === 'U' || p.sex === 'U'
      const years = c.birth_year - p.birth_year
      return sameNIN || (sex && years >= -2 && years <= 2)
    })
}

// Search: by national number, hospital number or birth date exactly, or by a
// part of the name in either alphabet. Throws "invalid" like the node.
export function search(t: Tables, q: string): Patient[] {
  q = q.trim()
  const name = normalize(q)
  if ([...name].length < 2 || q.length > 128) throw new Invalid('search with at least two letters or digits')
  return t.patients
    .filter((p) => p.nin === q || p.hospital_number === q || p.birth_date === q || p.norm_fr.includes(name) || p.norm_ar.includes(name))
    .sort((a, b) => a.norm_fr.localeCompare(b.norm_fr) || a.norm_ar.localeCompare(b.norm_ar) || a.id.localeCompare(b.id))
    .slice(0, MAX_RESULTS)
    .map((row) => ({ ...toPatient(row), possible_duplicate: duplicates(t, row).length > 0 }))
}

// Get: a patient with its linked records and possible duplicates.
export function detail(t: Tables, id: string): PatientDetail | null {
  const row = t.patients.find((p) => p.id === id)
  if (!row) return null
  const linked = linkedTo(t, id)
  const dup = duplicates(t, row).map(toPatient)
  return {
    ...toPatient(row),
    possible_duplicate: dup.length > 0,
    linked: t.patients.filter((p) => linked.includes(p.id)).sort((a, b) => a.id.localeCompare(b.id)).map(toPatient),
    possible_duplicates: dup,
  }
}

// --- care.go ---

// allergySummary: the allergies of the patient's last arrival record.
export function allergySummary(t: Tables, patient: string): Allergies {
  const last = t.care_entries
    .filter((e) => e.patient === patient && e.type === 'care.vitals')
    .sort((a, b) => b.at.localeCompare(a.at) || b.id.localeCompare(a.id))[0]
  if (!last) return { status: 'unknown' }
  return (JSON.parse(last.data) as { allergies: Allergies }).allergies
}

// Care: every entry in time order, the allergies of the last arrival, and
// the newborns.
export function careView(t: Tables, patient: string): CareView {
  const view: CareView = { patient, allergies: { status: 'unknown' }, entries: [], children: [] }
  const entries = t.care_entries
    .filter((e) => e.patient === patient)
    .sort((a, b) => a.at.localeCompare(b.at) || a.id.localeCompare(b.id))
    .slice(0, 1000)
  for (const row of entries) {
    // careData: department, the arrival's fields inline, medicine, children.
    const rest = JSON.parse(row.data) as Record<string, unknown>
    const { medicine, children } = rest
    delete rest.department
    delete rest.medicine
    delete rest.children
    const entry: CareEntry = {
      type: row.type as CareEntry['type'],
      department: row.department as CareEntry['department'],
      at: row.at,
      by: row.by,
    }
    if ('reason' in rest) {
      entry.arrival = rest as unknown as CareEntry['arrival']
      view.allergies = { ...(entry.arrival!.allergies as AllergyState), by: row.by, at: row.at }
    }
    if (medicine) entry.medicine = medicine as CareEntry['medicine']
    if (children) entry.birth = children as CareEntry['birth']
    view.entries.push(entry)
  }
  const mother = t.newborns.find((n) => n.child === patient)
  if (mother) view.mother = mother.mother
  view.children = t.newborns
    .filter((n) => n.mother === patient)
    .sort((a, b) => a.born_at.localeCompare(b.born_at) || a.child.localeCompare(b.child))
    .map((n) => ({ patient: n.child, born_at: n.born_at, sex: n.sex as 'F' | 'M', weight_grams: n.weight_grams }))
  return view
}

// --- requests.go ---

// scanRequest: the row, joined to the patient, with the kind's details.
function scanRequest(t: Tables, row: RequestRow): Request {
  const p = t.patients.find((x) => x.id === row.patient)
  return {
    id: row.id,
    patient: row.patient,
    patient_name: p ? p.name_fr || p.name_ar : '',
    identity_confirmed: p?.confirmed === 1,
    kind: row.kind as Request['kind'],
    from: row.from_dept as Department,
    to: row.to_dept as Department,
    priority: row.priority,
    reason: row.reason,
    created_at: row.created_at,
    created_by: row.created_by,
    state: row.state as Request['state'],
    step: row.step as Request['step'],
    cancel_asked: row.cancel_asked === 1,
    worker_by: row.worker_by,
    worker_at: row.worker_at,
    decline_reason: row.decline_reason,
    received: false,
    call_them: false,
    ...(JSON.parse(row.details) as Partial<Request>),
  }
}

// follow: received once the department doing the work has stored it (it is
// here, the request moved on, or it asked this node's feed past its number);
// "call them" when urgent and still not received after one minute.
function follow(t: Tables, here: Here, row: RequestRow, r: Request): Request {
  if (here.departments.includes(r.to) || r.state !== 'requested') {
    r.received = true
  } else if (row.created_source === here.source) {
    const ack = t.acks.find((a) => a.reader === r.to && a.source === here.source)
    r.received = (ack?.after ?? 0) >= row.created_seq
  }
  r.call_them = !r.received && r.priority === 'urgent' && here.now.getTime() - Date.parse(r.created_at) >= CALL_AFTER_MS
  if (r.call_them) r.message = CALL_THEM
  if (r.kind === 'medicine') r.allergies = allergySummary(t, r.patient)
  return r
}

export function request(t: Tables, here: Here, id: string): Request | null {
  const row = t.requests.find((r) => r.id === id)
  return row ? follow(t, here, row, scanRequest(t, row)) : null
}

const OPEN = ['requested', 'accepted', 'in_progress']

// Box: "in" is what is still to do, urgent first then oldest; "out" is what
// the department sent, newest first. At most 200.
export function box(t: Tables, here: Here, department: string, which: string): Request[] {
  let rows: RequestRow[]
  if (which === 'in') {
    rows = t.requests
      .filter((r) => r.to_dept === department && OPEN.includes(r.state))
      .sort((a, b) => Number(b.priority === 'urgent') - Number(a.priority === 'urgent') || a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id))
  } else if (which === 'out') {
    rows = t.requests
      .filter((r) => r.from_dept === department)
      .sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id))
  } else {
    throw new Invalid('box is in or out')
  }
  return rows.slice(0, MAX_LISTED).map((row) => follow(t, here, row, scanRequest(t, row)))
}

// --- stays.go ---

export function toStay(t: Tables, row: StayRow): Stay {
  const p = t.patients.find((x) => x.id === row.patient)
  return {
    id: row.id,
    patient: row.patient,
    patient_name: p ? p.name_fr || p.name_ar : '',
    reason: row.reason,
    opened_in: row.opened_in as Department,
    responsible: row.responsible as Department,
    opened_at: row.opened_at,
    opened_by: row.opened_by,
    open: row.open === 1,
    closed_at: row.closed_at,
    closed_by: row.closed_by,
  }
}

// Stays: the open stays a team is responsible for, oldest first.
export function stays(t: Tables, department: string): Stay[] {
  return t.stays
    .filter((s) => s.responsible === department && s.open === 1)
    .sort((a, b) => a.opened_at.localeCompare(b.opened_at) || a.id.localeCompare(b.id))
    .slice(0, MAX_LISTED)
    .map((s) => toStay(t, s))
}

export function beds(t: Tables): Bed[] {
  return [...t.beds]
    .sort((a, b) => a.department.localeCompare(b.department) || a.label.localeCompare(b.label))
    .map((b) => ({ ...b, department: b.department as Department }))
}

// --- stock.go ---

// lines: what is in a place, per batch: what came in minus what went out.
export function stockLines(t: Tables, loc: string, medicine = ''): StockLine[] {
  const sums = new Map<string, StockLine>()
  for (const m of t.stock_moves) {
    if ((m.to_loc !== loc && m.from_loc !== loc) || (medicine && m.medicine !== medicine)) continue
    const key = `${m.medicine}|${m.batch}|${m.expiry}`
    const line = sums.get(key) ?? { medicine: m.medicine, batch: m.batch, expiry: m.expiry, quantity: 0, expired: false }
    line.quantity += m.to_loc === loc ? m.quantity : -m.quantity
    sums.set(key, line)
  }
  return [...sums.values()]
    .filter((l) => l.quantity > 0)
    .sort((a, b) => a.expiry.localeCompare(b.expiry) || a.medicine.localeCompare(b.medicine) || a.batch.localeCompare(b.batch))
}

// Stock: the lines, expired ones marked, and what was given to patients from there.
export function stockView(t: Tables, here: Here, loc: string): StockView {
  const today = here.now.toISOString().slice(0, 10)
  const lines = stockLines(t, loc).map((l) => ({ ...l, expired: l.expiry < today }))
  const used = new Map<string, number>()
  for (const m of t.stock_moves) {
    if (m.from_loc === loc && m.to_loc === '' && m.kind === 'move') used.set(m.medicine, (used.get(m.medicine) ?? 0) + m.quantity)
  }
  const usedList: Used[] = [...used.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([medicine, n]) => ({ medicine, used: n }))
  return { location: loc as Department, lines, used: usedList }
}

// --- surgery.go ---

function later(a: string, b: string): boolean {
  const ta = Date.parse(a)
  if (Number.isNaN(ta)) return false
  const tb = Date.parse(b)
  return Number.isNaN(tb) || ta >= tb
}

// room: in use while an operation in it is started; to clean once one
// finished after the last cleaning; reserved by a slot not over yet;
// otherwise free.
export function room(t: Tables, here: Here, department: string, label: string): Room {
  const list = t.requests
    .filter((r) => r.to_dept === department && !['cancelled', 'declined'].includes(r.state))
    .map((r) => scanRequest(t, r))
    .filter((r) => r.slot?.room === label)
  const inUse = list.find((r) => r.state === 'in_progress' && r.step === 'started')
  if (inUse) return { department: department as Department, label, state: 'in_use', request: inUse.id }
  let finished: { id: string; at: string } | null = null
  for (const r of list) {
    const at = t.request_events
      .filter((e) => e.request === r.id && e.type === 'request.step' && e.department === department && JSON.parse(e.data).step === 'finished')
      .map((e) => e.at)
      .sort()
      .pop()
    if (at && (!finished || later(at, finished.at))) finished = { id: r.id, at }
  }
  const cleaned = t.room_cleanings
    .filter((c) => c.department === department && c.label === label)
    .map((c) => c.at)
    .sort()
    .pop() ?? ''
  if (finished && later(finished.at, cleaned)) return { department: department as Department, label, state: 'to_clean', request: finished.id }
  const reserved = list.find((r) => (r.step === 'scheduled' || r.step === 'ready') && r.slot && Date.parse(r.slot.end) > here.now.getTime())
  if (reserved) return { department: department as Department, label, state: 'reserved', request: reserved.id }
  return { department: department as Department, label, state: 'free' }
}

export function rooms(t: Tables, here: Here, department: string): Room[] {
  return t.rooms
    .filter((r) => r.department === department)
    .sort((a, b) => a.label.localeCompare(b.label))
    .map((r) => room(t, here, department, r.label))
}

// --- staff ---

export function toAccount(row: StaffRow): Account {
  return { id: row.id, name: row.name, roles: JSON.parse(row.roles) as RoleIn[], disabled: row.disabled === 1 }
}

export function toPerson(row: StaffRow): Person {
  return { id: row.id, name: row.name, roles: JSON.parse(row.roles) as RoleIn[] }
}

// The node's "invalid" answer, thrown by the readers above.
export class Invalid extends Error {}
