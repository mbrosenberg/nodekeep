// Package runs describes operations on the host. nodekeep-agent performs them with
// a Tracker, which keeps them in memory. nodekeep-server keeps the history.
package runs

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrNotFound is returned if there is no run with the requested ID.
	ErrNotFound = errors.New("no such run")
	// ErrBusy means that a run of the same kind on the same target is in progress.
	ErrBusy = errors.New("another run on the same target is in progress")
)

// Kinds of runs that Nodekeep performs.
const (
	KindGitSync          = "git.sync"
	KindStackApply       = "stack.apply"
	KindContainerRestart = "container.restart"
	KindSecurityScan     = "security.scan"
	KindBackup           = "backup.run"
	KindRestoreTest      = "backup.restore_test"
	KindHostUpdates      = "updates.apply"
	KindBaselineCheck    = "baseline.check"
	KindBaselineApply    = "baseline.apply"
	KindFirewallApply    = "firewall.apply"
	KindImageUpdate      = "image.update"
	KindSelfUpgrade      = "self.upgrade"
)

// Targets of runs that exist only once on a host.
const (
	TargetImages  = "images"
	TargetBackups = "backups"
	TargetHost    = "host"
)

// Statuses of a run.
const (
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCanceled  = "canceled"
)

// Statuses lists all statuses.
var Statuses = []string{StatusRunning, StatusSucceeded, StatusFailed, StatusCanceled}

// Levels of a log line.
const (
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

// Bounds of what is kept of a single run.
const (
	MaxLogLines     = 1000
	MaxMessageBytes = 1024
)

// Run is one operation on the host. FinishedAt is nil while it is in progress.
// JSON names match the Run schema in api/openapi.yaml.
type Run struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Target     string     `json:"target"`
	Actor      string     `json:"actor"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Summary    string     `json:"summary"`
	CommitSHA  string     `json:"commit_sha"`
	// AgentRunID is the ID under which nodekeep-agent performs the run.
	AgentRunID string `json:"-"`
}

// MarshalJSON adds the field initiator, which is the name of actor in the first
// version of the API.
func (r Run) MarshalJSON() ([]byte, error) {
	type plain Run
	return json.Marshal(struct {
		plain
		Initiator string `json:"initiator"`
	}{plain(r), r.Actor})
}

// LogLine is one line in the log of a run.
type LogLine struct {
	// Sequence is the position in the log, starting at 1.
	Sequence  int       `json:"sequence"`
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
}

// ansi matches terminal control sequences such as colors.
var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// Unprintable reports whether r changes how the text around it is shown, without
// being visible itself: control characters, format characters such as the ones
// that reverse the direction of writing, and separators of lines and paragraphs.
// Text from outside must not carry them into a log or a terminal, where they
// would make one entry look like another.
func Unprintable(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// CleanText returns text as it is stored: a single line of valid UTF-8 without
// control and format characters, cut to a maximum length.
func CleanText(text string) string {
	text = ansi.ReplaceAllString(strings.ToValidUTF8(text, "\uFFFD"), "")
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if Unprintable(r) {
			return ' '
		}
		return r
	}, text))
	return Truncate(text, MaxMessageBytes)
}

// Truncate cuts valid UTF-8 to at most limit bytes, and marks the cut with an
// ellipsis.
func Truncate(text string, limit int) string {
	const ellipsis = "…"
	if len(text) <= limit {
		return text
	}
	end := limit - len(ellipsis)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + ellipsis
}

// Count returns a number with the noun that fits.
func Count(number int, singular, plural string) string {
	if number == 1 {
		return "1 " + singular
	}
	return strconv.Itoa(number) + " " + plural
}

// Sentence turns the text of an error into a sentence for users.
func Sentence(text string) string {
	text = strings.TrimSuffix(CleanText(text), ".")
	if text == "" {
		return ""
	}
	first, size := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(first)) + text[size:] + "."
}
