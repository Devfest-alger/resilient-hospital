import { normalize } from './read'
import type { PatientRow, RequestEventRow, RequestRow, StockMoveRow, Tables } from './tables'

// The invented data of VITE_MOCK=all, as rows of node.db. Nothing here is a
// real person. National numbers start with 000000, which no real one does.
// Every value a node works out (stock counts, "received", duplicates, room
// states) is left to read.ts, as on a node.

// RFC 3339 to the second, as Go writes it: minutes before now (negative: after).
export const ago = (minutes: number, now = Date.now()): string =>
  new Date(now - minutes * 60_000).toISOString().slice(0, 19) + 'Z'

// A ULID: 10 letters of time, 16 of randomness, in Crockford's base 32. The
// randomness is a counter, so the data is the same at every reload.
const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'
let counter = 0
export function ulid(at: string): string {
  let time = Date.parse(at)
  let head = ''
  for (let i = 0; i < 10; i++) {
    head = CROCKFORD[time % 32] + head
    time = Math.floor(time / 32)
  }
  let n = ++counter
  let tail = ''
  for (let i = 0; i < 16; i++) {
    tail = CROCKFORD[n % 32] + tail
    n = Math.floor(n / 32)
  }
  return head + tail
}

// Each department's feed: hospital, department, life number.
export const LIFE = 1376936013
export const source = (department: string) => `A.${department}.${LIFE}`

const HASH = '$argon2id$v=19$m=65536,t=3,p=2$bW9jay1zYWx0$bW9jay1oYXNoLW5vdC1hLXJlYWwtb25l' // invented

export function seed(now = Date.now()): Tables {
  const at = (minutes: number) => ago(minutes, now)
  const t: Tables = {
    meta: [{ key: 'hospital', value: 'A' }],
    // The mock simulates no feed between nodes: these stay empty.
    events: [],
    received: [],
    cursors: [],
    acks: [],
    staff: [],
    sign_in_tries: [],
    patients: [],
    patient_links: [],
    request_events: [],
    requests: [],
    stay_events: [],
    stays: [],
    beds: [],
    care_entries: [],
    newborns: [],
    stock_moves: [],
    lab_drafts: [],
    imaging_drafts: [],
    image_parts: [],
    rooms: [],
    room_cleanings: [],
  }

  // --- staff: sign in with any of these numbers to see each role ---
  const staff: [string, string, string, string][] = [
    ['staff-001', 'Yacine Hamdi', 'administrator', 'gateway'],
    ['staff-002', 'Meriem Zerrouki', 'admission_clerk', 'admission'],
    ['staff-011', 'Karim Benali', 'doctor', 'maternity'],
    ['staff-017', 'Salima Haddad', 'nurse', 'maternity'],
    ['staff-021', 'Lina Mansouri', 'pharmacist', 'pharmacy'],
    ['staff-031', 'Riad Touati', 'lab_technician', 'laboratory'],
    ['staff-032', 'Sofia Brahimi', 'lab_doctor', 'laboratory'],
    ['staff-041', 'Walid Kaci', 'radiology_staff', 'radiology'],
    ['staff-051', 'Nadia Ferhat', 'doctor', 'surgery'],
    ['staff-052', 'Omar Saidi', 'nurse', 'surgery'],
  ]
  for (const [id, name, role, department] of staff) {
    t.staff.push({ id, name, hash: HASH, roles: JSON.stringify([{ role, department }]), disabled: 0 })
  }

  // --- patients ---
  const patient = (row: Omit<PatientRow, 'id' | 'norm_fr' | 'norm_ar'>): string => {
    const id = 'P' + ulid(row.registered_at)
    t.patients.push({ id, ...row, norm_fr: normalize(row.name_fr), norm_ar: normalize(row.name_ar) })
    return id
  }
  const amina = patient({
    name_fr: 'Amina Belkacem', name_ar: 'أمينة بلقاسم', sex: 'F', birth_date: '1994-03-12', birth_year: 1994,
    nin: '000000199403120017', hospital_number: '', confirmed: 1,
    registered_at: at(300), registered_by: 'staff-002', registered_in: 'admission',
  })
  // The same woman, registered twice: once without papers by the maternity,
  // once by admission. Same name, so read.ts finds the possible duplicate.
  patient({
    name_fr: 'Imane Cherif', name_ar: '', sex: 'F', birth_date: '', birth_year: 1998,
    nin: '', hospital_number: '', confirmed: 0,
    registered_at: at(45), registered_by: 'staff-017', registered_in: 'maternity',
  })
  const imane = patient({
    name_fr: 'Imane Chérif', name_ar: 'إيمان شريف', sex: 'F', birth_date: '1998-07-02', birth_year: 1998,
    nin: '000000199807020044', hospital_number: '', confirmed: 1,
    registered_at: at(9000), registered_by: 'staff-002', registered_in: 'admission',
  })
  patient({
    name_fr: 'Rachid Amrani', name_ar: '', sex: 'M', birth_date: '1971-11-30', birth_year: 1971,
    nin: '', hospital_number: 'HA-2026-0412', confirmed: 1,
    registered_at: at(600), registered_by: 'staff-002', registered_in: 'admission',
  })

  // --- requests, each with the events it was worked out from ---
  let seq = 100
  const event = (request: RequestRow, type: string, department: string, minutes: number, by: string, data: object) => {
    const e: RequestEventRow = {
      id: ulid(at(minutes)), request: request.id, type, department, life: LIFE, seq: ++seq,
      source: source(department), at: at(minutes), by, data: JSON.stringify({ department, ...data }),
    }
    t.request_events.push(e)
    return e
  }
  const request = (
    patientId: string, kind: string, from: string, to: string, minutes: number,
    row: Partial<RequestRow>, details: object = {},
  ): RequestRow => {
    const created = at(minutes)
    const r: RequestRow = {
      id: 'R' + ulid(created), patient: patientId, kind, from_dept: from, to_dept: to, priority: 'normal', reason: '',
      created_at: created, created_by: from === 'surgery' ? 'staff-051' : 'staff-011', created_source: source(from), created_seq: 0,
      state: 'requested', step: '', cancel_asked: 0, worker_by: '', worker_at: '', decline_reason: '',
      ...row, details: JSON.stringify(details),
    }
    const made = event(r, 'request.created', from, minutes, r.created_by, {
      patient: r.patient, kind, to, priority: r.priority, reason: r.reason, ...details,
    })
    r.created_seq = made.seq
    t.requests.push(r)
    return r
  }

  // Urgent, to the pharmacy, which has not confirmed it: "call them".
  const urgent = request(amina, 'medicine', 'maternity', 'pharmacy', 58,
    { priority: 'urgent', reason: 'Hémorragie du post-partum' }, { medicine: 'oxytocin-5iu', quantity: 4 })
  request(amina, 'lab', 'maternity', 'laboratory', 57, { reason: 'NFS, groupe sanguin' })
  const coag = request(amina, 'lab', 'maternity', 'laboratory', 56,
    { reason: 'Bilan de coagulation', state: 'in_progress', step: 'received', worker_by: 'staff-031', worker_at: at(30) },
    { specimen: { number: 'LAB-0417', collected_at: at(40), collector: 'staff-017' } })
  event(coag, 'request.step', 'maternity', 40, 'staff-017', { step: 'collected' })
  event(coag, 'request.step', 'laboratory', 30, 'staff-031', { step: 'received' })
  const echo = request(amina, 'imaging', 'maternity', 'radiology', 55,
    { reason: 'Échographie obstétricale', state: 'accepted', worker_by: 'staff-041', worker_at: at(20) })
  event(echo, 'request.accepted', 'radiology', 20, 'staff-041', {})
  // Done, but the pharmacy had 3 of the 4 asked.
  const para = request(amina, 'medicine', 'maternity', 'pharmacy', 54,
    { reason: 'Paracétamol 1 g', state: 'done', step: 'dispensed', worker_by: 'staff-021', worker_at: at(15) },
    { medicine: 'paracetamol-1g', quantity: 4, dispensed: 3 })
  event(para, 'request.accepted', 'pharmacy', 25, 'staff-021', {})
  event(para, 'request.step', 'pharmacy', 15, 'staff-021', { step: 'dispensed', dispensed: 3 })
  const xray = request(amina, 'imaging', 'maternity', 'radiology', 53,
    { reason: 'Radio thorax', state: 'declined', decline_reason: 'Appareil en panne', worker_by: 'staff-041', worker_at: at(35) })
  event(xray, 'request.declined', 'radiology', 35, 'staff-041', { reason: 'Appareil en panne' })
  const sugar = request(amina, 'lab', 'maternity', 'laboratory', 52, { reason: 'Glycémie', state: 'cancelled' })
  event(sugar, 'request.cancel_asked', 'maternity', 50, 'staff-011', {})
  event(sugar, 'request.cancelled', 'laboratory', 49, 'system', {})
  // Scheduled in bloc-1, with a cancellation asked after it started.
  const caesarean = request(amina, 'surgery', 'maternity', 'surgery', 51,
    { priority: 'urgent', reason: 'Césarienne', state: 'in_progress', step: 'scheduled', cancel_asked: 1, worker_by: 'staff-051', worker_at: at(10) },
    { slot: { room: 'bloc-1', start: at(-30), end: at(-120) } })
  event(caesarean, 'request.step', 'surgery', 10, 'staff-051', { step: 'scheduled' })
  event(caesarean, 'request.cancel_asked', 'maternity', 5, 'staff-011', {})
  // Finished in bloc-2, which nobody has cleaned since.
  const done = request(imane, 'surgery', 'maternity', 'surgery', 400,
    { reason: 'Cerclage', state: 'done', step: 'finished', worker_by: 'staff-051', worker_at: at(90) },
    { slot: { room: 'bloc-2', start: at(200), end: at(80) } })
  for (const [step, minutes] of [['scheduled', 300], ['ready', 210], ['started', 200], ['finished', 90]] as const) {
    event(done, 'request.step', 'surgery', minutes, 'staff-051', { step })
  }

  // What each department has read of the maternity's feed. The pharmacy has
  // stopped before the urgent request: it is not received.
  for (const reader of ['laboratory', 'radiology', 'surgery', 'gateway']) {
    t.acks.push({ reader, source: source('maternity'), after: seq, at: at(1) })
  }
  t.acks.push({ reader: 'pharmacy', source: source('maternity'), after: urgent.created_seq - 1, at: at(60) })

  // How far the maternity has read each sibling's feed, and when it last
  // heard from it. The pharmacy stopped answering 4 minutes ago.
  for (const sibling of ['gateway', 'admission', 'laboratory', 'pharmacy', 'radiology', 'surgery']) {
    t.cursors.push({ sibling, source: source(sibling), next: 40, heard_at: sibling === 'pharmacy' ? at(4) : at(0) })
  }

  // --- stays and beds ---
  const stay = 'S' + ulid(at(250))
  t.stays.push({
    id: stay, patient: amina, reason: 'Accouchement', opened_in: 'admission', responsible: 'maternity',
    opened_at: at(250), opened_by: 'staff-002', open: 1, closed_at: '', closed_by: '',
  })
  t.stay_events.push({
    id: ulid(at(250)), stay, type: 'stay.opened', department: 'admission', at: at(250), by: 'staff-002',
    data: JSON.stringify({ department: 'admission', patient: amina, reason: 'Accouchement', responsible: 'maternity' }),
  })
  const bed = (department: string, label: string, state: 'free' | 'used' | 'to_clean' | 'closed', minutes: number, patientId = '', stayId = '') =>
    t.beds.push({ id: `${department}-${label}`, department, label, state, patient: patientId, stay: stayId, at: at(minutes) })
  bed('maternity', 'M1', 'used', 240, amina, stay)
  bed('maternity', 'M2', 'free', 500)
  bed('maternity', 'M3', 'to_clean', 30)
  bed('maternity', 'M4', 'closed', 500)
  bed('surgery', 'C1', 'free', 500)

  // --- care: Amina's arrival, and oxytocin given from the cupboard ---
  t.care_entries.push({
    id: ulid(at(240)), patient: amina, type: 'care.vitals', department: 'maternity', at: at(240), by: 'staff-017',
    data: JSON.stringify({
      department: 'maternity', reason: 'Contractions régulières, 38 SA', systolic: 128, diastolic: 82, pulse: 96,
      urgency: 'urgent', allergies: { status: 'known', items: ['Pénicilline'] },
    }),
  })
  const oxytocin = { medicine: 'oxytocin-5iu', batch: 'OX-2703', expiry: '2027-03-31' }
  t.care_entries.push({
    id: ulid(at(45)), patient: amina, type: 'care.medicine_given', department: 'maternity', at: at(45), by: 'staff-017',
    data: JSON.stringify({
      department: 'maternity',
      medicine: { medicine: 'oxytocin-5iu', quantity: 6, batches: [{ ...oxytocin, quantity: 6, expired: false }] },
    }),
  })

  // --- stock: deliveries into the pharmacy, a cupboard refill, what was given ---
  const move = (m: Omit<StockMoveRow, 'id' | 'at' | 'patient' | 'request' | 'reason'> & Partial<StockMoveRow>, minutes: number) =>
    t.stock_moves.push({ id: ulid(at(minutes)), patient: '', request: '', reason: '', at: at(minutes), ...m })
  const delivery = (medicine: string, batch: string, expiry: string, quantity: number) =>
    move({ kind: 'correction', from_loc: '', to_loc: 'pharmacy', medicine, batch, expiry, quantity, reason: 'Livraison', by: 'staff-021' }, 2000)
  delivery('oxytocin-5iu', 'OX-2611', '2026-11-30', 6) // expired: shown, cannot leave
  delivery('oxytocin-5iu', 'OX-2703', '2027-03-31', 50)
  delivery('paracetamol-1g', 'PA-2801', '2028-01-31', 320)
  delivery('misoprostol-200', 'MI-2709', '2027-09-30', 24)
  move({ kind: 'move', from_loc: 'pharmacy', to_loc: 'maternity', ...oxytocin, quantity: 10, by: 'staff-021' }, 1000)
  move({ kind: 'move', from_loc: 'pharmacy', to_loc: 'maternity', medicine: 'paracetamol-1g', batch: 'PA-2801', expiry: '2028-01-31', quantity: 20, by: 'staff-021' }, 1000)
  move({ kind: 'move', from_loc: 'maternity', to_loc: '', ...oxytocin, quantity: 6, patient: amina, by: 'staff-017' }, 45)
  move({ kind: 'move', from_loc: 'pharmacy', to_loc: '', medicine: 'paracetamol-1g', batch: 'PA-2801', expiry: '2028-01-31', quantity: 3, patient: amina, request: para.id, by: 'staff-021' }, 15)

  // --- operating rooms ---
  t.rooms.push({ department: 'surgery', label: 'bloc-1', at: at(5000), by: 'staff-051' })
  t.rooms.push({ department: 'surgery', label: 'bloc-2', at: at(5000), by: 'staff-051' })
  t.room_cleanings.push({ id: ulid(at(500)), department: 'surgery', label: 'bloc-2', at: at(500), by: 'staff-052' })

  return t
}
