package llm

import (
	"math"
	"strconv"
	"testing"
)

// Regression tests for the max_tokens int64-overflow finding: a client-chosen
// max_tokens wrapped the reservation estimate negative, which admitted requests
// past exhausted budgets and could pin a shared scope's reservation.

func TestParseChatRequest_RejectsOutOfRangeMaxTokens(t *testing.T) {
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		for _, v := range []string{"-1", "922337203686", strconv.FormatInt(math.MaxInt64, 10), strconv.Itoa(MaxOutputTokens + 1)} {
			body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"` + field + `":` + v + `}`
			if _, err := ParseChatRequest([]byte(body)); err == nil {
				t.Errorf("%s=%s accepted", field, v)
			}
		}
	}
}

func TestParseChatRequest_AcceptsSaneMaxTokens(t *testing.T) {
	for _, v := range []string{"0", "1", "4096", strconv.Itoa(MaxOutputTokens)} {
		body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":` + v + `}`
		if _, err := ParseChatRequest([]byte(body)); err != nil {
			t.Errorf("max_tokens=%s rejected: %v", v, err)
		}
	}
}

func TestEstimateOutputTokens_ClampsMaxTokensToContextWindow(t *testing.T) {
	mt := 1_000_000
	if got := EstimateOutputTokens(&ChatRequest{MaxTokens: &mt}, &Model{ContextWindow: 128000}); got != 128000 {
		t.Fatalf("max_tokens above the context window must clamp to it, got %d", got)
	}
}

func TestEstimate_NeverNegativeEvenIfParseIsBypassed(t *testing.T) {
	// Defence in depth: the estimate must stay non-negative even for a value
	// that ParseChatRequest would have refused.
	m := &Model{Prices: Prices{InputMicros: 2_500_000, OutputMicros: 10_000_000}}
	for _, mt := range []int{922337203686, math.MaxInt64} {
		cost, tokens := Estimate(&ChatRequest{MaxTokens: &mt, Messages: []Message{{Parts: []Part{{Text: "hi"}}}}}, m)
		if cost < 0 || tokens < 0 {
			t.Fatalf("max_tokens=%d: negative estimate cost=%d tokens=%d", mt, cost, tokens)
		}
	}
}

func TestCost_SaturatesInsteadOfWrapping(t *testing.T) {
	p := Prices{InputMicros: 2_500_000, OutputMicros: 10_000_000}
	got := Cost(Usage{Output: 922337203686}, p)
	if got <= 0 {
		t.Fatalf("overflowing usage must saturate positive, got %d", got)
	}
	if want := int64(math.MaxInt64 / 1000); got != want {
		t.Fatalf("got %d, want saturated %d", got, want)
	}
}

func TestCost_NegativeUsageCountsAsZero(t *testing.T) {
	// A buggy upstream (cached > prompt) must never produce a negative charge.
	p := Prices{InputMicros: 2_500_000, OutputMicros: 10_000_000}
	if got := Cost(Usage{Input: -1000, Output: 500}, p); got != 5_000_000 {
		t.Fatalf("got %d, want only the output charge 5_000_000", got)
	}
}

func TestUsageTokens_SaturatesInsteadOfWrapping(t *testing.T) {
	u := Usage{Input: math.MaxInt64, Output: math.MaxInt64}
	if got := u.Tokens(); got != math.MaxInt64 {
		t.Fatalf("Tokens must saturate at MaxInt64, got %d", got)
	}
}

func TestSatAdd_Boundaries(t *testing.T) {
	for _, c := range []struct{ a, b, want int64 }{
		{1, 2, 3},
		{math.MaxInt64 - 1, 1, math.MaxInt64},
		{math.MaxInt64, 1, math.MaxInt64},
		{math.MaxInt64, math.MaxInt64, math.MaxInt64},
		{5, -1, 5}, // negative terms count as zero, never shrink the total
		{-5, 3, 3},
	} {
		if got := SatAdd(c.a, c.b); got != c.want {
			t.Errorf("SatAdd(%d, %d) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}
