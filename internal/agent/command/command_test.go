package command

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func sh(script string) Command { return Command{Args: []string{"sh", "-c", script}} }

func TestOutput(t *testing.T) {
	c := sh(`cat; echo "$NAME"; echo problem >&2`)
	c.Stdin, c.Env = "in ", []string{"NAME=value"}
	got, err := Host{}.Output(t.Context(), c)
	if err != nil || string(got) != "in value\n" {
		t.Errorf("Output = %q, %v", got, err)
	}
}

func TestFailuresExplainThemselves(t *testing.T) {
	c := sh(`echo half; echo "cannot open hunter22" >&2; exit 3`)
	c.Secrets = []string{"hunter22"}
	got, err := Host{}.Output(t.Context(), c)
	if err == nil || err.Error() != "cannot open ***" || ExitCode(err) != 3 || string(got) != "half\n" {
		t.Errorf("Output = %q, %v (code %d)", got, err, ExitCode(err))
	}
	if _, err := (Host{}).Output(t.Context(), Command{Args: []string{"no-such-program"}}); err == nil || err.Error() != "no-such-program is not installed" {
		t.Errorf("a missing program: %v", err)
	}
	slow := sh("echo waiting >&2; sleep 20")
	slow.Timeout = 50 * time.Millisecond
	start := time.Now()
	_, err = Host{}.Output(t.Context(), slow)
	if err == nil || !strings.Contains(err.Error(), "did not finish within 50ms") || time.Since(start) > 5*time.Second {
		t.Errorf("a slow program: %v after %s", err, time.Since(start))
	}
}

func TestStreamHidesSecrets(t *testing.T) {
	c := sh(`printf 'one\rtwo\n'; echo '{"key":"x\"<y>"} {"key":"x\"\u003cy\u003e"}'; echo 'three four'; echo 'https://user:p@ss@example.com/x' >&2; printf '%s' '{"key":"a\"b\\c d"}'; echo; echo a%22b%5Cc+d`)
	c.Secrets = []string{`a"b\c d`, "one", `x"<y>`, "three \t four"}
	var got []string
	if err := (Host{}).Stream(t.Context(), c, func(line string) { got = append(got, line) }); err != nil {
		t.Fatal(err)
	}
	want := []string{"one", "two", `{"key":"***"} {"key":"***"}`, "***", "https://example.com/x", `{"key":"***"}`, "***"}
	if !slices.Equal(got, want) {
		t.Errorf("Stream = %q, want %q", got, want)
	}
}

func TestNoProxy(t *testing.T) {
	names := []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}
	for _, name := range names {
		t.Setenv(name, "http://alex:hunter22@proxy.example.com")
	}
	for _, without := range []bool{false, true} {
		output, err := Host{}.Output(t.Context(), Command{Args: []string{"env"}, NoProxy: without})
		if err != nil || !strings.Contains(string(output), "PATH=") {
			t.Fatalf("%v, %s", err, output)
		}
		for _, name := range names {
			if got := strings.Contains(string(output), name+"="); got == without {
				t.Errorf("NoProxy = %t, and the program has %s: %t", without, name, got)
			}
		}
	}
}
