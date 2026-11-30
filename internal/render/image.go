package render

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// LeadImage returns the first useful image URL and alt text from raw article
// HTML. It is intended for the page image / infobox image, not all media.
func LeadImage(rawHTML string) (string, string) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<div id="ew-root">` + rawHTML + `</div>`))
	if err != nil {
		return "", ""
	}
	root := doc.Find("#ew-root")
	selectors := []string{
		"table.infobox img",
		"figure img",
		"img.mw-file-element",
		"img",
	}
	for _, sel := range selectors {
		var foundURL, foundAlt string
		root.Find(sel).EachWithBreak(func(_ int, s *goquery.Selection) bool {
			src, _ := s.Attr("src")
			src = strings.TrimSpace(src)
			if src == "" {
				return true
			}
			if strings.HasPrefix(src, "//") {
				src = "https:" + src
			}
			if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
				return true
			}
			if w, ok := s.Attr("width"); ok && (w == "1" || w == "2") {
				return true
			}
			foundURL = src
			foundAlt, _ = s.Attr("alt")
			foundAlt = strings.TrimSpace(foundAlt)
			return false
		})
		if foundURL != "" {
			return foundURL, foundAlt
		}
	}
	return "", ""
}
