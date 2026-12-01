package search

import "testing"

func TestParseFilters(t *testing.T) {
	body, title, f := ParseFilters(`title:netflix bookmarked:true recent:7d collection:Emergency comedy`)
	if body != "comedy" || title != "netflix" || !f.TitleOnly || !f.Bookmarked || f.RecentDays != 7 || f.Collection != "Emergency" {
		t.Fatalf("unexpected parse: body=%q title=%q filter=%#v", body, title, f)
	}
}
