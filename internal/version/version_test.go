package version

import (
	"runtime"
	"testing"
)

func TestGetReflectsLinkerVariables(t *testing.T) {
	oldVersion, oldCommit, oldDate := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = oldVersion, oldCommit, oldDate })
	Version, Commit, Date = "1.2.3", "abc1234", "2026-01-02T03:04:05Z"

	want := Info{
		Version:   "1.2.3",
		Commit:    "abc1234",
		Date:      "2026-01-02T03:04:05Z",
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
	if got := Get(); got != want {
		t.Errorf("Get() = %+v, want %+v", got, want)
	}
}

func TestInfoString(t *testing.T) {
	info := Info{Version: "1.2.3", Commit: "abc1234", Date: "today", GoVersion: "go1.24", Platform: "linux/arm64"}
	want := "1.2.3 (commit abc1234, built today, go1.24, linux/arm64)"
	if got := info.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}
