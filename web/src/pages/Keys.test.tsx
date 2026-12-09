import { describe, expect, it } from 'vitest'
import { keyStatus, STATUS_OPTIONS } from './Keys'
import type { ApiKey } from '../types'

function k(over: Partial<ApiKey>): ApiKey {
  return {
    id: 'k1',
    key_prefix: 'tg-abc12345',
    alias: 'a',
    user_id: 'u1',
    group_id: 'g1',
    models: [],
    budget_type: 'unlimited',
    budget_nanos: 0,
    spend_nanos: 0,
    reserved_nanos: 0,
    budget_reset_at: null,
    rpm_limit: null,
    tpm_limit: null,
    expires_at: null,
    revoked_at: null,
    rotated_at: null,
    last_used_at: null,
    created_at: '2026-01-01T00:00:00Z',
    ...over,
  }
}

describe('keyStatus', () => {
  it('classifies all four states and precedence', () => {
    const now = Date.parse('2026-06-01T00:00:00Z')
    expect(keyStatus(k({ revoked_at: '2026-05-01T00:00:00Z' }), now)).toBe('revoked')
    expect(keyStatus(k({ expires_at: '2026-05-01T00:00:00Z' }), now)).toBe('expired')
    expect(keyStatus(k({ rotated_at: '2026-05-01T00:00:00Z' }), now)).toBe('rotating')
    expect(keyStatus(k({}), now)).toBe('active')
    // revoked wins over expired
    expect(keyStatus(k({ revoked_at: '2026-05-01T00:00:00Z', expires_at: '2026-04-01T00:00:00Z' }), now)).toBe('revoked')
    // grace-expired rotated key reports expired
    expect(keyStatus(k({ rotated_at: '2026-05-01T00:00:00Z', expires_at: '2026-05-02T00:00:00Z' }), now)).toBe('expired')
  })

  it('pins filter option values to keyStatus states plus all sentinel', () => {
    expect(STATUS_OPTIONS.map((o) => o.value)).toEqual(['all', 'active', 'rotating', 'expired', 'revoked'])
    const now = Date.parse('2026-06-01T00:00:00Z')
    const states = [
      keyStatus(k({}), now),
      keyStatus(k({ rotated_at: '2026-05-01T00:00:00Z' }), now),
      keyStatus(k({ expires_at: '2026-05-01T00:00:00Z' }), now),
      keyStatus(k({ revoked_at: '2026-05-01T00:00:00Z' }), now),
    ]
    expect(STATUS_OPTIONS.slice(1).map((o) => o.value)).toEqual(states)
  })
})
