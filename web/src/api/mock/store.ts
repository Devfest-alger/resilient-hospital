import type {
  Account,
  Bed,
  CareView,
  Department,
  Patient,
  Person,
  Request,
  RequestKind,
  Room,
  StockLine,
  Stay,
} from '../types'

// Invented people and patients for VITE_MOCK=all. Held in memory: a reload starts again.

export const ago = (minutes: number): string => new Date(Date.now() - minutes * 60_000).toISOString().slice(0, 19) + 'Z'

// Sign in with one of these ids (any password of 10 characters or more) to see each role's screens.
export const people: Person[] = [
  { id: 'staff-017', name: 'Salima Haddad', roles: [{ role: 'nurse', department: 'maternity' }] },
  { id: 'staff-011', name: 'Karim Benali', roles: [{ role: 'doctor', department: 'maternity' }] },
  { id: 'staff-051', name: 'Nadia Ferhat', roles: [{ role: 'doctor', department: 'surgery' }] },
  { id: 'staff-052', name: 'Omar Saidi', roles: [{ role: 'nurse', department: 'surgery' }] },
  { id: 'staff-021', name: 'Lina Mansouri', roles: [{ role: 'pharmacist', department: 'pharmacy' }] },
  { id: 'staff-031', name: 'Riad Touati', roles: [{ role: 'lab_technician', department: 'laboratory' }] },
  { id: 'staff-032', name: 'Sofia Brahimi', roles: [{ role: 'lab_doctor', department: 'laboratory' }] },
  { id: 'staff-041', name: 'Walid Kaci', roles: [{ role: 'radiology_staff', department: 'radiology' }] },
  { id: 'staff-002', name: 'Meriem Zerrouki', roles: [{ role: 'admission_clerk', department: 'admission' }] },
  { id: 'staff-001', name: 'Yacine Hamdi', roles: [{ role: 'administrator', department: 'gateway' }] },
]

export function seed() {
  const patients: Patient[] = [
    {
      id: 'P01JX4A',
      name_fr: 'Amina Belkacem',
      name_ar: 'أمينة بلقاسم',
      sex: 'F',
      birth_date: '1994-03-12',
      nin: '109940312001',
      identity_confirmed: true,
      registered_at: ago(300),
      registered_by: 'staff-002',
      registered_in: 'admission',
      possible_duplicate: false,
    },
    {
      id: 'P01JX4B',
      name_fr: 'Imane Cherif',
      sex: 'F',
      approx_birth_year: 1998,
      identity_confirmed: false,
      registered_at: ago(45),
      registered_by: 'staff-017',
      registered_in: 'maternity',
      possible_duplicate: true,
    },
    {
      id: 'P01JX4C',
      name_fr: 'Imane Chérif',
      name_ar: 'إيمان شريف',
      sex: 'F',
      birth_date: '1998-07-02',
      nin: '109980702004',
      identity_confirmed: true,
      registered_at: ago(9000),
      registered_by: 'staff-002',
      registered_in: 'admission',
      possible_duplicate: false,
    },
    {
      id: 'P01JX4D',
      name_fr: 'Rachid Amrani',
      sex: 'M',
      birth_date: '1971-11-30',
      hospital_number: 'HA-2026-0412',
      identity_confirmed: true,
      registered_at: ago(600),
      registered_by: 'staff-002',
      registered_in: 'admission',
      possible_duplicate: false,
    },
  ]

  const care: Record<string, CareView> = {
    P01JX4A: {
      patient: 'P01JX4A',
      allergies: { status: 'known', items: ['Pénicilline'], by: 'staff-017', at: ago(240) },
      entries: [
        {
          type: 'care.vitals',
          department: 'maternity',
          at: ago(240),
          by: 'staff-017',
          arrival: {
            reason: 'Contractions régulières, 38 SA',
            systolic: 128,
            diastolic: 82,
            pulse: 96,
            urgency: 'urgent',
            allergies: { status: 'known', items: ['Pénicilline'] },
          },
        },
      ],
      children: [],
    },
  }

  let serial = 0
  const request = (kind: RequestKind, to: Department, extra: Partial<Request>): Request => ({
    id: `R01JX${String(++serial).padStart(2, '0')}`,
    patient: 'P01JX4A',
    patient_name: 'Amina Belkacem',
    identity_confirmed: true,
    kind,
    from: 'maternity',
    to,
    priority: 'normal',
    reason: '',
    created_at: ago(60 - serial),
    created_by: 'staff-011',
    state: 'requested',
    step: '',
    cancel_asked: false,
    worker_by: '',
    worker_at: '',
    decline_reason: '',
    received: true,
    call_them: false,
    ...extra,
  })

  const requests: Request[] = [
    request('medicine', 'pharmacy', {
      priority: 'urgent',
      reason: 'Hémorragie du post-partum',
      medicine: 'oxytocin-5iu',
      quantity: 4,
      allergies: { status: 'known', items: ['Pénicilline'] },
      received: false,
      call_them: true,
      message: 'Not received. Call them.',
    }),
    request('lab', 'laboratory', { reason: 'NFS, groupe sanguin', state: 'requested' }),
    request('lab', 'laboratory', {
      reason: 'Bilan de coagulation',
      state: 'in_progress',
      step: 'received',
      specimen: { number: 'LAB-0417', collected_at: ago(40), collector: 'staff-017' },
      worker_by: 'staff-031',
      worker_at: ago(30),
    }),
    request('imaging', 'radiology', {
      reason: 'Échographie obstétricale',
      state: 'accepted',
      worker_by: 'staff-041',
      worker_at: ago(20),
    }),
    request('medicine', 'pharmacy', {
      reason: 'Paracétamol 1 g',
      medicine: 'paracetamol-1g',
      quantity: 4,
      dispensed: 3,
      allergies: { status: 'known', items: ['Pénicilline'] },
      state: 'done',
      step: 'dispensed',
      worker_by: 'staff-021',
      worker_at: ago(15),
    }),
    request('imaging', 'radiology', { reason: 'Radio thorax', state: 'declined', decline_reason: 'Appareil en panne' }),
    request('lab', 'laboratory', { reason: 'Glycémie', state: 'cancelled' }),
    request('surgery', 'surgery', {
      priority: 'urgent',
      reason: 'Césarienne',
      state: 'in_progress',
      step: 'scheduled',
      cancel_asked: true,
      slot: { room: 'bloc-1', start: ago(-30), end: ago(-120) },
    }),
  ]

  const stays: Stay[] = [
    {
      id: 'S01JX4A',
      patient: 'P01JX4A',
      patient_name: 'Amina Belkacem',
      reason: 'Accouchement',
      opened_in: 'admission',
      responsible: 'maternity',
      opened_at: ago(250),
      opened_by: 'staff-002',
      open: true,
      closed_at: '',
      closed_by: '',
    },
  ]

  const bed = (department: Department, label: string, extra: Partial<Bed> = {}): Bed => ({
    id: `${department}-${label}`,
    department,
    label,
    state: 'free',
    patient: '',
    stay: '',
    at: ago(500),
    ...extra,
  })
  const beds: Bed[] = [
    bed('maternity', 'M1', { state: 'used', patient: 'P01JX4A', stay: 'S01JX4A', at: ago(240) }),
    bed('maternity', 'M2'),
    bed('maternity', 'M3', { state: 'to_clean', at: ago(30) }),
    bed('maternity', 'M4', { state: 'closed' }),
    bed('surgery', 'C1'),
  ]

  const rooms: Room[] = [
    { department: 'surgery', label: 'bloc-1', state: 'reserved', request: 'R01JX08' },
    { department: 'surgery', label: 'bloc-2', state: 'to_clean' },
  ]

  const line = (medicine: string, batch: string, expiry: string, quantity: number): StockLine => ({
    medicine,
    batch,
    expiry,
    quantity,
    expired: expiry < new Date().toISOString().slice(0, 10),
  })
  const stock: Record<string, StockLine[]> = {
    pharmacy: [
      line('oxytocin-5iu', 'OX-2611', '2026-11-30', 6),
      line('oxytocin-5iu', 'OX-2703', '2027-03-31', 40),
      line('paracetamol-1g', 'PA-2801', '2028-01-31', 300),
      line('misoprostol-200', 'MI-2709', '2027-09-30', 24),
    ],
    maternity: [line('oxytocin-5iu', 'OX-2703', '2027-03-31', 4), line('paracetamol-1g', 'PA-2801', '2028-01-31', 20)],
  }

  const staff: Account[] = people.map((p) => ({ ...p, disabled: false }))

  return { patients, care, requests, stays, beds, rooms, stock, staff }
}
