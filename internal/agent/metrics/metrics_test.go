package metrics

import (
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

// warmth counts up too, but the sensor says nothing in every other minute.
func warmth(minute int) float32 {
	if minute%2 == 1 {
		return 0
	}
	return float32(40 + minute%10)
}

// fill lets a recorder take a sample every minute, whose CPU use counts up.
func fill(r *Recorder, from time.Time, minutes int) {
	for minute := range minutes {
		at := from.Add(time.Duration(minute) * time.Minute)
		if r.add(at, use{"": {at, float32(minute % 10), 100, warmth(minute)}, "photos-web": {at, 1, uint64(minute % 10), 0}}) >= saveAfter {
			r.save()
		}
	}
}

func TestAverages(t *testing.T) {
	r := &Recorder{File: filepath.Join(t.TempDir(), "load.jsonl")}
	start := time.Now().Add(-3 * Day).Truncate(averaged)
	fill(r, start, 3*24*60)
	if got := r.Of(Day); len(got) < 24*60-1 || len(got) > 24*60+1 { // Both ends count.
		t.Errorf("%d samples of a day", len(got))
	}
	got := r.Of(7 * Day)
	if len(got) < 3*24*6-1 || len(got) > 3*24*6+1 || !got[0].Time.Equal(start) || got[0].CPU != 4.5 || got[0].Memory != 100 || got[0].Temperature != 44 {
		t.Errorf("%d samples of a week, first %+v", len(got), got[0])
	}
	if got[len(got)-1].CPU != 9 {
		t.Errorf("the last one is %+v, want that of now", got[len(got)-1])
	}
	if got := r.Of(7*Day, "photos-web"); got[0].CPU != 1 || got[0].Memory != 4 {
		t.Errorf("photos-web = %+v", got[0])
	}
	if got := r.Of(Month, "wiki"); got != nil {
		t.Errorf("wiki = %+v", got)
	}

	// A restart of the agent loses no average, and the last day consists of them now.
	r.Close()
	next := &Recorder{File: r.File}
	if err := next.load(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := next.Of(Month); len(got) != 3*24*6 || !got[0].Time.Equal(start) || got[0].Temperature != 44 {
		t.Errorf("%d averages after a restart, first %+v", len(got), got[0])
	}
	if got := next.Of(Day); len(got) < 24*6-1 || len(got) > 24*6 {
		t.Errorf("%d averages of the last day after a restart", len(got))
	}
}

func TestTogether(t *testing.T) {
	r := &Recorder{File: filepath.Join(t.TempDir(), "load.jsonl")}
	start := time.Now().Add(-2 * Day).Truncate(averaged)
	for minute := range 2 * 24 * 60 {
		at := start.Add(time.Duration(minute) * time.Minute)
		fresh := use{"": {at, 99, 9999, 50}, "photos-web": {at, 2, 100, 0}}
		if minute < 24*60+30 { // It has stopped, and nothing else has.
			fresh["photos-db"] = Sample{at, 1, 50, 0}
		}
		r.add(at, fresh)
	}
	for _, last := range []time.Duration{Day, Month} {
		got := r.Of(last, "photos-web", "photos-db")
		if !slices.IsSortedFunc(got, func(a, b Sample) int { return a.Time.Compare(b.Time) }) {
			t.Errorf("the samples of %v are not in their order", last)
		}
		for _, sample := range got {
			want := Sample{sample.Time, 3, 150, 0}
			if !sample.Time.Before(start.Add(Day + 30*time.Minute)) {
				want.CPU, want.Memory = 2, 100
			}
			if sample != want {
				t.Fatalf("a sample of %v is %+v, want %+v", last, sample, want)
			}
		}
		if alone := r.Of(last, "photos-web"); len(got) != len(alone) {
			t.Errorf("%d samples of %v, want %d as of one container", len(got), last, len(alone))
		}
	}
	if got := r.Of(Day, "wiki-web", "wiki-db"); got != nil {
		t.Errorf("wiki = %+v", got)
	}
}

func TestSlowDocker(t *testing.T) {
	r := &Recorder{}
	now := time.Now()
	r.add(now.Add(-time.Minute), use{"photos-web": {now.Add(-time.Minute), 2, 100, 0}, "photos-db": {now.Add(-time.Minute), 1, 50, 0}})
	memory := uint64(120)
	got := r.used(now, []docker.Container{{Name: "photos-web", State: "running", MemoryBytes: &memory}, {Name: "photos-db", State: "running"}, {Name: "wiki", State: "running"}})
	if want := (use{"photos-web": {now, 0, 120, 0}, "photos-db": {now, 1, 50, 0}}); !maps.Equal(got, want) {
		t.Errorf("used() = %+v, want %+v", got, want)
	}
	if got := r.used(now, []docker.Container{{Name: "photos-db", State: "exited"}}); len(got) != 0 {
		t.Errorf("a container that has ended uses %+v", got)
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

func TestFullDisk(t *testing.T) {
	r := &Recorder{File: filepath.Join(t.TempDir(), "load.jsonl")}
	start := time.Now().Add(-Day).Truncate(averaged)
	fill(r, start, 60)
	r.Close()
	saved, err := os.Stat(r.File)
	if err != nil {
		t.Fatal(err)
	}

	// The system refuses what goes beyond the limit, as it does without space on the disk.
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	full := limit
	full.Cur = uint64(saved.Size()) + 100
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &full); err != nil {
		t.Fatal(err)
	}
	fill(r, start.Add(time.Hour), 60)
	r.Close()
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(r.File); err != nil || now.Size() != saved.Size() {
		t.Errorf("the file has %d bytes on a full disk, want %d, %v", now.Size(), saved.Size(), err)
	}

	r.Close()
	records, err := r.read(start)
	if err != nil || len(records) != 12 {
		t.Fatalf("%d averages, %v", len(records), err)
	}
	for i, average := range records {
		if want := start.Add(time.Duration(i) * averaged).Unix(); average.At != want {
			t.Errorf("average %d is from %d, want %d", i, average.At, want)
		}
	}
}

func TestClockSetBack(t *testing.T) {
	r := &Recorder{File: filepath.Join(t.TempDir(), "load.jsonl")}
	now := time.Now().Truncate(averaged)
	fill(r, now.Add(Day), 60) // The clock is a day ahead.
	fill(r, now.Add(-time.Hour), 60)
	for _, last := range []time.Duration{Day, Month} {
		got := r.Of(last)
		if len(got) < 6 || !got[0].Time.Equal(now.Add(-time.Hour)) || got[len(got)-1].Time.After(now) {
			t.Errorf("%d samples of %v: %+v", len(got), last, got)
		}
	}

	r.Close()
	next := &Recorder{File: r.File}
	if err := next.load(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := next.Of(Month); len(got) != 6 || !got[0].Time.Equal(now.Add(-time.Hour)) {
		t.Errorf("%d averages after a restart: %+v", len(got), got)
	}
}

func TestMerge(t *testing.T) {
	start := time.Date(2099, 5, 1, 0, 0, 0, 0, time.UTC)
	var samples []Sample
	for i := range 25 {
		sample := Sample{Time: start.Add(time.Duration(i) * averaged), Memory: 100}
		if i >= 6 && i < 12 {
			sample.CPU = 100 // Busy for an hour.
		}
		samples = append(samples, sample)
	}
	got := Merge(samples, 2*time.Hour)
	want := []Sample{{start, 50, 100, 0}, {start.Add(2 * time.Hour), 0, 100, 0}, {start.Add(4 * time.Hour), 0, 100, 0}}
	if !slices.Equal(got, want) {
		t.Errorf("merged = %+v, want %+v", got, want)
	}
	// What was there before stays as it is when a sample comes or goes.
	if later := Merge(samples[1:24], 2*time.Hour); later[0].CPU <= 50 || later[1] != want[1] {
		t.Errorf("merged later = %+v", later)
	}
	if got := Merge(nil, time.Hour); got != nil {
		t.Errorf("merged nothing = %+v", got)
	}
}
