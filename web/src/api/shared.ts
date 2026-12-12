import { bloodGroup } from './directory'
import { markMock } from './mock/node'

// Entries of a patient's shared file that came from another hospital (S4).
// No route reads the shared file on a screen yet (#41, #42): invented here,
// and the page shows "Données simulées".
export interface SharedEntry {
  id: string
  kind: 'blood_group'
  value: string
  hospital: string // the hospital that wrote it
  written: string // the year it was written there
  received: string // when it reached this hospital (ISO)
  agreed: boolean
}

export function getSharedEntries(patient: string): SharedEntry[] {
  markMock('shared-file')
  return [
    {
      id: `shared-${patient}`,
      kind: 'blood_group',
      value: bloodGroup(patient),
      hospital: 'C',
      written: '2024',
      received: new Date(Date.now() - 45 * 60_000).toISOString(),
      agreed: true,
    },
  ]
}
