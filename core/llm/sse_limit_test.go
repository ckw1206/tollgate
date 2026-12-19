package llm

import (
	"errors"
	"strings"
	"testing"
)

// An event over the scanner's limit is a generic upstream error, not a raw one.
func TestReadSSE_OversizedEventIsGeneric(t *testing.T) {
	err := ReadSSE(strings.NewReader("data: "+strings.Repeat("x", 5<<20)+"\n\n"), func(string, string) error { return nil })
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.Message != "upstream event too large" {
		t.Fatalf("err=%v", err)
	}
}
