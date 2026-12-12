import { describe, expect, it } from 'vitest'
import type { AgreementStatus, Hospital } from '../../api/network'
import { agreementSummary } from './network'

const status: AgreementStatus = {
  voters: ['A', 'B', 'C'],
  leader: null,
  alone_since: '2026-12-11T13:05:00Z',
  last_position: 412,
  last_at: '2026-12-11T13:04:00Z',
  this_post: 'up_to_date',
}
const hospital = (reachable: boolean): Hospital => ({
  letter: 'B',
  name: { fr: 'Hôpital', ar: 'مستشفى' },
  kind: { fr: 'CHU', ar: 'مستشفى جامعي' },
  reachable,
  unreachable_since: null,
  last_heard: null,
  waiting: 0,
})

describe('the agreement section of S9', () => {
  it('cannot agree alone: 1 of 3, and 2 are needed', () => {
    expect(agreementSummary(status, [hospital(false), hospital(false)])).toEqual({ reachable: 1, majority: 2, canAgree: false })
  })

  it('agrees with one other hospital', () => {
    expect(agreementSummary(status, [hospital(true), hospital(false)]).canAgree).toBe(true)
  })
})
