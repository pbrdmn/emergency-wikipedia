package export

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

func fixture() model.Article {
	return model.Article{
		Title: "Test Article", Slug: "test-article", RevisionID: 42,
		SourceURL: "https://en.wikipedia.org/wiki/Test_Article",
		HTML:      `<div class="mw-parser-output"><p>Hello <a href="/wiki/Other">other</a>.</p><h2 id="s">Section</h2><ul><li>One</li><li>Two</li></ul></div>`,
		Text:      "Hello other.\nSection\nOne\nTwo",
	}
}

func TestRenderMarkdown(t *testing.T) {
	data, ext, err := Render(fixture(), "md")
	if err != nil {
		t.Fatal(err)
	}
	if ext != "md" {
		t.Fatalf("ext = %q", ext)
	}
	s := string(data)
	if !strings.Contains(s, "# Test Article") || !strings.Contains(s, "## Section") || !strings.Contains(s, "[other](/wiki/Other)") {
		t.Fatalf("unexpected markdown:\n%s", s)
	}
	if !strings.Contains(s, "CC BY-SA 4.0") {
		t.Fatal("missing attribution")
	}
}

func TestRenderHTML(t *testing.T) {
	data, ext, err := Render(fixture(), "html")
	if err != nil {
		t.Fatal(err)
	}
	if ext != "html" {
		t.Fatalf("ext = %q", ext)
	}
	s := string(data)
	if !strings.Contains(s, "<title>Test Article") || !strings.Contains(s, "Test Article") || !strings.Contains(s, "CC BY-SA") {
		t.Fatalf("unexpected html:\n%s", s)
	}
}

func TestRenderText(t *testing.T) {
	data, _, err := Render(fixture(), "txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Hello other.") || !strings.Contains(string(data), "Source:") {
		t.Fatalf("unexpected text: %s", data)
	}
}

func TestRenderCollection(t *testing.T) {
	articles := []model.Article{fixture(), fixture()}
	data, ext, err := RenderCollection("Test Collection", articles, "md")
	if err != nil {
		t.Fatal(err)
	}
	if ext != "md" || !strings.Contains(string(data), "# Collection: Test Collection") || strings.Count(string(data), "# Test Article") != 2 {
		t.Fatalf("unexpected collection output:\n%s", data)
	}
}

func TestRenderEPUB(t *testing.T) {
	data, err := RenderEPUB("Test Collection", []model.Article{fixture()})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range zr.File {
		found[f.Name] = true
	}
	for _, name := range []string{"mimetype", "META-INF/container.xml", "OEBPS/content.opf", "OEBPS/nav.xhtml", "OEBPS/article1.xhtml"} {
		if !found[name] {
			t.Errorf("EPUB missing %s", name)
		}
	}
}
