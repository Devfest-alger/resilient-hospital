import type { Reply } from '../types'
import type { QueueView, SharedAllergy, SharedEntry, SharedView } from '../shared'
import { mockHospitals } from './network'
import type { Tables } from './tables'

// The shared file for VITE_MOCK=all (#43). On a node it lives in the
// gateway's agreement store, not in node.db, so here it is kept in memory.
// As in the demo story, the other hospitals are cut off: what this hospital
// shares waits ("waiting") and is never shown as agreed.

type File = { id: string; access: string[]; entries: SharedEntry[] }
const files = new Map<string, File>()
let position = 412

const ok = (data: unknown): Reply<unknown> => ({ data, error: null })
const fail = (code: string, message: string): Reply<unknown> => ({ data: null, error: { code, message } })
const secs = (minutes: number) => Math.floor(Date.now() / 1000) - minutes * 60

function entry(fields: Partial<SharedEntry> & Pick<SharedEntry, 'type' | 'hospital' | 'author' | 'label'>): SharedEntry {
  position += 1
  return {
    position,
    entry_id: `E${position}`,
    created_at: secs(0),
    version: 1,
    receivers: ['A', 'C'],
    answer: fields.label === 'agreed' ? 'accepted' : fields.label === 'to_check' ? 'disputed' : fields.label === 'rejected' ? 'rejected' : 'waiting',
    readable: true,
    ...fields,
  }
}

// A first file, for the first patient of the seed: opened by A before the
// cut, a remark from C to check.
function seedFile(db: Tables, patient: string): File | undefined {
  const first = db.patients[0]
  if (!first || first.id !== patient) return undefined
  const file: File = {
    id: 'F7A3E21C9',
    access: ['A', 'C'],
    entries: [
      entry({ type: 'opening', hospital: 'A', author: 'staff-011', label: 'agreed', state: 'current', created_at: secs(80), text: '' }),
      entry({ type: 'summary', hospital: 'A', author: 'staff-011', label: 'agreed', state: 'current', created_at: secs(70), text: 'Grossesse suivie, allergie à la pénicilline.' }),
      entry({ type: 'remark', hospital: 'C', author: 'staff-c-07', label: 'to_check', state: 'disputed', created_at: secs(25), text: 'Groupe sanguin déterminé en 2024 : une seule détermination.' }),
    ],
  }
  files.set(patient, file)
  return file
}

function view(file: File): SharedView {
  const disputed = file.entries.some((e) => e.state === 'disputed')
  const allergies: SharedAllergy[] = disputed
    ? [
        { name: 'pénicilline', entry_id: file.entries[1].entry_id, hospital: 'A', disputed: false },
        { name: 'aucune déclarée', entry_id: file.entries[2].entry_id, hospital: 'C', disputed: true },
      ]
    : [{ name: 'pénicilline', entry_id: file.entries[1].entry_id, hospital: 'A', disputed: false }]
  return { file_id: file.id, access: file.access, allergies, disputed, last_confirmed_at: secs(20), entries: file.entries }
}

const othersAway = () => mockHospitals().every((h) => !h.reachable)

export function sharedReply(db: Tables, method: string, path: string, body: Record<string, unknown>, who: string): Reply<unknown> | null {
  let m = path.match(/^\/api\/shared\/([^/]+)$/)
  if (method === 'GET' && m) {
    const file = files.get(m[1]) ?? seedFile(db, m[1])
    return file ? ok(view(file)) : fail('not_found', 'no shared file')
  }
  m = path.match(/^\/api\/shared\/([^/]+)\/(entries|access|settle)$/)
  if (method === 'POST' && m) {
    const [, patient, action] = m
    let file = files.get(patient) ?? seedFile(db, patient)
    if (!file) {
      // Sharing opens the file first.
      file = { id: `F${patient.slice(-8)}`, access: ['A', 'C'], entries: [] }
      files.set(patient, file)
      file.entries.push(entry({ type: 'opening', hospital: 'A', author: who, label: othersAway() ? 'waiting' : 'agreed', text: '' }))
    }
    const label = othersAway() ? 'waiting' : 'agreed'
    let added: SharedEntry
    if (action === 'access') {
      const h = String(body.hospital ?? '')
      if (!/^[A-Z]$/.test(h)) return fail('invalid', 'invalid: hospital')
      added = entry({ type: 'access_grant', hospital: 'A', author: who, label, text: h })
      if (label === 'agreed') file.access = [...new Set([...file.access, h])]
    } else if (action === 'settle') {
      if (!String(body.text ?? '').trim()) return fail('invalid', 'invalid: text required')
      for (const e of file.entries) if (e.type === 'summary' || e.state === 'disputed') e.state = 'replaced'
      added = entry({ type: 'summary', hospital: 'A', author: who, label, state: 'current', text: String(body.text) })
    } else {
      const type = String(body.type ?? '')
      if (!['summary', 'care_event', 'remark', 'transfer'].includes(type)) return fail('invalid', 'invalid: type')
      if (!String(body.text ?? '').trim()) return fail('invalid', 'invalid: text required')
      if (type === 'summary') for (const e of file.entries) if (e.type === 'summary' && e.state === 'current') e.state = 'replaced'
      added = entry({ type, hospital: 'A', author: who, label, state: label === 'agreed' ? 'current' : undefined, text: String(body.text) })
    }
    file.entries.push(added)
    // 200 once agreed, 202 while waiting: the screen reads the answer.
    return ok({ entry_id: added.entry_id, position: added.position, answer: added.answer })
  }
  if (method === 'GET' && path === '/api/network/status') {
    return ok(mockHospitals().map((h) => ({ name: h.letter, reachable: h.reachable, last_seen: h.last_heard ?? '0001-01-01T00:00:00Z', waiting: h.waiting })))
  }
  if (method === 'GET' && path === '/api/network/queue') {
    const waiting = [...files.values()].flatMap((f) => f.entries.filter((e) => e.label === 'waiting').map((e) => ({ f, e })))
    const queue: QueueView = {
      waiting: waiting.length,
      last_confirmed_at: secs(20),
      entries: waiting.map(({ f, e }) => ({ entry_id: e.entry_id, file_id: f.id, type: e.type, queued_at: e.created_at, tries: 3, last_error: 'no majority' })),
    }
    return ok(queue)
  }
  return null
}
