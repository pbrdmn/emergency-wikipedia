package render

import (
	"strings"
	"testing"
)

func TestSearchTextExcludesTables(t *testing.T) {
	html := `<div class="mw-parser-output">
<table class="infobox"><tr><th>African rank</th><td>10</td></tr><tr><th>Year</th><td>2024</td></tr></table>
<p>This is the article prose about a country.</p>
<table class="wikitable"><tr><td>Table junk</td></tr></table>
<h2>History</h2><p>More useful prose.</p>
</div>`
	text := SearchText(html)
	if !strings.Contains(text, "article prose") || !strings.Contains(text, "More useful prose") {
		t.Fatalf("prose missing: %q", text)
	}
	for _, bad := range []string{"African rank", "Table junk", "Year", "2024"} {
		if strings.Contains(text, bad) {
			t.Errorf("search text still contains %q: %q", bad, text)
		}
	}
}
