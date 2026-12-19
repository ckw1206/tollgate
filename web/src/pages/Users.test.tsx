import { describe, expect, it } from 'vitest'
import { signInMethod, userStatus } from './Users'

describe('userStatus', () => {
  it('disabled wins, then pending, then active', () => {
    expect(userStatus({ pending: true, disabled: true })).toBe('disabled')
    expect(userStatus({ pending: true, disabled: false })).toBe('pending')
    expect(userStatus({ pending: false, disabled: false })).toBe('active')
  })
})

describe('signInMethod', () => {
  it('names the ways an account can sign in', () => {
    expect(signInMethod({ has_password: true, google_linked: false })).toBe('Password')
    expect(signInMethod({ has_password: true, google_linked: true })).toBe('Password + Google')
    expect(signInMethod({ has_password: false, google_linked: true })).toBe('Google')
  })
})
