package render

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
)

func ExtractTOC(html string) []Heading {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		return nil
	}
	var out []Heading
	doc.Find("h2,h3,h4").Each(func(_ int, s *goquery.Selection) {
		id, _ := s.Attr("id")
		text := strings.TrimSpace(s.Text())
		if id == "" || text == "" {
			return
		}
		level := 2
		switch goquery.NodeName(s) {
		case "h3":
			level = 3
		case "h4":
			level = 4
		}
		out = append(out, Heading{Level: level, ID: id, Text: text})
	})
	return out
}
