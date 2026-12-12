import type { Department, Reply, SiblingState } from '../types'
import { db, hospitalReply } from './hospital'
import { hospitalsReply } from './hospitals'
import { toPerson } from './read'
import { ago } from './seed'

// Answers every route when VITE_MOCK=all, so the screens run with no node.
// Invented data only. Each staff number in seed.ts signs in with its role,
// with any password of 10 characters or more.

const SIGNED_IN = 'wasl.mock.signed-in'

// The mock's one sibling that does not answer, as if it were stopped.
const DOWN: Department = 'pharmacy'
const DOWN_FOR_MINUTES = 4

const ok = <T>(data: unknown): Reply<T> => ({ data: data as T, error: null })
const fail = <T>(code: string, message: string): Reply<T> => ({ data: null, error: { code, message } })

function signedIn() {
  const row = db.staff.find((s) => s.id === sessionStorage.getItem(SIGNED_IN) && s.disabled === 0)
  return row ? toPerson(row) : null
}

// feed/status.go: every sibling of this node. Reachability lives in the
// node's memory; "last heard" is kept in the cursors table. In the mock the
// machine is whoever signs in: before that, nothing is shown as down, so a
// banner never claims a department "came back" because someone signed in.
// The care departments lose the pharmacy; the gateway loses the other
// hospitals instead (api/mock/network.ts), as on S9.
function departments(self: Department | null): SiblingState[] {
  const all: Department[] = ['gateway', 'admission', 'maternity', 'laboratory', 'pharmacy', 'radiology', 'surgery']
  return all
    .filter((name) => name !== self)
    .map((name) => {
      const cursor = db.cursors.find((c) => c.sibling === name)
      const down = self !== null && self !== 'gateway' && name === DOWN
      return {
        name,
        reachable: !down,
        unreachable_since: down ? ago(DOWN_FOR_MINUTES) : null,
        last_heard: down ? (cursor?.heard_at ?? null) : ago(0),
      }
    })
    .sort((a, b) => a.name.localeCompare(b.name))
}

export async function mockReply<T>(method: string, path: string, body?: unknown): Promise<Reply<T>> {
  const person = signedIn()
  const route = `${method} ${path}`
  if (route === 'POST /api/session') {
    const { id, password } = body as { id: string; password: string }
    const row = db.staff.find((s) => s.id === id.trim().toLowerCase() && s.disabled === 0)
    if (!row || password.length < 10) return fail('wrong', 'wrong number or password')
    sessionStorage.setItem(SIGNED_IN, row.id)
    return ok(toPerson(row))
  }
  if (route === 'DELETE /api/session') {
    sessionStorage.removeItem(SIGNED_IN)
    return ok('ok')
  }
  // Like the node: the banner's data needs no session.
  if (route === 'GET /api/departments/status') return ok(departments(person?.roles[0]?.department ?? null))
  if (!person) return fail('signed_out', 'sign in first')
  switch (route) {
    case 'GET /api/session':
      return ok(person)
    case 'POST /api/session/active':
    case 'POST /api/session/lock':
      return ok('ok')
    default:
      return (hospitalsReply(method, path, body, person.roles.some((r) => r.role === 'administrator')) ??
        hospitalReply(method, path, body, { id: person.id, department: person.roles[0].department })) as Reply<T>
  }
}
