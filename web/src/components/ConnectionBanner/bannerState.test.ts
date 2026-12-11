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
