package llm

import (
	"strings"
	"testing"
)

func TestReadSSE(t *testing.T) {
	in := "event: message_start\ndata: {\"a\":1}\n\n: comment\ndata: line1\ndata: line2\n\ndata: [DONE]\n\n"
	var got []string
	err := ReadSSE(strings.NewReader(in), func(ev, data string) error {
		got = append(got, ev+"|"+data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`message_start|{"a":1}`, "|line1\nline2", "|[DONE]"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %q", got)
	}
}

// One event can be far larger than bufio.Scanner's default 64 KiB line.
func TestReadSSE_LargeEvent(t *testing.T) {
	want := strings.Repeat("x", 1<<20)
	var got string
	if err := ReadSSE(strings.NewReader("data: "+want+"\n\n"), func(_, data string) error { got = data; return nil }); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %d bytes, want %d", len(got), len(want))
	}
}
