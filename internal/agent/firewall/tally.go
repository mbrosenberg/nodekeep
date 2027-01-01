package firewall

import (
	"maps"
	"slices"
	"time"
)

// tallyHours is how many hours a Tally keeps: a whole day, and the hour that runs.
const tallyHours = 25

// Tally is what the firewall has counted in each hour of the last day. The counters of the kernel
// only know how much there was since they began, and begin anew when the node restarts.
type Tally struct {
	// Since is when it began. Nobody knows what was before.
	Since time.Time `json:"since"`
	// Rules and Refused are the counters of the kernel when it has looked last.
	Rules   map[string]uint64 `json:"rules,omitempty"`
	Refused uint64            `json:"refused,omitempty"`
	// Hours are those in which something has happened, with the oldest first.
	Hours []Hour `json:"hours,omitempty"`
}

// Hour is what the firewall has counted in one hour.
type Hour struct {
	Start time.Time `json:"start"`
	// Connections are those that a rule has let in or kept out, by its ID.
	Connections map[string]uint64 `json:"connections,omitempty"`
	// Refused are the attempts that no rule allows.
	Refused uint64 `json:"refused,omitempty"`
}

// hourOf returns when the hour of a time has begun on the clock of the node. Some time zones are
// half an hour apart from the others. Two times of the same hour are equal only without the clock that
// Go keeps next to that of the node.
func hourOf(at time.Time) time.Time {
	return at.Round(0).Add(-time.Duration(at.Minute())*time.Minute - time.Duration(at.Second())*time.Second - time.Duration(at.Nanosecond()))
}

// Add counts what has happened since the last look, and reports whether there is something to
// remember.
func (t Tally) Add(seen Counts, now time.Time) (Tally, bool) {
	hour := Hour{Start: hourOf(now), Connections: map[string]uint64{}}
	if t.Since.IsZero() {
		return Tally{Since: now, Rules: seen.Connections, Refused: seen.Attempts}, true
	}
	// A counter that is lower than before has begun anew.
	since := func(before, after uint64) uint64 {
		if after < before {
			return after
		}
		return after - before
	}
	for id, packets := range seen.Connections {
		if more := since(t.Rules[id], packets); more > 0 {
			hour.Connections[id] = more
		}
	}
	hour.Refused = since(t.Refused, seen.Attempts)
	same := maps.Equal(t.Rules, seen.Connections) && t.Refused == seen.Attempts
	next := Tally{Since: t.Since, Rules: seen.Connections, Refused: seen.Attempts}
	next.Hours = slices.DeleteFunc(slices.Clone(t.Hours), func(h Hour) bool { return !h.Start.After(hour.Start.Add(-tallyHours * time.Hour)) })
	if hour.Refused == 0 && len(hour.Connections) == 0 {
		return next, !same
	}
	if last := len(next.Hours) - 1; last >= 0 && next.Hours[last].Start.Equal(hour.Start) {
		before := next.Hours[last]
		hour.Refused += before.Refused
		for id, count := range before.Connections {
			hour.Connections[id] += count
		}
		next.Hours[last] = hour
	} else {
		next.Hours = append(next.Hours, hour)
	}
	return next, true
}

// Today returns what there was since midnight.
func (t Tally) Today(now time.Time) Hour {
	year, month, day := now.Date()
	today := Hour{Start: time.Date(year, month, day, 0, 0, 0, 0, now.Location()), Connections: map[string]uint64{}}
	for _, hour := range t.Hours {
		if hour.Start.Before(today.Start) {
			continue
		}
		today.Refused += hour.Refused
		for id, count := range hour.Connections {
			today.Connections[id] += count
		}
	}
	return today
}

// Day returns the last 24 hours with the one that runs, and the oldest first. Those before the tally
// began are missing.
func (t Tally) Day(now time.Time) []Hour {
	var day []Hour
	for i := 23; i >= 0; i-- {
		hour := Hour{Start: hourOf(now).Add(-time.Duration(i) * time.Hour)}
		if t.Since.IsZero() || hour.Start.Before(hourOf(t.Since)) {
			continue
		}
		if at := slices.IndexFunc(t.Hours, func(h Hour) bool { return h.Start.Equal(hour.Start) }); at >= 0 {
			hour = t.Hours[at]
		}
		day = append(day, hour)
	}
	return day
}
