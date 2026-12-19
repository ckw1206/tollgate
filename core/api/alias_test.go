package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tollgate/core/db/repo"
)

// Clients configured with the bare site URL as their base URL call the gateway
// routes without /v1. The aliases serve the same API; GET /models stays the
// console's page for browsers.
func TestRootAliases(t *testing.T) {
	e := newEnv(t, repo.KeyInput{})
	page := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<html>console</html>")
	})
	mux := http.NewServeMux()
	e.srv.Register(mux)
	e.srv.RegisterRootAliases(mux, page)
	mux.Handle("GET /", page)

	send := func(method, path, accept, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	isJSON := func(w *httptest.ResponseRecorder) bool {
		return strings.HasPrefix(w.Header().Get("Content-Type"), "application/json")
	}

	t.Run("chat completions", func(t *testing.T) {
		w := send("POST", "/chat/completions", "", e.raw, chatBody)
		if w.Code != 200 || !isJSON(w) || len(e.records) != 1 {
			t.Fatalf("code=%d type=%q records=%d body=%s", w.Code, w.Header().Get("Content-Type"), len(e.records), w.Body)
		}
	})
	t.Run("embeddings", func(t *testing.T) {
		w := send("POST", "/embeddings", "", e.raw, `{"model":"fast","input":"hi"}`)
		if w.Code != 200 || !isJSON(w) {
			t.Fatalf("code=%d body=%s", w.Code, w.Body)
		}
	})
	t.Run("models with a key", func(t *testing.T) {
		w := send("GET", "/models", "text/html,*/*", e.raw, "")
		var b struct {
			Object string
			Data   []struct{ ID string }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &b) != nil || b.Object != "list" || len(b.Data) == 0 {
			t.Fatalf("code=%d body=%s", w.Code, w.Body)
		}
		if v := w.Header().Get("Vary"); !strings.Contains(v, "Authorization") || !strings.Contains(v, "Accept") {
			t.Fatalf("Vary=%q", v)
		}
	})
	t.Run("models without a key: API clients get a JSON 401", func(t *testing.T) {
		for _, accept := range []string{"", "*/*", "application/json"} {
			if w := send("GET", "/models", accept, "", ""); w.Code != 401 || !isJSON(w) {
				t.Fatalf("Accept %q: code=%d type=%q", accept, w.Code, w.Header().Get("Content-Type"))
			}
		}
	})
	t.Run("models page in a browser", func(t *testing.T) {
		w := send("GET", "/models", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "console") {
			t.Fatalf("code=%d body=%s", w.Code, w.Body)
		}
		if v := w.Header().Get("Vary"); !strings.Contains(v, "Accept") {
			t.Fatalf("Vary=%q", v)
		}
	})
	t.Run("routing around /models", func(t *testing.T) {
		browser := "text/html,application/xhtml+xml,*/*;q=0.8"
		for _, c := range []struct{ method, path, accept, authz string }{
			{"GET", "/models", browser, "Basic dXNlcjpwYXNz"}, // a proxy's Basic auth is not an API key
			{"HEAD", "/models", browser, ""},
			{"GET", "/models/", browser, ""},
			{"GET", "/models/credentials", browser, ""},
		} {
			r := httptest.NewRequest(c.method, c.path, nil)
			r.Header.Set("Accept", c.accept)
			if c.authz != "" {
				r.Header.Set("Authorization", c.authz)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != 200 || isJSON(w) {
				t.Errorf("%s %s (Authorization %q): code=%d type=%q, want the page", c.method, c.path, c.authz, w.Code, w.Header().Get("Content-Type"))
			}
		}
	})
	t.Run("a bad key still gets the gateway's 401", func(t *testing.T) {
		if w := send("POST", "/chat/completions", "", "tg-nope", chatBody); w.Code != 401 || errCode(t, w) != "invalid_api_key" {
			t.Fatalf("code=%d body=%s", w.Code, w.Body)
		}
	})
}
