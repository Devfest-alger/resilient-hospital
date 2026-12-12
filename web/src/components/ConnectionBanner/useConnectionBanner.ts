import { useRef, useState, useSyncExternalStore } from 'react'
import { useQuery } from '@tanstack/react-query'
import { nodeReach } from '../../api/client'
import { getAgreement, getHospitals } from '../../api/network'
import { getDepartmentsStatus } from '../../api/node'
import type { SiblingState } from '../../api/types'
import { currentBanner, type BannerState, type HospitalsReach } from './bannerState'

const FIRST_MS = 1000
const MAX_MS = 15_000

interface Banner {
  state: BannerState
  acknowledge: () => void
}

const reachKey = (siblings: SiblingState[] | undefined): string =>
  (siblings ?? []).map((s) => `${s.name}:${s.reachable}`).join(',')

// Polls every second, slowing to 15 s while nothing changes (spec.md §9).
// `withHospitals`: on the gateway, also say when the other hospitals are cut
// off (mocked until #9).
export function useConnectionBanner(withHospitals = false): Banner {
  const node = useSyncExternalStore(nodeReach.subscribe, nodeReach.get)
  const delay = useRef(FIRST_MS)
  const seen = useRef('')

  const { data: siblings, dataUpdatedAt } = useQuery({
    queryKey: ['departments-status'],
    queryFn: getDepartmentsStatus,
    refetchInterval: (query) => {
      const reach = reachKey(query.state.data)
      delay.current = reach === seen.current ? Math.min(delay.current * 2, MAX_MS) : FIRST_MS
      seen.current = reach
      return delay.current
    },
  })

  const hospitals = useQuery({ queryKey: ['hospitals'], queryFn: getHospitals, enabled: withHospitals, refetchInterval: 15_000 })
  const agreement = useQuery({ queryKey: ['agreement'], queryFn: getAgreement, enabled: withHospitals, refetchInterval: 15_000 })
  const reach: HospitalsReach | undefined = hospitals.data && {
    reachable: hospitals.data.map((h) => h.reachable),
    since: hospitals.data.map((h) => h.unreachable_since).filter((s): s is string => s !== null).sort()[0] ?? null,
    lastAgreed: agreement.data?.last_at ?? null,
  }
  const now = currentBanner(node, siblings, withHospitals ? reach : undefined)
  const isDown = now.kind !== 'none'
  const [wasDown, setWasDown] = useState(isDown)
  const [backAt, setBackAt] = useState<Date | null>(null)
  if (isDown !== wasDown) {
    setWasDown(isDown)
    setBackAt(isDown ? null : new Date(dataUpdatedAt))
  }

  const state: BannerState = now.kind === 'none' && backAt ? { kind: 'back', at: backAt } : now
  return { state, acknowledge: () => setBackAt(null) }
}
