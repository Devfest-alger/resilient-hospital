import { describe, expect, it } from 'vitest'
import type { SiblingState } from '../../api/types'
import { currentBanner } from './bannerState'

const up = { reachable: true, since: null }
const sibling = (name: SiblingState['name'], since: string | null): SiblingState => ({
  name,
  reachable: since === null,
  unreachable_since: since,
  last_heard: since,
})

describe('currentBanner', () => {
  it('shows nothing when the node and every department answer', () => {
    expect(currentBanner(up, [sibling('admission', null), sibling('pharmacy', null)])).toEqual({ kind: 'none' })
  })

  it('shows nothing before the first status arrives', () => {
    expect(currentBanner(up, undefined)).toEqual({ kind: 'none' })
  })

  it('says saving is impossible when this node does not answer, whatever the departments say', () => {
    const since = new Date('2026-12-11T13:05:00Z')
    expect(currentBanner({ reachable: false, since }, [sibling('pharmacy', '2026-12-11T13:00:00Z')])).toEqual({
      kind: 'nosave',
      since,
    })
  })

  it('names the departments that are down and keeps the earliest time', () => {
    const state = currentBanner(up, [
      sibling('admission', null),
      sibling('pharmacy', '2026-12-11T13:10:00Z'),
      sibling('laboratory', '2026-12-11T13:05:00Z'),
    ])
    expect(state).toEqual({
      kind: 'department',
      since: new Date('2026-12-11T13:05:00Z'),
      down: ['pharmacy', 'laboratory'],
    })
  })

  it('says sharing is down when the gateway is, whatever else is down', () => {
    const state = currentBanner(up, [
      sibling('pharmacy', '2026-12-11T13:00:00Z'),
      sibling('gateway', '2026-12-11T13:05:00Z'),
    ])
    expect(state).toEqual({ kind: 'gateway', since: new Date('2026-12-11T13:05:00Z') })
  })
})

describe('currentBanner on the gateway (#87)', () => {
  const cut = { reachable: [false, false], since: '2026-12-11T13:05:00Z', lastAgreed: '2026-12-11T13:04:00Z' }

  it('says the other hospitals are cut when none answers', () => {
    expect(currentBanner(up, [sibling('pharmacy', null)], cut)).toEqual({
      kind: 'hospitals',
      since: new Date(cut.since),
      lastAgreed: new Date(cut.lastAgreed),
    })
  })

  it('says nothing while one other hospital still answers', () => {
    expect(currentBanner(up, [sibling('pharmacy', null)], { ...cut, reachable: [false, true] })).toEqual({ kind: 'none' })
  })

  it('puts a department of this hospital first', () => {
    expect(currentBanner(up, [sibling('pharmacy', '2026-12-11T13:00:00Z')], cut).kind).toBe('department')
  })

  it('never says it for a post that does not talk to other hospitals', () => {
    expect(currentBanner(up, [sibling('pharmacy', null)])).toEqual({ kind: 'none' })
  })
})
