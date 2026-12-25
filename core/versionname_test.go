package main

import "testing"

// Releases are named 2.0, not 2.0.0. Older apps have to see that one as newer, and 2.0 itself
// must not offer the same version again.
func TestShortVersionNames(t *testing.T) {
	for _, c := range []struct {
		tag, have string
		newer     bool
	}{
		{"v2.0", "1.3.0", true}, {"v2.0", "2.0", false}, {"v2.0", "2.0.0", false},
		{"v2.0.1", "2.0", true}, {"v2.1", "2.0.0", true}, {"v2.0", "2.0.1", false},
	} {
		if got := versionGreater(cleanVersion(c.tag), cleanVersion(c.have)); got != c.newer {
			t.Errorf("%s for %s: got %v", c.tag, c.have, got)
		}
	}
}
