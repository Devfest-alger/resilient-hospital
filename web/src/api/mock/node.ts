import type { Language } from '../../i18n/dates'
import type { Department, NodeInfo, Person } from '../types'

// Which mocks the current page uses. The "Données simulées" tag reads it.
const sources = new Set<string>()
const listeners = new Set<() => void>()
let snapshot: readonly string[] = []

export function markMock(source: string) {
  if (sources.has(source)) return
  sources.add(source)
  snapshot = [...sources]
  queueMicrotask(() => listeners.forEach((listener) => listener()))
}

export const mockSources = {
  get: (): readonly string[] => snapshot,
  subscribe(listener: () => void): () => void {
    listeners.add(listener)
    return () => listeners.delete(listener)
  },
}

// The name of this machine, in both languages, as /api/node would give it (#84).
const HOSPITAL: Record<Language, string> = { fr: 'Hôpital A', ar: 'مستشفى A' }

const POSTS: Record<Department, Record<Language, string>> = {
  maternity: { fr: 'Poste 2 · salle de naissance', ar: 'الجهاز 2 · قاعة الولادة' },
  admission: { fr: 'Accueil des orientations', ar: 'استقبال التوجيه' },
  laboratory: { fr: 'Poste labo', ar: 'جهاز المخبر' },
  pharmacy: { fr: 'Comptoir', ar: 'الشباك' },
  radiology: { fr: 'Salle 1', ar: 'القاعة 1' },
  surgery: { fr: 'Bloc opératoire', ar: 'غرفة العمليات' },
  gateway: { fr: 'Réseau', ar: 'الشبكة' },
}

export function mockNodeInfo(person: Person | null, language: Language = 'fr'): NodeInfo {
  const department = person ? (person.roles[0]?.department ?? 'gateway') : 'maternity'
  return { hospital: HOSPITAL[language], department, post: POSTS[department][language] }
}
