import { call } from './client'
import type { Account, AccountIn } from './types'

// Gateway node only, for the administrator.

export const listStaff = (): Promise<Account[]> => call<Account[]>('GET', '/api/staff')

// An empty password keeps the current one. 409 `conflict`: the account is disabled, or no admin would remain.
export const saveAccount = (account: AccountIn): Promise<string> => call<string>('POST', '/api/staff', account)

export const disableAccount = (id: string): Promise<string> =>
  call<string>('POST', `/api/staff/${encodeURIComponent(id)}/disable`)
