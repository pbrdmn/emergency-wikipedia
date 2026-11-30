package render

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

// TerminalMarkdown converts stored article HTML into a compact, link-friendly
// document for terminal reading. Unlike the export renderer it hides raw URLs,
// extracts infoboxes into a "Quick facts" block and renders ordinary tables as
// readable rows.
func TerminalMarkdown(rawHTML string, width int) (string, error) {
	return terminalMarkdown(rawHTML, width, nil, -1, false)
}

// TerminalMarkdownWithLinks renders readable text with inline link markers.
// The selected link is marked with ▶, and missing links retain the † marker.
func TerminalMarkdownWithLinks(rawHTML string, width int, links []model.Link, selected int) (string, error) {
	return terminalMarkdown(rawHTML, width, links, selected, true)
}

func terminalMarkdown(rawHTML string, width int, links []model.Link, selected int, linkMode bool) (string, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<div id="ew-root">` + rawHTML + `</div>`))
	if err != nil {
		return "", err
	}
	root := doc.Find("#ew-root")
	if root.Length() == 0 {
		return "", fmt.Errorf("empty article HTML")
	}
	if mp := root.Find(".mw-parser-output").First(); mp.Length() > 0 {
		root = mp
	}

	root.Find("style,script,sup.reference,ol.references,.references,.reflist,.navbox,.metadata,.catlinks,.mw-editsection,.shortdescription,figure,.thumb,.gallery,.thumbcaption,figcaption,.mw-file-description").Remove()

	facts := extractFacts(root)
	root.Find("table.infobox").Remove()
	root.Find("table").Each(func(_ int, s *goquery.Selection) {
		if s.ParentsFiltered("table").Length() > 0 {
			// Nested tables are handled with their parent.
			return
		}
	})

	rw := &readWriter{width: width, linkSelected: selected}
	if linkMode {
		rw.linkMarkers = true
		rw.linkIndex = makeLinkIndex(links)
	}
	if len(facts) > 0 {
		rw.b.WriteString("### Quick facts\n\n")
		for _, f := range facts {
			rw.b.WriteString("- **" + f.Label + ":** " + f.Value + "\n")
		}
		rw.b.WriteString("\n")
	}
	walkReadable(root.Get(0), rw)
	if rw.missing > 0 {
		rw.b.WriteString("\n\n† Not included in this offline edition.\n")
	}
	return cleanReadable(rw.b.String()), nil
}

type fact struct {
	Label string
	Value string
}

func extractFacts(root *goquery.Selection) []fact {
	var facts []fact
	seen := make(map[string]bool)
	root.Find("table.infobox tr").Each(func(_ int, row *goquery.Selection) {
		th := row.ChildrenFiltered("th").First()
		if th.Length() == 0 {
			return
		}
		label := normalizeSpace(th.Text())
		if label == "" {
			return
		}
		var values []string
		row.ChildrenFiltered("td,th").Each(func(i int, cell *goquery.Selection) {
			if i == 0 && goquery.NodeName(cell) == "th" {
				return
			}
			v := normalizeSpace(nodeText(cell.Get(0)))
			v = strings.ReplaceAll(v, "\u200b", "")
			if v != "" {
				values = append(values, v)
			}
		})
		if len(values) == 0 {
			return
		}
		value := strings.Join(values, " · ")
		key := strings.ToLower(label + "|" + value)
		if seen[key] {
			return
		}
		seen[key] = true
		facts = append(facts, fact{Label: label, Value: value})
	})
	return facts
}

type readWriter struct {
	b            strings.Builder
	width        int
	missing      int
	linkMarkers  bool
	linkSelected int
	linkIndex    func(string) (int, bool)
}

func makeLinkIndex(links []model.Link) func(string) (int, bool) {
	bySlug := make(map[string]int)
	byTitle := make(map[string]int)
	for i, l := range links {
		if l.TargetSlug != "" {
			bySlug[l.TargetSlug] = i
		}
		byTitle[strings.ToLower(l.TargetTitle)] = i
	}
	return func(href string) (int, bool) {
		if strings.HasPrefix(href, "/wiki/") {
			slug, err := url.PathUnescape(strings.TrimPrefix(href, "/wiki/"))
			if err != nil {
				return 0, false
			}
			i, ok := bySlug[slug]
			return i, ok
		}
		if strings.HasPrefix(href, "/missing?") {
			u, err := url.Parse(href)
			if err != nil {
				return 0, false
			}
			i, ok := byTitle[strings.ToLower(u.Query().Get("title"))]
			return i, ok
		}
		return 0, false
	}
}

func walkReadable(n *html.Node, rw *readWriter) {
	if n.Type == html.TextNode {
		text := strings.ReplaceAll(n.Data, "\u200b", "")
		core := strings.Join(strings.Fields(text), " ")
		if core == "" {
			rw.space()
			return
		}
		if len(text) > 0 && (text[0] == ' ' || text[0] == '\n' || text[0] == '\t') {
			rw.space()
		}
		rw.b.WriteString(core)
		if len(text) > 0 && (text[len(text)-1] == ' ' || text[len(text)-1] == '\n' || text[len(text)-1] == '\t') {
			rw.space()
		}
		return
	}
	if n.Type != html.ElementNode {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkReadable(c, rw)
		}
		return
	}
	class := attrValue(n, "class")
	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.Data[1] - '0')
		if level < 2 {
			level = 2
		}
		if level > 4 {
			level = 4
		}
		rw.b.WriteString("\n\n" + strings.Repeat("#", level) + " ")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkReadable(c, rw)
		}
		rw.b.WriteString("\n\n")
		return
	case "p":
		rw.b.WriteString("\n\n")
	case "br":
		rw.b.WriteString("  \n")
	case "li":
		rw.b.WriteString("\n- ")
	case "ul", "ol":
		rw.b.WriteString("\n")
	case "blockquote":
		rw.b.WriteString("\n\n> ")
	case "pre":
		rw.b.WriteString("\n\n```\n")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkReadable(c, rw)
		}
		rw.b.WriteString("\n```\n\n")
		return
	case "code":
		if n.Parent == nil || n.Parent.Data != "pre" {
			rw.b.WriteByte('`')
		}
	case "a":
		href := attrValue(n, "href")
		sub := &readWriter{width: rw.width}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkReadable(c, sub)
		}
		text := normalizeSpace(sub.b.String())
		rw.missing += sub.missing
		if text == "" {
			return
		}
		missing := strings.HasPrefix(href, "/missing")
		if missing {
			rw.missing++
		}
		if rw.linkMarkers && rw.linkIndex != nil {
			if idx, ok := rw.linkIndex(href); ok {
				label := "**" + text + "**"
				if missing {
					label += "†"
				}
				marker := fmt.Sprintf(" [%d]", idx+1)
				if idx == rw.linkSelected {
					marker = " ▶"
				}
				rw.b.WriteString(label + marker)
				rw.linkSpace(n)
				return
			}
		}
		if missing {
			rw.b.WriteString(text + "†")
			rw.linkSpace(n)
			return
		}
		if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
			rw.b.WriteString(text + " ↗")
			rw.linkSpace(n)
			return
		}
		rw.b.WriteString(text)
		rw.linkSpace(n)
		return
	case "table":
		if strings.Contains(class, "infobox") || hasAncestorClass(n, "infobox") {
			if hasAncestorClass(n, "infobox") {
				return
			}
			return
		}
		renderReadableTable(n, rw)
		return
	case "img", "figure", "audio", "video", "source", "track", "map":
		if cap := attrValue(n, "alt"); cap != "" {
			rw.b.WriteString("[" + cap + "] ")
		}
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkReadable(c, rw)
	}
	switch n.Data {
	case "p", "div", "section", "article", "blockquote", "ul", "ol":
		rw.b.WriteString("\n\n")
	case "code":
		if n.Parent == nil || n.Parent.Data != "pre" {
			rw.b.WriteByte('`')
		}
	}
}

func renderReadableTable(n *html.Node, rw *readWriter) {
	doc := goquery.NewDocumentFromNode(n)
	doc.Find("tr").Each(func(_ int, row *goquery.Selection) {
		cells := row.ChildrenFiltered("th,td")
		if cells.Length() == 0 {
			return
		}
		var parts []string
		cells.Each(func(_ int, c *goquery.Selection) {
			t := normalizeSpace(nodeText(c.Get(0)))
			if t != "" {
				parts = append(parts, t)
			}
		})
		if len(parts) == 0 {
			return
		}
		if len(parts) == 2 {
			rw.b.WriteString("\n- **" + parts[0] + ":** " + parts[1])
		} else {
			rw.b.WriteString("\n- " + strings.Join(parts, " · "))
		}
	})
	rw.b.WriteString("\n\n")
}

func (rw *readWriter) space() {
	s := rw.b.String()
	if s == "" || strings.HasSuffix(s, " ") || strings.HasSuffix(s, "\n") {
		return
	}
	rw.b.WriteByte(' ')
}

func (rw *readWriter) linkSpace(n *html.Node) {
	next := nextTextChar(n)
	if next == 0 {
		return
	}
	switch next {
	case '.', ',', ';', ':', '!', '?', ')', ']', '}', '\'', '"':
		return
	}
	rw.space()
}

func nextTextChar(n *html.Node) rune {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type == html.TextNode {
			for _, r := range s.Data {
				if r == ' ' || r == '\n' || r == '\t' || r == '\u200b' {
					continue
				}
				return r
			}
			continue
		}
		if s.Type == html.ElementNode {
			for _, r := range strings.TrimSpace(nodeText(s)) {
				return r
			}
		}
	}
	return 0
}

func hasAncestorClass(n *html.Node, class string) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && strings.Contains(attrValue(p, "class"), class) {
			return true
		}
	}
	return false
}

func attrValue(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func cleanReadable(s string) string {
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
