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
