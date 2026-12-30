package metrics

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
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
}

// trimAfter is how much longer than a month an average stays in the file. Until then, saving
// only adds lines.
const trimAfter = 2 * Day

// load reads the averages of the last month.
func (r *Recorder) load(now time.Time) error {
	r.saving.Lock()
	defer r.saving.Unlock()
	records, torn, err := r.read(now.Add(-Month - trimAfter))
	if err != nil {
		return err
	}
	r.mu.Lock()
	for _, average := range records {
		r.remember(average)
	}
	forget(r.averages, now.Add(-Month), true)
	r.mu.Unlock()
	if torn { // A new line would go on where the node has lost its power.
		return r.replace(records)
	}
	return nil
}

// read returns the averages since a time. torn tells that the file has more than these.
func (r *Recorder) read(since time.Time) (records []record, torn bool, err error) {
	data, err := os.ReadFile(r.File)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	for line := range bytes.Lines(data) {
		var average record
		if json.Unmarshal(line, &average) != nil || average.At < since.Unix() {
			torn = true
			continue
		}
		records = append(records, average)
	}
	return records, torn || len(data) > 0 && data[len(data)-1] != '\n', nil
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
	file, err := os.OpenFile(r.File, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	return errors.Join(err, file.Close())
}

// trim removes the averages from before the last month as soon as the oldest is older than
// that by trimAfter.
func (r *Recorder) trim(now time.Time) error {
	file, err := os.Open(r.File)
	if err != nil {
		return err
	}
	line, _ := bufio.NewReader(file).ReadBytes('\n') // It has at least what append has written.
	if err := file.Close(); err != nil {
		return err
	}
	var oldest record
	if json.Unmarshal(line, &oldest) == nil && oldest.At >= now.Add(-Month-trimAfter).Unix() {
		return nil
	}
	records, _, err := r.read(now.Add(-Month))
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
	return atomicfile.Write(r.File, string(content), 0o600)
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
