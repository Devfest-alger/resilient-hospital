import type { AuditLine } from '../../api/audit'

// The filters of S10a (#38): Figma 156:2694. Patient by NIN (digits only,
// spaces ignored), person, action, decision.
export interface AuditFilter {
  nin: string
  who: string // '' for all
  action: string // '' for all
  decision: '' | 'allowed' | 'denied'
}

export function filterAudit(lines: AuditLine[], f: AuditFilter): AuditLine[] {
  const nin = f.nin.replace(/\D/g, '')
  return lines.filter(
    (l) =>
      (!nin || l.patient.includes(nin)) &&
      (!f.who || l.who === f.who) &&
      (!f.action || l.action === f.action) &&
      (!f.decision || (f.decision === 'allowed') === l.allowed),
  )
}
