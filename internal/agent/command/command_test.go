package command

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCommandTimeout(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	// The child would outlive a shell that is killed alone.
	cmd := Command{Timeout: 100 * time.Millisecond, Env: Environment(), Args: []string{"sh", "-c", "(sleep 1; touch " + marker + ") & wait"}}
	start := time.Now()
	_, err := cmd.Output(t.Context())
	if err == nil || !strings.Contains(err.Error(), "did not finish within 100ms") || time.Since(start) > 900*time.Millisecond {
		t.Errorf("Output() = %v after %s", err, time.Since(start))
	}
	time.Sleep(time.Until(start.Add(1200 * time.Millisecond)))
	if _, err := os.Stat(marker); err == nil {
		t.Error("a child process continued after the timeout")
	}
}

func TestCommandOutputIsBounded(t *testing.T) {
	cmd := Command{Timeout: 10 * time.Second, Env: Environment(), Args: []string{"head", "-c", "2000000", "/dev/zero"}}
	if _, err := cmd.Output(t.Context()); err == nil || !strings.Contains(err.Error(), "too much output") {
		t.Errorf("Output() = %v, want too much output", err)
	}
	longest := 0
	if err := cmd.Stream(t.Context(), func(line string) string { longest = max(longest, len(line)); return line }); err != nil || longest != maxOutputLine {
		t.Errorf("Stream() = %v with a line of %d bytes, want %d", err, longest, maxOutputLine)
	}
}

// TestStubbornChildIsKilled checks that nothing continues after a run, even if it
// ignores the request to end.
func TestStubbornChildIsKilled(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	script := "(trap '' TERM; sleep 1; touch " + marker + ") >/dev/null 2>&1 & wait"
	cmd := Command{Timeout: 200 * time.Millisecond, Env: Environment(), Args: []string{"sh", "-c", script}}
	start := time.Now()
	if _, err := cmd.Output(t.Context()); err == nil {
		t.Error("Output() = nil error, want a timeout")
	}
	time.Sleep(time.Until(start.Add(1500 * time.Millisecond)))
	if _, err := os.Stat(marker); err == nil {
		t.Error("a child process that ignores SIGTERM continued after the timeout")
	}
}

func TestWithoutCredentials(t *testing.T) {
	for text, want := range map[string]string{
		"https://alex:hunter2@git.example.net/a.git": "https://git.example.net/a.git",
		"https://alex:p@ss@git.example.net/a.git":    "https://git.example.net/a.git",
		"https://git.example.net/a@b.git":            "https://git.example.net/a@b.git",
		"git@git.example.net:a.git":                  "git@git.example.net:a.git",
	} {
		if got := WithoutCredentials(text); got != want {
			t.Errorf("WithoutCredentials(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestPassedProxies(t *testing.T) {
	t.Setenv("http_proxy", "http://proxy.example.net:3128")
	if env := Environment(); !slices.Contains(env, "http_proxy=http://proxy.example.net:3128") {
		t.Errorf("Environment() = %q, want the proxy", env)
	}
}

// TestTimeoutKeepsReason checks programs that try again until they are stopped.
func TestTimeoutKeepsReason(t *testing.T) {
	cmd := Command{Timeout: 200 * time.Millisecond, Env: Environment(), Args: []string{"sh", "-c", "echo 'https://alex:hunter2@backup.example.net: connection refused' >&2; exec sleep 5"}}
	want := "sh did not finish within 200ms: https://backup.example.net: connection refused"
	if _, err := cmd.Output(t.Context()); err == nil || err.Error() != want {
		t.Errorf("Output() = %v, want %s", err, want)
	}
	if err := cmd.Stream(t.Context(), func(line string) string { return line }); err == nil || err.Error() != want {
		t.Errorf("Stream() = %v, want %s", err, want)
	}
}
