// One row type per SQLite table of a node, with exactly its columns, as
// internal/store/store.go creates them. The mock keeps its data in these rows
// and builds every answer from them the way the Go code does (read.ts), so a
// screen cannot tell the mock from a real node.
//
// SQLite STRICT types: TEXT is a string, INTEGER a number. Flags are 0 or 1.
// "Not set" is an empty string, never null. JSON columns hold JSON text.

// --- Migration 1: events and feeds ---

export interface MetaRow {
  key: string
  value: string
}

// This node's own events, numbered from 1 in each life of the node.
export interface EventRow {
  seq: number
  id: string
  type: string
  at: string
  by: string
  to: string // JSON array of department names
  subject: string
  data: string // JSON
}

// Events read from the other nodes of the hospital.
export interface ReceivedRow extends EventRow {
  source: string
  received_at: string
}

// How far this node has read each sibling's feed.
export interface CursorRow {
  sibling: string
  source: string
  next: number
  heard_at: string
}

// How far each sibling has read this node's feed: "Sent" becomes "Received".
export interface AckRow {
  reader: string
  source: string
  after: number
  at: string
}

// --- Migration 2: staff accounts ---

export interface StaffRow {
  id: string
  name: string
  hash: string // Argon2id hash of the password
  roles: string // JSON array of {role, department}
  disabled: number
}

export interface SignInTryRow {
  id: string
  tries: number
  last: number // Unix seconds
}

// --- Migration 3: patients ---

export interface PatientRow {
  id: string
  name_fr: string
  name_ar: string
  norm_fr: string // as compared: see normalize in read.ts
  norm_ar: string
  sex: 'F' | 'M' | 'U'
  birth_date: string // empty when only an age is known
  birth_year: number
  nin: string
  hospital_number: string
  confirmed: number
  registered_at: string
  registered_by: string
  registered_in: string
}

// Two records of one person. Undoing a link keeps the row, with linked = 0.
export interface PatientLinkRow {
  a: string // a < b
  b: string
  linked: number
  at: string
  by: string
}

// --- Migration 4 and 7: requests between departments ---

// Every request event, as received. The request is worked out from them.
export interface RequestEventRow {
  id: string // the event's ID
  request: string
  type: string
  department: string // who wrote it
  life: number
  seq: number
  source: string
  at: string
  by: string
  data: string // JSON
}

export interface RequestRow {
  id: string
  patient: string
  kind: string
  from_dept: string
  to_dept: string
  priority: 'urgent' | 'normal'
  reason: string
  created_at: string
  created_by: string
  created_source: string
  created_seq: number
  state: string
  step: string
  cancel_asked: number
  worker_by: string
  worker_at: string
  decline_reason: string
  details: string // JSON: what depends on the kind (migration 7)
}

// --- Migration 5: stays and beds ---

export interface StayEventRow {
  id: string
  stay: string
  type: string
  department: string
  at: string
  by: string
  data: string // JSON
}

export interface StayRow {
  id: string
  patient: string
  reason: string
  opened_in: string
  responsible: string
  opened_at: string
  opened_by: string
  open: number
  closed_at: string
  closed_by: string
}

// A bed's ID starts with its department, its only writer.
export interface BedRow {
  id: string
  department: string
  label: string
  state: 'free' | 'used' | 'to_clean' | 'closed'
  patient: string
  stay: string
  at: string
}

// --- Migration 6: care records and stock ---

// Every recorded care fact. Never changed or deleted.
export interface CareEntryRow {
  id: string
  patient: string
  type: string
  department: string
  at: string
  by: string
  data: string // JSON
}

export interface NewbornRow {
  child: string
  mother: string
  born_at: string
  sex: string
  weight_grams: number
}

// Every stock change. from_loc empty: added by a correction. to_loc empty: to
// a patient, or removed by a correction.
export interface StockMoveRow {
  id: string
  kind: 'move' | 'correction'
  from_loc: string
  to_loc: string
  medicine: string
  batch: string
  expiry: string
  quantity: number // always > 0
  patient: string
  request: string
  reason: string
  at: string
  by: string
}

// --- Migration 7: laboratory ---

export interface LabDraftRow {
  id: string
  request: string
  data: string // JSON {values, entered_by, entered_at}
  at: string
  by: string
}

// --- Migration 8: radiology ---

export interface ImagingDraftRow {
  id: string
  request: string
  conclusion: string
  at: string
  by: string
}

// One image in parts, named by the SHA-256 of its bytes.
export interface ImagePartRow {
  request: string
  sha256: string
  part: number
  parts: number
  type: string
  size: number
  data: string // a BLOB in SQLite; the mock keeps no image bytes
  at: string
}

// --- Migration 9: operating rooms ---

export interface RoomRow {
  department: string
  label: string
  at: string
  by: string
}

export interface RoomCleaningRow {
  id: string
  department: string
  label: string
  at: string
  by: string
}

// Every table of a node's node.db.
export interface Tables {
  meta: MetaRow[]
  events: EventRow[]
  received: ReceivedRow[]
  cursors: CursorRow[]
  acks: AckRow[]
  staff: StaffRow[]
  sign_in_tries: SignInTryRow[]
  patients: PatientRow[]
  patient_links: PatientLinkRow[]
  request_events: RequestEventRow[]
  requests: RequestRow[]
  stay_events: StayEventRow[]
  stays: StayRow[]
  beds: BedRow[]
  care_entries: CareEntryRow[]
  newborns: NewbornRow[]
  stock_moves: StockMoveRow[]
  lab_drafts: LabDraftRow[]
  imaging_drafts: ImagingDraftRow[]
  image_parts: ImagePartRow[]
  rooms: RoomRow[]
  room_cleanings: RoomCleaningRow[]
}
