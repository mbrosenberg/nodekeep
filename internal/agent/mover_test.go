package agent

import (
	"testing"
	"time"
)

func TestProgressOf(t *testing.T) {
	const gigabyte = 1 << 30
	for _, test := range []struct {
		so, total uint64
		took      time.Duration
		want      string
	}{
		{120 * gigabyte, 600 * gigabyte, 30 * time.Minute, "120 GB of 600 GB copied, about 2 hours left"},
		{599 * gigabyte, 600 * gigabyte, time.Hour, "599 GB of 600 GB copied, about 1 minute left"},
		{0, 600 * gigabyte, time.Minute, "0 B copied"},
		{700 * gigabyte, 600 * gigabyte, time.Hour, "700 GB copied"},
	} {
		if got := progressOf(test.so, test.total, test.took, "copied"); got != test.want {
			t.Errorf("progressOf(%d, %d, %s) = %q, want %q", test.so, test.total, test.took, got, test.want)
		}
	}
}

func TestReserveOf(t *testing.T) {
	for total, want := range map[uint64]uint64{20 << 30: 1 << 30, 100 << 30: 2 << 30, 4 << 40: 2 << 30} {
		if got := reserveOf(total); got != want {
			t.Errorf("reserveOf(%d) = %d, want %d", total, got, want)
		}
	}
}
