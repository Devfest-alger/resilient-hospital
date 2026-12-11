import { ApiError } from '../api/client'
import type { TextKey } from './fr'

const KNOWN = ['wrong', 'wait', 'no_access', 'offline'] as const

// The server's messages are English; the screen writes its own from the code.
export function errorKey(error: unknown): TextKey {
  const code = error instanceof ApiError ? error.code : ''
  return (KNOWN as readonly string[]).includes(code) ? (`error.${code}` as TextKey) : 'error.unknown'
}
