package metrics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fill lets a recorder take a sample every minute, whose CPU use counts up.
func fill(r *Recorder, from time.Time, minutes int) {
	for minute := range minutes {
		at := from.Add(time.Duration(minute) * time.Minute)
		if r.add(at, use{"": {at, float32(minute % 10), 100}, "photos-web": {at, 1, uint64(minute % 10)}}, true) >= saveAfter {
			r.save()
		}
	}
}

func TestAverages(t *testing.T) {
	r := &Recorder{File: filepath.Join(t.TempDir(), "load.jsonl")}
	start := time.Now().Add(-3 * Day).Truncate(averaged)
	fill(r, start, 3*24*60)
	if got := r.Of("", Day); len(got) < 24*60-1 || len(got) > 24*60+1 { // Both ends count.
		t.Errorf("%d samples of a day", len(got))
	}
	got := r.Of("", 7*Day)
	if len(got) < 3*24*6-1 || len(got) > 3*24*6+1 || !got[0].Time.Equal(start) || got[0].CPU != 4.5 || got[0].Memory != 100 {
		t.Errorf("%d samples of a week, first %+v", len(got), got[0])
	}
	if got[len(got)-1].CPU != 9 {
		t.Errorf("the last one is %+v, want that of now", got[len(got)-1])
	}
	if got := r.Of("photos-web", 7*Day); got[0].CPU != 1 || got[0].Memory != 4 {
		t.Errorf("photos-web = %+v", got[0])
	}
	if got := r.Of("wiki", Month); got != nil {
		t.Errorf("wiki = %+v", got)
	}

	// A restart of the agent loses no average, and the last day consists of them now.
	r.Close()
	next := &Recorder{File: r.File}
	if err := next.load(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := next.Of("", Month); len(got) != 3*24*6 || !got[0].Time.Equal(start) {
		t.Errorf("%d averages after a restart, first %+v", len(got), got[0])
	}
	if got := next.Of("", Day); len(got) < 24*6-1 || len(got) > 24*6 {
		t.Errorf("%d averages of the last day after a restart", len(got))
	}
}

func TestFileStaysSmall(t *testing.T) {
	r := &Recorder{File: filepath.Join(t.TempDir(), "load.jsonl")}
	fill(r, time.Now().Add(-40*Day), 3*24*60)
	r.Close()
	if content, err := os.ReadFile(r.File); err != nil || len(content) != 0 {
		t.Errorf("the file has %d bytes from before the last month, %v", len(content), err)
	}

	// The node has lost its power while the agent was writing.
	const whole = `{"at":4102444800,"use":{"":{"cpu":1,"memory":2}}}` + "\n"
	if err := os.WriteFile(r.File, []byte(whole+strings.TrimSuffix(whole, "}}}\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.load(time.Now()); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(r.File); err != nil || string(content) != whole {
		t.Errorf("file = %q, %v", content, err)
	}
}
