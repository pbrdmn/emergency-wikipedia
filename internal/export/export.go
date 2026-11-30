package export

import (
	"fmt"
	stdhtml "html"
	"strings"

	"github.com/PuerkitoBio/goquery"
	xhtml "golang.org/x/net/html"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

const embeddedCSS = `
:root{color-scheme:light dark;--fg:#202122;--muted:#54595d;--bg:#fff;--link:#3366cc;--border:#a2a9b1}
@media (prefers-color-scheme:dark){:root{--fg:#e8e8e8;--muted:#a8b0b8;--bg:#101418;--link:#8ab4f8;--border:#3b444c}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.65 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:820px;margin:0 auto;padding:2rem 1.25rem 4rem}
h1,h2,h3,h4{line-height:1.25;margin:1.8em 0 .5em;font-weight:650}
h1{font-size:2rem;margin-top:0}
a{color:var(--link);text-decoration:none}a:hover{text-decoration:underline}
table{border-collapse:collapse;width:100%;margin:1rem 0;font-size:.92em}
th,td{border:1px solid var(--border);padding:.35rem .55rem;vertical-align:top}
.infobox{float:right;width:min(22rem,100%);margin:0 0 1rem 1.5rem;font-size:.9em}
.infobox th{background:rgba(127,127,127,.12)}
blockquote{border-left:4px solid var(--border);margin:1rem 0;padding:.2rem 0 .2rem 1rem;color:var(--muted)}
code,pre{font-family:ui-monospace,monospace;background:rgba(127,127,127,.12);border-radius:4px}
code{padding:.1rem .3rem}pre{padding:.8rem;overflow:auto}
img{max-width:100%;height:auto}
.thumb,.gallery,figure{display:none}
.reference{font-size:.75em}
.attribution{margin-top:3rem;padding-top:1rem;border-top:1px solid var(--border);color:var(--muted);font-size:.85em}
@media print{body{background:#fff;color:#000}main{max-width:none;padding:0}a{color:#000}.attribution{page-break-inside:avoid}}
`

func Render(a model.Article, format string) ([]byte, string, error) {
	switch strings.ToLower(format) {
	case "txt", "text":
		return []byte(a.Text + attribution(a)), "txt", nil
	case "md", "markdown":
		md, err := Markdown(a)
		if err != nil {
			return nil, "", err
		}
		return []byte(md), "md", nil
	case "html", "htm":
		return []byte(HTML(a, false)), "html", nil
	case "print":
		return []byte(HTML(a, true)), "html", nil
	default:
		return nil, "", fmt.Errorf("unsupported export format %q", format)
	}
}

func attribution(a model.Article) string {
	src := a.SourceURL
	if src == "" {
		src = "https://en.wikipedia.org/wiki/" + strings.ReplaceAll(a.Title, " ", "_")
	}
	rev := ""
	if a.RevisionID > 0 {
		rev = fmt.Sprintf(" Revision %d.", a.RevisionID)
	}
	return fmt.Sprintf("\n\n---\nSource: %s.%s Text is available under CC BY-SA 4.0.\n", src, rev)
}

func HTML(a model.Article, printMode bool) string {
	body := a.HTML
	title := stdhtml.EscapeString(a.Title)
	src := stdhtml.EscapeString(a.SourceURL)
	if src == "" {
		src = "https://en.wikipedia.org/wiki/" + strings.ReplaceAll(a.Title, " ", "_")
	}
	rev := ""
	if a.RevisionID > 0 {
		rev = fmt.Sprintf(" · revision %d", a.RevisionID)
	}
	extra := ""
	if printMode {
		extra = `<meta name="robots" content="noindex">`
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s — Emergency Wikipedia</title>%s<style>%s</style></head>
<body><main><h1>%s</h1>
%s
<div class="attribution">From <a href="%s">Wikipedia</a>%s. Text is available under the <a href="https://creativecommons.org/licenses/by-sa/4.0/">CC BY-SA 4.0</a> license.</div>
</main></body></html>`, title, extra, embeddedCSS, title, body, src, rev)
}

// Markdown converts the cleaned article HTML into a readable Markdown document.
func Markdown(a model.Article) (string, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<div id="ew-root">` + a.HTML + `</div>`))
	if err != nil {
		return "", err
	}
	root := doc.Find("#ew-root")
	var b strings.Builder
	b.WriteString("# " + a.Title + "\n\n")
	walk(root.Get(0), &b)
	b.WriteString(attribution(a))
	return cleanMarkdown(b.String()), nil
}

func cleanMarkdown(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, line := range lines {
		line = strings.TrimRight(line, " ")
		if line == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n")) + "\n"
}

func walk(n *xhtml.Node, b *strings.Builder) {
	if n.Type == xhtml.TextNode {
		t := strings.TrimSpace(n.Data)
		if t != "" {
			b.WriteString(t)
			b.WriteByte(' ')
		}
		return
	}
	if n.Type != xhtml.ElementNode {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, b)
		}
		return
	}
	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.Data[1] - '0')
		b.WriteString("\n\n" + strings.Repeat("#", level) + " ")
	case "p", "div", "section", "article":
		b.WriteString("\n\n")
	case "br":
		b.WriteString("  \n")
	case "li":
		b.WriteString("\n- ")
	case "tr":
		b.WriteString("\n| ")
	case "td", "th":
		b.WriteString(" ")
	case "blockquote":
		b.WriteString("\n\n> ")
	case "pre":
		b.WriteString("\n\n```\n")
	case "code":
		if n.Parent != nil && n.Parent.Data != "pre" {
			b.WriteByte('`')
		}
	case "strong", "b":
		b.WriteString("**")
	case "em", "i":
		b.WriteString("*")
	case "a":
		href := attr(n, "href")
		if href != "" && !strings.HasPrefix(href, "#") {
			var label strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, &label)
			}
			b.WriteString("[" + strings.TrimSpace(label.String()) + "](" + href + ")")
			return
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, b)
	}
	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "section", "article", "blockquote":
		b.WriteString("\n\n")
	case "pre":
		b.WriteString("\n```\n\n")
	case "code":
		if n.Parent != nil && n.Parent.Data != "pre" {
			b.WriteByte('`')
		}
	case "strong", "b":
		b.WriteString("**")
	case "em", "i":
		b.WriteString("*")
	case "tr":
		b.WriteString(" |")
	}
}

func attr(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
