package llm

import "testing"

func TestEstimateLostChat(t *testing.T) {
	parse := func(s string) *ChatRequest {
		r, err := ParseChatRequest([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	openai := &Model{Provider: "openai", ContextWindow: 8000}
	anthropic := &Model{Provider: "anthropic", ContextWindow: 8000}
	n4 := parse(`{"model":"m","max_tokens":1000,"n":4,"messages":[{"role":"user","content":"hi"}]}`)
	for _, c := range []struct {
		name  string
		req   *ChatRequest
		m     *Model
		bytes int64
		want  int64
	}{
		{"reservation times n (openai)", n4, openai, 0, 4000},
		{"n ignored where it isn't forwarded", n4, anthropic, 0, 1000},
		{"bytes never exceed max_tokens per choice", n4, openai, 1 << 30, 4000},
		{"no max_tokens: bytes that arrived win when larger", parse(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`), anthropic, 20000, 5000},
		{"no max_tokens: capped at the context window", parse(`{"model":"m","n":2,"messages":[{"role":"user","content":"hi"}]}`), openai, 1 << 30, 16000},
		{"no max_tokens: the default", parse(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`), openai, 0, defaultOutputTokens},
		{"max_tokens clamped to the context window", parse(`{"model":"m","max_tokens":50000,"messages":[{"role":"user","content":"hi"}]}`), openai, 0, 8000},
	} {
		if got := EstimateLostChat(c.req, c.m, c.bytes).Output; got != c.want {
			t.Errorf("%s: output %d, want %d", c.name, got, c.want)
		}
	}
}
