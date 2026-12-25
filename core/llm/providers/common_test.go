package providers

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tollgate/core/llm"
)

// An upstream that drops a keep-alive connection the client reuses (uvicorn closes idle
// connections after 5s) must not surface as a 502: the POST is retried on a fresh connection.
func TestPost_RetriesOnStaleKeepAlive(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sawKey := make(chan bool, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				for n := 0; ; n++ {
					req, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					io.Copy(io.Discard, req.Body)
					_, has := req.Header["X-Idempotency-Key"]
					sawKey <- has
					if n == 1 {
						return // second request on this connection: close without answering
					}
					io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}")
				}
			}(c)
		}
	}()

	c := &http.Client{Transport: &http.Transport{}}
	url := "http://" + ln.Addr().String() + "/v1/chat/completions"
	for i := range 2 {
		resp, err := post(context.Background(), c, url, nil, []byte(`{"model":"m"}`))
		if err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	for range 3 { // first, dropped, retried
		if <-sawKey {
			t.Fatal("X-Idempotency-Key must not be sent upstream")
		}
	}
}

// A transport failure must not hand the upstream URL (internal api_base host,
// port, path) to the API client: Message is generic, Detail keeps it for logs
// and the spend record.
func TestPost_TransportErrorHidesURL(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens: connection refused
	url := "http://" + addr + "/internal-vllm/v1/chat/completions"
	_, err = post(context.Background(), http.DefaultClient, url, nil, []byte(`{}`))
	var ue *llm.UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("err=%v", err)
	}
	if ue.Status != http.StatusBadGateway || ue.Message != "upstream unreachable" {
		t.Fatalf("status=%d message=%q", ue.Status, ue.Message)
	}
	if strings.Contains(ue.Message, addr) || strings.Contains(ue.Message, "internal-vllm") {
		t.Fatalf("client message leaks URL: %q", ue.Message)
	}
	if !strings.Contains(ue.Detail, addr) || strings.Contains(err.Error(), addr) {
		t.Fatalf("detail must keep the URL, Error() must not: detail=%q err=%q", ue.Detail, err)
	}
}

func TestPost_TimeoutIsGeneric(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := post(ctx, srv.Client(), srv.URL+"/v1/chat/completions", nil, []byte(`{}`))
	var ue *llm.UpstreamError
	if !errors.As(err, &ue) || ue.Status != http.StatusGatewayTimeout || ue.Message != "upstream timeout" {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(ue.Message, srv.Listener.Addr().String()) {
		t.Fatalf("client message leaks URL: %q", ue.Message)
	}
}

// Every provider's non-streaming read goes through the same cap.
func TestChat_CapsTheResponseBodyForEveryProvider(t *testing.T) {
	old := maxUpstreamBody
	maxUpstreamBody = 1 << 10
	t.Cleanup(func() { maxUpstreamBody = old })
	big := `{"pad":"` + strings.Repeat("x", 4<<10) + `"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, big) }))
	t.Cleanup(srv.Close)
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	for name, call := range map[string]func() error{
		"anthropic": func() error {
			_, err := (&Anthropic{HTTP: srv.Client()}).Chat(context.Background(),
				&llm.Model{Provider: "anthropic", UpstreamModel: "x", APIBase: srv.URL, Secret: []byte("k")}, req(t, body))
			return err
		},
		"google": func() error {
			_, err := (&Google{HTTP: srv.Client()}).Chat(context.Background(),
				&llm.Model{Provider: "google", UpstreamModel: "x", APIBase: srv.URL + "/v1beta", CredentialKind: "api_key", Secret: []byte("k")}, req(t, body))
			return err
		},
		"openai": func() error {
			_, err := (&OpenAI{HTTP: srv.Client()}).Chat(context.Background(),
				&llm.Model{Provider: "openai", UpstreamModel: "x", APIBase: srv.URL, Secret: []byte("k")}, req(t, body))
			return err
		},
	} {
		var ue *llm.UpstreamError
		if err := call(); !errors.As(err, &ue) || ue.Status != http.StatusBadGateway || !strings.Contains(ue.Message, "too large") {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}

// errAfter yields some bytes, then fails the way a reset connection does.
type errAfter struct{ sent bool }

func (r *errAfter) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, `{"partial":`), nil
	}
	return 0, errors.New("read tcp 10.0.0.5:41234->203.0.113.7:443: read: connection reset by peer")
}

// A failed body read gets the same generic transport error as a failed dial:
// the raw error names internal and upstream addresses.
func TestReadCapped_ReadErrorIsGeneric(t *testing.T) {
	_, err := readCapped(&errAfter{})
	var ue *llm.UpstreamError
	if !errors.As(err, &ue) || ue.Status != http.StatusBadGateway || ue.Message != "upstream unreachable" {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), "10.0.0.5") || !strings.Contains(ue.Detail, "10.0.0.5") {
		t.Fatalf("client error leaks address or detail lost: err=%q detail=%q", err, ue.Detail)
	}
}
