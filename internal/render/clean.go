package render

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

type Heading struct {
	Level int
	ID    string
	Text  string
}

type Result struct {
	HTML      string
	Text      string
	Summary   string
	WordCount int
	Links     []model.Link
	TOC       []Heading
}

type Resolver func(title string) (slug string, ok bool)

var nonArticleNamespaces = map[string]bool{
	"special": true, "wikipedia": true, "file": true, "image": true, "template": true,
	"help": true, "category": true, "portal": true, "talk": true, "draft": true,
	"module": true, "mediawiki": true, "user": true, "book": true, "timedtext": true,
	"education program": true, "gadget": true, "gadget definition": true, "topic": true,
}

// Clean normalizes Parsoid/MediaWiki HTML, removes media and dangerous markup,
// rewrites internal links, and extracts search/copy text.
func Clean(rawHTML, title string, base *url.URL, resolve Resolver) (Result, error) {
	wrapped := `<div id="ew-root">` + rawHTML + `</div>`
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(wrapped))
	if err != nil {
		return Result{}, err
	}
	root := doc.Find("#ew-root")
	if root.Length() == 0 {
		return Result{}, fmt.Errorf("empty article HTML")
	}
	if mp := root.Find(".mw-parser-output").First(); mp.Length() > 0 {
		root = mp
	}

	root.Find("script,style,link,meta,base,noscript,iframe,object,embed,form,input,button,textarea,select").Remove()
	root.Find("img,picture,video,audio,source,track,map,svg,canvas").Remove()
	root.Find("figure,.thumb,.gallery,.mw-file-description").Remove()
	root.Find(".mw-editsection,.navbox,.vertical-navbox,.navbox-styles,.metadata,.ambox,.sistersitebox,.mw-empty-elt,.catlinks,.printfooter,.mw-jump-link,.mw-indicators,.shortdescription,.mw-references-columns").Remove()
	root.Find(".mw-parser-output .mw-empty-elt").Remove()
	root.Find("tr").Each(func(_ int, s *goquery.Selection) {
		if strings.TrimSpace(s.Text()) == "" && s.Find("a").Length() == 0 {
			s.Remove()
		}
	})
	root.Find("table").Each(func(_ int, s *goquery.Selection) {
		if s.ParentsFiltered(".table-wrap").Length() == 0 {
			s.Wrap("<div class=\"table-wrap\"></div>")
		}
	})

	linkSeen := make(map[string]bool)
	var links []model.Link
	linkOrdinal := 0

	root.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		href = strings.TrimSpace(href)
		if href == "" {
			return
		}
		if strings.HasPrefix(href, "#") {
			return
		}
		u, err := url.Parse(href)
		if err != nil {
			return
		}
		if base != nil && !u.IsAbs() {
			u = base.ResolveReference(u)
		}
		internal, target, frag := internalTarget(u)
		if !internal {
			if u.Scheme == "http" || u.Scheme == "https" {
				s.SetAttr("target", "_blank")
				s.SetAttr("rel", "noopener noreferrer")
				s.AddClass("external")
			} else {
				s.RemoveAttr("href")
			}
			return
		}
		if target == "" {
			// Same-page section link.
			if frag != "" {
				s.SetAttr("href", "#"+frag)
			}
			return
		}
		if isNonArticle(target) {
			s.ReplaceWithHtml(html.EscapeString(s.Text()))
			return
		}
		target = canonicalTitle(target)
		anchor := strings.TrimSpace(s.Text())
		if len(anchor) > 200 {
			anchor = anchor[:200]
		}
		if !linkSeen[target] && anchor != "" {
			linkSeen[target] = true
			links = append(links, model.Link{TargetTitle: target, Anchor: anchor, Ordinal: linkOrdinal})
			linkOrdinal++
		}
		var local string
		if resolve != nil {
			if slug, ok := resolve(target); ok && slug != "" {
				local = "/wiki/" + url.PathEscape(slug)
			}
		}
		if local == "" {
			local = "/missing?title=" + url.QueryEscape(target)
		}
		if frag != "" {
			local += "#" + frag
		}
		s.SetAttr("href", local)
		s.RemoveAttr("target")
		s.RemoveAttr("rel")
	})

	root.Find("*").Each(func(_ int, s *goquery.Selection) {
		for _, node := range s.Nodes {
			cleanAttrs(node)
		}
	})

	var toc []Heading
	usedIDs := make(map[string]int)
	root.Find("h2,h3,h4").Each(func(_ int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Text())
		if text == "" {
			return
		}
		id, _ := s.Attr("id")
		if id == "" {
			id = headingID(text)
		}
		if n := usedIDs[id]; n > 0 {
			id = fmt.Sprintf("%s-%d", id, n)
		}
		usedIDs[id]++
		s.SetAttr("id", id)
		level := 2
		if goquery.NodeName(s) == "h3" {
			level = 3
		} else if goquery.NodeName(s) == "h4" {
			level = 4
		}
		toc = append(toc, Heading{Level: level, ID: id, Text: text})
	})

	out, err := root.Html()
	if err != nil {
		return Result{}, err
	}
	out = `<div class="mw-parser-output">` + out + `</div>`

	textSel := root.Clone()
	textSel.Find("sup.reference,ol.references,.references,.reflist,.navbox,.metadata,.mw-editsection").Remove()
	text := cleanText(nodeText(textSel.Get(0)))
	summary := summaryFrom(root)
	words := len(strings.Fields(text))

	return Result{
		HTML:      out,
		Text:      text,
		Summary:   summary,
		WordCount: words,
		Links:     links,
		TOC:       toc,
	}, nil
}

func cleanAttrs(n *html.Node) {
	if n.Type != html.ElementNode {
		return
	}
	allowed := map[string]bool{
		"id": true, "class": true, "href": true, "title": true, "lang": true, "dir": true,
		"colspan": true, "rowspan": true, "scope": true, "start": true, "reversed": true,
		"type": true, "value": true, "datetime": true, "cite": true, "abbr": true,
		"align": true, "valign": true, "width": true, "height": true, "border": true,
		"cellpadding": true, "cellspacing": true, "target": true, "rel": true,
		"mathvariant": true, "display": true, "xmlns": true, "encoding": true,
		"definitionurl": true, "notation": true, "stretchy": true, "fence": true,
		"separator": true, "lspace": true, "rspace": true, "columnalign": true,
	}
	var keep []html.Attribute
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		if strings.HasPrefix(key, "on") || strings.HasPrefix(key, "data-") || key == "style" || key == "src" || key == "srcset" || key == "resource" || key == "typeof" {
			continue
		}
		if !allowed[key] {
			continue
		}
		if key == "href" {
			lower := strings.ToLower(strings.TrimSpace(a.Val))
			if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") {
				continue
			}
		}
		keep = append(keep, a)
	}
	n.Attr = keep
}

func internalTarget(u *url.URL) (bool, string, string) {
	host := strings.ToLower(u.Hostname())
	if host != "" && host != "en.wikipedia.org" && host != "wikipedia.org" && host != "www.wikipedia.org" && host != "zim.local" {
		return false, "", ""
	}
	path := u.EscapedPath()
	idx := strings.Index(path, "/wiki/")
	if idx < 0 {
		return false, "", ""
	}
	raw := path[idx+len("/wiki/"):]
	title, err := url.PathUnescape(raw)
	if err != nil {
		title = raw
	}
	title = strings.TrimPrefix(title, "A/")
	title = strings.TrimPrefix(title, "C/")
	title = strings.ReplaceAll(title, "_", " ")
	title = strings.TrimSpace(title)
	frag := u.Fragment
	return true, title, frag
}

func isNonArticle(title string) bool {
	if title == "" || strings.HasPrefix(title, "_") {
		return true
	}
	parts := strings.SplitN(title, ":", 2)
	if len(parts) == 2 && nonArticleNamespaces[strings.ToLower(strings.TrimSpace(parts[0]))] {
		return true
	}
	return false
}

func canonicalTitle(t string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return t
	}
	r := []rune(t)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}

func headingID(s string) string {
	var b strings.Builder
	last := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			last = false
		} else if !last && b.Len() > 0 {
			b.WriteByte('-')
			last = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "section"
	}
	return out
}

func summaryFrom(root *goquery.Selection) string {
	var summary string
	root.Find("p").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if s.ParentsFiltered("table,.infobox,.navbox,.metadata").Length() > 0 {
			return true
		}
		t := normalizeSpace(s.Text())
		if len(t) < 40 {
			return true
		}
		summary = t
		return false
	})
	if len(summary) > 400 {
		summary = summary[:400] + "…"
	}
	return summary
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func cleanText(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = normalizeSpace(line)
		if line == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "br": true,
	"caption": true, "dd": true, "div": true, "dl": true, "dt": true, "figcaption": true,
	"figure": true, "footer": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "header": true, "hr": true, "li": true, "main": true,
	"nav": true, "ol": true, "p": true, "pre": true, "section": true, "table": true,
	"td": true, "th": true, "tr": true, "ul": true,
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			return
		}
		block := blockTags[n.Data]
		if block {
			b.WriteByte('\n')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if block {
			b.WriteByte('\n')
		}
	}
	walk(n)
	return b.String()
}
