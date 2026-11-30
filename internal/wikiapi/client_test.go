package wikiapi

import "testing"

func TestExcludedTitle(t *testing.T) {
	for _, title := range []string{"Main Page", "Special:Search", "Wikipedia:Featured pictures", "File:Example.jpg", "Category:Knots", ""} {
		if !excludedTitle(title) {
			t.Errorf("%q should be excluded", title)
		}
	}
	for _, title := range []string{"Bowline", "Star Trek: The Next Generation", "Deaths in 2026", ".xxx"} {
		if excludedTitle(title) {
			t.Errorf("%q should be included", title)
		}
	}
}

func TestCleanTitle(t *testing.T) {
	if got := cleanTitle("Black_Hole"); got != "Black Hole" {
		t.Fatalf("got %q", got)
	}
	if got := cleanTitle("Star_Trek%3A_The_Next_Generation"); got != "Star Trek: The Next Generation" {
		t.Fatalf("got %q", got)
	}
}
