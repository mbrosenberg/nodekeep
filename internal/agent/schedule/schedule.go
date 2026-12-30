// Package schedule says when something that happens again and again is due.
package schedule

import (
	"regexp"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// Schedule is a rule for times. One of its parts is set, or none.
type Schedule struct {
	// EveryHours counts from midnight, so that 12 means midnight and noon.
	EveryHours int `json:"every_hours,omitempty"`
	// Time is one of the day, such as "03:00", and Days are those of the week on which it
	// counts. Without any, it is every day.
	Time string         `json:"time,omitempty"`
	Days []time.Weekday `json:"days,omitempty"`
}

var validTime = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Check says what is wrong with a schedule.
func (s Schedule) Check() error {
	switch {
	case s.EveryHours != 0 && (s.EveryHours < 1 || s.EveryHours > 24):
		return fault.New("Choose between 1 and 24 hours.")
	case s.EveryHours == 0 && !validTime.MatchString(s.Time):
		return fault.New("Enter a time such as 03:00.")
	case slices.ContainsFunc(s.Days, func(day time.Weekday) bool { return day < time.Sunday || day > time.Saturday }):
		return fault.New("A week has seven days.")
	}
	return nil
}

// Next returns the first time after another one, in the time zone of that. It is zero if
// there is none.
func (s Schedule) Next(after time.Time) time.Time {
	hours, minute := []int{}, 0
	if s.EveryHours > 0 {
		for hour := 0; hour < 24; hour += s.EveryHours {
			hours = append(hours, hour)
		}
	} else {
		at, err := time.Parse("15:04", s.Time)
		if err != nil {
			return time.Time{}
		}
		hours, minute = append(hours, at.Hour()), at.Minute()
	}
	year, month, day := after.Date()
	for offset := range 9 { // The time of today in a week can be over already.
		// A time that a clock skips in spring becomes the one an hour later.
		date := time.Date(year, month, day+offset, 12, 0, 0, 0, after.Location())
		if len(s.Days) > 0 && !slices.Contains(s.Days, date.Weekday()) {
			continue
		}
		for _, hour := range hours {
			if at := time.Date(year, month, day+offset, hour, minute, 0, 0, after.Location()); at.After(after) {
				return at
			}
		}
	}
	return time.Time{}
}

// Between returns all times after one and until another.
func (s Schedule) Between(after, until time.Time) []time.Time {
	var times []time.Time
	for at := s.Next(after); !at.IsZero() && !at.After(until); at = s.Next(at) {
		times = append(times, at)
	}
	return times
}
