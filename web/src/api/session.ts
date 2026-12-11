import { call } from './client'
import type { Person } from './types'

export const getSession = (): Promise<Person> => call<Person>('GET', '/api/session')

export const signIn = (id: string, password: string): Promise<Person> =>
  call<Person>('POST', '/api/session', { id, password })

// The server counts only POST, PUT and DELETE as activity (docs/staff.md).
export const keepActive = (): Promise<string> => call<string>('POST', '/api/session/active')

export const lockSession = (): Promise<string> => call<string>('POST', '/api/session/lock')

export const signOut = (): Promise<string> => call<string>('DELETE', '/api/session')
