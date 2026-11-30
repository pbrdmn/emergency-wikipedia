package render

import (
	"strings"
	"testing"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

func TestTerminalMarkdownWithLinks(t *testing.T) {
	html := `<div class="mw-parser-output"><p>Watch <a href="/wiki/netflix">Netflix</a> and <a href="/missing?title=Marbella">Marbella</a>.</p></div>`
	links := []model.Link{
		{TargetTitle: "Netflix", TargetSlug: "netflix", TargetID: 1},
		{TargetTitle: "Marbella"},
	}
	out, err := TerminalMarkdownWithLinks(html, 80, links, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"**Netflix**", "▶", "**Marbella**†", "[2]"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "/wiki/") || strings.Contains(out, "/missing?") {
		t.Fatalf("raw URLs leaked into output:\n%s", out)
	}
}
