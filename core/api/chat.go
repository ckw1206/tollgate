package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"tollgate/core/db/repo"
	"tollgate/core/llm"
)

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	s.ChatAs(w, r, authFrom(r.Context()))
}

// ChatAs runs the chat path for an authenticated principal: a key, or a
// key-less one (playground session) whose limits and model access come from
// the user's group only.
func (s *Server) ChatAs(w http.ResponseWriter, r *http.Request, info *repo.AuthInfo) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		WriteError(w, 413, "invalid_request_error", "request_too_large", "request body too large")
		return
	}
	req, err := llm.ParseChatRequest(body)
	if err != nil {
		WriteError(w, 400, "invalid_request_error", "invalid_request", err.Error())
		return
	}
	m, p, ok := s.Registry.Get(req.Model)
	if !ok {
		WriteError(w, 404, "invalid_request_error", "model_not_found", fmt.Sprintf("model %q not found", req.Model))
		return
	}
	if !modelAllowed(info, m.Name) {
		WriteError(w, 403, "permission_error", "model_not_allowed", fmt.Sprintf("model %q isn't allowed for this key, its owner or the owner's group", m.Name))
		return
	}
	resv, ok := s.admit(w, r, info, func() (int64, int64) { return llm.Estimate(req, m) })
	if !ok {
		return
	}
	// From here every exit must settle or release the reservation: an
	// abandoned reservation pins the scope's budget until its TTL expires.
	settled := false
	defer func() {
		if !settled {
			resv.release(s.Cache, context.Background())
		}
	}()

	start := s.Now()
	rec := newRecord(info, m, start)
	// Upstream is detached from the client so a disconnect still gets billed. A $0
	// model has nothing to bill, so tie it to the client instead: an abandoned long
	// prefill on a self-hosted backend otherwise keeps running and starves the
	// client's own retry.
	parent := context.WithoutCancel(r.Context())
	if m.Prices.Free() {
		parent = r.Context()
	}
	upCtx, cancel := context.WithTimeout(parent, upstreamTimeout)
	defer cancel()

	var u llm.Usage
	estimated := false // usage partly estimated: the stream was cut before its final usage report
	if req.Stream {
		u, estimated, err = s.stream(w, r, upCtx, m, p, req)
	} else {
		var res *llm.Result
		if res, err = p.Chat(upCtx, m, req); err == nil {
			u = res.Usage
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Tollgate-Cost", llm.FormatUSD(llm.Cost(u, m.Prices)))
			w.WriteHeader(200)
			w.Write(res.Body)
		}
	}
	if errors.Is(err, llm.ErrBadRequest) {
		if !req.Stream || !streamStarted(w) {
			WriteError(w, 400, "invalid_request_error", "unsupported", err.Error())
		}
		return // never reached upstream; nothing to bill. The deferred release frees the estimate.
	}
	fill(&rec, u, m, s.Now().Sub(start))
	if err != nil {
		rec.Status, rec.ErrorMessage = "error", err.Error()
		if estimated {
			rec.ErrorMessage += " (" + estimatedNote + ")"
		}
		// Only a $0 model's upstream can be cancelled by the client (upCtx's
		// parent); priced models keep main's labelling. Checked on upCtx, not err:
		// providers flatten the cancel into an UpstreamError string.
		clientGone := m.Prices.Free() && (errors.Is(upCtx.Err(), context.Canceled) || errors.Is(err, errClientGone))
		switch {
		case clientGone:
			rec.ErrorMessage, rec.HTTPStatus = errClientGone.Error(), 499
			if u.Tokens() == 0 {
				// The cancel lost the usage chunk, but the backend still did the
				// prefill: charge the input estimate to TPM so abandon+retry can't
				// dodge the limit. rec keeps the honest 0.
				u.Input = llm.EstimateInputTokens(req)
			}
		case req.Stream && streamStarted(w):
			rec.HTTPStatus = 200 // headers already sent
		default:
			rec.HTTPStatus = writeUpstreamError(w, err)
		}
	}
	settled = true
	s.finish(info, resv, rec, u)
}

var errClientGone = errors.New("client disconnected mid-stream")

// estimatedNote marks a spend log whose usage was partly estimated.
const estimatedNote = "usage estimated: stream ended before the final usage report"

// stream proxies SSE. If the client goes away, it stops writing; for a priced
// model the provider drains upstream (upCtx is detached from the client) so
// usage is exact, for a $0 model upCtx is cancelled and upstream stops.
//
// A priced stream that ends in an error after output arrived (the upstream
// deadline, a dropped connection, an upstream error event) never got its final
// usage report: OpenAI-compatible upstreams send all usage last, Anthropic the
// output count. That usage is raised to an estimate of what did arrive, so a
// cut stream is never billed at zero; estimated reports when that happened.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, upCtx context.Context, m *llm.Model, p llm.Provider, req *llm.ChatRequest) (u llm.Usage, estimated bool, err error) {
	sw := &streamWriter{w: w}
	stop := sw.keepalive(s.keepalive())
	defer stop() // a provider panic: net/http tears down the conn the goroutine writes to
	u, err = p.ChatStream(upCtx, m, req, sw.write)
	stop()
	if err != nil && !m.Prices.Free() && sw.outChunks > 0 {
		u, estimated = cutStreamUsage(u, req, sw.outTokens())
	}
	if sw.gone {
		return u, estimated, errClientGone
	}
	if err != nil {
		if sw.started {
			b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": err.Error(), "type": "api_error", "code": "upstream_error"}})
			sw.write(b)
		}
		return u, estimated, err
	}
	sw.start()
	io.WriteString(w, "data: [DONE]\n\n")
	sw.flush()
	return u, false, nil
}

// cutStreamUsage fills in what a cut stream never reported: the input estimate
// when no input was reported, and the output that arrived when no output count
// was. A reported count is kept as is: OpenAI-compatible and Anthropic upstreams
// send the output count only in their final report, and Gemini's running count
// is real output, so a reported figure is never replaced by a byte-based guess.
// Token counts only; the cost follows from them in integers (fill).
func cutStreamUsage(u llm.Usage, req *llm.ChatRequest, outTokens int64) (llm.Usage, bool) {
	changed := false
	if u.Input+u.CacheRead+u.CacheWrite == 0 {
		u.Input, changed = llm.EstimateInputTokens(req), true
	}
	if u.Output == 0 && outTokens > 0 {
		u.Output, changed = outTokens, true
	}
	return u, changed
}

// streamWriter is written by the provider (write) and by the keepalive
// goroutine, so both go through mu.
type streamWriter struct {
	mu            sync.Mutex
	w             http.ResponseWriter
	started, gone bool
	last          time.Time // last successful write, for keepalive

	// Output received from upstream, counted even after the client is gone (the
	// provider still drains): the floor for a stream cut before its usage report.
	outBytes, outChunks int64
}

// outTokens estimates the output tokens received: ~4 bytes per token, and at
// least one per chunk that carried output (upstreams stream a token or more per
// chunk). Like EstimateInputTokens it is a heuristic, not an upper bound.
func (sw *streamWriter) outTokens() int64 {
	return max((sw.outBytes+3)/4, sw.outChunks)
}

// streamChunk is the OpenAI-shaped chunk every provider emits; only the fields
// that carry generated output are read.
type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			Refusal          string `json:"refusal"`
			ToolCalls        []struct {
				Function struct {
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

// count adds the generated output in one chunk to the running totals.
func (sw *streamWriter) count(chunk []byte) {
	var c streamChunk
	if json.Unmarshal(chunk, &c) != nil {
		return
	}
	for _, ch := range c.Choices {
		d := ch.Delta
		n := len(d.Content) + len(d.ReasoningContent) + len(d.Reasoning) + len(d.Refusal)
		for _, tc := range d.ToolCalls {
			n += len(tc.Function.Arguments)
		}
		if n > 0 {
			sw.outBytes += int64(n)
			sw.outChunks++
		}
	}
}

// keepalive sends an SSE comment whenever the stream has been silent for every,
// so a reverse proxy's read timeout doesn't cut a request whose first token is
// slow (a long prefill on a self-hosted backend). The first comment also sends
// the headers: an upstream failure after that becomes an SSE error event with
// HTTP 200, while one within every still gets its real status code. stop waits
// for the goroutine, so nothing writes to w after the handler returns, and is
// safe to call more than once (the caller also defers it for panics).
func (sw *streamWriter) keepalive(every time.Duration) (stop func()) {
	sw.last = time.Now()
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		t := time.NewTimer(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			sw.mu.Lock()
			next := every
			if idle := time.Since(sw.last); idle >= every {
				sw.send([]byte(": keepalive\n\n"))
			} else {
				next = every - idle
			}
			gone := sw.gone
			sw.mu.Unlock()
			if gone {
				return
			}
			t.Reset(next)
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }); <-exited }
}

func (sw *streamWriter) start() {
	if sw.started {
		return
	}
	sw.started = true
	h := sw.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	sw.w.WriteHeader(200)
}

func (sw *streamWriter) flush() {
	if f, ok := sw.w.(http.Flusher); ok {
		f.Flush()
	}
}

// write never returns an error: after a client disconnect it silently discards,
// so the provider keeps reading upstream to the end.
func (sw *streamWriter) write(chunk []byte) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.count(chunk)
	sw.send(fmt.Appendf(nil, "data: %s\n\n", chunk))
	return nil
}

// send writes one SSE block, starting the stream if needed. Caller holds mu.
func (sw *streamWriter) send(b []byte) {
	if sw.gone {
		return
	}
	sw.start()
	if _, err := sw.w.Write(b); err != nil {
		sw.gone = true
		return
	}
	sw.flush()
	sw.last = time.Now()
}

// streamStarted reports whether headers went out (so a JSON error can't be written).
func streamStarted(w http.ResponseWriter) bool {
	return w.Header().Get("Content-Type") == "text/event-stream"
}

func writeUpstreamError(w http.ResponseWriter, err error) int {
	var ue *llm.UpstreamError
	if errors.As(err, &ue) {
		status := ue.Status
		if status < 400 || status > 599 {
			status = 502
		}
		WriteError(w, status, "api_error", "upstream_error", ue.Message)
		return status
	}
	WriteError(w, 502, "api_error", "upstream_error", err.Error())
	return 502
}

func newRecord(info *repo.AuthInfo, m *llm.Model, start time.Time) repo.SpendRecord {
	source := "api"
	if info.Key.ID == "" { // key-less (playground) principals bill the group only
		source = "playground"
	}
	return repo.SpendRecord{KeyID: info.Key.ID, Source: source, UserID: info.Key.UserID, GroupID: info.Key.GroupID,
		ModelID: m.ID, ModelName: m.Name, Provider: m.Provider, Status: "success", HTTPStatus: 200, CreatedAt: start}
}

func fill(rec *repo.SpendRecord, u llm.Usage, m *llm.Model, latency time.Duration) {
	rec.InputTokens, rec.OutputTokens, rec.CacheReadTokens, rec.CacheWriteTokens = u.Input, u.Output, u.CacheRead, u.CacheWrite
	rec.CostNanos = llm.Cost(u, m.Prices)
	rec.LatencyMS = latency.Milliseconds()
}
