package backup

import (
	"context"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// Attempt is a backup of the last days, or one that has failed. The node remembers it longer than
// the backup itself, which goes away once it is too old, and also if the backups go somewhere else.
type Attempt struct {
	Item         string    `json:"item"`
	At           time.Time `json:"at"`
	BeforeChange bool      `json:"before_change,omitempty"`
	// Problem is why there is no backup. Empty if there is one.
	Problem string `json:"problem,omitempty"`
	// Test is the last one of the backup, or nil.
	Test *Test `json:"test,omitempty"`
}

// same reports whether another one says the same. A time that was stored differs in how Go has it.
func (a Attempt) same(other Attempt) bool {
	sameTest := a.Test == other.Test || a.Test != nil && other.Test != nil && a.Test.At.Equal(other.Test.At) && a.Test.Problem == other.Test.Problem
	return sameTest && a.Item == other.Item && a.At.Equal(other.At) && a.BeforeChange == other.BeforeChange && a.Problem == other.Problem
}

// attemptDays is for how long the node remembers them: 30 nights, and the one that is not over yet.
const attemptDays = 31

// attemptsName is the fact with all attempts.
const attemptsName = "attempts"

// Attempts returns the backups of the last days, and those that have failed, oldest first. status is
// what the node knows now.
func (b *Backups) Attempts(ctx context.Context, status Status) ([]Attempt, error) {
	known, err := store.OptionalFact[[]Attempt](ctx, b.Store, kind, attemptsName)
	// What nobody has noted yet is from before the node did that.
	return status.attempts(known, time.Now()), err
}

// attempts adds to those that are known what the status says, and leaves out what is too old.
func (s Status) attempts(known []Attempt, now time.Time) []Attempt {
	all := slices.Clone(known)
	// A copy of a backup has the same time, but another ID.
	at := func(item string, at time.Time) *Attempt {
		i := slices.IndexFunc(all, func(a Attempt) bool { return a.Item == item && a.At.Equal(at) })
		if i < 0 {
			i, all = len(all), append(all, Attempt{Item: item, At: at})
		}
		return &all[i]
	}
	for _, saved := range s.Backups {
		attempt := at(saved.Item, saved.At)
		attempt.BeforeChange = saved.BeforeChange
		if test, ok := s.Tests[saved.ID]; ok {
			attempt.Test = &test
		}
	}
	for item, failure := range s.Failures {
		at(item, failure.At).Problem = failure.Problem
	}
	all = slices.DeleteFunc(all, func(a Attempt) bool { return a.At.Before(now.AddDate(0, 0, -attemptDays)) })
	slices.SortFunc(all, func(a, b Attempt) int { return a.At.Compare(b.At) })
	return all
}
