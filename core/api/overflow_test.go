package api

import (
	"context"
	"testing"

	"tollgate/core/db/repo"
)

// The max_tokens overflow: with the budget exhausted, a request whose
// max_tokens wraps the int64 cost estimate negative used to be admitted, and
// leave a reservation behind. It must now be a 400 that reserves nothing.
func TestChat_OverflowingMaxTokensRefusedAndReservesNothing(t *testing.T) {
	e := newEnv(t, repo.KeyInput{BudgetType: "total", BudgetNanos: 1})
	e.db.Pool.Exec(context.Background(), `UPDATE api_keys SET spend_nanos = 1`)

	for _, mt := range []string{"922337203686", "9223372036854775807", "-5"} {
		body := `{"model":"fast","max_tokens":` + mt + `,"messages":[{"role":"user","content":"hi"}]}`
		w := e.do("POST", "/v1/chat/completions", e.raw, body)
		if w.Code != 400 {
			t.Fatalf("max_tokens=%s: want 400, got %d %s", mt, w.Code, w.Body)
		}
	}
	if len(e.records) != 0 {
		t.Fatalf("refused requests must not reach upstream or be recorded, got %d records", len(e.records))
	}
	for _, sc := range []struct{ name, id string }{{"key", e.key.ID}, {"group", e.key.GroupID}} {
		cost, tokens, err := e.srv.Cache.Reserved(context.Background(), sc.name, sc.id)
		if err != nil || cost != 0 || tokens != 0 {
			t.Fatalf("%s reservation left behind: cost=%d tokens=%d err=%v", sc.name, cost, tokens, err)
		}
	}
	// The budget is still enforced for a normal request.
	if w := e.do("POST", "/v1/chat/completions", e.raw, chatBody); w.Code != 429 {
		t.Fatalf("exhausted budget must still refuse a normal request, got %d", w.Code)
	}
}

// Same refusal when the scope enforces TPM rather than a budget: the token
// estimate used to wrap negative too and slip under the TPM limit.
func TestChat_OverflowingMaxTokensRefusedUnderTPMLimit(t *testing.T) {
	limit := int32(2000)
	e := newEnv(t, repo.KeyInput{TPMLimit: &limit})
	body := `{"model":"fast","max_tokens":9223372036854775807,"messages":[{"role":"user","content":"hi"}]}`
	if w := e.do("POST", "/v1/chat/completions", e.raw, body); w.Code != 400 {
		t.Fatalf("want 400, got %d %s", w.Code, w.Body)
	}
	if _, tokens, _ := e.srv.Cache.Reserved(context.Background(), "key", e.key.ID); tokens != 0 {
		t.Fatalf("TPM reservation left behind: %d", tokens)
	}
	// A max_tokens above the limit but in range is refused by TPM, not admitted.
	big := `{"model":"fast","max_tokens":100000,"messages":[{"role":"user","content":"hi"}]}`
	if w := e.do("POST", "/v1/chat/completions", e.raw, big); w.Code != 429 {
		t.Fatalf("estimate above the TPM limit must be refused with 429, got %d", w.Code)
	}
}
