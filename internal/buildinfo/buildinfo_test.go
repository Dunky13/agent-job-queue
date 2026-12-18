package buildinfo

import "testing"

func TestParseAcceptsOnlyPositiveDecimalBuilds(t *testing.T) {
	for value, want := range map[string]int{"": 0, "0": 0, "-3": 0, "x": 0, "1.5": 0, "412": 412} {
		if got := parse(value); got != want {
			t.Errorf("parse(%q) = %d, want %d", value, got, want)
		}
	}
	if Number() != 0 {
		t.Errorf("an unlinked test binary is untracked, got build %d", Number())
	}
}
