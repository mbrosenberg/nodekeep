// Package recording keeps what a terminal shows, together with the time. A recording is a
// compressed file in the format of asciinema, so other programs can play it too.
package recording

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// MaxOutput is how much a terminal can write into one recording.
	MaxOutput = 32 << 20
	// flushInterval bounds what is lost of a recording if the agent ends at once, and syncInterval
	// if the power fails. A sync each second would be much work for an SD card.
	flushInterval = time.Second
	syncInterval  = 30 * time.Second

	output = "o"
	resize = "r"
)

// ErrFull is the error of a recording that has no space for more.
var ErrFull = errors.New("the terminal has written more than a recording can have")

type header struct {
	Version   int   `json:"version"`
	Width     int   `json:"width"`
	Height    int   `json:"height"`
	Timestamp int64 `json:"timestamp"`
}

// Event is what a terminal has written at a time, or a new size of its window.
type Event struct {
	At            time.Duration
	Output        string
	Columns, Rows int
}

// Recorder writes a recording. It is safe for concurrent use.
type Recorder struct {
	// Mark is what the shell writes before each command. Commands counts it.
	Mark string

	mu    sync.Mutex
	file  *os.File
	sum   hash.Hash
	zip   *gzip.Writer
	begun time.Time
	size  int
	// partial is the start of a character whose rest is still to come.
	partial []byte
	// marked is how much of the next mark was there.
	marked, commands int
	// waiting tells that something is not in the file yet, and unsynced that something in it may not
	// be on the disk. synced is when all of it was there the last time.
	waiting, unsynced bool
	synced            time.Time
	failed            error
	done              chan struct{}
}

// Create begins a recording of a window. There must be no such file yet.
func Create(path string, columns, rows int) (*Recorder, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	r := &Recorder{file: file, sum: sha256.New(), begun: time.Now(), done: make(chan struct{})}
	r.zip = gzip.NewWriter(summed{file, r.sum})
	if err := errors.Join(r.write(header{2, columns, rows, r.begun.Unix()}), r.flush()); err != nil {
		return nil, errors.Join(err, file.Close(), os.Remove(path))
	}
	go r.follow()
	return r, nil
}

// follow brings what is new to the file every now and then.
func (r *Recorder) follow() {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.done:
			return
		case <-ticker.C:
		}
		r.mu.Lock()
		if (r.waiting || r.unsynced) && r.failed == nil {
			r.failed = r.flush()
		}
		r.mu.Unlock()
	}
}

func (r *Recorder) flush() error {
	if r.waiting {
		if err := r.zip.Flush(); err != nil {
			return err
		}
		r.waiting, r.unsynced = false, true
	}
	if !r.unsynced || time.Since(r.synced) < syncInterval {
		return nil
	}
	r.unsynced, r.synced = false, time.Now()
	return r.file.Sync()
}

func (r *Recorder) write(value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	r.waiting = true
	_, err = r.zip.Write(append(line, '\n'))
	return err
}

func (r *Recorder) event(kind, data string) error {
	seconds := math.Round(time.Since(r.begun).Seconds()*1000) / 1000
	return r.write([]any{seconds, kind, data})
}

// Output adds what the terminal has written. After an error, the recording takes nothing more.
func (r *Recorder) Output(data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed != nil {
		return r.failed
	}
	if r.size += len(data); r.size > MaxOutput {
		r.failed = ErrFull
		return r.failed
	}
	r.count(data)
	text := append(r.partial, data...)
	end := complete(text)
	r.partial = append([]byte(nil), text[end:]...)
	if end > 0 {
		r.failed = r.event(output, string(text[:end]))
	}
	return r.failed
}

// Resize adds a new size of the window.
func (r *Recorder) Resize(columns, rows int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed == nil {
		r.failed = r.event(resize, fmt.Sprintf("%dx%d", columns, rows))
	}
	return r.failed
}

// Commands returns how many commands somebody has entered so far.
func (r *Recorder) Commands() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.commands
}

func (r *Recorder) count(data []byte) {
	for _, b := range data {
		switch {
		case r.Mark == "":
			return
		case b == r.Mark[r.marked]:
			r.marked++
		case b == r.Mark[0]:
			r.marked = 1
		default:
			r.marked = 0
		}
		if r.marked == len(r.Mark) {
			r.commands, r.marked = r.commands+1, 0
		}
	}
}

// Close ends the recording, and returns the SHA-256 of what is in its file. What it has so far
// stays, also after an error.
func (r *Recorder) Close() (sum string, err error) {
	close(r.done)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed == nil && len(r.partial) > 0 {
		err = r.event(output, string(r.partial))
	}
	if errors.Is(r.failed, ErrFull) {
		r.failed = nil // All before is there.
	}
	err = errors.Join(r.failed, err, r.zip.Close(), r.file.Sync(), r.file.Close())
	return hex.EncodeToString(r.sum.Sum(nil)), err
}

// summed is a file with the checksum of what was written to it. A full disk can take only a part.
type summed struct {
	file *os.File
	sum  hash.Hash
}

func (s summed) Write(data []byte) (int, error) {
	n, err := s.file.Write(data)
	_, _ = s.sum.Write(data[:n])
	return n, err
}

// complete returns where the last character ends that is there as a whole.
func complete(text []byte) int {
	for back := 1; back < utf8.UTFMax && back <= len(text); back++ {
		if start := len(text) - back; utf8.RuneStart(text[start]) {
			if utf8.FullRune(text[start:]) {
				break
			}
			return start
		}
	}
	return len(text)
}

// Read passes on the events of a recording, which can still go on. If its end is missing, for
// example after a power failure, it returns no error.
func Read(path string, yield func(Event) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	zip, err := gzip.NewReader(file)
	if err != nil {
		return ignoreEnd(err)
	}
	lines := bufio.NewReader(zip)
	var first header
	if err := next(lines, &first); err != nil {
		return ignoreEnd(err)
	}
	if err := yield(Event{Columns: first.Width, Rows: first.Height}); err != nil {
		return err
	}
	for {
		var seconds float64
		var kind, data string
		if err := next(lines, &[]any{&seconds, &kind, &data}); err != nil {
			return ignoreEnd(err)
		}
		event := Event{At: time.Duration(seconds * float64(time.Second))}
		switch kind {
		case output:
			event.Output = data
		case resize:
			if _, err := fmt.Sscanf(data, "%dx%d", &event.Columns, &event.Rows); err != nil {
				return err
			}
		default:
			continue
		}
		if err := yield(event); err != nil {
			return err
		}
	}
}

func next(lines *bufio.Reader, value any) error {
	line, err := lines.ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, value)
}

func ignoreEnd(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return err
}

// Count returns how often a mark is in the output of a recording.
func Count(path, mark string) (int, error) {
	counter := &Recorder{Mark: mark}
	err := Read(path, func(event Event) error {
		counter.count([]byte(event.Output))
		return nil
	})
	return counter.commands, err
}

// Checksum returns the SHA-256 of a recording.
func Checksum(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
