import { describe, expect, it } from 'vitest'
import { ApiError } from '../../api/client'
import { fr } from '../../i18n/fr'
import { actionError } from './actionError'

describe('the message under a failed action', () => {
  it('says the role does not allow it on no_access', () => {
    const key = actionError(new ApiError('no_access', 'Your role does not allow this.'))
    expect(fr[key]).toBe('Votre rôle ne permet pas cela ici.')
  })

  it('says the node does not answer when it is offline', () => {
    expect(actionError(new ApiError('offline', 'the node does not answer'))).toBe('error.offline')
  })

  it('asks to try again for anything else', () => {
    expect(actionError(new ApiError('error', 'Something went wrong.'))).toBe('error.unknown')
    expect(actionError(new Error('boom'))).toBe('error.unknown')
  })
})
