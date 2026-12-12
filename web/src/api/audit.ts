import { markMock } from './mock/node'
import type { Role } from './types'

// The audit log for the administrator (S10a). No route reads it yet: the node
// writes every line (internal/audit, law 25-11 41 bis 3) but only the command
// line shows them (#38, gap 4 of #84). Invented here, with "Données
// simulées"; when a route exists, only this file changes.

export type AuditAction = 'read_denied' | 'message_sent' | 'sign_in_denied' | 'sign_in' | 'account_disabled' | 'held_linked'

export interface AuditLine {
  at: string
  who: string // a staff number, or a hospital
  role: Role | 'hospital' | 'none'
  action: AuditAction
  detail: Record<string, string>
  patient: string // a NIN, or empty: the administrator sees nothing medical
  allowed: boolean
}

export interface AuditView {
  lines: AuditLine[]
  checked: string // when the chain was last checked whole
}

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()

export async function getAudit(): Promise<AuditView> {
  markMock('audit')
  return {
    checked: ago(0),
    lines: [
      { at: ago(8), who: 'staff-002', role: 'admission_clerk', action: 'read_denied', detail: {}, patient: '', allowed: false },
      { at: ago(14), who: 'A', role: 'hospital', action: 'message_sent', detail: { to: 'B', since: '' }, patient: '', allowed: true },
      { at: ago(21), who: 'staff-044', role: 'none', action: 'sign_in_denied', detail: {}, patient: '', allowed: false },
      { at: ago(32), who: 'staff-011', role: 'doctor', action: 'sign_in', detail: { post: 'maternity' }, patient: '', allowed: true },
      { at: ago(49), who: 'staff-001', role: 'administrator', action: 'account_disabled', detail: { account: 'staff-027' }, patient: '', allowed: true },
      { at: ago(55), who: 'staff-001', role: 'administrator', action: 'held_linked', detail: { from: 'C' }, patient: '000000194031200170', allowed: true },
    ],
  }
}
