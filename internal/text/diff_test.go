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

func TestMerge(t *testing.T) {
	const base = "a\nb\nc\nd\ne\n"
	for _, test := range []struct {
		name, after, own, want string
		conflicts              []string
	}{
		{"only they", "a\nx\nc\nd\ne\n", base, "a\nx\nc\nd\ne\n", nil},
		{"only I", base, "a\nb\nc\ne\n", "a\nb\nc\ne\n", nil},
		{"both, in other places", "a\nx\nc\nd\ne\nf\n", "a\nb\nc\ne\n", "a\nx\nc\ne\nf\n", nil},
		{"both the same", "a\nx\nc\nd\ne\n", "a\nx\nc\nd\ne\n", "a\nx\nc\nd\ne\n", nil},
		{"both, in one place", "a\nx\nc\nd\n", "a\ny\nc\nd\ne", "a\ny\nc\nd\n", []string{"-b", "+x"}},
		{"nothing left", "", "a\ny\nc\nd\ne\n", "a\ny\nc\nd\ne\n", []string{"-a", "-b", "-c", "-d", "-e", "+"}},
	} {
		if got, conflicts := Merge(base, test.after, test.own); got != test.want || !slices.Equal(conflicts, test.conflicts) {
			t.Errorf("%s: Merge() = %q, %q", test.name, got, conflicts)
		}
	}
}

// TestMergeRepeatedLines checks the merge with short texts of few different lines.
func TestMergeRepeatedLines(t *testing.T) {
	var texts []string
	for n := range 3 * 3 * 3 * 3 {
		line := func(of int) string { return string(rune('a'+n/of%3)) + "\n" }
		texts = append(texts, line(1)+line(3)+line(9)+line(27))
	}
	texts = append(texts, "a\nb\n", "b\na\nb\na\nb\n")
	for _, base := range texts {
		for _, other := range texts {
			for _, merge := range []struct{ after, own string }{{base, other}, {other, base}, {other, other}} {
				if got, conflicts := Merge(base, merge.after, merge.own); got != other || conflicts != nil {
					t.Fatalf("Merge(%q, %q, %q) = %q, %q", base, merge.after, merge.own, got, conflicts)
				}
			}
		}
	}
	const service = "  web:\n    mem_limit: 1g\n  db:\n    mem_limit: 1g\n"
	got, conflicts := Merge(service, "  web:\n    mem_limit: 1g\n  cache:\n    mem_limit: 1g\n  db:\n    mem_limit: 1g\n", "  web:\n    mem_limit: 1g\n  db:\n    mem_limit: 2g\n")
	if want := "  web:\n    mem_limit: 1g\n  cache:\n    mem_limit: 1g\n  db:\n    mem_limit: 2g\n"; got != want || conflicts != nil {
		t.Errorf("Merge() = %q, %q", got, conflicts)
	}
}
