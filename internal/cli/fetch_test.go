package cli

import "testing"

func TestParseFetchSelection(t *testing.T) {
	cases := []struct {
		in     string
		n      int
		choice int
		all    bool
	}{
		{"", 5, 0, false},
		{"1", 5, 0, false},
		{"3", 5, 2, false},
		{"0", 5, 0, true},
		{"6", 5, 0, false},
		{"nonsense", 5, 0, false},
	}
	for _, c := range cases {
		choice, all := parseFetchSelection(c.in, c.n)
		if choice != c.choice || all != c.all {
			t.Errorf("parseFetchSelection(%q,%d) = (%d,%v), want (%d,%v)", c.in, c.n, choice, all, c.choice, c.all)
		}
	}
}
