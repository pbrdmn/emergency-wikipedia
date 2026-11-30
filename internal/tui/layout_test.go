package tui

import (
	"strings"
	"testing"

	appmodel "github.com/pbrdmn/emergency-wikipedia/internal/model"
)

func TestResultsPageSize(t *testing.T) {
	cases := []struct {
		height   int
		status   bool
		expected int
	}{
		{40, false, 16},
		{12, false, 2},
		{12, true, 2},
		{10, true, 1},
		{0, false, 11},
	}
	for _, c := range cases {
		if got := resultsPageSize(c.height, c.status); got != c.expected {
			t.Errorf("resultsPageSize(%d,%v) = %d, want %d", c.height, c.status, got, c.expected)
		}
	}
}

func TestListPageSize(t *testing.T) {
	if got := listPageSize(30, false, true); got != 21 {
		t.Errorf("listPageSize(30,false,true) = %d, want 21", got)
	}
	if got := listPageSize(8, true, true); got != 1 {
		t.Errorf("small listPageSize = %d, want 1", got)
	}
}

func TestVisibleWindow(t *testing.T) {
	start, end := visibleWindow(100, 50, 10)
	if start != 45 || end != 55 {
		t.Fatalf("middle window = %d..%d, want 45..55", start, end)
	}
	start, end = visibleWindow(100, 99, 10)
	if start != 90 || end != 100 {
		t.Fatalf("end window = %d..%d, want 90..100", start, end)
	}
	start, end = visibleWindow(4, 1, 10)
	if start != 0 || end != 4 {
		t.Fatalf("short list window = %d..%d, want 0..4", start, end)
	}
}

func TestResultsViewFitsShortWindow(t *testing.T) {
	m := model{w: 80, h: 12, selected: 5}
	for i := 0; i < 20; i++ {
		m.results = append(m.results, appmodel.SearchResult{Title: "Result title", Snippet: "snippet"})
	}
	out := m.viewResults()
	if lines := strings.Count(out, "\n"); lines > 7 {
		t.Fatalf("result view used %d lines in a 12-line window:\n%s", lines, out)
	}
}
