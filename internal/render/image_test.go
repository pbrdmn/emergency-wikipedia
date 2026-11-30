package render

import "testing"

func TestLeadImage(t *testing.T) {
	html := `<div class="mw-parser-output"><table class="infobox"><tr><td><img src="//upload.wikimedia.org/example.jpg" width="250" alt="Example person"></td></tr></table></div>`
	u, alt := LeadImage(html)
	if u != "https://upload.wikimedia.org/example.jpg" {
		t.Fatalf("url = %q", u)
	}
	if alt != "Example person" {
		t.Fatalf("alt = %q", alt)
	}
	if u, _ := LeadImage(`<p>No image</p>`); u != "" {
		t.Fatalf("unexpected image %q", u)
	}
}
