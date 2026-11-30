package search

import (
	"strings"
	"unicode"
)

// Query converts human input into a safe FTS5 MATCH expression.
// It supports quoted phrases and a trailing * on a term.
func Query(input string) string {
	input = strings.TrimSpace(input)
	if input == "" {
		return ""
	}
	var terms []string
	var cur strings.Builder
	inQuote := false
	flush := func() {
		t := strings.TrimSpace(cur.String())
		cur.Reset()
		if t == "" {
			return
		}
		prefix := strings.HasSuffix(t, "*")
		t = strings.Trim(t, "*")
		t = strings.Trim(t, `"`)
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		if strings.HasPrefix(t, "-") {
			t = strings.TrimSpace(strings.TrimPrefix(t, "-"))
		}
		t = strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) || r == '-' || r == '_' || r == '\'' {
				return r
			}
			return ' '
		}, t)
		t = strings.Join(strings.Fields(t), " ")
		if t == "" {
			return
		}
		q := `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
		if prefix {
			q += "*"
		}
		terms = append(terms, q)
	}
	for _, r := range input {
		switch {
		case r == '"':
			inQuote = !inQuote
			if !inQuote {
				flush()
			}
		case unicode.IsSpace(r) && !inQuote:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return strings.Join(terms, " AND ")
}
