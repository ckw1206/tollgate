package llm

import "strconv"

// Cost returns nano-USD. Prices are micro-USD per 1M tokens, so
// tokens * micros / 1e6 = micro-USD, and * 1000 = nano-USD → tokens * micros / 1000.
//
// Cost is never negative and never wraps: negative counts are treated as zero
// and the products and sum saturate at math.MaxInt64 (see satmath.go). A
// wrapped estimate once turned a client's huge max_tokens into a negative
// reservation that bypassed budgets.
func Cost(u Usage, p Prices) int64 {
	cr, cw := p.InputMicros, p.InputMicros
	if p.CacheReadMicros != nil {
		cr = *p.CacheReadMicros
	}
	if p.CacheWriteMicros != nil {
		cw = *p.CacheWriteMicros
	}
	total := satMul(nonNeg(u.Input), nonNeg(p.InputMicros))
	total = SatAdd(total, satMul(nonNeg(u.Output), nonNeg(p.OutputMicros)))
	total = SatAdd(total, satMul(nonNeg(u.CacheRead), nonNeg(cr)))
	total = SatAdd(total, satMul(nonNeg(u.CacheWrite), nonNeg(cw)))
	return total / 1000
}

func FormatUSD(nanos int64) string {
	return strconv.FormatFloat(float64(nanos)/1e9, 'f', -1, 64)
}
