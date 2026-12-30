package agent

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
)

// endless writes one line each second into the log of the node, the newest of them at 1789000000.
type endless struct{ command.Runner }

func (endless) Stream(ctx context.Context, _ command.Command, yield func(string)) error {
	for i := 0; ctx.Err() == nil; i++ {
		yield(fmt.Sprintf(`{"__REALTIME_TIMESTAMP":"%d000000","__CURSOR":"%d","SYSLOG_IDENTIFIER":"cron","MESSAGE":"line %d"}`, 1789000000-i, i, i))
	}
	return ctx.Err()
}

func TestSearchEnds(t *testing.T) {
	defer func(before int) { maxLogRead = before }(maxLogRead)
	maxLogRead = 100
	for name, test := range map[string]struct {
		text       string
		lines      int
		more       bool
		incomplete bool
	}{
		"enough lines fit":     {"line", 10, true, false},
		"few lines fit":        {"line 7", 10, true, false}, // 7 and 70 to 79
		"nothing fits":         {"nothing", 0, false, true},
		"it is in the program": {"cron", 10, true, false},
		"one line fits":        {"line 99", 1, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			source := &nodeLog{system: &system.System{Runner: endless{}}}
			found, err := source.past(t.Context(), logFilter{text: test.text}, 10)
			if err != nil || len(found.entries) != test.lines || found.more != test.more || found.readSince.IsZero() == test.incomplete || source.cursor != "0" {
				t.Fatalf("found = %d lines, more = %t, since %v, %v", len(found.entries), found.more, found.readSince, err)
			}
			if test.incomplete && !found.readSince.Equal(time.Unix(1789000000-99, 0)) {
				t.Errorf("read since %v", found.readSince)
			}
			if test.lines > 1 && !found.entries[0].GetTime().AsTime().Before(found.entries[1].GetTime().AsTime()) {
				t.Error("the oldest is not the first")
			}
		})
	}
}
