package providers

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tollgate/core/llm"
)

// A stream cut after message_start has only Anthropic's placeholder output
// count (1): the usage must not be Final, so the gateway bills what arrived.
func TestAnthropic_StreamCutAfterMessageStart_IsNotFinal(t *testing.T) {
	srv, m := anthropicServer(t, func(w http.ResponseWriter, _ map[string]any) {
		io.WriteString(w, `event: message_start`+"\n"+`data: {"type":"message_start","message":{"usage":{"input_tokens":12,"output_tokens":1}}}`+"\n\n")
		io.WriteString(w, `event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Hi"}}`+"\n\n")
		io.WriteString(w, `event: error`+"\n"+`data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`+"\n\n")
	})
	u, err := (&Anthropic{HTTP: srv.Client()}).ChatStream(context.Background(), m,
		req(t, `{"model":"claude","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		func([]byte) error { return nil })
	if err == nil {
		t.Fatal("want the upstream error")
	}
	if u.Final || u.Input != 12 {
		t.Fatalf("usage %+v: want exact input, not Final", u)
	}
}

// A Gemini chunk without usageMetadata must not reset the running counts.
func TestGoogle_StreamKeepsUsageAcrossChunksWithoutMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "data: "+`{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1}}`+"\n\n")
		io.WriteString(w, "data: "+`{"candidates":[{"content":{"parts":[{"text":"b"}]},"finishReason":"STOP"}]}`+"\n\n")
	}))
	defer srv.Close()
	m := &llm.Model{Name: "gem", Provider: "google", UpstreamModel: "g", APIBase: srv.URL, CredentialKind: "gcp_service_account",
		Secret: []byte(`{}`), Extra: llm.Extra{VertexProject: "p", VertexLocation: "l"}}
	g := &Google{HTTP: srv.Client(), TokenFor: func(context.Context, []byte) (string, error) { return "tok", nil }}
	u, err := g.ChatStream(context.Background(), m,
		req(t, `{"model":"g","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		func([]byte) error { return nil })
	// The closing chunk carried no count, so the running one (1) isn't Final:
	// the gateway bills at least the output that arrived.
	if err != nil || u != (llm.Usage{Input: 3, Output: 1}) {
		t.Fatalf("u=%+v err=%v", u, err)
	}
}

// "stream_options": null used to panic (assignment to a nil map).
func TestOpenAI_StreamOptionsNullDoesNotPanic(t *testing.T) {
	for _, so := range []string{`null`, `"x"`, `[]`, `{"include_usage":false}`} {
		raw := `{"model":"m","stream":true,"stream_options":` + so + `,"messages":[{"role":"user","content":"hi"}]}`
		r, err := llm.ParseChatRequest([]byte(raw))
		if err != nil {
			continue // the parser may refuse a malformed value; that's fine too
		}
		b, err := chatBody(r.Raw, "up", true)
		if err != nil || !strings.Contains(string(b), `"include_usage":true`) {
			t.Fatalf("stream_options=%s: body=%s err=%v", so, b, err)
		}
	}
}

// A connection reset mid-stream names both addresses: clients get the generic
// transport message, Detail keeps it for the logs.
func TestOpenAI_StreamReadErrorIsGeneric(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 4096)
		c.Read(buf)
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n"+
			`data: {"choices":[{"delta":{"content":"hi"}}]}`+"\n\n")
		c.(*net.TCPConn).SetLinger(0) // RST instead of FIN
		c.Close()
	}()
	m := &llm.Model{Provider: "openai", UpstreamModel: "x", APIBase: "http://" + ln.Addr().String() + "/v1", Secret: []byte("k")}
	_, err = (&OpenAI{HTTP: &http.Client{}}).ChatStream(context.Background(), m,
		req(t, `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		func([]byte) error { return nil })
	var ue *llm.UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("err=%v (%T)", err, err)
	}
	if strings.Contains(err.Error(), "127.0.0.1") || ue.Message != "upstream unreachable" {
		t.Fatalf("client-visible error leaks the address: %q", err)
	}
}

// An over-cap body is marked Generated: the upstream ran it, so it's billed.
func TestReadCapped_LostBodyIsMarkedGenerated(t *testing.T) {
	old := maxUpstreamBody
	maxUpstreamBody = 8
	t.Cleanup(func() { maxUpstreamBody = old })
	_, err := readCapped(strings.NewReader("0123456789"))
	var ue *llm.UpstreamError
	if !errors.As(err, &ue) || !ue.Generated || ue.BodyBytes != 9 {
		t.Fatalf("over cap: %v", err)
	}
	maxUpstreamBody = old
	_, err = readCapped(&errAfter{})
	if !errors.As(err, &ue) || !ue.Generated || ue.BodyBytes != int64(len(`{"partial":`)) {
		t.Fatalf("read error: %v", err)
	}
}

// Gemini's early chunks can carry only the prompt count: that is not Final, so
// a stream cut there is billed on the output that arrived.
func TestGoogle_PromptOnlyUsageIsNotFinal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "data: "+`{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":3}}`+"\n\n")
	}))
	defer srv.Close()
	m := &llm.Model{Name: "gem", Provider: "google", UpstreamModel: "g", APIBase: srv.URL, CredentialKind: "gcp_service_account",
		Secret: []byte(`{}`), Extra: llm.Extra{VertexProject: "p", VertexLocation: "l"}}
	g := &Google{HTTP: srv.Client(), TokenFor: func(context.Context, []byte) (string, error) { return "tok", nil }}
	u, _ := g.ChatStream(context.Background(), m, req(t, `{"model":"g","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		func([]byte) error { return nil })
	if u.Final || u.Input != 3 {
		t.Fatalf("u=%+v: prompt-only usage must not be Final", u)
	}
}

// A running count followed by more text is not Final; the closing chunk's is.
func TestGoogle_OnlyTheClosingCountIsFinal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		final bool
		last  string
	}{
		{"cut after a running count", false, `{"candidates":[{"content":{"parts":[{"text":"more text"}]}}]}`},
		{"closing chunk with its count", true, `{"candidates":[{"content":{"parts":[{"text":"b"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":9}}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, "data: "+`{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1}}`+"\n\n")
			io.WriteString(w, "data: "+tc.last+"\n\n")
		}))
		m := &llm.Model{Name: "gem", Provider: "google", UpstreamModel: "g", APIBase: srv.URL, CredentialKind: "gcp_service_account",
			Secret: []byte(`{}`), Extra: llm.Extra{VertexProject: "p", VertexLocation: "l"}}
		g := &Google{HTTP: srv.Client(), TokenFor: func(context.Context, []byte) (string, error) { return "tok", nil }}
		u, _ := g.ChatStream(context.Background(), m, req(t, `{"model":"g","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
			func([]byte) error { return nil })
		srv.Close()
		if u.Final != tc.final {
			t.Errorf("%s: usage %+v, want Final=%v", tc.name, u, tc.final)
		}
	}
}

// A finishing chunk followed by a usage-only closing chunk: the stream ended
// normally and its last count is exact, so it must stay Final (not be raised
// to a byte estimate on a clean end).
func TestGoogle_UsageOnlyChunkAfterFinishIsFinal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "data: "+`{"candidates":[{"content":{"parts":[{"text":"    \n\n    "}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`+"\n\n")
		io.WriteString(w, "data: "+`{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`+"\n\n")
	}))
	defer srv.Close()
	m := &llm.Model{Name: "gem", Provider: "google", UpstreamModel: "g", APIBase: srv.URL, CredentialKind: "gcp_service_account",
		Secret: []byte(`{}`), Extra: llm.Extra{VertexProject: "p", VertexLocation: "l"}}
	g := &Google{HTTP: srv.Client(), TokenFor: func(context.Context, []byte) (string, error) { return "tok", nil }}
	u, err := g.ChatStream(context.Background(), m, req(t, `{"model":"g","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		func([]byte) error { return nil })
	if err != nil || u != (llm.Usage{Input: 3, Output: 2, Final: true}) {
		t.Fatalf("u=%+v err=%v", u, err)
	}
}
