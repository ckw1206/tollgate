package llm

import (
	"bufio"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// ReadSSE parses a text/event-stream and calls fn once per event.
func ReadSSE(r io.Reader, fn func(event, data string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var event string
	var data []string
	dispatch := func() error {
		if len(data) == 0 {
			event = ""
			return nil
		}
		err := fn(event, strings.Join(data, "\n"))
		event, data = "", nil
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if err := dispatch(); err != nil {
				return err
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(line[len("data:"):], " "))
		}
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return &UpstreamError{Status: http.StatusBadGateway, Message: "upstream event too large"}
		}
		// A failed read names the upstream address (a reset connection): log it,
		// give callers only the generic transport message.
		slog.Warn("upstream stream read failed", "err", err)
		return TransportError(err)
	}
	return dispatch()
}
