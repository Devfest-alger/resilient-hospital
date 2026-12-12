import { createContext, useContext, useEffect, useRef } from 'react'

// The button on the connection banner belongs to the screen under it:
// "Demandes en attente (1)" on the work list, "En attente d'accord (3)" on
// the network view. A screen sets it; the shell shows it.
export interface BannerAction {
  label: string
  onClick: () => void
}

export const BannerActionContext = createContext<(action: BannerAction | null) => void>(() => {})

// The banner changes only when the label does; a click always runs the
// screen's latest handler.
export function useBannerAction(action: BannerAction | null) {
  const set = useContext(BannerActionContext)
  const handler = useRef(action?.onClick)
  useEffect(() => {
    handler.current = action?.onClick
  })
  const label = action?.label ?? null
  useEffect(() => {
    set(label ? { label, onClick: () => handler.current?.() } : null)
  }, [set, label])
  useEffect(() => () => set(null), [set])
}
