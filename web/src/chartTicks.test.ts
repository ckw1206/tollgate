import { describe, expect, it } from 'vitest'
import { niceTicks, tickLabel, usdTickLabel } from './chartTicks'

const labels = (max: number, usd = false) => {
  const { ticks, step } = niceTicks(max)
  return ticks.map((t) => (usd ? usdTickLabel(t, step) : tickLabel(t, step)))
}

describe('niceTicks', () => {
  it('covers max in 1/2/5 steps', () => {
    expect(niceTicks(2_600_000)).toEqual({ ticks: [0, 1e6, 2e6, 3e6], step: 1e6 })
    expect(niceTicks(1234).ticks).toEqual([0, 500, 1000, 1500])
    expect(niceTicks(100).ticks).toEqual([0, 50, 100])
  })
  it('never steps below 1 (integer values)', () => {
    expect(niceTicks(3).ticks).toEqual([0, 1, 2, 3])
    expect(niceTicks(1).ticks).toEqual([0, 1])
  })
  it('handles an all-zero series', () => {
    expect(niceTicks(0).ticks).toEqual([0, 1])
  })
})

describe('tick labels', () => {
  it('abbreviates counts without rounding a tick onto its neighbour', () => {
    expect(labels(2_600_000)).toEqual(['0', '1M', '2M', '3M'])
    expect(labels(1234)).toEqual(['0', '500', '1K', '1.5K'])
    expect(labels(7_300_000)).toEqual(['0', '2M', '4M', '6M', '8M'])
  })
  it('formats nano-USD as exact dollars', () => {
    expect(labels(18_000_000, true)).toEqual(['$0', '$0.005', '$0.01', '$0.015', '$0.02'])
    expect(labels(4_700_000, true)).toEqual(['$0', '$0.002', '$0.004', '$0.006'])
    expect(labels(2.6e9, true)).toEqual(['$0', '$1', '$2', '$3'])
    expect(labels(1300e9, true)).toEqual(['$0', '$500', '$1K', '$1.5K'])
    expect(labels(75_000, true)).toEqual(['$0', '$0.00002', '$0.00004', '$0.00006', '$0.00008'])
  })
})
