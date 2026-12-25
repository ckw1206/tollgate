package cache

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTest(t *testing.T) (*Cache, *miniredis.Miniredis) {
	mr := miniredis.RunT(t)
	return FromClient(redis.NewClient(&redis.Options{Addr: mr.Addr()})), mr
}

func TestHitRPM_CountsPerMinuteWindow(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0) // minute boundary irrelevant; same minute below
	for i := int64(1); i <= 3; i++ {
		n, err := c.HitRPM(ctx, "key", "k1", t0)
		if err != nil || n != i {
			t.Fatalf("hit %d: n=%d err=%v", i, n, err)
		}
	}
	if n, _ := c.HitRPM(ctx, "key", "k1", t0.Add(time.Minute)); n != 1 {
		t.Fatalf("next minute should start at 1, got %d", n)
	}
	if n, _ := c.HitRPM(ctx, "group", "k1", t0); n != 1 {
		t.Fatalf("scopes must not share counters, got %d", n)
	}
	key := rpmKey("key", "k1", t0)
	if ttl := mr.TTL(key); ttl <= 0 || ttl > 120*time.Second {
		t.Fatalf("ttl=%v", ttl)
	}
}

func TestTPM_AddAndRead(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	now := time.Now()
	if n, _ := c.TPM(ctx, "key", "k1", now); n != 0 {
		t.Fatalf("empty TPM = %d", n)
	}
	c.AddTPM(ctx, "key", "k1", 700, now)
	c.AddTPM(ctx, "key", "k1", 300, now)
	if n, _ := c.TPM(ctx, "key", "k1", now); n != 1000 {
		t.Fatalf("TPM = %d", n)
	}
	if n, _ := c.TPM(ctx, "key", "k1", now.Add(time.Minute)); n != 0 {
		t.Fatalf("next minute should start at 0, got %d", n)
	}
	if ttl := mr.TTL(tpmKey("key", "k1", now)); ttl <= 0 || ttl > 120*time.Second {
		t.Fatalf("ttl=%v", ttl)
	}
}

func TestSessions(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	c.SetSession(ctx, "h1", "user-1", time.Hour)
	if id, _ := c.GetSession(ctx, "h1"); id != "user-1" {
		t.Fatalf("got %q", id)
	}
	mr.FastForward(2 * time.Hour)
	if id, _ := c.GetSession(ctx, "h1"); id != "" {
		t.Fatal("session should expire")
	}
	c.SetSession(ctx, "h2", "user-2", time.Hour)
	c.DelSession(ctx, "h2")
	if id, _ := c.GetSession(ctx, "h2"); id != "" {
		t.Fatal("session should be deleted")
	}
}

// failLogin reserves an attempt and leaves it standing, as a wrong password does.
func failLogin(t *testing.T, c *Cache, ip, email string) {
	t.Helper()
	if ok, err := c.LoginAttempt(context.Background(), ip, email); err != nil || !ok {
		t.Fatalf("attempt for %s/%q refused: ok=%v err=%v", ip, email, ok, err)
	}
}

// loginBlocked reads the counters without reserving anything.
func loginBlocked(mr *miniredis.Miniredis, ip, email string) bool {
	for _, k := range []string{ipKey(ip), emailKey(email)} {
		if v, _ := mr.Get(k); atoi(v) >= LoginMaxFailures {
			return true
		}
	}
	return false
}

func TestLoginThrottle_ByIPAndByEmail(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	for i := 0; i < LoginMaxFailures; i++ {
		failLogin(t, c, "1.2.3.4", "victim@x.io")
	}
	if ok, _ := c.LoginAttempt(ctx, "9.9.9.9", "victim@x.io"); ok {
		t.Fatal("email lock must apply from any IP")
	}
	if ok, _ := c.LoginAttempt(ctx, "1.2.3.4", "other@x.io"); ok {
		t.Fatal("IP lock must apply to any email")
	}
	if loginBlocked(mr, "9.9.9.9", "other@x.io") {
		t.Fatal("refused attempts must reserve nothing")
	}
	if ok, _ := c.LoginAttempt(ctx, "9.9.9.9", "other@x.io"); !ok {
		t.Fatal("unrelated ip+email blocked")
	}
	if ttl := mr.TTL("loginfail:ip:1.2.3.4"); ttl <= 0 || ttl > LoginWindow {
		t.Fatalf("ttl %v", ttl)
	}
	mr.FastForward(LoginWindow + time.Second)
	if ok, _ := c.LoginAttempt(ctx, "1.2.3.4", "victim@x.io"); !ok {
		t.Fatal("lock should expire")
	}
}

// A parallel burst must get exactly LoginMaxFailures attempts, not one per
// request that passed a check before any failure was counted.
func TestLoginThrottle_ConcurrentBurstGetsOnlyTheLimit(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	const burst = 64
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := c.LoginAttempt(ctx, "1.2.3.4", "victim@x.io"); err == nil && ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := allowed.Load(); n != LoginMaxFailures {
		t.Fatalf("burst of %d got %d attempts, want %d", burst, n, LoginMaxFailures)
	}
	if !loginBlocked(mr, "5.5.5.5", "victim@x.io") {
		t.Fatal("account not locked after the burst")
	}
}

func TestLoginThrottle_SuccessClearsEmailAndRefundsIP(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	for i := 0; i < LoginMaxFailures-1; i++ {
		failLogin(t, c, "1.2.3.4", "victim@x.io")
	}
	failLogin(t, c, "1.2.3.4", "me@x.io") // the 10th attempt from this IP succeeds
	if err := c.LoginSucceeded(ctx, "1.2.3.4", "me@x.io"); err != nil {
		t.Fatal(err)
	}
	if v, _ := mr.Get("loginfail:ip:1.2.3.4"); v != "9" {
		t.Fatalf("ip counter %q: a success must not count against the IP", v)
	}
	if mr.Exists("loginfail:email:me@x.io") {
		t.Fatal("success must clear the account counter")
	}
	if v, _ := mr.Get("loginfail:email:victim@x.io"); v != "9" {
		t.Fatalf("another account's counter changed: %q", v)
	}
}

// A counter left without a TTL (an INCR whose EXPIRE never ran) must not lock
// the account forever: the next attempt gives it a window.
func TestLoginThrottle_RepairsCounterWithoutTTL(t *testing.T) {
	c, mr := newTest(t)
	mr.Set("loginfail:email:victim@x.io", "3")
	failLogin(t, c, "1.2.3.4", "victim@x.io")
	if ttl := mr.TTL("loginfail:email:victim@x.io"); ttl <= 0 || ttl > LoginWindow {
		t.Fatalf("ttl %v", ttl)
	}
}

// Padded or re-cased variants of an email reach the same account (the user
// lookup normalizes), so they must share that account's counter.
func TestLoginThrottle_EmailVariantsShareOneCounter(t *testing.T) {
	c, mr := newTest(t)
	variants := []string{" victim@x.io", "victim@x.io\t", "VICTIM@x.io", "\nVictim@X.io ", "victim@x.io"}
	for i := 0; i < LoginMaxFailures; i++ {
		ip := "10.0.0." + strconv.Itoa(i) // a fresh IP each time: only the email counter can block
		failLogin(t, c, ip, variants[i%len(variants)])
	}
	if !loginBlocked(mr, "9.9.9.9", "victim@x.io") {
		t.Fatal("failures under padded/re-cased variants did not count toward the account")
	}
	if ok, _ := c.LoginAttempt(context.Background(), "9.9.9.9", "  Victim@X.IO  "); ok {
		t.Fatal("a padded variant escaped the account lock")
	}
}

func TestSetupThrottle_ByIPOnlyAndSeparateFromLogin(t *testing.T) {
	c, mr := newTest(t)
	ctx := context.Background()
	for i := 0; i < SetupMaxFailures; i++ {
		if blocked, _ := c.SetupBlocked(ctx, "1.2.3.4"); blocked {
			t.Fatalf("blocked after %d failures", i)
		}
		if err := c.RecordSetupFailure(ctx, "1.2.3.4"); err != nil {
			t.Fatal(err)
		}
	}
	if blocked, _ := c.SetupBlocked(ctx, "1.2.3.4"); !blocked {
		t.Fatal("not blocked at the limit")
	}
	if blocked, _ := c.SetupBlocked(ctx, "5.6.7.8"); blocked {
		t.Fatal("another IP is blocked")
	}
	if ttl := mr.TTL("setupfail:ip:1.2.3.4"); ttl <= 0 || ttl > SetupWindow {
		t.Fatalf("ttl %v", ttl)
	}
	if loginBlocked(mr, "1.2.3.4", "victim@x.io") {
		t.Fatal("setup failures leaked into the sign-in throttle")
	}
}
