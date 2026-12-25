package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"tollgate/console/rbac"
	"tollgate/core/cache"
	"tollgate/core/db/dbtest"
	"tollgate/core/db/repo"
)

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, c := range []struct{ name, peer, xff, want string }{
		{"one hop", "10.1.1.1:5555", "1.2.3.4", "1.2.3.4"},
		{"skips trusted hops from the right, never trusts the leftmost", "10.1.1.1:5555", "6.6.6.6, 1.2.3.4, 10.2.2.2", "1.2.3.4"},
		{"untrusted peer: header ignored", "8.8.8.8:5555", "1.2.3.4", "8.8.8.8"},
		{"IPv4-mapped trusted peer", "[::ffff:10.1.1.1]:5555", "1.2.3.4", "1.2.3.4"},
		{"no header", "10.1.1.1:5555", "", "10.1.1.1"},
		{"only trusted hops", "10.1.1.1:5555", "10.3.3.3, 10.2.2.2", "10.1.1.1"},
		{"stops at a hop that isn't an address", "10.1.1.1:5555", "1.2.3.4, unknown", "10.1.1.1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if ip := ClientIP(r, trusted); ip != c.want {
			t.Errorf("%s: got %s, want %s", c.name, ip, c.want)
		}
	}
}

func TestCSRF(t *testing.T) {
	h := CSRF("https://gw.example.com", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	cases := []struct {
		method, path, ct, origin string
		want                     int
	}{
		{"POST", "/console/api/v1/keys", "application/json", "https://gw.example.com", 204},
		{"POST", "/console/api/v1/keys", "application/json", "", 204},
		{"POST", "/console/api/v1/keys", "application/x-www-form-urlencoded", "", 403},
		{"DELETE", "/console/api/v1/keys/1", "application/json", "https://evil.example", 403},
		{"POST", "/auth/login", "text/plain", "", 403},
		{"GET", "/console/api/v1/keys", "", "https://evil.example", 204},
		{"POST", "/v1/chat/completions", "text/plain", "https://evil.example", 204}, // API keys, not cookies
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader("{}"))
		if c.ct != "" {
			r.Header.Set("Content-Type", c.ct)
		}
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s %s ct=%q origin=%q: got %d want %d", c.method, c.path, c.ct, c.origin, w.Code, c.want)
		}
	}
}

func TestSessions_StartLoadRequireEnd(t *testing.T) {
	s := repo.New(dbtest.New(t))
	ctx := context.Background()
	g, _ := s.GetGroupByName(ctx, "default")
	u, _ := s.CreateUser(ctx, "m@x.io", "M", "hunter22hunter22", "member", g.ID)
	mr := miniredis.RunT(t)
	sess := &Sessions{Cache: cache.FromClient(redis.NewClient(&redis.Options{Addr: mr.Addr()})), Store: s, TTL: time.Hour}

	w := httptest.NewRecorder()
	if err := sess.Start(ctx, w, u.ID); err != nil {
		t.Fatal(err)
	}
	cookie := w.Result().Cookies()[0]
	if cookie.Name != CookieName || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags: %+v", cookie)
	}

	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	call := func(h http.Handler, withCookie bool) int {
		r := httptest.NewRequest("GET", "/", nil)
		if withCookie {
			r.AddCookie(cookie)
		}
		rw := httptest.NewRecorder()
		sess.Load(h).ServeHTTP(rw, r)
		return rw.Code
	}
	if c := call(sess.Require(rbac.KeysReadOwn, ok), true); c != 200 {
		t.Fatalf("member reading own keys: %d", c)
	}
	if c := call(sess.Require(rbac.UsersRead, ok), true); c != 403 {
		t.Fatalf("member reading users: %d", c)
	}
	if c := call(sess.Require(rbac.KeysReadOwn, ok), false); c != 401 {
		t.Fatalf("anonymous: %d", c)
	}

	disabled := true
	s.UpdateUser(ctx, u.ID, repo.UserUpdate{Disabled: &disabled})
	if c := call(sess.Require("", ok), true); c != 401 {
		t.Fatalf("disabled user kept session: %d", c)
	}
	disabled = false
	s.UpdateUser(ctx, u.ID, repo.UserUpdate{Disabled: &disabled})
	if c := call(sess.Require("", ok), true); c != 200 {
		t.Fatalf("re-enabled at the store, before End: %d", c)
	}

	// Signing out ends the session on the server too, not only in this browser.
	r := httptest.NewRequest("POST", "/auth/logout", nil)
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	sess.End(w, r)
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Name != CookieName || c[0].Value != "" || c[0].MaxAge >= 0 {
		t.Fatalf("End must clear the cookie: %+v", c)
	}
	if c := call(sess.Require("", ok), true); c != 401 {
		t.Fatalf("the old cookie still works after End: %d", c)
	}
}
