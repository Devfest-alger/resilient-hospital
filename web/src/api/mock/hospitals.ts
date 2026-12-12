import type { HospitalsView, Invitation, JoinRequest } from '../hospitals'
import type { Reply } from '../types'

// The new-hospital routes (#182) when VITE_MOCK=all. Invented: one request
// from D, held at A's door and already signed by B. In memory only.

const ok = (data: unknown): Reply<unknown> => ({ data, error: null })
const fail = (code: string, message: string): Reply<unknown> => ({ data: null, error: { code, message } })

const view: HospitalsView = {
  version: 1,
  hospitals: ['A', 'B', 'C'],
  here: 'A',
  requests: [
    {
      id: '6b882a473c8c22dd',
      at: 'A',
      name: 'D',
      address: '10.42.4.1',
      range: '10.42.4.0/24',
      fingerprint: 'b5fbfdccb1df9885b92cb7cc9d4487c5d9045aa86f20b11dbb8bfa0c4c97f4d2',
      signed_by: ['B'],
      need: 2,
      signers: ['A', 'B', 'C'],
      state: 'pending',
    },
  ],
}

export function hospitalsReply(method: string, path: string, body: unknown, isAdmin: boolean): Reply<unknown> | null {
  if (!path.startsWith('/api/hospitals')) return null
  if (!isAdmin) return fail('no_access', 'Your role does not allow this.')
  if (method === 'GET' && path === '/api/hospitals') return ok(view)
  if (method === 'POST' && path === '/api/hospitals/invitations') {
    const name = (body as { name?: string }).name ?? ''
    if (!/^[A-Za-z0-9-]{1,64}$/.test(name)) return fail('invalid', 'a name of letters, digits and dashes, 1 to 64')
    const invitation: Invitation = { name, code: 'invented-code-' + name.toLowerCase() + '-not-valid-anywhere', expires: Math.floor(Date.now() / 1000) + 30 * 60 }
    return ok(invitation)
  }
  const m = /^\/api\/hospitals\/requests\/([^/]+)\/([^/]+)\/(approve|refuse)$/.exec(path)
  const r: JoinRequest | undefined = m ? view.requests.find((x) => x.at === decodeURIComponent(m[1]) && x.id === decodeURIComponent(m[2])) : undefined
  if (!m || !r) return fail('not_found', 'no such request')
  if (r.state !== 'pending') return fail('refused', 'join: the request is no longer pending')
  if (m[3] === 'refuse') {
    r.state = 'refused'
    return ok(r)
  }
  if ((body as { fingerprint?: string }).fingerprint !== r.fingerprint) return fail('refused', 'the request\'s list is not the one you read: check the fingerprint')
  if (!r.signed_by.includes(view.here)) r.signed_by = [...r.signed_by, view.here].sort()
  if (r.signed_by.length >= r.need) {
    Object.assign(r, { state: 'proposed', answer: 'accepted', position: 18 })
    view.version = 2
    view.hospitals = [...view.hospitals, r.name]
  }
  return ok(r)
}
