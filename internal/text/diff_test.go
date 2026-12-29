package text

import (
	"slices"
	"testing"
)

func TestDiff(t *testing.T) {
	if got := Diff("a\nb\nc\n", "a\nx\nc\nd\n"); !slices.Equal(got, []string{"-b", "+x", "+d"}) {
		t.Errorf("Diff() = %q", got)
	}
	if got := Diff("a\n", "a"); len(got) != 0 {
		t.Errorf("Diff() of the same text = %q", got)
	}
}
