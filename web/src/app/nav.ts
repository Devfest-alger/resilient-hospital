import type { Person } from '../api/types'
import type { TextKey } from '../i18n/fr'

// The tabs under the top bar (#38): the screens a person reaches from their
// post. Figma draws them for the administrator (S10a, S10b: "Journal d'audit ·
// Comptes du personnel · Réseau"); the other posts follow the same pattern.
// One screen only: no tabs.
export interface Tab {
  to: string
  label: TextKey
}

export function tabsFor(person: Person | null): Tab[] {
  const first = person?.roles[0]
  if (!first) return []
  const roles = new Set(person!.roles.map((r) => r.role))
  switch (first.department) {
    case 'maternity':
    case 'surgery':
      return [
        { to: '/', label: 'nav.worklist' },
        { to: '/patients', label: 'nav.patients' },
        { to: '/beds', label: 'nav.beds' },
        { to: '/transfers', label: 'nav.transfers' },
        { to: '/paper', label: 'nav.paper' },
      ]
    case 'admission':
      return [
        { to: '/', label: 'nav.patients' },
        { to: '/beds', label: 'nav.beds' },
      ]
    case 'pharmacy':
      return [
        { to: '/', label: 'nav.inbox' },
        { to: '/stock', label: 'nav.stock' },
      ]
    case 'gateway':
      return roles.has('administrator')
        ? [
            { to: '/audit', label: 'nav.audit' },
            { to: '/staff', label: 'nav.staff' },
            { to: '/hospitals', label: 'nav.hospitals' },
            { to: '/', label: 'nav.network' },
          ]
        : roles.has('guard_director')
          ? [
              { to: '/', label: 'nav.network' },
              { to: '/transfers', label: 'nav.transfers' },
            ]
          : []
    default:
      return []
  }
}
