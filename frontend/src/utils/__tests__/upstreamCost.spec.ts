import { describe, expect, it } from 'vitest'
import { comparisonRate, usageRate } from '../billingMode'

describe('per-request API price comparison', () => {
  const row = { billing_mode: 'upstream_cost', total_cost: 0.06, actual_cost: 0.015, rate_multiplier: 9 }

  it('compares the two recorded amounts independently of group pricing', () => {
    expect(comparisonRate(row)).toBe('0.25')
    expect(comparisonRate({ ...row, actual_cost: 0.12 })).toBe('2.00')
    expect(comparisonRate({ ...row, actual_cost: 0.016 })).toBe('0.27')
    expect(usageRate({ ...row, billing_mode: 'token' })).toBe(9)
  })

  it('distinguishes free requests from missing usage and absent prices', () => {
    expect(comparisonRate({ ...row, actual_cost: 0 })).toBe('0.00')
    expect(comparisonRate({ ...row, actual_cost: 0.0001 })).toBe('<0.01')
    expect(usageRate({ ...row, total_cost: 0 })).toBeNull()
    expect(usageRate({ ...row, billing_mode: 'upstream_unmetered' })).toBeNull()
  })
})
