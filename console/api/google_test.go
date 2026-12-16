package consoleapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"tollgate/console/auth"
	"tollgate/core/cache"
	"tollgate/core/db/dbtest"
	"tollgate/core/db/repo"
)

// stubGoogle serves the token and userinfo endpoints of a fake Google.
func stubGoogle(t *testing.T, userinfo string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"***","token_type":"Bearer","expires_in":3600}`))
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(userinfo))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// googleTenv is a CSRF-wrapped console server with Google configured (or not,
// when google is false), pointing the OAuth endpoints at a stub. It returns the
// handler, store, and cache.
func googleTenv(t *testing.T, userinfo string, google bool) (http.Handler, *repo.Store, *cache.Cache) {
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
	return auth.CSRF(base, mux), s, c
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
	h, _, c := googleTenv(t, `{}`, true)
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
	// The state nonce must be stored, one-shot.
	if !c.ConsumeGoogleState(context.Background(), vals.Get("state")) {
		t.Fatal("state not stored")
	}
	if c.ConsumeGoogleState(context.Background(), vals.Get("state")) {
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
			h, s, c := googleTenv(t, tc.userinfo, true)
			ctx := context.Background()
			if tc.existing != "" {
				u, _ := s.CreateUser(ctx, "member@x.io", "M", "hunter22hunter22", "member", mustGroup(t, s).ID)
				if tc.existing == "disabled" {
					d := true
					if _, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Disabled: &d}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.state != "nope" {
				if err := c.SetGoogleState(ctx, tc.state, time.Minute); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := s.CountUsers(ctx)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/auth/google/callback?code=***&state="+tc.state, nil))
			if tc.want == "ok" {
				if w.Code != 302 || w.Result().Header.Get("Location") != "/" {
					t.Fatalf("got %d %v", w.Code, w.Result().Header)
				}
				if len(w.Result().Cookies()) == 0 {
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
		h, _, c := googleTenv(t, `{"email":"r@x.io","email_verified":true,"name":"R"}`, true)
		ctx := context.Background()
		if err := c.SetGoogleState(ctx, "once", time.Minute); err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{"/", "/login?error=google"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/auth/google/callback?code=***&state=once", nil))
			if w.Result().Header.Get("Location") != want {
				t.Fatalf("attempt %d: got %s want %s", i, w.Result().Header.Get("Location"), want)
			}
		}
	})
}

func TestGoogleUnconfigured(t *testing.T) {
	h, _, _ := googleTenv(t, `{}`, false)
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
