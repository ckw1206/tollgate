package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tollgate/core/llm"
)

func TestGoogle_AIStudio_Chat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-x:generateContent" || r.Header.Get("x-goog-api-key") != "gk" {
			t.Errorf("path=%s key=%q", r.URL.Path, r.Header.Get("x-goog-api-key"))
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		sys := body["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)
		contents := body["contents"].([]any)
		gc := body["generationConfig"].(map[string]any)
		if sys["text"] != "be brief" || len(contents) != 2 || contents[1].(map[string]any)["role"] != "model" || gc["maxOutputTokens"] != float64(50) {
			t.Errorf("body=%v", body)
		}
		io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],
			"usageMetadata":{"promptTokenCount":40,"cachedContentTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":20}}`)
	}))
	defer srv.Close()
	m := &llm.Model{Name: "gem", Provider: "google", UpstreamModel: "gemini-x", APIBase: srv.URL + "/v1beta", CredentialKind: "api_key", Secret: []byte("gk")}
	res, err := (&Google{HTTP: srv.Client()}).Chat(context.Background(), m, req(t, `{"model":"gem","max_tokens":50,"messages":[
		{"role":"developer","content":"be brief"},{"role":"user","content":"hello"},{"role":"assistant","content":"yo"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage != (llm.Usage{Input: 30, CacheRead: 10, Output: 25}) {
		t.Fatalf("usage %+v", res.Usage)
	}
}

func TestGoogle_Vertex_StreamURLAndToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "/v1/projects/proj/locations/us-east5/publishers/google/models/gemini-x:streamGenerateContent"
		if r.URL.Path != want || r.URL.Query().Get("alt") != "sse" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("path=%s q=%s auth=%q", r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"))
		}
		io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"a\"}]}}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":1}}\n\n")
		io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"b\"}]},\"finishReason\":\"MAX_TOKENS\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":2}}\n\n")
	}))
	defer srv.Close()
	g := &Google{HTTP: srv.Client(), TokenFor: func(context.Context, []byte) (string, error) { return "tok", nil }}
	m := &llm.Model{Name: "gem", Provider: "google", UpstreamModel: "gemini-x", APIBase: srv.URL, CredentialKind: "gcp_service_account",
		Secret: []byte(`{}`), Extra: llm.Extra{VertexProject: "proj", VertexLocation: "us-east5"}}
	var chunks []string
	u, err := g.ChatStream(context.Background(), m, req(t, `{"model":"gem","stream":true,"messages":[{"role":"user","content":"x"}]}`),
		func(c []byte) error { chunks = append(chunks, string(c)); return nil })
	if err != nil {
		t.Fatal(err)
	}
	// role + 2 text + finish
	if len(chunks) != 4 || !strings.Contains(chunks[1], `"content":"a"`) || !strings.Contains(chunks[2], `"content":"b"`) ||
		!strings.Contains(chunks[3], `"finish_reason":"length"`) || u != (llm.Usage{Input: 3, Output: 2, Final: true}) {
		t.Fatalf("chunks=%v usage=%+v", chunks, u)
	}
}

// The global location has its own host, not a "global-" prefixed one.
func TestGoogle_VertexHostFollowsLocation(t *testing.T) {
	for loc, want := range map[string]string{
		"":             "https://us-central1-aiplatform.googleapis.com/v1/projects/p/locations/us-central1/",
		"europe-west4": "https://europe-west4-aiplatform.googleapis.com/v1/projects/p/locations/europe-west4/",
		"global":       "https://aiplatform.googleapis.com/v1/projects/p/locations/global/",
	} {
		g := &Google{TokenFor: func(context.Context, []byte) (string, error) { return "tok", nil }}
		url, _, err := g.endpoint(context.Background(), &llm.Model{UpstreamModel: "x", CredentialKind: "gcp_service_account",
			Extra: llm.Extra{VertexProject: "p", VertexLocation: loc}}, false)
		if err != nil || !strings.HasPrefix(url, want) {
			t.Errorf("%q: %s (%v), want prefix %s", loc, url, err, want)
		}
	}
}

func TestGoogle_VertexRequiresProject(t *testing.T) {
	g := &Google{HTTP: http.DefaultClient, TokenFor: func(context.Context, []byte) (string, error) { return "t", nil }}
	m := &llm.Model{Provider: "google", UpstreamModel: "x", CredentialKind: "gcp_service_account"}
	if _, err := g.Chat(context.Background(), m, req(t, `{"model":"g","messages":[{"role":"user","content":"x"}]}`)); !errors.Is(err, llm.ErrBadRequest) {
		t.Fatalf("err=%v", err)
	}
}

// A Vertex token failure can name the service account and project: the client
// gets a generic message, the detail stays server-side.
func TestGoogle_VertexTokenErrorIsGeneric(t *testing.T) {
	tokenErr := errors.New(`oauth2: cannot fetch token for tg-sa@secret-proj-123.iam.gserviceaccount.com`)
	g := &Google{HTTP: http.DefaultClient, TokenFor: func(context.Context, []byte) (string, error) { return "", tokenErr }}
	m := &llm.Model{Name: "gem", Provider: "google", UpstreamModel: "x", CredentialKind: "gcp_service_account",
		Secret: []byte(`{}`), Extra: llm.Extra{VertexProject: "secret-proj-123"}}
	_, err := g.Chat(context.Background(), m, req(t, `{"model":"g","messages":[{"role":"user","content":"x"}]}`))
	var ue *llm.UpstreamError
	if !errors.As(err, &ue) || ue.Status != http.StatusBadGateway || ue.Message != "upstream authentication failed" {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(ue.Message, "secret-proj") || !strings.Contains(ue.Detail, "secret-proj") {
		t.Fatalf("message=%q detail=%q", ue.Message, ue.Detail)
	}
}
