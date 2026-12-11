// The JSON the Go node sends and reads. Paths are under internal/.
// Times are RFC3339 strings. An empty string means "not yet" where the Go field is a plain string.

export type Department = 'admission' | 'maternity' | 'laboratory' | 'pharmacy' | 'radiology' | 'surgery' | 'gateway'

export type Role =
  | 'nurse'
  | 'doctor'
  | 'admission_clerk'
  | 'lab_technician'
  | 'lab_doctor'
  | 'pharmacist'
  | 'radiology_staff'
  | 'guard_director'
  | 'administrator'

export interface RoleIn {
  role: Role
  department: Department
}

// staff/session.go: GET /api/session
export interface Person {
  id: string
  name: string
  roles: RoleIn[]
}

// staff/staff.go: GET /api/staff
export interface Account extends Person {
  disabled: boolean
}

export interface AccountIn {
  id: string
  name: string
  password: string
  roles: RoleIn[]
  enable: boolean
}

// feed/status.go: GET /api/departments/status
export interface SiblingState {
  name: Department
  reachable: boolean
  unreachable_since: string | null
  last_heard: string | null
}

// Proposed in #84, mocked until the backend has it.
export interface NodeInfo {
  hospital: string
  department: Department
  post: string
}

// hospital/patients.go
export type Sex = 'F' | 'M' | 'U'

export interface Identity {
  name_fr?: string
  name_ar?: string
  sex: Sex
  birth_date?: string
  approx_age?: number
  approx_birth_year?: number
  nin?: string
  hospital_number?: string
}

export interface Patient extends Omit<Identity, 'approx_age'> {
  id: string
  identity_confirmed: boolean
  registered_at: string
  registered_by: string
  registered_in: Department
  possible_duplicate: boolean
}

export interface PatientDetail extends Patient {
  linked: Patient[]
  possible_duplicates: Patient[]
}

export interface PatientIn extends Identity {
  provisional: boolean
}

// hospital/care.go
export type AllergyStatus = 'unknown' | 'none' | 'known'
export type Urgency = 'normal' | 'urgent' | 'very_urgent'

export interface Allergies {
  status: AllergyStatus
  items?: string[]
}

export interface AllergyState extends Allergies {
  by?: string
  at?: string
}

export interface Arrival {
  reason: string
  systolic?: number
  diastolic?: number
  pulse?: number
  urgency: Urgency
  allergies: Allergies
}

// hospital/stock.go
export interface StockLine {
  medicine: string
  batch: string
  expiry: string
  quantity: number
  expired: boolean
}

export interface Given {
  medicine: string
  quantity: number
  batches: StockLine[]
}

export interface BirthIn {
  born_at: string
  sex: 'F' | 'M'
  weight_grams: number
}

export interface Child extends BirthIn {
  patient: string
}

export interface CareEntry {
  type: 'care.vitals' | 'care.medicine_given' | 'care.birth'
  department: 'maternity' | 'surgery'
  at: string
  by: string
  arrival?: Arrival
  medicine?: Given
  birth?: Child[]
}

export interface CareView {
  patient: string
  allergies: AllergyState
  entries: CareEntry[]
  mother?: string
  children: Child[]
}

// The node picks the department: the one care department here where the person may do it.
export type CareIn =
  | ({ kind: 'arrival' } & Arrival)
  | { kind: 'medicine'; medicine: string; quantity: number }
  | { kind: 'birth'; children: BirthIn[] }

// hospital/requests.go
export type RequestKind = 'lab' | 'medicine' | 'imaging' | 'surgery' | 'handover'
export type RequestState = 'requested' | 'accepted' | 'in_progress' | 'done' | 'declined' | 'cancelled'
export type Priority = 'urgent' | 'normal'

export const STEPS = {
  lab: ['collected', 'received', 'entered', 'released'],
  medicine: ['prepared', 'dispensed'],
  imaging: ['scheduled', 'arrived', 'performed', 'released'],
  surgery: ['scheduled', 'ready', 'started', 'finished'],
  handover: [],
} as const satisfies Record<RequestKind, readonly string[]>

export type Step = (typeof STEPS)[RequestKind][number]

export const READINESS = [
  'identity_checked',
  'consent',
  'allergies_read',
  'blood_available',
  'team_present',
  'room_ready',
] as const

export type ReadinessItem = (typeof READINESS)[number]

export interface Specimen {
  number: string
  collected_at: string
  collector: string
}

export interface LabValue {
  test: string
  value: string
  unit: string
}

export interface LabResult {
  values: LabValue[]
  entered_by: string
  entered_at: string
  verified_by: string
  verified_at: string
  verified_by_one_person: boolean
  one_person_reason?: string
}

export interface LabDraft {
  values: LabValue[]
  entered_by: string
  entered_at: string
}

// Released is null until the result is out; the draft is for laboratory staff only.
export interface ResultView {
  released: LabResult | null
  draft?: LabDraft
}

export interface Slot {
  room: string
  start: string
  end: string
}

export interface ImageRef {
  sha256: string
  type: 'image/png' | 'image/jpeg'
  size: number
  parts: number
}

export interface ImagingReport {
  conclusion: string
  image?: ImageRef
  written_by: string
  written_at: string
  released_by: string
  released_at: string
}

export interface ReportDraft {
  conclusion: string
  written_by: string
  written_at: string
  image?: ImageRef
}

export interface ReportView {
  released: ImagingReport | null
  draft?: ReportDraft
}

export interface Readiness {
  checked: ReadinessItem[] | null
  missing?: ReadinessItem[]
}

export interface HandoverNote {
  done: string
  watch: string
  medicines: string
  next_check: string
}

export interface Request {
  id: string
  patient: string
  patient_name: string
  identity_confirmed: boolean
  kind: RequestKind
  from: Department
  to: Department
  priority: Priority
  reason: string
  created_at: string
  created_by: string
  state: RequestState
  step: Step | ''
  cancel_asked: boolean
  worker_by: string
  worker_at: string
  decline_reason: string
  received: boolean
  call_them: boolean
  message?: string
  specimen?: Specimen
  result?: LabResult
  medicine?: string
  quantity?: number
  dispensed?: number
  allergies?: Allergies
  slot?: Slot
  report?: ImagingReport
  readiness?: Readiness
  start_reason?: string
  handover?: HandoverNote
}

export interface RequestIn {
  patient: string
  kind: RequestKind
  from?: Department
  to?: Department
  priority: Priority
  reason: string
  medicine?: string
  quantity?: number
  handover?: HandoverNote
}

// hospital/stays.go
export type BedState = 'free' | 'used' | 'to_clean' | 'closed'

export interface Bed {
  id: string
  department: Department
  label: string
  state: BedState
  patient: string
  stay: string
  at: string
}

export interface DepartmentHeard {
  name: Department
  here: boolean
  last_heard: string | null
}

export interface BedOverview {
  beds: Bed[]
  departments: DepartmentHeard[]
}

export interface Stay {
  id: string
  patient: string
  patient_name: string
  reason: string
  opened_in: Department
  responsible: Department
  opened_at: string
  opened_by: string
  open: boolean
  closed_at: string
  closed_by: string
}

export interface StayIn {
  patient: string
  reason: string
  department: Department
}

export type Decision = 'cancel' | 'keep'

// hospital/surgery.go
export type RoomState = 'free' | 'reserved' | 'in_use' | 'to_clean'

export interface Room {
  department: Department
  label: string
  state: RoomState
  request?: string
}

// hospital/stock.go
export interface Used {
  medicine: string
  used: number
}

export interface StockView {
  location: Department
  lines: StockLine[]
  used: Used[]
}

export interface CorrectionIn {
  location: Department
  medicine: string
  batch: string
  expiry: string
  delta: number
  reason: string
}

export interface MoveIn {
  to: Department
  medicine: string
  quantity: number
}

export interface Reply<T> {
  data: T | null
  error: { code: string; message: string } | null
}
