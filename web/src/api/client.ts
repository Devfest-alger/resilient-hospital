import { mockReply } from './mock/server'
import type { Reply } from './types'

export const isMockAll = import.meta.env.VITE_MOCK === 'all'

// `data` is set only on the 409s that carry it: `exists` (the patient) and `decide` (the open requests).
export class ApiError extends Error {
  readonly code: string
  readonly data: unknown

  constructor(code: string, message: string, data: unknown = null) {
    super(message)
    this.code = code
    this.data = data
  }
}

// Whether this page can reach its own node. Read by the red banner.
export interface NodeReach {
  reachable: boolean
  since: Date | null
}

let reach: NodeReach = { reachable: true, since: null }
const reachListeners = new Set<() => void>()
const endedListeners = new Set<() => void>()

function setReach(reachable: boolean) {
  if (reachable === reach.reachable) return
  reach = { reachable, since: reachable ? null : new Date() }
  reachListeners.forEach((listener) => listener())
}

export const nodeReach = {
  get: (): NodeReach => reach,
  subscribe(listener: () => void): () => void {
    reachListeners.add(listener)
    return () => reachListeners.delete(listener)
  },
}

// The server ended or locked the session: the screen locks.
export function onSessionEnded(listener: () => void): () => void {
  endedListeners.add(listener)
  return () => endedListeners.delete(listener)
}

async function send<T>(method: string, path: string, body?: unknown): Promise<Reply<T>> {
  if (isMockAll) return mockReply<T>(method, path, body)
  const response = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers: body === undefined ? {} : { 'Content-Type': body instanceof Blob ? body.type : 'application/json' },
    body: body === undefined || body instanceof Blob ? body : JSON.stringify(body),
  })
  const text = await response.text()
  try {
    return JSON.parse(text) as Reply<T>
  } catch {
    // The node's own 404 for a route it does not have (Go answers in plain
    // text): the node did answer, so it is reachable. A department node does
    // not pass the shared file's routes to its gateway yet (#43).
    if (response.status === 404) return { data: null, error: { code: 'not_here', message: 'not on this node' } }
    // Any other page that is not JSON (a proxy's error page): no answer.
    throw new Error('not JSON')
  }
}

export async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  let reply: Reply<T>
  try {
    reply = await send<T>(method, path, body)
  } catch {
    setReach(false)
    throw new ApiError('offline', 'the node does not answer')
  }
  setReach(true)
  if (reply.error) {
    if (reply.error.code === 'locked' || reply.error.code === 'signed_out') {
      endedListeners.forEach((listener) => listener())
    }
    throw new ApiError(reply.error.code, reply.error.message, reply.data)
  }
  return reply.data as T
}
