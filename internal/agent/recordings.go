package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/checksum"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/recording"
	"github.com/mbrosenberg/nodekeep/internal/agent/shell"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factRecorded are the recordings of the terminal of the node, by the ID of their run.
	factRecorded = "recording"

	// Recordings are kept for a year, unless all of them together become too large.
	recordingLifetime = 365 * 24 * time.Hour
	maxRecordings     = 200 << 20
	// strangeLifetime is how long a file stays that no recording has.
	strangeLifetime = 24 * time.Hour
	recordingEnd    = ".cast.gz"
	// maxEvents is how much of a recording a page gets at once.
	maxEvents = 256 << 10

	recordingGone = "The recording is gone, but Nodekeep has not removed it."
)

// recorded describes a recording. Its file is named after the run.
type recorded struct {
	Name     string    `json:"name"`
	Begun    time.Time `json:"begun"`
	Ended    time.Time `json:"ended,omitzero"`
	Commands int       `json:"commands"`
}

func (s *service) recordingFile(id string) string {
	return filepath.Join(s.Recordings, id+recordingEnd)
}

// beginRecording records a shell that is about to open. Until there is an end, the next start of the
// agent completes the recording.
func (s *service) beginRecording(ctx context.Context, id string, about recorded) (*recording.Recorder, error) {
	if err := os.MkdirAll(s.Recordings, 0o700); err != nil {
		return nil, fmt.Errorf("record the terminal: %w", err)
	}
	// The file comes first. So whoever finds none for a recording knows that somebody has removed it.
	recorder, err := recording.Create(s.recordingFile(id), 80, 24)
	if err != nil {
		return nil, fmt.Errorf("record the terminal: %w", err)
	}
	recorder.Mark = shell.Mark
	err = s.Store.SaveFact(ctx, factRecorded, id, about)
	if err == nil {
		// What somebody does in the shell can bring the node down.
		err = s.Store.Sync(ctx)
	}
	if err != nil {
		_, problem := recorder.Close()
		return nil, errors.Join(err, problem, s.forgetRecording(context.WithoutCancel(ctx), id))
	}
	return recorder, nil
}

// endRecording completes the recording of a shell that has ended, and returns what is wrong with it.
func (s *service) endRecording(ctx context.Context, id string, about recorded, recorder *recording.Recorder) (remark string, err error) {
	// The checksum is that of what Nodekeep has written. The shell can have put another file there.
	sum, err := recorder.Close()
	if err != nil {
		remark = "The end of the recording is missing: " + text.Sentence(err.Error())
	} else if now, err := checksum.Of(s.recordingFile(id)); err != nil || now != sum {
		remark = "Somebody has changed or removed the recording."
	}
	return remark, s.completeRecording(ctx, id, about, store.OutcomeSuccess, strings.TrimSpace(checksumText(sum)+" "+remark))
}

func checksumText(sum string) string { return "The checksum of the recording is " + sum + "." }

// completeRecording stores the end of a recording. Its checksum in the history shows whether somebody
// has changed the file since. The history comes first: if the agent ends in between, the next one
// completes the recording again.
func (s *service) completeRecording(ctx context.Context, id string, about recorded, outcome, detail string) error {
	if err := s.Store.AppendAudit(ctx, store.AuditRecord{Actor: change.Recoverer, Action: store.ActionTerminal, Target: "Recorded " + theNodeTerminal, Outcome: outcome, Detail: detail, RunID: id}); err != nil {
		return err
	}
	return s.Store.SaveFact(ctx, factRecorded, id, about)
}

func (s *service) forgetRecording(ctx context.Context, id string) error {
	// A file without a fact is removed later. The other way round, it would look as if somebody had
	// taken it away.
	if err := s.Store.RemoveFact(ctx, factRecorded, id); err != nil {
		return err
	}
	if err := os.Remove(s.recordingFile(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// EndShells ends the shells that an agent before this one has left, and completes their recordings.
func (s *service) EndShells(ctx context.Context) error {
	err := shell.EndAll(ctx, s.Runner)
	all, err2 := store.Facts[recorded](ctx, s.Store, factRecorded)
	problems := []error{err, err2}
	for id, about := range all {
		if !about.Ended.IsZero() {
			continue
		}
		problems = append(problems, s.completeLost(ctx, id, about))
	}
	return errors.Join(problems...)
}

func (s *service) completeLost(ctx context.Context, id string, about recorded) error {
	file := s.recordingFile(id)
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		about.Ended = time.Now()
		return s.completeRecording(ctx, id, about, store.OutcomeFailure, recordingGone)
	}
	if err != nil {
		return err
	}
	about.Ended = info.ModTime()
	about.Commands, err = recording.Count(file, shell.Mark)
	if err != nil {
		slog.Warn("cannot read a recording", "run", id, "error", err)
	}
	sum, err := checksum.Of(file)
	if err != nil {
		return err
	}
	return s.completeRecording(ctx, id, about, store.OutcomeSuccess, checksumText(sum)+" Nodekeep has made it only after an interruption, so it does not say whether somebody has changed the recording before.")
}

// ForgetRecordings removes the recordings that are too old. If all of them together are too large,
// the oldest ones go as well.
func (s *service) ForgetRecordings(ctx context.Context) error {
	entries, err := os.ReadDir(s.Recordings)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	all, err := store.Facts[recorded](ctx, s.Store, factRecorded)
	if err != nil {
		return err
	}
	sizes := map[string]int64{}
	var problems []error
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), recordingEnd)
		info, err := entry.Info()
		if err != nil { // It is gone meanwhile.
			continue
		}
		if _, known := all[id]; known {
			sizes[id] = info.Size()
		} else if time.Since(info.ModTime()) > strangeLifetime { // A new one can have begun just now.
			problems = append(problems, os.RemoveAll(filepath.Join(s.Recordings, entry.Name())))
		}
	}
	var total int64
	for _, id := range newestFirst(all) {
		total += sizes[id]
		if !all[id].Ended.IsZero() && (total > maxRecordings || time.Since(all[id].Begun) > recordingLifetime) {
			problems = append(problems, s.forgetRecording(ctx, id))
		}
	}
	return errors.Join(problems...)
}

func newestFirst(all map[string]recorded) []string {
	return slices.SortedFunc(maps.Keys(all), func(a, b string) int { return all[b].Begun.Compare(all[a].Begun) })
}

func (s *service) recordingToProto(id string, about recorded) *nodekeepv1.Recording {
	if about.Ended.IsZero() {
		about.Commands = s.terminals.commands(id)
	}
	return &nodekeepv1.Recording{RunId: id, Person: about.Name, StartTime: timestamppb.New(about.Begun), EndTime: optionalTimestamp(about.Ended), Commands: uint32(about.Commands)} //nolint:gosec // It is small.
}

// commands returns how many commands somebody has entered so far in a shell of the node.
func (t *terminals) commands(run string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if item := t.open[run]; item != nil && item.node != nil {
		return item.node.recorder.Commands()
	}
	return 0
}

func (s *service) StreamRecording(ctx context.Context, req *connect.Request[nodekeepv1.StreamRecordingRequest], stream *connect.ServerStream[nodekeepv1.StreamRecordingResponse]) error {
	id := req.Msg.GetRunId()
	about, err := store.Fact[recorded](ctx, s.Store, factRecorded, id)
	if errors.Is(err, store.ErrNotFound) {
		return fault.Missing("There is no such recording any more.")
	}
	if err != nil {
		return err
	}
	if about.Ended.IsZero() { // It shows the shell as it is right now.
		if _, err := s.besideHome(ctx, callerFrom(ctx)); err != nil {
			return err
		}
	}
	response := &nodekeepv1.StreamRecordingResponse{Recording: s.recordingToProto(id, about)}
	if response.Problem, err = s.examineRecording(ctx, id, about); err != nil {
		return err
	}
	size := 0
	err = recording.Read(s.recordingFile(id), func(event recording.Event) error {
		response.Events = append(response.Events, &nodekeepv1.RecordingEvent{Offset: durationpb.New(event.At), Output: event.Output, Columns: uint32(event.Columns), Rows: uint32(event.Rows)}) //nolint:gosec // A window is small.
		if size += len(event.Output) + 32; size < maxEvents {
			return nil
		}
		sent := response
		response, size = &nodekeepv1.StreamRecordingResponse{}, 0
		return stream.Send(sent)
	})
	if err != nil && response.GetProblem() == "" { // The page says already what is wrong.
		slog.Warn("cannot read a recording", "run", id, "error", err)
		response.Problem = "Nodekeep cannot read all of it."
	}
	return stream.Send(response)
}

// examineRecording says what is wrong with a recording, or nothing.
func (s *service) examineRecording(ctx context.Context, id string, about recorded) (string, error) {
	if about.Ended.IsZero() {
		return "", nil // It has no checksum yet.
	}
	sum, err := checksum.Of(s.recordingFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return recordingGone, nil
	}
	if err != nil {
		return "", err
	}
	same, err := s.Store.HasAudit(ctx, id, sum)
	if err != nil || same {
		return "", err
	}
	return "Somebody has changed it since: its checksum is not the one in the history.", nil
}
