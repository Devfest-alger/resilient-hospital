import { useEffect, useRef, useState } from 'react'
import { step } from './engine'
import type { SimState } from './model'
import { template } from './templates'

// Runs the sandbox's clock (#164). The network you build is kept in this
// browser (localStorage), so a reload does not lose it; packets in flight are
// not kept.
const KEY = 'wasl.sandbox'

function saved(): SimState {
  try {
    const raw = localStorage.getItem(KEY)
    if (raw) {
      const { nodes, links, counter } = JSON.parse(raw) as Pick<SimState, 'nodes' | 'links' | 'counter'>
      if (Array.isArray(nodes) && Array.isArray(links)) return { ...template('empty'), nodes, links, counter: Number(counter) || 0 }
    }
  } catch {
    // a broken save starts from the template
  }
  return template('three')
}

export function useSimulation() {
  const [state, setState] = useState<SimState>(saved)
  const [playing, setPlaying] = useState(true)
  const [speed, setSpeed] = useState(1)
  const last = useRef<number | null>(null)

  useEffect(() => {
    if (!playing) {
      last.current = null
      return
    }
    let frame = 0
    const tick = (now: number) => {
      // At most 100 ms of real time per frame, so a hidden tab does not jump.
      const dt = last.current === null ? 0 : Math.min(100, now - last.current)
      last.current = now
      if (dt > 0) setState((s) => step(s, dt * speed))
      frame = requestAnimationFrame(tick)
    }
    frame = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(frame)
  }, [playing, speed])

  useEffect(() => {
    localStorage.setItem(KEY, JSON.stringify({ nodes: state.nodes, links: state.links, counter: state.counter }))
  }, [state.nodes, state.links, state.counter])

  return { state, setState, playing, setPlaying, speed, setSpeed }
}
