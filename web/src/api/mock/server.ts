import type { Person, Reply, SiblingState } from '../types'

// Answers every route when VITE_MOCK=all, so the screens run with no node.
// Invented data only.

const SIGNED_IN = 'wasl.mock.signed-in'
const person: Person = {
  id: 'staff-017',
  name: 'Salima Haddad',
  roles: [{ role: 'nurse', department: 'maternity' }],
  disabled: false,
}

const ok = <T>(data: unknown): Reply<T> => ({ data: data as T, error: null })
const fail = <T>(code: string, message: string): Reply<T> => ({ data: null, error: { code, message } })

function departments(): SiblingState[] {
  const since = new Date(Date.now() - 4 * 60_000).toISOString()
  const heard = new Date().toISOString()
  return [
    { name: 'admission', reachable: true, unreachable_since: null, last_heard: heard },
    { name: 'gateway', reachable: true, unreachable_since: null, last_heard: heard },
    { name: 'pharmacy', reachable: false, unreachable_since: since, last_heard: since },
  ]
}

export async function mockReply<T>(method: string, path: string, body?: unknown): Promise<Reply<T>> {
  const signedIn = sessionStorage.getItem(SIGNED_IN) === '1'
  const route = `${method} ${path}`
  if (route === 'POST /api/session') {
    const { password } = body as { id: string; password: string }
    if (password.length < 10) return fail('wrong', 'wrong number or password')
    sessionStorage.setItem(SIGNED_IN, '1')
    return ok(person)
  }
  if (route === 'DELETE /api/session') {
    sessionStorage.removeItem(SIGNED_IN)
    return ok('ok')
  }
  // Like the node: the banner's data needs no session.
  if (route === 'GET /api/departments/status') return ok(departments())
  if (!signedIn) return fail('signed_out', 'sign in first')
  switch (route) {
    case 'GET /api/session':
      return ok(person)
    case 'POST /api/session/active':
    case 'POST /api/session/lock':
      return ok('ok')
    default:
      return fail('not_found', `no mock for ${route}`)
  }
}
