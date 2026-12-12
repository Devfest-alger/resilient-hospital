import type { Language } from '../i18n/dates'
import { call } from './client'
import { markMock, mockNodeInfo } from './mock/node'
import type { NodeInfo, Person, SiblingState } from './types'

export const getDepartmentsStatus = (): Promise<SiblingState[]> =>
  call<SiblingState[]>('GET', '/api/departments/status')

// No route yet (#84): the facility and the post come from a mock, in the
// screen's language.
export function getNodeInfo(person: Person | null, language: Language = 'fr'): NodeInfo {
  markMock('node')
  return mockNodeInfo(person, language)
}
