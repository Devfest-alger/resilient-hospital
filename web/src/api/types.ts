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

// internal/staff: GET /api/session
export interface Person {
  id: string
  name: string
  roles: RoleIn[]
  disabled: boolean
}

// internal/feed/status.go: GET /api/departments/status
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

export interface Reply<T> {
  data: T | null
  error: { code: string; message: string } | null
}
