import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, call, nodeReach, onSessionEnded } from './client'

function answer(body: unknown) {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify(body))))
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('call', () => {
  it('returns the data of a good answer', async () => {
    answer({ data: { id: 'staff-017' }, error: null })
    await expect(call('GET', '/api/session')).resolves.toEqual({ id: 'staff-017' })
  })

  it('throws the server error code', async () => {
    answer({ data: null, error: { code: 'wrong', message: 'wrong number or password' } })
    await expect(call('POST', '/api/session', { id: 'x', password: 'y' })).rejects.toMatchObject({ code: 'wrong' })
  })

  it('marks the node unreachable when it does not answer, then reachable again', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    const failure = await call('GET', '/api/session').catch((error: unknown) => error)
    expect(failure).toBeInstanceOf(ApiError)
    expect((failure as ApiError).code).toBe('offline')
    expect(nodeReach.get().reachable).toBe(false)
    expect(nodeReach.get().since).toBeInstanceOf(Date)

    answer({ data: 'ok', error: null })
    await call('POST', '/api/session/active')
    expect(nodeReach.get()).toEqual({ reachable: true, since: null })
  })

  it('treats a page that is not JSON as no answer', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('<html>proxy error</html>')))
    await expect(call('GET', '/api/session')).rejects.toMatchObject({ code: 'offline' })
  })

  it('a route this node does not have is an answer, not an outage', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('404 page not found\n', { status: 404 })))
    await expect(call('GET', '/api/shared/P1')).rejects.toMatchObject({ code: 'not_here' })
    expect(nodeReach.get().reachable).toBe(true)
  })

  it('tells the screen when the server locked or ended the session', async () => {
    const ended = vi.fn()
    const stop = onSessionEnded(ended)
    answer({ data: null, error: { code: 'locked', message: 'locked' } })
    await call('GET', '/api/session').catch(() => {})
    stop()
    expect(ended).toHaveBeenCalledOnce()
  })
})
