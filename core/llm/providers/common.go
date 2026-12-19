package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"tollgate/core/llm"
)

// maxUpstreamBody caps a non-streaming upstream response read into memory.
var maxUpstreamBody = 64 << 20 // a var only so tests can shrink it

// readCapped reads a whole upstream response body, refusing one over
// maxUpstreamBody instead of buffering whatever the upstream sends.
func readCapped(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, int64(maxUpstreamBody)+1))
	if err != nil {
		// A read error names the upstream address: log it, give callers only the
		// generic transport message (504 on a deadline).
		slog.Warn("upstream body read failed", "err", err)
		ue := llm.TransportError(err)
		ue.Generated, ue.BodyBytes = true, int64(len(b))
		return nil, ue
	}
	if len(b) > maxUpstreamBody {
		return nil, &llm.UpstreamError{Status: http.StatusBadGateway, Message: "upstream response too large",
			Generated: true, BodyBytes: int64(len(b))}
	}
	return b, nil
}

func post(ctx context.Context, c *http.Client, url string, headers map[string]string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// Upstreams close idle keep-alive connections early (uvicorn: 5s) while Go keeps them 90s,
	// so a POST on a reused, already-closed connection fails with EOF. Marking the request
	// idempotent lets the Transport retry it on a fresh connection; an empty value is never
	// sent on the wire. A retry happens only before any response byte, so nothing reached the client.
	req.Header["X-Idempotency-Key"] = []string{}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		// err names the full upstream URL: log it, keep it in Detail, and give
		// callers and the spend record only a generic message.
		slog.Warn("upstream request failed", "err", err)
		return nil, llm.TransportError(err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return nil, &llm.UpstreamError{Status: resp.StatusCode, Message: upstreamMessage(b)}
	}
	return resp, nil
}

func upstreamMessage(b []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	if len(b) > 500 {
		b = b[:500]
	}
	return string(b)
}

func usageFromOpenAI(raw json.RawMessage) llm.Usage {
	var u struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		Details          struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	}
	json.Unmarshal(raw, &u)
	return llm.Usage{Input: u.PromptTokens - u.Details.CachedTokens, CacheRead: u.Details.CachedTokens, Output: u.CompletionTokens}
}
