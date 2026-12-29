package command

import (
	"strings"
	"testing"
	"time"
)

func TestWithoutQueryCredentials(t *testing.T) {
	for text, want := range map[string]string{
		"https://git.example.net/config.git?private_token=tok-12345":         "https://git.example.net/config.git?private_token=***",
		"fatal: 'https://git.example.net/c.git?ref=main&access_token=abc' x": "fatal: 'https://git.example.net/c.git?ref=main&access_token=***' x",
		"rest:https://backup.example.net/repo?X-Api-Key=abc#frag":            "rest:https://backup.example.net/repo?X-Api-Key=***#frag",
		"REST:https://user:pw@backup.example.net/?PASSWORD=abc&page=2":       "REST:https://backup.example.net/?PASSWORD=***&page=2",
		"https://example.net/search?q=nodes&page=2":                          "https://example.net/search?q=nodes&page=2",
		"Is it done? yes & no": "Is it done? yes & no",
	} {
		if got := WithoutCredentials(text); got != want {
			t.Errorf("WithoutCredentials(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestRedactor(t *testing.T) {
	r := NewRedactor("[redacted]", 6, "hunter2secret", "secretvalue99", "p&ss<word>", "a b/c+d", "short", "abcdef", "abcdefgh", "caf%C3%A9-key")
	for text, want := range map[string]string{
		"nothing to hide":                         "nothing to hide",
		"the value is hunter2secret.":             "the value is [redacted].",
		"twice: abcdef and abcdef":                "twice: [redacted] and [redacted]",
		"longer first: abcdefgh!":                 "longer first: [redacted]!",
		"overlap: hunter2secretvalue99 end":       "overlap: [redacted] end",
		"adjacent: abcdefabcdefgh end":            "adjacent: [redacted] end",
		"short stays":                             "short stays",
		"other case: HUNTER2Secret":               "other case: [redacted]",
		`json: {"v":"p\u0026ss\u003cword\u003e"}`: `json: {"v":"[redacted]"}`,
		`plain json: {"v":"p&ss<word>"}`:          `plain json: {"v":"[redacted]"}`,
		"query: v=a+b%2Fc%2Bd&x=1":                "query: v=[redacted]&x=1",
		"lower hex: v=a+b%2fc%2bd":                "lower hex: v=[redacted]",
		"path: /a%20b%2Fc+d/x":                    "path: /[redacted]/x",
		"decoded: café-key":                       "decoded: [redacted]",
		"url: https://user:abcdef@example.net":    "url: https://example.net",
	} {
		if got := r.Text(text); got != want {
			t.Errorf("Text(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestRedactorWithoutValues(t *testing.T) {
	for _, r := range []*Redactor{nil, NewRedactor("***", 4), NewRedactor("***", 4, "abc")} {
		if got := r.Text("abc https://user:pw@example.net/x"); got != "abc https://example.net/x" {
			t.Errorf("Text() = %q", got)
		}
	}
}

// A line that is longer than the limit is cut before it is redacted, so a value
// can lose its end.
func TestRedactorCutLine(t *testing.T) {
	r := NewRedactor("***", 4, "correct-horse-battery")
	for name, test := range map[string]struct{ end, want string }{
		"start of a value":      {"password correct-horse-b", "password ***"},
		"one byte of a value":   {"password c", "password ***"},
		"whole value":           {"correct-horse-battery", "***"},
		"start of credentials":  {"https://user:pass", "https://"},
		"nothing at the end":    {" plain end", " plain end"},
		"value before the end":  {"correct-horse-battery plain", "*** plain"},
		"overlaps a whole one":  {"correct-horse-batterycorrect-h", "***"},
		"url without the value": {"see https://example.net/path", "see https://example.net/path"},
	} {
		line := strings.Repeat("x", maxOutputLine-len(test.end)) + test.end
		want := strings.Repeat("x", maxOutputLine-len(test.end)) + test.want
		if got := r.Text(line); got != want {
			t.Errorf("%s: the line ends in %q, want %q", name, got[max(0, len(got)-40):], test.want)
		}
		// A shorter line is complete.
		short := "y" + test.end
		if got := r.Text(short); strings.HasSuffix(test.end, "correct-horse-b") && !strings.HasSuffix(got, "correct-horse-b") {
			t.Errorf("%s: a complete line lost its end: %q", name, got)
		}
	}
}

// The writer yields cut lines of exactly the length that Text recognizes.
func TestCutLineIsRecognized(t *testing.T) {
	var lines []string
	w := lineWriter{yield: func(line string) { lines = append(lines, line) }}
	secret := "correct-horse-battery"
	_, _ = w.Write([]byte(strings.Repeat("x", maxOutputLine-5) + secret + "\n"))
	if len(lines) != 1 || len(lines[0]) != maxOutputLine {
		t.Fatalf("lines = %d, want one of %d bytes", len(lines), maxOutputLine)
	}
	got := NewRedactor("***", 4, secret).Text(lines[0])
	if strings.Contains(got, "corre") || !strings.HasSuffix(got, "x***") {
		t.Errorf("the cut line ends in %q", got[len(got)-20:])
	}
}

// TestFailureIsRedacted checks that the explanation of a failure, which is the
// last line that a program has printed, shows no value either.
func TestFailureIsRedacted(t *testing.T) {
	r := NewRedactor("[redacted]", 6, "hunter2secret", "secretvalue99")
	script := "echo 'login with hunter2secretvalue99 at https://alex:pw@example.net/?token=abc failed' >&2; exit 3"
	cmd := Command{Timeout: 10 * time.Second, Env: Environment(), Redactor: r, Args: []string{"sh", "-c", script}}
	want := "login with [redacted] at https://example.net/?token=*** failed: exit status 3"
	if _, err := cmd.Output(t.Context()); err == nil || err.Error() != want {
		t.Errorf("Output() = %v, want %s", err, want)
	}
	// Stream shows the lines that its caller has cleaned.
	err := cmd.Stream(t.Context(), func(line string) string { return r.Text(line) })
	if err == nil || err.Error() != want {
		t.Errorf("Stream() = %v, want %s", err, want)
	}
	// A line that was cut can end in the first part of a value.
	cmd.Args[2] = "printf '%s' \"$(head -c 4090 /dev/zero | tr '\\0' x)hunter2secret\" >&2; exit 3"
	if _, err := cmd.Output(t.Context()); err == nil || strings.Contains(err.Error(), "hunt") || !strings.Contains(err.Error(), "x[redacted]: exit status 3") {
		t.Errorf("Output() with a long line = %.20v…%v", err, err.Error()[max(0, len(err.Error())-40):])
	}
}

func TestIsPassed(t *testing.T) {
	t.Setenv("NODEKEEP_TEST", "x")
	for name, want := range map[string]bool{"PATH": true, "HOME": true, "LC_ALL": true, "https_proxy": true, "HTTPS_PROXY": true, "DOCKER_CONFIG": true, "DOCKER_HOST": false, "NODEKEEP_TEST": false, "": false} {
		if got := IsPassed(name); got != want {
			t.Errorf("IsPassed(%q) = %t, want %t", name, got, want)
		}
	}
	// What is not passed is not in the environment of a command, whatever the
	// agent itself was started with.
	t.Setenv("COMPOSE_PROFILES", "hidden")
	t.Setenv("DOCKER_HOST", "tcp://other.example.net:2375")
	for _, variable := range Environment("DOCKER_HOST=unix:///run/docker.sock") {
		if name, value, _ := strings.Cut(variable, "="); !IsPassed(name) && variable != "DOCKER_HOST=unix:///run/docker.sock" {
			t.Errorf("Environment() contains %s=%s", name, value)
		}
	}
}

func BenchmarkRedactor(b *testing.B) {
	values := make([]string, 5000)
	for i := range values {
		values[i] = strings.Repeat("v", 8) + string(rune('a'+i%26)) + strings.Repeat("w", i%40)
	}
	r := NewRedactor("***", 6, values...)
	line := strings.Repeat("some output of a program ", 160)
	for b.Loop() {
		r.Text(line)
	}
}
