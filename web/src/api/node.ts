import { call } from './client'
import { markMock, mockNodeInfo } from './mock/node'
import type { NodeInfo, Person, SiblingState } from './types'

export const getDepartmentsStatus = (): Promise<SiblingState[]> =>
  call<SiblingState[]>('GET', '/api/departments/status')

// No route yet (#84): the facility and the post come from a mock.
export function getNodeInfo(person: Person | null): NodeInfo {
  markMock('node')
  return mockNodeInfo(person)
}
