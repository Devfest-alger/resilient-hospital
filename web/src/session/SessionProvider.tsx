import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { onSessionEnded } from '../api/client'
import { getSession, keepActive, lockSession, signIn, signOut } from '../api/session'
import type { Person } from '../api/types'

const IDLE_MS = 10 * 60_000
const PING_MS = 30_000
const ACTIVITY = ['keydown', 'input', 'pointerdown', 'pointermove', 'wheel'] as const

type Status = 'loading' | 'signed-out' | 'signed-in' | 'locked'

interface SessionValue {
  status: Status
  person: Person | null
  lockedAt: Date | null
  signIn: (id: string, password: string) => Promise<void>
  unlock: (password: string) => Promise<void>
  switchPerson: () => Promise<void>
}

const SessionContext = createContext<SessionValue | null>(null)

export function SessionProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<Status>('loading')
  const [person, setPerson] = useState<Person | null>(null)
  const [lockedAt, setLockedAt] = useState<Date | null>(null)
  const current = useRef<Status>('loading')
  const lastActive = useRef(0)
  const lastPing = useRef(0)

  const move = useCallback((next: Status) => {
    current.current = next
    setStatus(next)
  }, [])

  useEffect(() => {
    getSession().then(
      (p) => {
        setPerson(p)
        move('signed-in')
      },
      () => move('signed-out'),
    )
  }, [move])

  const lock = useCallback(() => {
    if (current.current !== 'signed-in') return
    setLockedAt(new Date())
    move('locked')
    lockSession().catch(() => {})
  }, [move])

  useEffect(() => onSessionEnded(lock), [lock])

  // The clock, not one long timer: a sleeping machine stops timers.
  useEffect(() => {
    if (status !== 'signed-in') return
    lastActive.current = lastPing.current = Date.now()
    const active = () => {
      const now = Date.now()
      if (now - lastActive.current >= IDLE_MS) return lock()
      lastActive.current = now
      if (now - lastPing.current >= PING_MS) {
        lastPing.current = now
        keepActive().catch(() => {})
      }
    }
    ACTIVITY.forEach((kind) => document.addEventListener(kind, active, { passive: true }))
    const clock = setInterval(() => {
      if (Date.now() - lastActive.current >= IDLE_MS) lock()
    }, 1000)
    return () => {
      ACTIVITY.forEach((kind) => document.removeEventListener(kind, active))
      clearInterval(clock)
    }
  }, [status, lock])

  const value = useMemo<SessionValue>(
    () => ({
      status,
      person,
      lockedAt,
      async signIn(id, password) {
        const p = await signIn(id, password)
        setPerson(p)
        move('signed-in')
      },
      async unlock(password) {
        if (!person) return
        await signIn(person.id, password)
        move('signed-in')
      },
      async switchPerson() {
        await signOut().catch(() => {})
        location.replace(location.pathname)
      },
    }),
    [status, person, lockedAt, move],
  )

  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>
}

export function useSession(): SessionValue {
  const value = useContext(SessionContext)
  if (!value) throw new Error('useSession outside SessionProvider')
  return value
}
