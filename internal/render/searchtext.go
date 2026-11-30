package render

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// SearchText extracts readable prose for full-text search. Tables, infoboxes,
// navigation boxes and references are intentionally omitted so search snippets
// do not contain raw table cells or column labels.
func SearchText(rawHTML string) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<div id="ew-root">` + rawHTML + `</div>`))
	if err != nil {
		return ""
	}
	root := doc.Find("#ew-root")
	if root.Length() == 0 {
		return ""
	}
	if mp := root.Find(".mw-parser-output").First(); mp.Length() > 0 {
		root = mp
	}
	root.Find("style,script,table,.infobox,.navbox,.vertical-navbox,.metadata,.ambox,.sistersitebox,sup.reference,ol.references,.references,.reflist,.catlinks,.mw-editsection,.shortdescription,figure,.thumb,.gallery").Remove()
	return cleanText(nodeText(root.Get(0)))
}
