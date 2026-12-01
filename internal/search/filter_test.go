package search

import "testing"

func TestParseFilters(t *testing.T) {
	body, title, f := ParseFilters(`title:netflix bookmarked:true recent:7d folder:Emergency/Cardiology comedy`)
	if body != "comedy" || title != "netflix" || !f.TitleOnly || !f.Bookmarked || f.RecentDays != 7 || f.Folder != "Emergency/Cardiology" {
		t.Fatalf("unexpected parse: body=%q title=%q filter=%#v", body, title, f)
	}
}

func TestParseFiltersCollectionAlias(t *testing.T) {
	_, _, f := ParseFilters(`collection:Emergency`)
	if f.Folder != "Emergency" {
		t.Fatalf("collection alias not parsed: %#v", f)
	}
}
