package api

import (
	"errors"
	"strings"
	"testing"

	"tollgate/core/db/repo"
	"tollgate/core/llm"
)

// A non-streaming response lost after the upstream accepted it (over the read
// cap, or the read failed) is billed an estimate on a priced model, not $0:
// the request's reservation per choice, or the bytes that arrived if more.
func TestChat_LostBodyBillsAnEstimate(t *testing.T) {
	lost := &llm.UpstreamError{Status: 502, Message: "upstream response too large", Generated: true}
	fast := llm.Prices{InputMicros: 2_500_000, OutputMicros: 10_000_000}
	cases := []struct {
		name, body string
		wantOut    int64
	}{
		{"max_tokens times n", `{"model":"fast","max_tokens":2000,"n":3,"messages":[{"role":"user","content":"hi"}]}`, 6000},
		{"no max_tokens: the default reservation", chatBody, 1024},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, repo.KeyInput{})
			e.prov.err = lost
			w := e.do("POST", "/v1/chat/completions", e.raw, tc.body)
			if w.Code != 502 {
				t.Fatalf("code=%d", w.Code)
			}
			if len(e.records) != 1 {
				t.Fatalf("records=%d", len(e.records))
			}
			req, _ := llm.ParseChatRequest([]byte(tc.body))
			want := llm.Usage{Input: llm.EstimateInputTokens(req), Output: tc.wantOut}
			got := e.records[0]
			if got.OutputTokens != tc.wantOut || got.CostNanos != llm.Cost(want, fast) || got.CostNanos == 0 ||
				!strings.Contains(got.ErrorMessage, "usage estimated") {
				t.Fatalf("record=%+v, want usage %+v", got, want)
			}
		})
	}
	t.Run("$0 model stays $0", func(t *testing.T) {
		e := newEnv(t, repo.KeyInput{})
		e.prov.err = lost
		e.do("POST", "/v1/chat/completions", e.raw, strings.Replace(chatBody, `"fast"`, `"slow"`, 1))
		if len(e.records) != 1 || e.records[0].CostNanos != 0 || e.records[0].OutputTokens != 0 {
			t.Fatalf("records=%+v", e.records)
		}
	})
}

// Same for embeddings: the upstream ran the batch, so the input is billed.
func TestEmbeddings_LostBodyBillsTheInput(t *testing.T) {
	e := newEnv(t, repo.KeyInput{})
	e.prov.embedErr = &llm.UpstreamError{Status: 502, Message: "upstream response too large", Generated: true}
	w := e.do("POST", "/v1/embeddings", e.raw, `{"model":"fast","input":"hello world"}`)
	if w.Code != 502 || len(e.records) != 1 {
		t.Fatalf("code=%d records=%d", w.Code, len(e.records))
	}
	if got := e.records[0]; got.InputTokens == 0 || got.CostNanos == 0 || !strings.Contains(got.ErrorMessage, "usage estimated") {
		t.Fatalf("record=%+v", got)
	}
}

// An error that isn't an UpstreamError (a malformed api_base, an unexpected
// provider failure) can name internal hosts: clients, SSE error events and
// spend records get a generic message.
func TestChat_NonUpstreamErrorIsGeneric(t *testing.T) {
	const internal = `parse "http://10.1.2.3:8000/v1/chat/completions": invalid port`
	for _, stream := range []bool{false, true} {
		e := newEnv(t, repo.KeyInput{})
		e.prov.err = errors.New(internal)
		body := chatBody
		if stream {
			e.prov.chunks = []string{`{"a":1}`} // headers sent: the error becomes an SSE event
			body = streamBody
		}
		w := e.do("POST", "/v1/chat/completions", e.raw, body)
		if strings.Contains(w.Body.String(), "10.1.2.3") || !strings.Contains(w.Body.String(), "upstream request failed") {
			t.Fatalf("stream=%v: client body=%s", stream, w.Body)
		}
		if len(e.records) != 1 || strings.Contains(e.records[0].ErrorMessage, "10.1.2.3") {
			t.Fatalf("stream=%v: records=%+v", stream, e.records)
		}
	}
}

// A server that ignores include_usage ends cleanly with no usage report: the
// output that arrived is billed, not $0, and the record says it's estimated.
func TestChat_StreamWithoutUsageReportBillsWhatArrived(t *testing.T) {
	e := newEnv(t, repo.KeyInput{})
	e.prov.chunks = contentChunks(10) // 400 bytes = 100 tokens
	e.prov.usage = llm.Usage{}        // no usage report at all
	w := e.do("POST", "/v1/chat/completions", e.raw, streamBody)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("code=%d body=%q", w.Code, w.Body)
	}
	got := e.records[0]
	if got.Status != "success" || got.OutputTokens != 100 || got.InputTokens == 0 || got.CostNanos == 0 ||
		!strings.Contains(got.ErrorMessage, "usage estimated") {
		t.Fatalf("record=%+v", got)
	}
}
