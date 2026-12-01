package search

import (
	"strconv"
	"strings"
)

type Filter struct {
	TitleOnly  bool
	Bookmarked bool
	RecentDays int
	Folder     string
}

// ParseFilters extracts supported search operators and returns the remaining
// text query:
//
//	title:foo        title-only search
//	bookmarked:true  only bookmarked articles
//	folder:A/B       only bookmarks in a folder path (collection: is an alias)
//	recent:7d        only articles read in the last 7 days
func ParseFilters(input string) (string, string, Filter) {
	var body, title []string
	var f Filter
	for _, field := range strings.Fields(input) {
		lower := strings.ToLower(field)
		switch {
		case strings.HasPrefix(lower, "title:"):
			v := strings.TrimSpace(field[len("title:"):])
			if v != "" {
				title = append(title, v)
			}
			f.TitleOnly = true
		case strings.HasPrefix(lower, "bookmarked:"):
			v := strings.ToLower(strings.TrimSpace(field[len("bookmarked:"):]))
			f.Bookmarked = v == "1" || v == "true" || v == "yes"
		case strings.HasPrefix(lower, "folder:"), strings.HasPrefix(lower, "collection:"):
			key := "folder:"
			if strings.HasPrefix(lower, "collection:") {
				key = "collection:"
			}
			v := strings.TrimSpace(field[len(key):])
			if v != "" {
				f.Folder = v
			}
		case strings.HasPrefix(lower, "recent:"):
			v := strings.TrimSpace(field[len("recent:"):])
			v = strings.TrimSuffix(strings.ToLower(v), "d")
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				f.RecentDays = n
			}
		default:
			body = append(body, field)
		}
	}
	return strings.Join(body, " "), strings.Join(title, " "), f
}
