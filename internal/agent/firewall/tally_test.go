package firewall

import (
	"testing"
	"time"
)

func TestTally(t *testing.T) {
	zone := time.FixedZone("half", 5*3600+1800)
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 3, day, hour, minute, 7, 9, zone) }
	var tally Tally
	look := func(now time.Time, web, refused uint64) bool {
		t.Helper()
		var changed bool
		tally, changed = tally.Add(Counts{Connections: map[string]uint64{"web": web}, Attempts: refused}, now)
		return changed
	}

	look(at(1, 22, 10), 100, 50)
	if got := tally.Today(at(1, 22, 10)); got.Refused != 0 || got.Connections["web"] != 0 {
		t.Errorf("what was before the first look counts: %v", got)
	}
	look(at(1, 22, 40), 103, 51)
	look(at(1, 22, 59), 104, 51)
	if look(at(1, 23, 1), 104, 51) {
		t.Error("nothing has happened, but there is something to remember")
	}
	look(at(2, 0, 5), 2, 60) // The node has restarted, and the counter of the rule begins anew.
	look(at(2, 1, 5), 4, 0)  // The firewall was off in between.

	now := at(2, 1, 30)
	if got := tally.Today(now); got.Refused != 9 || got.Connections["web"] != 4 {
		t.Errorf("today = %v", got)
	}
	day := tally.Day(now)
	var refused []uint64
	for _, hour := range day {
		refused = append(refused, hour.Refused)
	}
	if len(day) != 4 || refused[0] != 1 || refused[1] != 0 || refused[2] != 9 || refused[3] != 0 || day[0].Connections["web"] != 4 {
		t.Errorf("day = %v", day)
	}
	if got := day[3].Start; !got.Equal(time.Date(2026, 3, 2, 1, 0, 0, 0, zone)) {
		t.Errorf("the hour begins at %v", got)
	}

	look(at(3, 1, 30), 5, 0)
	if len(tally.Hours) != 2 || len(tally.Day(at(3, 1, 30))) != 24 {
		t.Errorf("hours = %v", tally.Hours)
	}
}

func TestEmptyTally(t *testing.T) {
	if day := (Tally{}).Day(time.Now()); len(day) != 0 {
		t.Errorf("day = %v", day)
	}
}

// TestHourInMemory checks that two looks in the same hour belong together, also before the tally was
// written.
func TestHourInMemory(t *testing.T) {
	first := time.Now()
	time.Sleep(time.Millisecond)
	second := time.Now()
	if !hourOf(first).Equal(hourOf(second)) && first.Hour() == second.Hour() {
		t.Errorf("%v and %v are in the same hour", first, second)
	}
}
