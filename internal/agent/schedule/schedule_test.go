package schedule

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	const layout = "2006-01-02 15:04"
	for _, test := range []struct {
		name        string
		schedule    Schedule
		after, want string
	}{
		{"later today", Schedule{Time: "03:00"}, "2026-05-04 01:00", "2026-05-04 03:00"},
		{"not at the same time again", Schedule{Time: "03:00"}, "2026-05-04 03:00", "2026-05-05 03:00"},
		{"on a day of the week", Schedule{Time: "04:00", Days: []time.Weekday{time.Sunday}}, "2026-05-04 01:00", "2026-05-10 04:00"},
		{"in a week", Schedule{Time: "04:00", Days: []time.Weekday{time.Monday}}, "2026-05-04 04:00", "2026-05-11 04:00"},
		{"at noon", Schedule{EveryHours: 12}, "2026-05-04 00:00", "2026-05-04 12:00"},
		{"at midnight", Schedule{EveryHours: 12}, "2026-05-31 12:00", "2026-06-01 00:00"},
		{"every five hours", Schedule{EveryHours: 5}, "2026-05-04 20:00", "2026-05-05 00:00"},
		{"a time that the clock skips", Schedule{Time: "02:30"}, "2026-03-29 00:00", "2026-03-29 03:30"},
		{"a time that the clock has twice", Schedule{Time: "02:30"}, "2026-10-25 02:30", "2026-10-26 02:30"},
	} {
		after, _ := time.ParseInLocation(layout, test.after, zone)
		if got := test.schedule.Next(after).Format(layout); got != test.want {
			t.Errorf("%s: Next(%s) = %s, want %s", test.name, test.after, got, test.want)
		}
	}
	after := time.Date(2026, 5, 4, 1, 0, 0, 0, zone)
	if times := (Schedule{EveryHours: 6}).Between(after, after.Add(24*time.Hour)); len(times) != 4 {
		t.Errorf("Between() = %v", times)
	}
	if at := (Schedule{}).Next(after); !at.IsZero() {
		t.Errorf("Next() without a rule = %s", at)
	}
}

func TestCheck(t *testing.T) {
	for _, bad := range []Schedule{{}, {EveryHours: 25}, {EveryHours: -1}, {Time: "24:00"}, {Time: "3:00"}, {Time: "03:00", Days: []time.Weekday{7}}} {
		if bad.Check() == nil {
			t.Errorf("Check() accepts %+v", bad)
		}
	}
	for _, good := range []Schedule{{EveryHours: 12}, {Time: "23:59", Days: []time.Weekday{0, 6}}} {
		if err := good.Check(); err != nil {
			t.Errorf("Check(%+v) = %v", good, err)
		}
	}
}
