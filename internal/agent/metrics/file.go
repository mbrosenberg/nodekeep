package metrics

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
)

// record is a line of the file: the averages from one time on, by container.
type record struct {
	At  int64               `json:"at"` // in seconds
	Use map[string]measured `json:"use"`
}

type measured struct {
	CPU    float32 `json:"cpu"`
	Memory uint64  `json:"memory"`
	// Temperature is absent for containers, and without a sensor.
	Temperature float32 `json:"temperature,omitempty"`
}

// trimAfter is how much longer than a month an average stays in the file. Until then, saving
// only adds lines.
const trimAfter = 2 * Day

// load reads the averages of the last month.
func (r *Recorder) load(now time.Time) error {
	r.saving.Lock()
	defer r.saving.Unlock()
	records, err := r.read(now.Add(-Month - trimAfter))
	if err != nil {
		return err
	}
	r.oldest = first(records)
	r.mu.Lock()
	for _, average := range records {
		r.remember(average)
	}
	forget(r.averages, now.Add(-Month), now)
	r.mu.Unlock()
	if r.torn {
		return r.replace(records)
	}
	return nil
}

// read returns the averages since a time, the oldest first.
func (r *Recorder) read(since time.Time) ([]record, error) {
	data, err := os.ReadFile(r.File)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.torn = len(data) > 0 && data[len(data)-1] != '\n'
	var records []record
	for line := range bytes.Lines(data) {
		var average record
		if json.Unmarshal(line, &average) == nil && average.At >= since.Unix() {
			records = append(records, average)
		}
	}
	// They have another order after somebody has set the clock back.
	slices.SortStableFunc(records, func(a, b record) int { return cmp.Compare(a.At, b.At) })
	return records, nil
}

// write adds what is new to the file. Every other day, it also removes what is too old.
func (r *Recorder) write() error {
	r.saving.Lock()
	defer r.saving.Unlock()
	r.mu.Lock()
	fresh := r.unsaved
	r.mu.Unlock()
	if len(fresh) == 0 {
		return nil
	}
	if err := r.append(fresh); err != nil {
		return err
	}
	r.mu.Lock()
	r.unsaved = r.unsaved[len(fresh):]
	r.mu.Unlock()
	return r.trim(time.Now())
}

func (r *Recorder) append(records []record) error {
	content, err := lines(records)
	if err != nil {
		return err
	}
	if r.torn {
		content = append([]byte{'\n'}, content...)
	}
	file, err := os.OpenFile(r.File, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		// The disk may be full. What it has got of these comes again with the next ones.
		return errors.Join(err, file.Truncate(before.Size()))
	}
	r.torn = false
	if r.oldest == 0 {
		r.oldest = first(records)
	}
	return nil
}

// trim removes the averages from before the last month as soon as the oldest is older than
// that by trimAfter.
func (r *Recorder) trim(now time.Time) error {
	if r.oldest >= now.Add(-Month-trimAfter).Unix() {
		return nil
	}
	records, err := r.read(now.Add(-Month))
	if err != nil {
		return err
	}
	return r.replace(records)
}

func (r *Recorder) replace(records []record) error {
	content, err := lines(records)
	if err != nil {
		return err
	}
	if err := atomicfile.Write(r.File, string(content), 0o600); err != nil {
		return err
	}
	r.oldest, r.torn = first(records), false
	return nil
}

// first returns when the first average was taken, or 0 without one.
func first(records []record) int64 {
	if len(records) == 0 {
		return 0
	}
	return records[0].At
}

func lines(records []record) ([]byte, error) {
	var content bytes.Buffer
	encoder := json.NewEncoder(&content)
	for _, average := range records {
		if err := encoder.Encode(average); err != nil {
			return nil, err
		}
	}
	return content.Bytes(), nil
}
