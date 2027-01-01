package vault

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// lineOf returns what OpenBao writes about a request of the app Photos. more is the name of something
// that it has sent.
func lineOf(second int, operation, more string) string {
	return fmt.Sprintf(`{"time":"2026-01-02T03:04:%02dZ","type":"response","auth":{"metadata":{"role_name":"app-photos"}},"request":{"operation":%q,"path":"secret/data/apps/photos","data":{%q:""}}}`, second, operation, more) + "\n"
}

func TestLog(t *testing.T) {
	dir := t.TempDir()
	log := &Log{Old: filepath.Join(dir, "audit.log.1"), Current: filepath.Join(dir, "audit.log")}
	write := func(name, content string) {
		t.Helper()
		file, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteString(content); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, want ...string) {
		t.Helper()
		reads, err := log.Reads()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		var got []string
		for _, read := range reads {
			got = append(got, read.Time.Format("5 ")+read.Action)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	check("without a file")
	write(log.Old, lineOf(1, "read", ""))
	write(log.Current, lineOf(2, "update", ""))
	check("both files", "1 read", "2 changed")
	// An app decides how long a line is, and must not hide the others with it.
	write(log.Current, lineOf(3, "update", strings.Repeat("x", 3*maxLine))+lineOf(4, "read", ""))
	check("a line that is too long", "1 read", "2 changed", "4 read")
	next := lineOf(5, "read", "")
	write(log.Current, next[:50])
	check("half of a line", "1 read", "2 changed", "4 read")
	write(log.Current, next[50:])
	check("the rest of it", "1 read", "2 changed", "4 read", "5 read")
	check("nothing new", "1 read", "2 changed", "4 read", "5 read")

	if err := os.Rename(log.Current, log.Old); err != nil {
		t.Fatal(err)
	}
	check("between two files", "2 changed", "4 read", "5 read")
	write(log.Current, lineOf(6, "read", ""))
	check("a new file", "2 changed", "4 read", "5 read", "6 read")
	if err := os.Truncate(log.Current, 0); err != nil {
		t.Fatal(err)
	}
	check("an empty file", "2 changed", "4 read", "5 read")
}

func TestLogReadsOnlyTheEnd(t *testing.T) {
	name := filepath.Join(t.TempDir(), "audit.log")
	filler := strings.Repeat("{}\n", maxLogBytes/3)
	if err := os.WriteFile(name, []byte(lineOf(1, "read", "")+filler+lineOf(2, "read", "")), 0o600); err != nil {
		t.Fatal(err)
	}
	reads, err := (&Log{Old: name + ".1", Current: name}).Reads()
	if err != nil || len(reads) != 1 || reads[0].Time.Second() != 2 {
		t.Errorf("Reads() = %v, %v", reads, err)
	}
}
