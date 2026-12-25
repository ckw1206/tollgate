package consoleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"

	"tollgate/console/auth"
	"tollgate/core/cache"
	"tollgate/core/db/dbtest"
	"tollgate/core/db/repo"
)

// gotVerifier receives the code_verifier the stub token endpoint last saw.
var gotVerifier = make(chan string, 1)

// stubGoogle serves the token and userinfo endpoints of a fake Google.
func stubGoogle(t *testing.T, userinfo string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		// Like Google with a PKCE flow: no verifier, no token.
		v := r.PostFormValue("code_verifier")
		if v == "" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		select {
		case gotVerifier <- v:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"***","token_type":"Bearer","expires_in":3600}`))
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ***" { // the token /token handed out
			http.Error(w, `{"error":"invalid_token"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(userinfo))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// googleTenv is a CSRF-wrapped console server with Google configured (or not,
// when google is false), pointing the OAuth endpoints at a stub. It returns the
// handler, store, cache, and the miniredis handle (for TTL/expiry assertions).
func googleTenv(t *testing.T, userinfo string, google bool) (http.Handler, *repo.Store, *cache.Cache, *miniredis.Miniredis) {
	t.Helper()
	h, s, c, mr := googleTenvBeforeSetup(t, userinfo, google)
	// Google sign-in is refused until first-run setup has created an admin.
	if _, err := s.BootstrapAdmin(context.Background(), "admin@x.io", "Admin", "hunter22hunter22"); err != nil {
		t.Fatal(err)
	}
	return h, s, c, mr
}

// googleTenvBeforeSetup is googleTenv with an empty users table (setup not done).
func googleTenvBeforeSetup(t *testing.T, userinfo string, google bool) (http.Handler, *repo.Store, *cache.Cache, *miniredis.Miniredis) {
	t.Helper()
	srv := stubGoogle(t, userinfo)
	oldAuth, oldToken, oldUI := googleAuthURL, googleTokenURL, googleUserinfoURL
	googleAuthURL, googleTokenURL = srv.URL+"/auth", srv.URL+"/token"
	googleUserinfoURL = srv.URL + "/userinfo"
	t.Cleanup(func() { googleAuthURL, googleTokenURL, googleUserinfoURL = oldAuth, oldToken, oldUI })

	s := repo.New(dbtest.New(t))
	mr := miniredis.RunT(t)
	c := cache.FromClient(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	srvr := &Server{Store: s, Cache: c, BaseURL: base,
		Sessions: &auth.Sessions{Cache: c, Store: s, TTL: time.Hour}}
	if google {
		srvr.GoogleClientID, srvr.GoogleClientSecret = "cid", "secret"
	}
	mux := http.NewServeMux()
	srvr.Register(mux)
	return auth.CSRF(base, mux), s, c, mr
}

// callbackReq is Google's redirect back to us, from the browser that started the flow
// (it carries the state cookie googleStart set).
func callbackReq(state string) *http.Request {
	r := httptest.NewRequest("GET", "/auth/google/callback?code=***&state="+url.QueryEscape(state), nil)
	r.AddCookie(&http.Cookie{Name: googleStateCookie, Value: state})
	return r
}

func sessionCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.CookieName && c.Value != "" {
			return c
		}
	}
	return nil
}

func mustGroup(t *testing.T, s *repo.Store) *repo.Group {
	t.Helper()
	g, err := s.GetGroupByName(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGoogleStart(t *testing.T) {
	h, _, c, _ := googleTenv(t, `{}`, true)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/auth/google", nil))
	if w.Code != 302 {
		t.Fatalf("code %d", w.Code)
	}
	q, _ := url.Parse(w.Result().Header.Get("Location"))
	vals := q.Query()
	if vals.Get("client_id") != "cid" || vals.Get("redirect_uri") != base+"/auth/google/callback" ||
		vals.Get("response_type") != "code" || vals.Get("scope") != "openid email profile" || vals.Get("state") == "" {
		t.Fatalf("params: %s", q)
	}
	// The state is bound to this browser by a cookie the callback checks.
	var bound bool
	for _, ck := range w.Result().Cookies() {
		bound = bound || (ck.Name == googleStateCookie && ck.Value == vals.Get("state") && ck.HttpOnly)
	}
	if !bound {
		t.Fatal("state cookie not set")
	}
	// The state nonce must be stored, one-shot, with the PKCE verifier whose
	// S256 challenge went to Google.
	v, ok := c.ConsumeGoogleState(context.Background(), vals.Get("state"))
	if !ok || vals.Get("code_challenge_method") != "S256" || vals.Get("code_challenge") != oauth2.S256ChallengeFromVerifier(v) {
		t.Fatalf("state/PKCE: ok=%v params=%s", ok, q)
	}
	if _, ok := c.ConsumeGoogleState(context.Background(), vals.Get("state")); ok {
		t.Fatal("state must be consumed once")
	}
}

func TestGoogleCallback(t *testing.T) {
	cases := []struct {
		name, userinfo, state, want string // want: "ok" | "err"
		existing                    string // "" | "member" | "disabled"
	}{
		{"new user", `{"email":"New@X.io","email_verified":true,"name":"New"}`, "st1", "ok", ""},
		{"existing", `{"email":"member@x.io","email_verified":true,"name":"M"}`, "st2", "ok", "member"},
		{"disabled", `{"email":"member@x.io","email_verified":true,"name":"M"}`, "st3", "err", "disabled"},
		{"unverified", `{"email":"u@x.io","email_verified":false,"name":"U"}`, "st4", "err", ""},
		{"missing email", `{"email_verified":true,"name":"M"}`, "st6", "err", ""},
		{"bad state", `{"email":"b@x.io","email_verified":true,"name":"B"}`, "nope", "err", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, s, c, _ := googleTenv(t, tc.userinfo, true)
			ctx := context.Background()
			if tc.existing != "" {
				u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
				if tc.existing == "member" {
					// links are remembered: an existing account signs in directly only once linked
					if err := s.MarkGoogleLinked(ctx, u.ID); err != nil {
						t.Fatal(err)
					}
				}
				if tc.existing == "disabled" {
					d := true
					if _, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Disabled: &d}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.state != "nope" {
				if err := c.SetGoogleState(ctx, tc.state, "verifier", time.Minute); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := s.CountUsers(ctx)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, callbackReq(tc.state))
			if tc.want == "ok" {
				if w.Code != 302 || w.Result().Header.Get("Location") != "/" {
					t.Fatalf("got %d %v", w.Code, w.Result().Header)
				}
				if sessionCookie(w) == nil {
					t.Fatal("no session cookie")
				}
			} else {
				if w.Code != 302 || w.Result().Header.Get("Location") != "/login?error=google" {
					t.Fatalf("got %d %v", w.Code, w.Result().Header)
				}
			}
			after, _ := s.CountUsers(ctx)
			if tc.want == "err" && after != before {
				t.Fatalf("failed callback created a user: %d -> %d", before, after)
			}
			if tc.name == "new user" {
				u, err := s.GetUserByEmail(ctx, "new@x.io")
				if err != nil || !u.Pending || u.Role != "member" {
					t.Fatalf("pending member: %v %+v", err, u)
				}
			}
		})
	}
	t.Run("replay", func(t *testing.T) {
		h, _, c, _ := googleTenv(t, `{"email":"r@x.io","email_verified":true,"name":"R"}`, true)
		ctx := context.Background()
		if err := c.SetGoogleState(ctx, "once", "verifier", time.Minute); err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{"/", "/login?error=google"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, callbackReq("once"))
			if w.Result().Header.Get("Location") != want {
				t.Fatalf("attempt %d: got %s want %s", i, w.Result().Header.Get("Location"), want)
			}
		}
	})
}

// Login CSRF: a valid state nonce from someone else's flow must not be accepted by a
// browser that doesn't hold the matching state cookie.
func TestGoogleCallback_StateBoundToBrowser(t *testing.T) {
	for name, cookie := range map[string]string{"no cookie": "", "other browser": "someone-else"} {
		t.Run(name, func(t *testing.T) {
			h, s, c, _ := googleTenv(t, `{"email":"atk@x.io","email_verified":true,"name":"A"}`, true)
			ctx := context.Background()
			if err := c.SetGoogleState(ctx, "attacker-state", "verifier", time.Minute); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("GET", "/auth/google/callback?code=***&state=attacker-state", nil)
			if cookie != "" {
				r.AddCookie(&http.Cookie{Name: googleStateCookie, Value: cookie})
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 302 || w.Result().Header.Get("Location") != "/login?error=google" || len(w.Result().Cookies()) != 0 {
				t.Fatalf("got %d %v", w.Code, w.Result().Header)
			}
			if _, err := s.GetUserByEmail(ctx, "atk@x.io"); err == nil {
				t.Fatal("a callback without the browser's state cookie created an account")
			}
		})
	}
}

func TestGoogleUnconfigured(t *testing.T) {
	h, _, _, _ := googleTenv(t, `{}`, false)
	for _, path := range []string{"/auth/google", "/auth/google/callback?code=***&state=x"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Errorf("%s: got %d want 404", path, w.Code)
		}
	}
}

func TestLandingGoogleFlag(t *testing.T) {
	newHandler := func(google bool) http.Handler {
		s := repo.New(dbtest.New(t))
		mr := miniredis.RunT(t)
		c := cache.FromClient(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
		srv := &Server{Store: s, Cache: c, BaseURL: base, Sessions: &auth.Sessions{Cache: c, Store: s, TTL: time.Hour}}
		if google {
			srv.GoogleClientID, srv.GoogleClientSecret = "cid", "secret"
		}
		mux := http.NewServeMux()
		srv.Register(mux)
		return mux
	}
	for _, tc := range []struct {
		google bool
		want   string
	}{{false, `"google":false`}, {true, `"google":true`}} {
		w := httptest.NewRecorder()
		newHandler(tc.google).ServeHTTP(w, httptest.NewRequest("GET", "/auth/landing", nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("google=%v: %d %s", tc.google, w.Code, w.Body)
		}
	}
}

// callback: existing account that is NOT linked -> redirect to /link?token=*** no session
func TestGoogleCallback_ExistingNotLinked(t *testing.T) {
	h, s, c, _ := googleTenv(t, `{"email":"member@x.io","email_verified":true,"name":"M"}`, true)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
	_ = c.SetGoogleState(ctx, "st1", "verifier", time.Minute)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, callbackReq("st1"))
	if w.Code != 302 || !strings.HasPrefix(w.Result().Header.Get("Location"), "/link?token=") {
		t.Fatalf("got %d %v", w.Code, w.Result().Header)
	}
	if sessionCookie(w) != nil {
		t.Fatal("must not create a session before the password is confirmed")
	}
	// the token maps to the user and is retrievable
	tok := strings.TrimPrefix(w.Result().Header.Get("Location"), "/link?token=")
	id, ok := c.GetLinkToken(ctx, tok)
	if !ok || id != u.ID {
		t.Fatalf("link token: %q %v", id, ok)
	}
}

// callback: existing account that IS linked -> sign in directly, no /link redirect
func TestGoogleCallback_AlreadyLinked(t *testing.T) {
	h, s, c, _ := googleTenv(t, `{"email":"member@x.io","email_verified":true,"name":"M"}`, true)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
	if err := s.MarkGoogleLinked(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	_ = c.SetGoogleState(ctx, "st2", "verifier", time.Minute)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, callbackReq("st2"))
	if w.Code != 302 || w.Result().Header.Get("Location") != "/" {
		t.Fatalf("got %d %v", w.Code, w.Result().Header)
	}
	if sessionCookie(w) == nil {
		t.Fatal("linked account must get a session")
	}
}

// link confirmation shares the sign-in throttle and reserves before the bcrypt
// compare: a parallel burst of wrong passwords gets exactly the limit.
func TestLinkConfirm_ParallelBurstGetsOnlyTheLimit(t *testing.T) {
	h, s, c, _ := googleTenv(t, `{}`, true)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
	if err := c.SetLinkToken(ctx, "tok", u.ID, time.Minute); err != nil {
		t.Fatal(err)
	}
	post := func(pw string) int {
		body, _ := json.Marshal(map[string]string{"token": "tok", "password": pw})
		r := httptest.NewRequest("POST", "/auth/google/link", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	const burst = 30
	codes := make([]int, burst)
	var wg sync.WaitGroup
	for i := range burst {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i] = post("wrong") }()
	}
	wg.Wait()
	n401 := 0
	for _, code := range codes {
		if code == 401 {
			n401++
		} else if code != 429 {
			t.Fatalf("unexpected status %d", code)
		}
	}
	if n401 != cache.LoginMaxFailures {
		t.Fatalf("burst of %d: %d passwords checked, want %d", burst, n401, cache.LoginMaxFailures)
	}
	if code := post("hunter22hunter22"); code != 429 {
		t.Fatalf("locked account confirmed a link: %d", code)
	}
	if got, _ := s.GetUserByEmail(ctx, "member@x.io"); got.GoogleLinked {
		t.Fatal("locked account was linked")
	}
}

// verify endpoint: correct password -> 200, marks linked, session; wrong password -> 401, not linked, no session
func TestLinkConfirm(t *testing.T) {
	cases := []struct {
		name, password string
		want           int
	}{
		{"correct password", "hunter22hunter22", 200},
		{"wrong password", "wrong", 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, s, c, _ := googleTenv(t, `{}`, true)
			ctx := context.Background()
			u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
			if err := c.SetLinkToken(ctx, "tok", u.ID, time.Minute); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/auth/google/link",
				strings.NewReader(`{"token":"tok","password":"`+tc.password+`"}`))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("got %d want %d: %s", w.Code, tc.want, w.Body)
			}
			got, _ := s.GetUserByEmail(ctx, "member@x.io")
			if tc.want == 200 {
				if !got.GoogleLinked {
					t.Fatal("success must mark google_linked")
				}
				if len(w.Result().Cookies()) == 0 {
					t.Fatal("success must create a session")
				}
			} else {
				if code := errCode(t, w); code != "invalid_credentials" {
					t.Fatalf("wrong password: got error code %q want invalid_credentials", code)
				}
				if got.GoogleLinked {
					t.Fatal("wrong password must not mark google_linked")
				}
				if len(w.Result().Cookies()) != 0 {
					t.Fatal("wrong password must not create a session")
				}
			}
		})
	}
	t.Run("token reuse after success", func(t *testing.T) {
		h, s, c, _ := googleTenv(t, `{}`, true)
		ctx := context.Background()
		u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
		_ = c.SetLinkToken(ctx, "tok", u.ID, time.Minute)
		pw := "hunter22hunter22"
		body, _ := json.Marshal(map[string]string{"token": "tok", "password": pw})
		r := httptest.NewRequest("POST", "/auth/google/link", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w1 := httptest.NewRecorder()
		h.ServeHTTP(w1, r)
		if w1.Code != 200 {
			t.Fatalf("first: %d", w1.Code)
		}
		r2 := httptest.NewRequest("POST", "/auth/google/link", bytes.NewReader(body))
		r2.Header.Set("Content-Type", "application/json")
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, r2)
		if w2.Code == 200 {
			t.Fatal("a consumed token must not link again")
		}
	})
	t.Run("expired token", func(t *testing.T) {
		h, s, c, mr := googleTenv(t, `{}`, true)
		ctx := context.Background()
		u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
		// Seed with a real TTL, then FastForward past it: miniredis expires the key
		// on wall-clock, so the handler sees a genuinely expired token (not a missing one).
		if err := c.SetLinkToken(ctx, "tok", u.ID, time.Minute); err != nil {
			t.Fatal(err)
		}
		mr.FastForward(2 * time.Minute)
		pw := "hunter22hunter22"
		body, _ := json.Marshal(map[string]string{"token": "tok", "password": pw})
		r := httptest.NewRequest("POST", "/auth/google/link", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code == 200 {
			t.Fatal("an expired token must not link")
		}
		if got, _ := s.GetUserByEmail(ctx, "member@x.io"); got.GoogleLinked {
			t.Fatal("an expired token must not mark google_linked")
		}
	})
	t.Run("wrong password feeds the login throttle", func(t *testing.T) {
		h, s, c, _ := googleTenv(t, `{}`, true)
		ctx := context.Background()
		u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
		if err := c.SetLinkToken(ctx, "tok", u.ID, time.Minute); err != nil {
			t.Fatal(err)
		}
		// LoginMaxFailures wrong attempts must each 401 and feed the throttle…
		for i := 0; i < cache.LoginMaxFailures; i++ {
			body, _ := json.Marshal(map[string]string{"token": "tok", "password": "***"})
			r := httptest.NewRequest("POST", "/auth/google/link", bytes.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 401 {
				t.Fatalf("attempt %d: got %d want 401: %s", i, w.Code, w.Body)
			}
		}
		// …so the next attempt is locked out with 429, even with the correct password.
		body, _ := json.Marshal(map[string]string{"token": "tok", "password": "***"})
		r := httptest.NewRequest("POST", "/auth/google/link", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 429 {
			t.Fatalf("throttle not fed: got %d want 429: %s", w.Code, w.Body)
		}
		if got, _ := s.GetUserByEmail(ctx, "member@x.io"); got.GoogleLinked {
			t.Fatal("a throttled attempt must not mark google_linked")
		}
	})
	t.Run("disabled account", func(t *testing.T) {
		h, s, c, _ := googleTenv(t, `{}`, true)
		ctx := context.Background()
		u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
		d := true
		if _, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Disabled: &d}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetLinkToken(ctx, "tok", u.ID, time.Minute); err != nil {
			t.Fatal(err)
		}
		pw := "hunter22hunter22" // even the correct password must not link a disabled account
		body, _ := json.Marshal(map[string]string{"token": "tok", "password": pw})
		r := httptest.NewRequest("POST", "/auth/google/link", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatalf("disabled account: got %d want 401: %s", w.Code, w.Body)
		}
		if got, _ := s.GetUserByEmail(ctx, "member@x.io"); got.GoogleLinked {
			t.Fatal("a disabled account must not be marked google_linked")
		}
		if len(w.Result().Cookies()) != 0 {
			t.Fatal("a disabled account must not get a session")
		}
	})
}

// End to end through the browser: start sets the state cookie and sends an S256
// challenge; the callback presents the cookie, clears it, and redeems the code
// with the matching verifier.
func TestGoogleFlow_PKCEAndCookieCleared(t *testing.T) {
	h, _, _, _ := googleTenv(t, `{"email":"pk@x.io","email_verified":true,"name":"P"}`, true)
	select { // drain a verifier left by an earlier test
	case <-gotVerifier:
	default:
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/auth/google", nil))
	loc, _ := url.Parse(w.Result().Header.Get("Location"))
	state, challenge := loc.Query().Get("state"), loc.Query().Get("code_challenge")
	var stateCookie *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == googleStateCookie {
			stateCookie = ck
		}
	}
	if stateCookie == nil || stateCookie.Path != "/auth/google/callback" || stateCookie.MaxAge != 600 ||
		stateCookie.SameSite != http.SameSiteLaxMode || !stateCookie.Secure {
		t.Fatalf("state cookie: %+v", stateCookie)
	}
	r := httptest.NewRequest("GET", "/auth/google/callback?code=c&state="+url.QueryEscape(state), nil)
	r.AddCookie(&http.Cookie{Name: googleStateCookie, Value: state})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 302 || w.Result().Header.Get("Location") != "/" || sessionCookie(w) == nil {
		t.Fatalf("got %d %v", w.Code, w.Result().Header)
	}
	select {
	case v := <-gotVerifier:
		if oauth2.S256ChallengeFromVerifier(v) != challenge {
			t.Fatal("token exchange used a verifier that doesn't match the challenge")
		}
	default:
		t.Fatal("token exchange sent no code_verifier")
	}
	var cleared bool
	for _, ck := range w.Result().Cookies() {
		cleared = cleared || (ck.Name == googleStateCookie && ck.MaxAge < 0 && ck.Path == "/auth/google/callback")
	}
	if !cleared {
		t.Fatal("state cookie not cleared after the callback")
	}
}

// Before first-run setup, Google sign-in must not create a (pending) user: that
// would make setup's "no users yet" guard 409 forever. Start and callback both
// refuse, and web setup still works afterwards.
func TestGoogle_RefusedBeforeSetup(t *testing.T) {
	h, s, c, _ := googleTenvBeforeSetup(t, `{"email":"early@x.io","email_verified":true,"name":"E"}`, true)
	ctx := context.Background()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/auth/google", nil))
	if w.Code != 302 || w.Result().Header.Get("Location") != "/login?error=google" {
		t.Fatalf("start: got %d %v", w.Code, w.Result().Header)
	}
	// A callback with a valid state and cookie (a flow started before the guard) too.
	if err := c.SetGoogleState(ctx, "early", "verifier", time.Minute); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, callbackReq("early"))
	if w.Code != 302 || w.Result().Header.Get("Location") != "/login?error=google" || sessionCookie(w) != nil {
		t.Fatalf("callback: got %d %v", w.Code, w.Result().Header)
	}
	if n, err := s.CountUsers(ctx); err != nil || n != 0 {
		t.Fatalf("users=%d err=%v", n, err)
	}
	if _, err := s.BootstrapAdmin(ctx, "admin@x.io", "Admin", "hunter22hunter22"); err != nil {
		t.Fatalf("setup blocked after an early Google sign-in: %v", err)
	}
}
