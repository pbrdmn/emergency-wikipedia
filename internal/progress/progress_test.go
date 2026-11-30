package progress

import (
	"bytes"
	"strings"
	"testing"
)

func TestPlainProgress(t *testing.T) {
	var buf bytes.Buffer
	r := NewWriter(&buf, "plain")
	r.Update("fetching", 1, 10, "")
	r.Update("fetching", 10, 10, "done")
	r.Finish()
	out := buf.String()
	if !strings.Contains(out, "Phase 3/4") || !strings.Contains(out, "Fetching articles") || !strings.Contains(out, "10/10") {
		t.Fatalf("unexpected progress output: %q", out)
	}
}

func TestProgressNone(t *testing.T) {
	var buf bytes.Buffer
	r := NewWriter(&buf, "none")
	r.Update("ranking", 1, 10, "")
	r.Finish()
	if buf.Len() != 0 {
		t.Fatalf("expected no output, got %q", buf.String())
	}
}
