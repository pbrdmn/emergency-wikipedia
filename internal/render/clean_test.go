package render

import (
	"net/url"
	"strings"
	"testing"
)

func TestCleanRewritesAndStrips(t *testing.T) {
	raw := `<div class="mw-parser-output"><p>Hello <a href="./Target">target</a> and <a href="https://example.com/x">outside</a>.</p>
<script>alert(1)</script><img src="x"><h2>Section</h2><table><tr><td>A</td></tr></table>
<p><a href="./Missing">missing</a></p></div>`
	base, _ := url.Parse("https://en.wikipedia.org/wiki/Test")
	res, err := Clean(raw, "Test", base, func(title string) (string, bool) {
		if title == "Target" {
			return "target", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<script", "<img"} {
		if strings.Contains(res.HTML, bad) {
			t.Errorf("cleaned HTML still contains %q", bad)
		}
	}
	if !strings.Contains(res.HTML, `href="/wiki/target"`) {
		t.Errorf("internal link not rewritten: %s", res.HTML)
	}
	if !strings.Contains(res.HTML, `href="/missing?title=Missing"`) {
		t.Errorf("missing link not rewritten: %s", res.HTML)
	}
	if !strings.Contains(res.HTML, `target="_blank"`) {
		t.Errorf("external link not marked: %s", res.HTML)
	}
	if len(res.Links) != 2 {
		t.Errorf("got %d links, want 2", len(res.Links))
	}
	if len(res.TOC) != 1 || res.TOC[0].Text != "Section" {
		t.Errorf("unexpected TOC: %#v", res.TOC)
	}
	if !strings.Contains(res.Text, "Hello") || !strings.Contains(res.Text, "Section") {
		t.Errorf("unexpected text: %q", res.Text)
	}
	if res.WordCount == 0 {
		t.Error("word count is zero")
	}
}

func TestCleanIgnoresNonArticleNamespaces(t *testing.T) {
	raw := `<div class="mw-parser-output"><p><a href="./File:Photo.jpg">photo</a> <a href="./Category:Things">things</a></p></div>`
	base, _ := url.Parse("https://en.wikipedia.org/wiki/Test")
	res, err := Clean(raw, "Test", base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.HTML, "/missing") {
		t.Errorf("non-article link should be unwrapped, got %s", res.HTML)
	}
}

func TestCleanKeepsReferenceList(t *testing.T) {
	raw := `<div class="mw-parser-output"><p>Body<a href="#cite_note-1">[1]</a></p><div class="mw-references-columns"><ol class="references"><li id="cite_note-1">A source <a href="#cite_ref-1">↑</a></li></ol></div></div>`
	res, err := Clean(raw, "Test", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`id="cite_note-1"`, `class="references"`, `href="#cite_ref-1"`} {
		if !strings.Contains(res.HTML, want) {
			t.Errorf("references lost %q:\n%s", want, res.HTML)
		}
	}
}
