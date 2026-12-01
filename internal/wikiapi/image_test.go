package wikiapi

import "testing"

func TestCommonsFilename(t *testing.T) {
	cases := map[string]string{
		"https://upload.wikimedia.org/wikipedia/commons/9/96/Example.jpg":                             "Example.jpg",
		"https://upload.wikimedia.org/wikipedia/commons/thumb/9/96/Example.svg/250px-Example.svg.png": "Example.svg",
	}
	for u, want := range cases {
		if got := CommonsFilename(u); got != want {
			t.Errorf("CommonsFilename(%q) = %q, want %q", u, got, want)
		}
	}
}
