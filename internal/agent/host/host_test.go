package host

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/fstest"
	"time"
)

func fixture() fstest.MapFS {
	files := map[string]string{
		"proc/stat":                 "cpu  100 0 100 700 100 0 0 0 50 0\ncpu0 50 0 50 350 50 0 0 0 0 0\ncpu1 50 0 50 350 50 0 0 0 0 0\nintr 1 2 3\n",
		"proc/meminfo":              "MemTotal:        1884160 kB\nMemFree:          100000 kB\nMemAvailable:     847872 kB\nSwapTotal:       1884160 kB\nSwapFree:        1667072 kB\nHugePages_Total:       0\n",
		"proc/sys/kernel/hostname":  "node.example.net\n",
		"proc/sys/kernel/osrelease": "6.12.0-example\n",
		"etc/os-release":            "NAME=\"Debian GNU/Linux\"\nPRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\n",
	}
	fsys := fstest.MapFS{}
	for name, content := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return fsys
}

func newFixtureCollector(files fstest.MapFS) *Collector {
	return &Collector{files: files, statfs: func(string) (Filesystem, error) {
		return Filesystem{Total: 1000, Available: 900}, nil
	}}
}

func TestCollect(t *testing.T) {
	got, err := newFixtureCollector(fixture()).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Status{
		Memory: Memory{Total: 1840 << 20, Available: 828 << 20, SwapTotal: 1840 << 20, SwapFree: 1628 << 20},
		Root:   Filesystem{Total: 1000, Available: 900},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Collect() = %+v\nwant %+v", got, want)
	}
	if name, system := newFixtureCollector(fixture()).Name(); name != "node.example.net" || system != "Debian GNU/Linux 13 (trixie)" {
		t.Errorf("Name() = %q, %q", name, system)
	}
}

func TestCollectReportsMalformedFiles(t *testing.T) {
	for name, content := range map[string]string{
		"proc/stat":    "cpu a b c d\n",
		"proc/meminfo": "MemFree: 1 kB\n",
	} {
		t.Run(name, func(t *testing.T) {
			files := fixture()
			files[name] = &fstest.MapFile{Data: []byte(content)}
			if _, err := newFixtureCollector(files).Collect(context.Background()); err == nil {
				t.Error("Collect() = nil error, want an error")
			}
		})
	}
}

func TestCollectHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newFixtureCollector(fixture()).Collect(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Collect() = %v, want context.Canceled", err)
	}
}

func TestUsage(t *testing.T) {
	for _, tt := range []struct {
		from, to cpuTimes
		want     float64
	}{
		{cpuTimes{busy: 100, total: 1000}, cpuTimes{busy: 112, total: 1100}, 12},
		{cpuTimes{busy: 100, total: 1000}, cpuTimes{busy: 100, total: 1000}, 0},
		{cpuTimes{busy: 100, total: 1000}, cpuTimes{busy: 90, total: 1100}, 0},
	} {
		if got := usage(tt.from, tt.to); got != tt.want {
			t.Errorf("usage(%v, %v) = %v, want %v", tt.from, tt.to, got, tt.want)
		}
	}
}

func TestCollectLocalHost(t *testing.T) {
	got, err := NewCollector().Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Memory.Total == 0 || got.Root.Total == 0 {
		t.Errorf("incomplete snapshot: %+v", got)
	}
	if got.CPUPercent < 0 || got.CPUPercent > 100 {
		t.Errorf("CPUPercent = %v", got.CPUPercent)
	}
}

func TestCPUUsageAfterBreak(t *testing.T) {
	c := newFixtureCollector(fixture())
	// An hour ago, everything was idle. Nothing has changed in the last interval.
	c.previous, c.sampled = cpuTimes{busy: 0, total: 1}, time.Now().Add(-time.Hour)
	if got, err := c.Collect(context.Background()); err != nil || got.CPUPercent != 0 {
		t.Errorf("CPUPercent = %v, %v; want that of the last interval, 0", got.CPUPercent, err)
	}
}

func TestMemoryOfZFS(t *testing.T) {
	for name, test := range map[string]struct {
		cache string
		want  uint64
	}{
		"without ZFS":          {"", 1 << 30},
		"it gives back most":   {"9 1 0x01 147 39984 1 2\nname type data\nhits 4 77\nc_min 4 536870912\nsize 4 8589934592\narc_no_grow 4 0\n", 1<<30 + 8<<30 - 512<<20},
		"it needs that itself": {"name type data\nc_min 4 536870912\nsize 4 1000\n", 1 << 30},
		"nonsense":             {"size 4 99999999999999999\n", 16 << 30},
	} {
		files := fstest.MapFS{"proc/meminfo": {Data: []byte("MemTotal: 16777216 kB\nMemAvailable: 1048576 kB\n")}}
		if test.cache != "" {
			files["proc/spl/kstat/zfs/arcstats"] = &fstest.MapFile{Data: []byte(test.cache)}
		}
		memory, err := (&Collector{files: files}).Memory()
		if err != nil || memory.Available != test.want {
			t.Errorf("%s: %d, %v, want %d", name, memory.Available, err, test.want)
		}
	}
}
