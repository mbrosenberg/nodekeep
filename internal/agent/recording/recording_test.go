package recording

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const mark = "\x1b]133;C\a"

func record(t *testing.T) (*Recorder, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "run.cast.gz")
	r, err := Create(path, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	r.Mark = mark
	return r, path
}

// end closes a recording, whose checksum has to be that of its file.
func end(t *testing.T, r *Recorder, path string) {
	t.Helper()
	sum, err := r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if now, err := Checksum(path); err != nil || now != sum {
		t.Errorf("Close() = %s, and the file has %s, %v", sum, now, err)
	}
}

// play returns the output of a recording, and the sizes of its window.
func play(t *testing.T, path string) (text string, sizes [][2]int) {
	t.Helper()
	var last time.Duration
	if err := Read(path, func(event Event) error {
		if event.At < last {
			t.Errorf("an event at %s comes after one at %s", event.At, last)
		}
		last = event.At
		text += event.Output
		if event.Columns > 0 {
			sizes = append(sizes, [2]int{event.Columns, event.Rows})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return text, sizes
}

func TestRecording(t *testing.T) {
	r, path := record(t)
	want := "root@node:~# ls 中 é\r\n" + mark + "a\r\n" + mark
	// The pieces end in the middle of characters and of marks.
	for piece := range slices.Chunk([]byte(want), 1) {
		if err := r.Output(piece); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if got := r.Commands(); got != 2 {
		t.Errorf("Commands() = %d, want 2", got)
	}
	// Bytes that are no text do not end the recording.
	if err := r.Output([]byte{0xff, 'x', 0xe4}); err != nil {
		t.Fatal(err)
	}
	end(t, r, path)
	text, sizes := play(t, path)
	if text != want+"\ufffdx\ufffd" {
		t.Errorf("the recording has %q", text)
	}
	if !slices.Equal(sizes, [][2]int{{80, 24}, {120, 40}}) {
		t.Errorf("the window has the sizes %v", sizes)
	}
	if got, err := Count(path, mark); got != 2 || err != nil {
		t.Errorf("Count() = %d, %v", got, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file has the rights %v, %v", info.Mode(), err)
	}
}

// TestRecordingInProgress checks that somebody can see it before its end, and what is left of it
// after a power failure.
func TestRecordingInProgress(t *testing.T) {
	r, path := record(t)
	if err := r.Output([]byte("first")); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if text, _ := play(t, path); text == "first" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing has reached the disk")
		}
	}
	if err := r.Output(bytes.Repeat([]byte("next "), 1000)); err != nil {
		t.Fatal(err)
	}
	end(t, r, path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for size := 0; size < len(data); size += 5 {
		if err := os.WriteFile(path, data[:size], 0o600); err != nil {
			t.Fatal(err)
		}
		if text, _ := play(t, path); !strings.HasPrefix("first"+strings.Repeat("next ", 1000), text) {
			t.Fatalf("the first %d bytes have %q", size, text)
		}
	}
}

func TestRecordingFull(t *testing.T) {
	r, path := record(t)
	piece := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
	for range MaxOutput / len(piece) {
		if err := r.Output(piece); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := r.Output([]byte("x")); !errors.Is(err, ErrFull) {
			t.Fatalf("Output() = %v", err)
		}
	}
	end(t, r, path)
	if text, _ := play(t, path); len(text) != MaxOutput {
		t.Errorf("the recording has %d bytes", len(text))
	}
}

// TestDiskFull checks that a shell learns that nobody records it any more.
func TestDiskFull(t *testing.T) {
	r, _ := record(t)
	if err := r.file.Close(); err != nil { // Writing fails from now on.
		t.Fatal(err)
	}
	if err := r.Output([]byte("lost")); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); r.Output(nil) == nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Output() hides that writing fails")
		}
	}
	if _, err := r.Close(); err == nil {
		t.Error("Close() hides that writing has failed")
	}
	if _, err := Create("/dev/full/none", 80, 24); err == nil {
		t.Error("Create() works without a folder")
	}
}

func TestChecksum(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if sum, err := Checksum(path); err != nil || sum != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("Checksum() = %q, %v", sum, err)
	}
}
