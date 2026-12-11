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

const posts: Partial<Record<Department, string>> = {
  maternity: 'Poste 2 · salle de naissance',
  admission: 'Accueil des orientations',
  gateway: "Serveur de l'établissement",
}

export function mockNodeInfo(person: Person | null): NodeInfo {
  const department = person ? (person.roles[0]?.department ?? 'gateway') : 'maternity'
  return { hospital: 'Hôpital A', department, post: posts[department] ?? 'Poste 1' }
}
