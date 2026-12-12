import { useSearchParams } from 'react-router'

// Under 900 px (phones and portrait tablets, #146) a list screen shows one
// pane at a time:
// the list, or the selected row's detail. Both live in the URL, ?r= for the
// selection and &v=detail for the pane, so switching the language keeps them
// and the phone's own back button returns to the list. Wider screens show both
// panes and never add &v=.
export const PHONE = '(max-width: 899px)'

export type Pane = 'list' | 'detail'

export function usePane() {
  const [params, setParams] = useSearchParams()
  const pane: Pane = params.get('v') === 'detail' ? 'detail' : 'list'

  // A copy of the current parameters with some changed: the router keeps
  // anything else in the URL.
  const write = (change: (next: URLSearchParams) => void, replace: boolean) => {
    const next = new URLSearchParams(params)
    change(next)
    setParams(next, { replace })
  }

  // Up and Down: move the selection, stay on the list.
  const select = (id: string) => write((next) => next.set('r', id), true)

  // A click or Enter: under 900 px, open the detail as a new history entry, so
  // the phone's back button returns to the list.
  const open = (id: string) => {
    const phone = window.matchMedia(PHONE).matches
    write((next) => {
      next.set('r', id)
      if (phone) next.set('v', 'detail')
    }, !phone)
  }

  const back = () => write((next) => next.delete('v'), true)

  return { params, pane, select, open, back }
}
