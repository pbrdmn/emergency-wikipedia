package presets

import "testing"

func TestPresets(t *testing.T) {
	for name, titles := range All {
		if len(titles) < 10 {
			t.Errorf("preset %q too small: %d", name, len(titles))
		}
		seen := make(map[string]bool)
		for _, title := range titles {
			if seen[title] {
				t.Errorf("preset %q has duplicate %q", name, title)
			}
			seen[title] = true
		}
	}
}
