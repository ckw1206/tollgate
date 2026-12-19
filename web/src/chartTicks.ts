// Y-axis ticks for the dashboard charts. Recharts' own "nice" ticks can land on values like
// 0.0135 or 1.95M that a short label would round wrong, so the charts pass these instead:
// 0..top in 1/2/5×10^k steps, and labels exactly as precise as the step.

// niceTicks: about `intervals` equal steps from 0 to at least max. Values are integers (tokens,
// requests, nano-USD), so a step is never below 1. max <= 0 gives [0, 1].
export function niceTicks(max: number, intervals = 4): { ticks: number[]; step: number } {
  if (!(max > 0)) return { ticks: [0, 1], step: 1 }
  const raw = max / intervals
  const p = 10 ** Math.floor(Math.log10(raw))
  const step = Math.max(1, [1, 2, 5, 10].map((m) => m * p).find((s) => s >= raw * (1 - 1e-9))!)
  const n = Math.max(1, Math.ceil(max / step - 1e-9))
  return { ticks: Array.from({ length: n + 1 }, (_, i) => i * step), step }
}

const UNITS: [number, string][] = [[1e9, 'B'], [1e6, 'M'], [1e3, 'K']]

// tickLabel: v with a K/M/B suffix and as many decimals as the step needs (so adjacent ticks
// never share a label), trailing zeros dropped: 0, 500K, 1M, 1.5M; 0.002, 0.004.
export function tickLabel(v: number, step: number) {
  if (v === 0) return '0'
  const [unit, suffix] = UNITS.find(([u]) => Math.abs(v) >= u) ?? [1, '']
  const decimals = Math.min(9, Math.max(0, -Math.floor(Math.log10(step / unit) + 1e-9)))
  let s = (v / unit).toFixed(decimals)
  if (s.includes('.')) s = s.replace(/\.?0+$/, '')
  return s + suffix
}

// usdTickLabel: a nano-USD tick in dollars, for display only.
export const usdTickLabel = (nanos: number, stepNanos: number) => '$' + tickLabel(nanos / 1e9, stepNanos / 1e9)
