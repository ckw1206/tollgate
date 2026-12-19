package cache

import (
	"context"
	"testing"
	"time"
)

func TestSessionIndex_RevokeKeepsOnlyTheNamedSession(t *testing.T) {
	c, _ := newTest(t)
	ctx := context.Background()
	for _, h := range []string{"a", "b", "c"} {
		if err := c.SetSession(ctx, h, "u1", time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	c.SetSession(ctx, "other", "u2", time.Hour)
	if err := c.RevokeUserSessions(ctx, "u1", "b"); err != nil {
		t.Fatal(err)
	}
	for h, want := range map[string]string{"a": "", "b": "u1", "c": "", "other": "u2"} {
		if got, _ := c.GetSession(ctx, h); got != want {
			t.Errorf("session %s: %q, want %q", h, got, want)
		}
	}
}

// Logout removes the hash from the index; expired hashes are pruned on the
// next sign-in; the index's TTL is only ever extended.
func TestSessionIndex_Hygiene(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	c.SetSession(ctx, "long", "u1", 2*time.Hour)
	c.SetSession(ctx, "short", "u1", time.Minute)
	if ttl := mr.TTL("sess:user:u1"); ttl != 2*time.Hour {
		t.Fatalf("index ttl %v, want the longest session's", ttl)
	}
	c.DelSession(ctx, "long")
	mr.FastForward(2 * time.Minute) // "short" expires
	c.SetSession(ctx, "new", "u1", time.Hour)
	members, _ := mr.Members("sess:user:u1")
	if len(members) != 1 || members[0] != "new" {
		t.Fatalf("index %v, want only the live session", members)
	}
}

// Sessions created before the index existed are indexed at startup, so a
// revoke reaches them.
func TestIndexSessions_BackfillsUnindexedSessions(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	mr.Set("sess:old1", "u1")
	mr.SetTTL("sess:old1", 3*time.Hour)
	mr.Set("sess:old2", "u2")
	mr.SetTTL("sess:old2", time.Hour)
	n, err := c.IndexSessions(ctx)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if again, _ := c.IndexSessions(ctx); again != 0 { // one-shot: the marker is set
		t.Fatalf("second run indexed %d", again)
	}
	if ttl := mr.TTL("sess:user:u1"); ttl != 3*time.Hour {
		t.Fatalf("index ttl %v", ttl)
	}
	c.RevokeUserSessions(ctx, "u1", "")
	if got, _ := c.GetSession(ctx, "old1"); got != "" {
		t.Fatal("a pre-index session survived the revoke")
	}
	if got, _ := c.GetSession(ctx, "old2"); got != "u2" {
		t.Fatal("another user's session was revoked")
	}
}

// Before the backfill has finished, a revoke still reaches unindexed sessions.
func TestRevokeUserSessions_BeforeBackfillScans(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	mr.Set("sess:old", "u1")
	mr.Set("sess:keep", "u1")
	mr.Set("sess:theirs", "u2")
	if err := c.RevokeUserSessions(ctx, "u1", "keep"); err != nil {
		t.Fatal(err)
	}
	for h, want := range map[string]string{"old": "", "keep": "u1", "theirs": "u2"} {
		if got, _ := c.GetSession(ctx, h); got != want {
			t.Errorf("session %s: %q, want %q", h, got, want)
		}
	}
}

// Once the backfill has run, a revoke uses the index alone (no scan).
func TestRevokeUserSessions_AfterBackfillUsesTheIndex(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	mr.Set(sessionsIndexedKey, "1")
	mr.Set("sess:stray", "u1") // not indexed: only a scan would find it
	c.SetSession(ctx, "indexed", "u1", time.Hour)
	if err := c.RevokeUserSessions(ctx, "u1", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.GetSession(ctx, "indexed"); got != "" {
		t.Fatal("the indexed session survived")
	}
	if got, _ := c.GetSession(ctx, "stray"); got != "u1" {
		t.Fatal("scanned although the backfill marker is set")
	}
}
