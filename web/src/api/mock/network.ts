import { formatTime, type Language } from '../../i18n/dates'
import { isolate } from '../../i18n/isolate'
import type { Department } from '../types'
import { db } from './hospital'
import { ago } from './seed'

// The network part of S9 that has no route yet: other hospitals (#9), held
// entries (#14), the agreement queue (#42) and its status (#39, gap 10 of
// #84). Invented, in French and Arabic.

type Both = Record<Language, string>

export interface Hospital {
  letter: string // the hospital's name in the signed list: A, B, C
  name: Both
  kind: Both // EHS, CHU…
  reachable: boolean
  unreachable_since: string | null
  last_heard: string | null
  waiting: number
}

export interface HeldEntry {
  id: string
  title: Both
  why: Both
}

export interface QueuedEntry {
  id: string
  title: Both
  detail: Both
}

export interface AgreementStatus {
  voters: string[]
  leader: string | null
  alone_since: string | null
  last_position: number
  last_at: string
  this_post: 'up_to_date' | 'catching_up'
}

const CUT_MINUTES = 20

export function mockHospitals(): Hospital[] {
  const since = ago(CUT_MINUTES)
  return [
    { letter: 'B', name: { fr: 'Hôpital B', ar: 'مستشفى B' }, kind: { fr: 'EHS', ar: 'متخصص' }, reachable: false, unreachable_since: since, last_heard: since, waiting: 3 },
    { letter: 'C', name: { fr: 'Hôpital C', ar: 'مستشفى C' }, kind: { fr: 'CHU', ar: 'جامعي' }, reachable: false, unreachable_since: since, last_heard: since, waiting: 3 },
  ]
}

export function mockHeld(): HeldEntry[] {
  return [
    {
      id: 'H1',
      title: { fr: 'Lier deux dossiers partagés : 7F3A-21C9 et 9B10-6D2E', ar: `ربط ملفين مشتركين: ${isolate('7F3A-21C9')} و${isolate('9B10-6D2E')}` },
      why: { fr: "Lier deux dossiers attend l'accord des hôpitaux", ar: 'ربط ملفين ينتظر موافقة المستشفيات' },
    },
  ]
}

export function mockQueue(): QueuedEntry[] {
  const at = (minutes: number) => new Date(Date.now() - minutes * 60_000)
  const time = (d: Date) => formatTime(d)
  return [
    {
      id: 'Q1',
      title: { fr: 'Résumé · dossier 7F3A-21C9', ar: `ملخص · الملف ${isolate('7F3A-21C9')}` },
      detail: { fr: `Signé par Hôpital A à ${time(at(15))} · partira au retour`, ar: `وقّعه مستشفى A على الساعة ${time(at(15))} · يُرسل عند العودة` },
    },
    {
      id: 'Q2',
      title: { fr: 'Résultat · dossier 7F3A-21C9', ar: `نتيجة · الملف ${isolate('7F3A-21C9')}` },
      detail: { fr: `Libéré à ${time(at(4))} · partira au retour`, ar: `صدرت على الساعة ${time(at(4))} · تُرسل عند العودة` },
    },
    {
      id: 'Q3',
      title: { fr: 'Remarque · dossier 2C91-B04E', ar: `ملاحظة · الملف ${isolate('2C91-B04E')}` },
      detail: { fr: `Signée à ${time(at(14))} · partira au retour`, ar: `وُقّعت على الساعة ${time(at(14))} · تُرسل عند العودة` },
    },
  ]
}

export function mockAgreement(): AgreementStatus {
  return {
    voters: ['A', 'B', 'C'],
    leader: null,
    alone_since: ago(CUT_MINUTES),
    last_position: 412,
    last_at: ago(CUT_MINUTES + 1),
    this_post: 'up_to_date',
  }
}

// Requests still waiting for each department: asked, and not yet received
// by it. Worked out from the mock's rows; a node would answer this (#84).
export function mockWaiting(): Partial<Record<Department, number>> {
  const out: Partial<Record<Department, number>> = {}
  for (const r of db.requests) {
    if (r.state !== 'requested') continue
    const ack = db.acks.find((a) => a.reader === r.to_dept && a.source === r.created_source)
    if ((ack?.after ?? 0) < r.created_seq) {
      const to = r.to_dept as Department
      out[to] = (out[to] ?? 0) + 1
    }
  }
  return out
}
