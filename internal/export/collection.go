package export

import (
	"fmt"
	stdhtml "html"
	"strings"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

// RenderFolder exports several articles from a bookmark folder as one
// Markdown, text, HTML or EPUB file.
func RenderFolder(name string, articles []model.Article, format string) ([]byte, string, error) {
	switch strings.ToLower(format) {
	case "md", "markdown":
		var b strings.Builder
		b.WriteString("# Bookmarks: " + name + "\n\n")
		for _, a := range articles {
			md, err := Markdown(a)
			if err != nil {
				return nil, "", err
			}
			b.WriteString(strings.TrimSpace(md))
			b.WriteString("\n\n---\n\n")
		}
		return []byte(b.String()), "md", nil
	case "txt", "text":
		var b strings.Builder
		b.WriteString("Bookmarks: " + name + "\n\n")
		for _, a := range articles {
			b.WriteString(a.Title + "\n" + strings.Repeat("=", len(a.Title)) + "\n\n")
			b.WriteString(a.Text)
			b.WriteString(attribution(a))
			b.WriteString("\n\n")
		}
		return []byte(b.String()), "txt", nil
	case "epub":
		data, err := RenderEPUB(name, articles)
		return data, "epub", err
	case "html", "htm":
		var b strings.Builder
		b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><title>`)
		b.WriteString(stdhtml.EscapeString(name))
		b.WriteString(` — Emergency Wikipedia</title><style>` + embeddedCSS + `</style></head><body><main>`)
		b.WriteString("<h1>Bookmarks: " + stdhtml.EscapeString(name) + "</h1>")
		for _, a := range articles {
			b.WriteString("<article><h2>" + stdhtml.EscapeString(a.Title) + "</h2>")
			b.WriteString(a.HTML)
			b.WriteString(`<div class="attribution">From <a href="` + stdhtml.EscapeString(a.SourceURL) + `">Wikipedia</a>. Text is available under CC BY-SA 4.0.</div></article>`)
		}
		b.WriteString("</main></body></html>")
		return []byte(b.String()), "html", nil
	default:
		return nil, "", fmt.Errorf("unsupported folder format %q", format)
	}
}
