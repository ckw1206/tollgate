import { describe, expect, it } from 'vitest'
import { userStatus } from './Users'

describe('userStatus', () => {
  it('disabled wins, then pending, then active', () => {
    expect(userStatus({ pending: true, disabled: true })).toBe('disabled')
    expect(userStatus({ pending: true, disabled: false })).toBe('pending')
    expect(userStatus({ pending: false, disabled: false })).toBe('active')
  })
})
