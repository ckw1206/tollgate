package cache

import (
	"context"
	"testing"
	"time"
)

func TestLinkToken(t *testing.T) {
	c, _ := newTest(t) // the same miniredis-backed helper the other cache tests use
	ctx := context.Background()
	if err := c.SetLinkToken(ctx, "tok123", "user-1", 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	id, ok := c.GetLinkToken(ctx, "tok123")
	if !ok || id != "user-1" {
		t.Fatalf("get: %q %v", id, ok)
	}
	// persistent across reads (retry allowed) until deleted
	if _, ok := c.GetLinkToken(ctx, "tok123"); !ok {
		t.Fatal("token must survive reads until success")
	}
	if err := c.DelLinkToken(ctx, "tok123"); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.GetLinkToken(ctx, "tok123"); ok {
		t.Fatal("token gone after delete")
	}
	// missing token
	if _, ok := c.GetLinkToken(ctx, "nope"); ok {
		t.Fatal("missing token must report false")
	}
}

// TestLinkToken_Expires pins that a link token carries a real TTL and actually
// expires: miniredis expires keys on wall-clock via FastForward (see cache_test.go).
func TestLinkToken_Expires(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	if err := c.SetLinkToken(ctx, "tok-ttl", "user-1", 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if ttl := mr.TTL("link:tok:tok-ttl"); ttl <= 0 || ttl > 5*time.Minute {
		t.Fatalf("token TTL = %v, want (0, 5m]", ttl)
	}
	mr.FastForward(5*time.Minute + time.Second)
	if _, ok := c.GetLinkToken(ctx, "tok-ttl"); ok {
		t.Fatal("token must be gone after its TTL elapses")
	}
}
