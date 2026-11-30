package search

import "testing"

func TestQuery(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"black hole", `"black" AND "hole"`},
		{`"black hole"`, `"black hole"`},
		{"black*", `"black"*`},
		{"  ", ""},
		{`foo" OR "bar`, `"foo OR" AND "bar"`},
		{"-rocket science", `"rocket" AND "science"`},
		{"C++", `"C"`},
	}
	for _, c := range cases {
		if got := Query(c.in); got != c.want {
			t.Errorf("Query(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
