import type { Language } from '../../i18n/dates'
import { isolate } from '../../i18n/isolate'
import type { Department } from '../types'

// Values the backend does not give yet (#84), in French and Arabic. Invented.

type Both = Record<Language, string>

// --- staff names: a node outside the gateway cannot list staff ---
const STAFF: Record<string, { name: string; doctor?: boolean }> = {
  'staff-001': { name: 'Y. Hamdi' },
  'staff-002': { name: 'M. Zerrouki' },
  'staff-011': { name: 'K. Benali', doctor: true },
  'staff-017': { name: 'S. Haddad' },
  'staff-021': { name: 'L. Mansouri' },
  'staff-031': { name: 'R. Touati' },
  'staff-032': { name: 'S. Brahimi', doctor: true },
  'staff-041': { name: 'W. Kaci' },
  'staff-051': { name: 'N. Ferhat', doctor: true },
  'staff-052': { name: 'O. Saidi' },
}

export function mockStaffName(id: string, language: Language): string {
  const found = STAFF[id]
  if (!found) return isolate(id)
  if (!found.doctor) return isolate(found.name)
  return language === 'ar' ? `د. ${isolate(found.name)}` : `Dr ${found.name}`
}

// --- blood group: not in the patient record yet ---
const GROUPS = ['O+', 'A+', 'O+', 'B+', 'O−', 'A−', 'AB+', 'O+']

export function mockBloodGroup(patient: string): string {
  // The end of a ULID is its random part: the same at every reload of the mock.
  let n = 0
  for (const c of patient.slice(-16)) n = (n * 31 + c.charCodeAt(0)) % 9973
  return GROUPS[n % GROUPS.length]
}

// --- medicine names and units: requests carry an id and a number ---
interface Medicine {
  name: Both
  short: Both // for a list: "Acide tranexamique · 2 amp."
  unit: Record<Language, { one: string; many: string; short: string }>
}

const AMPOULE = { fr: { one: 'ampoule', many: 'ampoules', short: 'amp.' }, ar: { one: 'أمبولة', many: 'أمبولات', short: 'أمبولة' } }
const TABLET = { fr: { one: 'comprimé', many: 'comprimés', short: 'cp.' }, ar: { one: 'قرص', many: 'أقراص', short: 'قرص' } }
const VIAL = { fr: { one: 'flacon', many: 'flacons', short: 'fl.' }, ar: { one: 'قارورة', many: 'قارورات', short: 'قارورة' } }

const MEDICINES: Record<string, Medicine> = {
  'oxytocin-5iu': { name: { fr: 'Oxytocine 5 UI', ar: 'أوكسيتوسين 5 وحدات' }, short: { fr: 'Oxytocine', ar: 'أوكسيتوسين' }, unit: AMPOULE },
  'tranexamic-acid-1g': { name: { fr: 'Acide tranexamique 1 g', ar: 'حمض الترانيكساميك 1 غ' }, short: { fr: 'Acide tranexamique', ar: 'حمض الترانيكساميك' }, unit: AMPOULE },
  'paracetamol-1g': { name: { fr: 'Paracétamol 1 g', ar: 'باراسيتامول 1 غ' }, short: { fr: 'Paracétamol', ar: 'باراسيتامول' }, unit: TABLET },
  'misoprostol-200': { name: { fr: 'Misoprostol 200 µg', ar: 'ميزوبروستول 200 مكغ' }, short: { fr: 'Misoprostol', ar: 'ميزوبروستول' }, unit: TABLET },
  'cefazolin-2g': { name: { fr: 'Céfazoline 2 g', ar: 'سيفازولين 2 غ' }, short: { fr: 'Céfazoline 2 g', ar: 'سيفازولين 2 غ' }, unit: VIAL },
  'iron-sucrose-100mg': { name: { fr: 'Fer injectable 100 mg', ar: 'حديد بالحقن 100 مغ' }, short: { fr: 'Fer injectable', ar: 'حديد بالحقن' }, unit: AMPOULE },
}

export function mockMedicineName(id: string, language: Language, short = false): string {
  const found = MEDICINES[id]
  if (!found) return id
  return short ? found.short[language] : found.name[language]
}

export function mockMedicineUnit(id: string, quantity: number, language: Language, short = false): string {
  const unit = MEDICINES[id]?.unit[language]
  if (!unit) return String(quantity)
  return `${quantity} ${short ? unit.short : quantity > 1 ? unit.many : unit.one}`
}

// --- phone extensions of the departments, for "call them" ---
const PHONES: Record<Department, string> = {
  admission: '2110',
  maternity: '2120',
  laboratory: '2150',
  pharmacy: '2140',
  radiology: '2160',
  surgery: '2170',
  gateway: '1200',
}

export const mockPhone = (department: Department): string => PHONES[department]
