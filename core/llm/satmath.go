package llm

import "math"

// Saturating int64 arithmetic for money and token counts. Inputs reach these
// paths from clients (max_tokens) and upstreams (usage), so a wrapped multiply
// or sum would turn a huge value into a negative charge or reservation. Values
// clamp at math.MaxInt64 instead.

// SatAdd returns a+b, saturating at math.MaxInt64. Negative inputs count as
// zero: every caller sums non-negative money or token amounts, and a negative
// term must never shrink a total that a cap is checked against.
func SatAdd(a, b int64) int64 {
	a, b = nonNeg(a), nonNeg(b)
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// satMul returns a*b for non-negative a and b, saturating at math.MaxInt64.
func satMul(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a > math.MaxInt64/b {
		return math.MaxInt64
	}
	return a * b
}

// nonNeg clamps a negative count to zero: a buggy upstream can report, e.g.,
// more cached tokens than prompt tokens, and that must never refund spend.
func nonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
