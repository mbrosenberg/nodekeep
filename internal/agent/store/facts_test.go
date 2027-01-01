package store

import (
	"maps"
	"slices"
	"testing"
)

func TestFactsBelow(t *testing.T) {
	s, err := Open(t.Context(), Memory)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, name := range []string{"a", "a/1", "a/é", "a0", "ab/1", "A/1"} {
		if err := s.SaveFact(t.Context(), "name", name, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveFact(t.Context(), "other", "a/2", "a/2"); err != nil {
		t.Fatal(err)
	}
	names := func(facts map[string]string, err error) []string {
		if err != nil {
			t.Error(err)
		}
		return slices.Sorted(maps.Values(facts))
	}
	if got := names(FactsBelow[string](t.Context(), s, "name", "a")); !slices.Equal(got, []string{"a/1", "a/é"}) {
		t.Errorf("FactsBelow() = %q", got)
	}
	if err := s.RemoveFactsBelow(t.Context(), "name", "a"); err != nil {
		t.Error(err)
	}
	if got := names(Facts[string](t.Context(), s, "name")); !slices.Equal(got, []string{"A/1", "a", "a0", "ab/1"}) {
		t.Errorf("what is left = %q", got)
	}
}
