package render

import (
	"strings"
	"testing"
)

func TestTerminalMarkdown(t *testing.T) {
	html := `<div class="mw-parser-output">
<table class="infobox"><tr><th>Born</th><td>19 February 2004</td></tr><tr><th>Citizenship</th><td>United Kingdom</td></tr></table>
<p>Brown is an <a href="/wiki/actor">actor</a> from <a href="/missing?title=Marbella">Marbella</a>.</p>
<h2>Career</h2>
<p>She appeared in <a href="https://en.wikipedia.org/wiki/Netflix">Netflix</a> productions.</p>
<table class="wikitable"><tr><th>Year</th><th>Title</th></tr><tr><td>2016</td><td>Stranger Things</td></tr></table>
<ul><li>One</li><li>Two</li></ul>
</div>`
	out, err := TerminalMarkdown(html, 80)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Quick facts", "**Born:** 19 February 2004", "**Citizenship:** United Kingdom", "actor", "Marbella†", "## Career", "Netflix", "Stranger Things", "- One"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, bad := range []string{"/wiki/", "/missing?", "http://", "https://", "| Born |"} {
		if strings.Contains(out, bad) {
			t.Errorf("output should not contain %q:\n%s", bad, out)
		}
	}
}
