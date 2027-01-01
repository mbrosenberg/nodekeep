package agent

import (
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/schedule"
)

func TestMissedBackups(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) // A Friday.
	on := func(days ...int) []backup.Backup {
		var saved []backup.Backup
		for _, day := range days {
			saved = append(saved, backup.Backup{At: time.Date(2026, 12, day, 3, 5, 0, 0, time.UTC)})
		}
		return saved
	}
	daily := schedule.Schedule{Time: "03:00"}
	late := schedule.Schedule{Time: "23:00"}
	weekly := schedule.Schedule{Time: "03:00", Days: []time.Weekday{time.Sunday}}
	for _, test := range []struct {
		name     string
		schedule schedule.Schedule
		saved    []backup.Backup
		want     int32
	}{
		{"all there", daily, on(18, 17, 16, 15, 14), 0},
		{"two in between", daily, on(18, 15, 14), 2},
		{"today can still come", daily, on(17, 16), 0},
		{"yesterday", daily, on(16, 15), 1},
		{"none at all", daily, nil, 0},
		{"later on each day", late, on(17, 15, 14), 1},
		{"once a week", weekly, on(13, 6), 0},
		{"a day late", weekly, on(14, 6), 0},
		{"the last of a week", weekly, on(6), 1},
		{"twice a day", schedule.Schedule{EveryHours: 12}, on(18, 17, 15), 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			planned := append(test.schedule.Between(now.AddDate(0, 0, -countedDays), now), test.schedule.Next(now))
			if got := missed(test.saved, planned, now); got != test.want {
				t.Errorf("missed = %d, want %d", got, test.want)
			}
		})
	}
}
