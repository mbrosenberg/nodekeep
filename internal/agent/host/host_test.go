package host

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"testing"
	"testing/fstest"
	"time"
)

func fixture() fstest.MapFS {
	files := map[string]string{
		"proc/stat":                 "cpu  100 0 100 700 100 0 0 0 50 0\ncpu0 50 0 50 350 50 0 0 0 0 0\ncpu1 50 0 50 350 50 0 0 0 0 0\nintr 1 2 3\n",
		"proc/meminfo":              "MemTotal:        1884160 kB\nMemFree:          100000 kB\nMemAvailable:     847872 kB\nSwapTotal:       1884160 kB\nSwapFree:        1667072 kB\nHugePages_Total:       0\n",
		"proc/loadavg":              "0.42 0.38 0.31 1/234 5678\n",
		"proc/uptime":               "1051200.55 4000000.00\n",
		"proc/swaps":                "Filename\t\t\t\tType\t\tSize\t\tUsed\t\tPriority\n/dev/zram0                              partition\t1884160\t\t217088\t\t100\n/swapfile                               file\t\t1024\t\t0\t\t-2\n",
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
	if got.ObservedAt.IsZero() {
		t.Error("ObservedAt is zero")
	}
	got.ObservedAt = time.Time{}
	want := Status{
		Hostname:      "node.example.net",
		OSName:        "Debian GNU/Linux 13 (trixie)",
		KernelVersion: "6.12.0-example",
		Architecture:  runtime.GOARCH,
		Uptime:        292 * time.Hour,
		Load:          [3]float64{0.42, 0.38, 0.31},
		CPUCount:      2,
		Memory:        Memory{Total: 1840 << 20, Available: 828 << 20, SwapTotal: 1840 << 20, SwapFree: 1628 << 20},
		Swaps: []Swap{
			{Path: "/dev/zram0", Total: 1840 << 20, Used: 212 << 20, Zram: true},
			{Path: "/swapfile", Total: 1 << 20},
		},
		Root: Filesystem{Total: 1000, Available: 900},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Collect() = %+v\nwant %+v", got, want)
	}
}

func TestCollectReportsMalformedFiles(t *testing.T) {
	for name, content := range map[string]string{
		"proc/stat":    "cpu a b c d\n",
		"proc/meminfo": "MemFree: 1 kB\n",
		"proc/loadavg": "high\n",
		"proc/uptime":  "",
		"proc/swaps":   "header\n/dev/zram0 partition big 0 100\n",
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
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	got, err := NewCollector().Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Hostname == "" || got.KernelVersion == "" || got.Memory.Total == 0 || got.Root.Total == 0 || got.CPUCount == 0 {
		t.Errorf("incomplete snapshot: %+v", got)
	}
	if got.CPUPercent < 0 || got.CPUPercent > 100 {
		t.Errorf("CPUPercent = %v", got.CPUPercent)
	}
}

func TestCollectWithoutSwapSupport(t *testing.T) {
	files := fixture()
	delete(files, "proc/swaps")
	if got, err := newFixtureCollector(files).Collect(context.Background()); err != nil || len(got.Swaps) != 0 {
		t.Errorf("Collect() = %+v, %v; want a host without swap", got.Swaps, err)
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
