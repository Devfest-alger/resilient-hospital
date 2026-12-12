import { call } from './client'
import { markMock } from './mock/node'
import { mockAgreement, mockHeld, mockWaiting, type Hospital, type QueuedEntry } from './mock/network'
import { getNetworkQueue, type SharedType } from './shared'

// What S9 shows about other hospitals and the agreement between them. The
// other hospitals (#9) and the agreement queue (#42) come from the gateway;
// what has no route yet is invented, marks the page "Données simulées" and
// names the issue it waits for.

export type { AgreementStatus, HeldEntry, Hospital, QueuedEntry } from './mock/network'

// GET /api/network/status: internal/network/status Peer.
interface Peer {
  name: string
  reachable: boolean
  last_seen: string // the zero time: never since the gateway started
  waiting: number
}

// The kinds of the demo's hospitals, from the Figma identity page.
const KIND: Record<string, { fr: string; ar: string }> = {
  A: { fr: 'EPH', ar: 'عمومي' },
  B: { fr: 'EHS', ar: 'متخصص' },
  C: { fr: 'CHU', ar: 'جامعي' },
}

const letter = (name: string) => (/^[A-Z]$/.test(name) ? name : (name.split(/[-_ ]/).pop() ?? name).toUpperCase())
const seen = (iso: string) => (!iso || iso.startsWith('0001-') ? null : iso)

// Other hospitals: reachable, last heard, messages waiting for each (#9).
export async function getHospitals(): Promise<Hospital[]> {
  const peers = await call<Peer[]>('GET', '/api/network/status')
  return peers.map((p) => {
    const l = letter(p.name)
    return {
      letter: l,
      name: { fr: `Hôpital ${l}`, ar: `مستشفى ${l}` },
      kind: KIND[l] ?? { fr: '', ar: '' },
      reachable: p.reachable,
      unreachable_since: p.reachable ? null : seen(p.last_seen),
      last_heard: seen(p.last_seen),
      waiting: p.waiting,
    }
  })
}

const TYPE: Record<string, { fr: string; ar: string }> = {
  summary: { fr: 'Résumé', ar: 'ملخص' },
  care_event: { fr: 'Soin', ar: 'علاج' },
  remark: { fr: 'Remarque', ar: 'ملاحظة' },
  transfer: { fr: 'Transfert', ar: 'تحويل' },
  lab: { fr: 'Résultat', ar: 'نتيجة' },
  imaging: { fr: 'Compte rendu', ar: 'تقرير' },
  access_grant: { fr: 'Accès donné', ar: 'منح الوصول' },
  opening: { fr: 'Ouverture du dossier', ar: 'فتح الملف' },
}
const hhmm = (secs: number) => new Date(secs * 1000).toLocaleTimeString('fr-DZ', { hour: '2-digit', minute: '2-digit', timeZone: 'Africa/Algiers' })

// Entries signed here, waiting for the hospitals' agreement (#42):
// GET /api/network/queue on the gateway. The administrator sees the type and
// the file number, never the patient.
export async function getAgreementQueue(): Promise<QueuedEntry[]> {
  const queue = await getNetworkQueue()
  return queue.entries.map((q) => {
    const type = TYPE[q.type as SharedType] ?? { fr: q.type, ar: q.type }
    return {
      id: q.entry_id,
      title: { fr: `${type.fr} · dossier ${q.file_id}`, ar: `${type.ar} · الملف ${q.file_id}` },
      detail: { fr: `Signé à ${hhmm(q.queued_at)} · partira au retour`, ar: `وُقّع على الساعة ${hhmm(q.queued_at)} · يُرسل عند العودة` },
    }
  })
}

// Incoming entries held for a person to decide (#14).
export async function getHeld() {
  markMock('held')
  return mockHeld()
}

// Who votes, the leader, the last agreed entry (#39, gap 10 of #84).
export async function getAgreement() {
  markMock('agreement')
  return mockAgreement()
}

// Requests still waiting for each department of this hospital (#84).
export async function getWaiting() {
  markMock('waiting')
  return mockWaiting()
}
