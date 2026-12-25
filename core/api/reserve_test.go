package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"tollgate/core/cache"
	"tollgate/core/db/repo"
	"tollgate/core/llm"
)

// Tests for in-flight reservations (#23, #28).
//
// The defect these cover: admit() reads only committed spend, which finish()
// writes after upstream completes. N concurrent requests therefore all admit
// against the same pre-spend counter. Before this change none of the tests
// below existed, which is why both bugs shipped.

// blockingProvider holds every request inside upstream until released, so
// concurrent admits are genuinely in flight together — the condition the old
// code got wrong. Without this, a fast fake provider finishes before the next
// request admits and the race never reproduces.
type blockingProvider struct {
	entered chan struct{}
	release chan struct{}
	usage   llm.Usage
}

func newBlockingProvider(usage llm.Usage) *blockingProvider {
	return &blockingProvider{entered: make(chan struct{}, 128), release: make(chan struct{}), usage: usage}
}

func (b *blockingProvider) Chat(context.Context, *llm.Model, *llm.ChatRequest) (*llm.Result, error) {
	b.entered <- struct{}{}
	<-b.release
	return &llm.Result{Body: []byte(`{"id":"x","choices":[]}`), Usage: b.usage}, nil
}

func (b *blockingProvider) ChatStream(ctx context.Context, m *llm.Model, r *llm.ChatRequest, emit func([]byte) error) (llm.Usage, error) {
	b.entered <- struct{}{}
	<-b.release
	return b.usage, nil
}

func (b *blockingProvider) Embed(context.Context, *llm.Model, []byte) (*llm.Result, error) {
	b.entered <- struct{}{}
	<-b.release
	return &llm.Result{Body: []byte(`{"data":[]}`), Usage: b.usage}, nil
}

// releaseAll lets every held request through.
func (b *blockingProvider) releaseAll() { close(b.release) }

// budgetAndTPM caps a key on both reserved dimensions, with room for any single request.
func budgetAndTPM() repo.KeyInput {
	limit := int32(1_000_000)
	return repo.KeyInput{BudgetType: "total", BudgetNanos: 100_000_000, TPMLimit: &limit}
}

// setProvider swaps the provider used by the "fast" model.
func (e *env) setProvider(p llm.Provider) {
	reg := llm.NewRegistry(map[string]llm.Provider{"openai": p})
	reg.Replace([]*llm.Model{
		{ID: "11111111-1111-1111-1111-111111111111", Name: "fast", Provider: "openai",
			Prices: llm.Prices{InputMicros: 2_500_000, OutputMicros: 10_000_000}, ContextWindow: 128000},
	})
	e.srv.Registry = reg
}

// TestAdmit_ConcurrentRequestsDoNotOvershoot is the acceptance test of #23
// (budget) and #28 (TPM).
//
// A key whose limit fits exactly one request opens N concurrent requests.
// Every one must be admitted or refused on the reservation, and the total
// admitted must never exceed what the limit allows.
func TestAdmit_ConcurrentRequestsDoNotOvershoot(t *testing.T) {
	// Each request uses 1000 in + 500 out = 1500 tokens. At 2.5M/10M micros per
	// 1M tokens that costs (1000*2_500_000 + 500*10_000_000)/1000 = 7_500_000 nanos.
	tpm := int32(2000)
	for name, in := range map[string]repo.KeyInput{
		"budget": {BudgetType: "total", BudgetNanos: 11_250_000}, // 1.5 requests' worth
		"TPM":    {TPMLimit: &tpm},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, in)
			bp := newBlockingProvider(llm.Usage{Input: 1000, Output: 500})
			e.setProvider(bp)
			// max_tokens pins the estimate to the actual usage, so the
			// arithmetic above is exact rather than heuristic.
			body := `{"model":"fast","max_tokens":500,"messages":[{"role":"user","content":"` + strings.Repeat("x", 4000) + `"}]}`

			const n = 8
			codes := make(chan int, n)
			for range n {
				go func() { codes <- e.do("POST", "/v1/chat/completions", e.raw, body).Code }()
			}
			// Hold every admitted request inside upstream until all n are
			// decided, so they are genuinely in flight together.
			admitted := 0
			for range n {
				select {
				case <-bp.entered:
					admitted++
				case code := <-codes:
					if code != 429 {
						t.Errorf("refused with %d, want 429", code)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("a request was neither admitted nor refused")
				}
			}
			bp.releaseAll()
			if admitted != 1 {
				t.Fatalf("%d requests admitted against a limit fitting 1", admitted)
			}
			if code := <-codes; code != 200 {
				t.Fatalf("the admitted request got %d", code)
			}
		})
	}
}

// TestAdmit_ReservationReleasedOnSuccess: after a request finishes, the
// in-flight reservation must be gone. A lingering reservation would slowly
// strand the scope's budget.
//
// The request's actual cost is deliberately NOT held against the cap: the
// recorder commits it within ~2s, and holding it too would double-count every
// committed request. See core/cache.Settle.
func TestAdmit_ReservationReleasedOnSuccess(t *testing.T) {
	e := newEnv(t, budgetAndTPM())
	ctx := context.Background()

	if w := e.do("POST", "/v1/chat/completions", e.raw, chatBody); w.Code != 200 {
		t.Fatalf("baseline %d %s", w.Code, w.Body)
	}
	cost, tokens, err := e.srv.Cache.Reserved(ctx, "key", e.key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cost != 0 || tokens != 0 {
		t.Fatalf("in-flight reservation leaked after success: cost=%d tpm=%d", cost, tokens)
	}
	held, _, err := e.srv.Cache.Held(ctx, "key", e.key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if held != 0 {
		t.Fatalf("nothing should remain held after a settled request, got %d", held)
	}
}

// TestAdmit_ReservationReleasedOnUpstreamError: a failed upstream call still
// occupied in-flight budget, and must not keep occupying it.
func TestAdmit_ReservationReleasedOnUpstreamError(t *testing.T) {
	e := newEnv(t, budgetAndTPM())
	e.prov.err = &llm.UpstreamError{Status: 503, Message: "overloaded"}
	ctx := context.Background()

	if w := e.do("POST", "/v1/chat/completions", e.raw, chatBody); w.Code != 503 {
		t.Fatalf("expected 503, got %d %s", w.Code, w.Body)
	}
	if cost, tokens, _ := e.srv.Cache.Reserved(ctx, "key", e.key.ID); cost != 0 || tokens != 0 {
		t.Fatalf("reservation leaked after upstream error: cost=%d tpm=%d", cost, tokens)
	}
}

// TestAdmit_ReservationReleasedOnBadRequest: the 400 path returns before
// finish(), so only the deferred release prevents a leak. This is the path
// most likely to be forgotten.
func TestAdmit_ReservationReleasedOnBadRequest(t *testing.T) {
	e := newEnv(t, budgetAndTPM())
	e.prov.err = llm.ErrBadRequest
	ctx := context.Background()

	if w := e.do("POST", "/v1/chat/completions", e.raw, chatBody); w.Code != 400 {
		t.Fatalf("expected 400, got %d %s", w.Code, w.Body)
	}
	if cost, tokens, _ := e.srv.Cache.Reserved(ctx, "key", e.key.ID); cost != 0 || tokens != 0 {
		t.Fatalf("reservation leaked after bad request (never reached upstream): cost=%d tpm=%d", cost, tokens)
	}
}

// TestAdmit_ReservationReleasedOnClientDisconnect: the client goes away while
// the request is genuinely IN FLIGHT, and the reservation must be released.
//
// This asserts the reservation is actually held at the moment of disconnect
// (otherwise the test would pass vacuously against a build that never reserves
// at all, which is how the original bug went unnoticed).
func TestAdmit_ReservationReleasedOnClientDisconnect(t *testing.T) {
	e := newEnv(t, budgetAndTPM())
	bp := newBlockingProvider(llm.Usage{Input: 1000, Output: 500})
	e.setProvider(bp)
	ctx := context.Background()

	r := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"fast","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	r.Header.Set("Authorization", "Bearer "+e.raw)

	// Cancel the client's context while the provider is parked: a real
	// mid-flight disconnect.
	cctx, cancel := context.WithCancel(r.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.h.ServeHTTP(&failingWriter{ResponseRecorder: httptest.NewRecorder()}, r.WithContext(cctx))
	}()

	select {
	case <-bp.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("request never reached upstream")
	}
	// Precondition: the request is in flight and its budget IS reserved, so a
	// later zero is meaningful rather than vacuous.
	if cost, _, _ := e.srv.Cache.Reserved(ctx, "key", e.key.ID); cost == 0 {
		t.Fatal("precondition: expected an in-flight reservation while parked upstream")
	}
	cancel()
	bp.releaseAll()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("request did not finish after disconnect")
	}

	if cost, tokens, _ := e.srv.Cache.Reserved(ctx, "key", e.key.ID); cost != 0 || tokens != 0 {
		t.Fatalf("reservation leaked after client disconnect mid-flight: cost=%d tpm=%d", cost, tokens)
	}
}

// TestAdmit_ReservationReleasedAfterClientLeft: r.Context() is dead once the
// client disconnects, which is exactly when a reservation is most likely to be
// stranded. The release must not run on it.
func TestAdmit_ReservationReleasedAfterClientLeft(t *testing.T) {
	e := newEnv(t, budgetAndTPM())
	ctx, leave := context.WithCancel(context.Background())
	e.prov.during = func(context.Context) { leave() }
	e.prov.err = llm.ErrBadRequest // skips finish(): only the deferred release can free the estimate
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(chatBody)).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer "+e.raw)
	e.h.ServeHTTP(httptest.NewRecorder(), r)
	if ctx.Err() == nil {
		t.Fatal("precondition: the request never reached the provider")
	}
	if cost, tokens, err := e.srv.Cache.Reserved(context.Background(), "key", e.key.ID); err != nil || cost != 0 || tokens != 0 {
		t.Fatalf("reservation leaked after the client left: cost=%d tpm=%d err=%v", cost, tokens, err)
	}
}

// TestAdmit_NoReservationLeakUnderChurn hammers the admit path and asserts the
// in-flight reservation returns to zero once every request has finished. A
// leak here would not fail a single request; it would slowly strand budget
// until the scope could no longer serve anything.
func TestAdmit_NoReservationLeakUnderChurn(t *testing.T) {
	e := newEnv(t, repo.KeyInput{BudgetType: "total", BudgetNanos: 10_000_000_000})
	ctx := context.Background()

	const rounds = 40
	var wg sync.WaitGroup
	for range rounds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(chatBody))
			r.Header.Set("Authorization", "Bearer "+e.raw)
			e.h.ServeHTTP(w, r)
		}()
	}
	wg.Wait()

	// Every request settled, so nothing may remain in flight.
	cost, tokens, err := e.srv.Cache.Reserved(ctx, "key", e.key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cost != 0 || tokens != 0 {
		t.Fatalf("in-flight reservation leaked under churn: cost=%d tpm=%d", cost, tokens)
	}
}

// TestAdmit_RefusalHoldsNothing: a refusal must release what earlier scopes and
// the refusing scope itself reserved within the SAME request, or a rejected
// request permanently consumes budget it never used.
//
// The key (the tightest scope) has a budget and a TPM limit with room, so both
// are reserved before the group refuses.
func TestAdmit_RefusalHoldsNothing(t *testing.T) {
	for _, tc := range []struct{ limit, set, code string }{
		{"budget", `budget_type='total', budget_nanos=1`, "budget_exceeded"},
		{"TPM", `budget_type='total', budget_nanos=100000000, tpm_limit=1`, "rate_limit_exceeded"},
		{"RPM", `budget_type='total', budget_nanos=100000000, tpm_limit=1000000, rpm_limit=1`, "rate_limit_exceeded"},
	} {
		t.Run(tc.limit, func(t *testing.T) {
			e := newEnv(t, budgetAndTPM())
			ctx := context.Background()
			at := time.Now().Truncate(time.Minute).Add(45 * time.Second)
			e.srv.Now = func() time.Time { return at }
			if _, err := e.db.Pool.Exec(ctx, `UPDATE groups SET `+tc.set+` WHERE id=$1`, e.key.GroupID); err != nil {
				t.Fatal(err)
			}
			if _, err := e.srv.Cache.HitRPM(ctx, "group", e.key.GroupID, at); err != nil { // the one request RPM allows
				t.Fatal(err)
			}
			w := e.do("POST", "/v1/chat/completions", e.raw, chatBody)
			if w.Code != 429 || errCode(t, w) != tc.code || !strings.Contains(w.Body.String(), "group") {
				t.Fatalf("want 429 %s from the group, got %d %s", tc.code, w.Code, w.Body)
			}
			if retry := w.Header().Get("Retry-After"); tc.code == "rate_limit_exceeded" && retry != "15" {
				t.Fatalf("Retry-After=%q at :45, want 15", retry)
			}
			if len(e.records) != 0 {
				t.Fatalf("refused request recorded: %+v", e.records)
			}
			for scope, id := range map[string]string{"key": e.key.ID, "group": e.key.GroupID} {
				if cost, tokens, err := e.srv.Cache.Reserved(ctx, scope, id); err != nil || cost != 0 || tokens != 0 {
					t.Errorf("%s reservation leaked: cost=%d tpm=%d err=%v", scope, cost, tokens, err)
				}
			}
		})
	}
}

// TestAdmit_RedisDownFailsClosed: a limit that can't be checked must refuse,
// never admit. A key with no limits doesn't need Redis and keeps working.
func TestAdmit_RedisDownFailsClosed(t *testing.T) {
	limit := int32(1_000_000)
	for name, in := range map[string]repo.KeyInput{
		"budget":   {BudgetType: "total", BudgetNanos: 100_000_000},
		"TPM":      {TPMLimit: &limit},
		"RPM":      {RPMLimit: &limit},
		"no limit": {},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, in)
			mr := miniredis.RunT(t)
			mr.SetError("ERR down")
			e.srv.Cache = cache.FromClient(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
			reached := false
			e.prov.during = func(context.Context) { reached = true }
			w := e.do("POST", "/v1/chat/completions", e.raw, chatBody)
			if name == "no limit" {
				if w.Code != 200 || !reached {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				return
			}
			if w.Code != 503 || errCode(t, w) != "rate_limiter_unavailable" || reached {
				t.Fatalf("reached upstream=%v: %d %s", reached, w.Code, w.Body)
			}
		})
	}
}

// TestAdmit_BudgetCapacityIsExactlyTheLimit pins the boundary at the heart of
// the fix: a cap of exactly N estimates must admit N requests, not N-1.
//
// An earlier version compared `committed + Reserve()` where Reserve already
// returned a total including this request, charging it twice and shrinking
// every budget to floor(cap/estimate)-1. The single-request case masked it,
// because `>` and the double-charge cancelled at that one boundary.
func TestAdmit_BudgetCapacityIsExactlyTheLimit(t *testing.T) {
	const est = 10_245_000 // chatBody's estimate: 1024 default output at fast prices
	ctx := context.Background()
	e := newEnv(t, repo.KeyInput{BudgetType: "total", BudgetNanos: 3 * est})

	admitted := 0
	for i := 0; i < 5; i++ {
		w := e.do("POST", "/v1/chat/completions", e.raw, chatBody)
		if w.Code != 200 {
			break
		}
		admitted++
		// Simulate the recorder committing this request's spend between
		// requests, which is what happens in production within 2s. Spending
		// the full estimate puts the third request exactly on the cap.
		if _, err := e.db.Pool.Exec(ctx,
			`UPDATE api_keys SET spend_nanos = spend_nanos + $1 WHERE id=$2`, est, e.key.ID); err != nil {
			t.Fatal(err)
		}
	}
	if admitted != 3 {
		t.Fatalf("a cap of exactly 3 estimates must admit 3 requests, got %d", admitted)
	}
}

// TestAdmit_TPMBoundaryIsInclusive: a request landing exactly on the limit does
// not exceed it, so it is admitted. This matches the budget comparison, which
// uses the same `>` rather than `>=`.
func TestAdmit_TPMBoundaryIsInclusive(t *testing.T) {
	// chatBody estimates 1026 tokens (1024 default output + input); the fake
	// provider reports 1500 actual. A limit equal to the estimate must admit.
	limit := int32(1026)
	e := newEnv(t, repo.KeyInput{TPMLimit: &limit})
	if w := e.do("POST", "/v1/chat/completions", e.raw, chatBody); w.Code != 200 {
		t.Fatalf("exactly-on-the-limit request should be admitted, got %d %s", w.Code, w.Body)
	}
}

// TestAdmit_UnlimitedBudgetTakesNoReservation: with no cap there is nothing to
// reserve, and the admit path must not pay for a Redis round trip.
func TestAdmit_UnlimitedBudgetTakesNoReservation(t *testing.T) {
	e := newEnv(t, repo.KeyInput{BudgetType: "unlimited"})
	ctx := context.Background()
	if w := e.do("POST", "/v1/chat/completions", e.raw, chatBody); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if cost, tokens, _ := e.srv.Cache.Reserved(ctx, "key", e.key.ID); cost != 0 || tokens != 0 {
		t.Fatalf("unlimited budget should not reserve: cost=%d tpm=%d", cost, tokens)
	}
}

// TestAdmit_NoTPMLimitTakesNoTokenReservation pins that TPM is only reserved
// when the scope actually sets a limit.
func TestAdmit_NoTPMLimitTakesNoTokenReservation(t *testing.T) {
	e := newEnv(t, repo.KeyInput{BudgetType: "unlimited"})
	ctx := context.Background()
	if w := e.do("POST", "/v1/chat/completions", e.raw, chatBody); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if _, tokens, _ := e.srv.Cache.Reserved(ctx, "group", e.key.GroupID); tokens != 0 {
		t.Fatalf("no TPM limit should reserve no tokens, got %d", tokens)
	}
}

// TestAdmit_GroupScopeReservedToo: a key under the cap but a group over it must
// still be refused, and the group is a separate scope with its own reservation.
func TestAdmit_GroupScopeReservedToo(t *testing.T) {
	e := newEnv(t, repo.KeyInput{BudgetType: "unlimited"})
	ctx := context.Background()
	if _, err := e.db.Pool.Exec(ctx,
		`UPDATE groups SET budget_type='total', budget_nanos=1, spend_nanos=1 WHERE id=$1`, e.key.GroupID); err != nil {
		t.Fatal(err)
	}
	w := e.do("POST", "/v1/chat/completions", e.raw, chatBody)
	if w.Code != 429 || errCode(t, w) != "budget_exceeded" {
		t.Fatalf("group budget should refuse: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "group") {
		t.Fatalf("expected the group scope named in the error: %s", w.Body)
	}
}
