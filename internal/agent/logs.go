package agent

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxTail bounds how many old lines a stream of logs begins with.
	maxTail    = 5000
	maxLogTime = 10 * 365 * 24 * time.Hour
	// searchTime bounds how long the agent reads old lines.
	searchTime = 20 * time.Second
	// logBatch bounds the lines in one message.
	logBatch = 500
	// maxLogGap is how many lines a container may write between the end of its old lines and
	// the moment when the agent begins to follow it.
	maxLogGap = 10_000
	// startInterval is how often the agent looks whether a container has started again.
	startInterval = 2 * time.Second
)

// maxLogRead bounds how many old lines the agent reads of each log.
var maxLogRead = 1_000_000

var errSlowLog = fault.New("The node is too busy to read this log. Nodekeep tries it again.")

// problemLine matches a line of a log that tells of a problem.
var problemLine = regexp.MustCompile(`(?i)\b(error|err|fatal|panic|critical|crit|warn|warning|exception|traceback|failed|failure|denied|refused)\b`)

// logFilter is what somebody looks for in a log.
type logFilter struct {
	// text is in small letters.
	text     string
	problems bool
	since    time.Time
}

// everything tells whether all lines of the time fit.
func (f logFilter) everything() bool { return f.text == "" && !f.problems }

func (f logFilter) hasText(words string) bool {
	return f.text == "" || strings.Contains(strings.ToLower(words), f.text)
}

// logPast is what was found of the lines that a log has already.
type logPast struct {
	// entries are the newest that fit, the oldest first.
	entries []*nodekeepv1.LogEntry
	// more tells that older ones fit too.
	more bool
	// readSince is from when on all lines were read. It is zero if there was no need to stop.
	readSince time.Time
}

// logSource is something that writes a log. New lines are those after the ones that past has read.
type logSource interface {
	// past returns up to tail lines that fit.
	past(ctx context.Context, filter logFilter, tail int) (logPast, error)
	// follow calls yield for new lines that fit, until only another request finds what is new.
	follow(ctx context.Context, filter logFilter, yield func(*nodekeepv1.LogEntry)) error
}

// logEntry returns a line as the page shows it. Only then a long one is cut.
func logEntry(source, message string, at time.Time, problem bool) *nodekeepv1.LogEntry {
	entry := &nodekeepv1.LogEntry{Source: source, Text: text.Cut(message), Problem: problem}
	if !at.IsZero() {
		entry.Time = timestamppb.New(at)
	}
	return entry
}

type containerLog struct {
	docker   *docker.Client
	id, name string
	// before is how the container was before past has read its lines.
	before docker.Detail
	// last is when the newest of these lines was written.
	last time.Time
}

// entry returns nil if the line does not fit.
func (l *containerLog) entry(line docker.LogLine, filter logFilter) *nodekeepv1.LogEntry {
	message := text.Whole(line.Message)
	if !filter.hasText(message) {
		return nil
	}
	problem := problemLine.MatchString(message)
	if filter.problems && !problem {
		return nil
	}
	return logEntry(l.name, message, line.Time, problem)
}

// past asks for more and more of the last lines, because Docker reads a log only forwards. If it
// takes too long, the newest lines were read at least.
func (l *containerLog) past(ctx context.Context, filter logFilter, tail int) (logPast, error) {
	windows := []int{maxLogRead / 100, maxLogRead / 10, maxLogRead}
	if filter.everything() {
		windows = []int{tail + 1}
	}
	var err error
	if l.before, err = l.docker.Inspect(ctx, l.id); err != nil {
		return logPast{}, err
	}
	l.last = time.Now()
	limited, cancel := context.WithTimeout(ctx, searchTime)
	defer cancel()
	var found logPast
	for i, window := range windows {
		var next logPast
		var first, last time.Time
		read, err := l.docker.Logs(limited, l.id, docker.LogQuery{Tail: window, Since: filter.since}, func(line docker.LogLine) error {
			if first.IsZero() {
				first = line.Time
			}
			last = line.Time
			if entry := l.entry(line, filter); entry != nil {
				next.entries = append(next.entries, entry)
			}
			// One more than it returns tells that there are others.
			if len(next.entries) > 2*tail+1 {
				next.entries, next.more = newest(next.entries, tail), true
			}
			return nil
		})
		if ctx.Err() == nil && limited.Err() != nil {
			if i > 0 {
				return found, nil
			}
			return logPast{}, errSlowLog
		}
		if err != nil {
			return logPast{}, err
		}
		next.more = next.more || len(next.entries) > tail
		next.entries = newest(next.entries, tail)
		found = next
		if !last.IsZero() {
			l.last = last
		}
		if found.more || read < window {
			return found, nil
		}
		if filter.everything() {
			found.more = true // Long lines count several times.
			return found, nil
		}
		found.readSince = first
	}
	return found, nil
}

// follow ends with the container, because a new one may take its place. If the container does not
// run, follow ends once it has started again.
func (l *containerLog) follow(ctx context.Context, filter logFilter, yield func(*nodekeepv1.LogEntry)) error {
	// A paused container still has its log open, and goes on without a new start.
	for l.before.State != "running" && l.before.State != "paused" {
		detail, err := l.docker.Inspect(ctx, l.id)
		if errors.Is(err, docker.ErrNotFound) || err == nil && !detail.StartedAt.Equal(l.before.StartedAt) {
			return nil
		}
		if err := errors.Join(err, wait.For(ctx, startInterval)); err != nil {
			return err
		}
	}
	query := docker.LogQuery{Tail: maxLogGap, Since: l.last, Follow: true}
	if l.last.After(time.Now()) {
		// The clock of the node has gone back, so new lines look older than the last one.
		l.last, query = time.Time{}, docker.LogQuery{Follow: true}
	}
	_, err := l.docker.Logs(ctx, l.id, query, func(line docker.LogLine) error {
		if line.Time.After(l.last) {
			if entry := l.entry(line, filter); entry != nil {
				yield(entry)
			}
		}
		return ctx.Err()
	})
	return err
}

type nodeLog struct {
	system  *system.System
	service string
	// began is when past has begun to read, and cursor the place of the newest line then.
	began  time.Time
	cursor string
}

// entry returns nil if the line does not fit.
func (l *nodeLog) entry(line system.Entry, filter logFilter) *nodekeepv1.LogEntry {
	message := text.Whole(line.Text)
	if !filter.hasText(message) && (l.service != "" || !filter.hasText(line.Program)) {
		return nil
	}
	return logEntry(line.Program, message, line.Time, line.Problem)
}

func (l *nodeLog) past(ctx context.Context, filter logFilter, tail int) (logPast, error) {
	l.began = time.Now()
	limited, cancel := context.WithTimeout(ctx, searchTime)
	defer cancel()
	var found logPast
	var oldest time.Time
	read := 0
	err := l.system.OldLog(limited, system.LogQuery{Service: l.service, Problems: filter.problems, Since: filter.since}, func(line system.Entry) bool {
		if read == 0 {
			l.cursor = line.Cursor
		}
		oldest = line.Time
		read++
		if entry := l.entry(line, filter); entry != nil {
			if len(found.entries) == tail {
				found.more = true
				return false
			}
			found.entries = append(found.entries, entry)
		}
		return read < maxLogRead
	})
	late := ctx.Err() == nil && limited.Err() != nil && !found.more
	switch {
	case late && read == 0:
		return logPast{}, errSlowLog
	case late || read == maxLogRead:
		found.readSince = oldest
	case err != nil:
		return logPast{}, err
	}
	slices.Reverse(found.entries)
	return found, nil
}

func (l *nodeLog) follow(ctx context.Context, filter logFilter, yield func(*nodekeepv1.LogEntry)) error {
	return l.system.NewLog(ctx, system.LogQuery{Service: l.service, Problems: filter.problems, Since: l.began}, l.cursor, func(line system.Entry) {
		if entry := l.entry(line, filter); entry != nil {
			yield(entry)
		}
	})
}

// newest returns the last entries, and forgets the others.
func newest(entries []*nodekeepv1.LogEntry, count int) []*nodekeepv1.LogEntry {
	return slices.Delete(entries, 0, max(0, len(entries)-count))
}

func byTime(a, b *nodekeepv1.LogEntry) int { return a.GetTime().AsTime().Compare(b.GetTime().AsTime()) }

func (s *service) StreamLogs(ctx context.Context, req *connect.Request[nodekeepv1.StreamLogsRequest], stream *connect.ServerStream[nodekeepv1.StreamLogsResponse]) error {
	filter := logFilter{text: strings.ToLower(text.Clean(req.Msg.GetText())), problems: req.Msg.GetProblems()}
	if hours := req.Msg.GetHours(); hours > 0 {
		filter.since = time.Now().Add(-min(time.Duration(hours), maxLogTime/time.Hour) * time.Hour)
	}
	sources, err := s.logSources(ctx, req.Msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	past, err := readPast(ctx, sources, filter, min(max(int(req.Msg.GetTail()), 0), maxTail))
	if err != nil {
		return err
	}
	for len(past.entries) > logBatch {
		if err := stream.Send(&nodekeepv1.StreamLogsResponse{Entries: past.entries[:logBatch]}); err != nil {
			return err
		}
		past.entries = past.entries[logBatch:]
	}
	about := &nodekeepv1.LogPast{More: past.more}
	if !past.readSince.IsZero() {
		about.ReadSince = timestamppb.New(past.readSince)
	}
	if err := stream.Send(&nodekeepv1.StreamLogsResponse{Entries: past.entries, Past: about}); err != nil {
		return err
	}
	return followLogs(ctx, sources, filter, stream)
}

// logSources returns what a stream of logs is about.
func (s *service) logSources(ctx context.Context, req *nodekeepv1.StreamLogsRequest) ([]logSource, error) {
	if req.GetNode() {
		return []logSource{&nodeLog{system: s.System, service: req.GetService()}}, nil
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	var sources []logSource
	for _, name := range slices.Compact(slices.Sorted(slices.Values(req.GetContainers()))) {
		i := slices.IndexFunc(containers, func(c docker.Container) bool { return c.Name == name })
		if i < 0 {
			return nil, docker.ErrNotFound
		}
		sources = append(sources, &containerLog{docker: s.Docker, id: containers[i].ID, name: name})
	}
	return sources, nil
}

// readPast returns the newest lines of all sources together.
func readPast(ctx context.Context, sources []logSource, filter logFilter, tail int) (logPast, error) {
	pasts, failed := make([]logPast, len(sources)), make([]error, len(sources))
	var jobs sync.WaitGroup
	for i, source := range sources {
		jobs.Go(func() { pasts[i], failed[i] = source.past(ctx, filter, tail) })
	}
	jobs.Wait()
	if err := errors.Join(failed...); err != nil {
		return logPast{}, err
	}
	if len(pasts) == 1 {
		return pasts[0], nil // The clock of the node may have changed. The order of the log is right.
	}
	var all logPast
	for _, past := range pasts {
		all.entries, all.more = append(all.entries, past.entries...), all.more || past.more
		if past.readSince.After(all.readSince) {
			all.readSince = past.readSince
		}
	}
	slices.SortStableFunc(all.entries, byTime)
	all.more = all.more || len(all.entries) > tail
	all.entries = newest(all.entries, tail)
	return all, nil
}

// followLogs sends new lines until there is nothing more to follow in one of the sources.
func followLogs(ctx context.Context, sources []logSource, filter logFilter, stream *connect.ServerStream[nodekeepv1.StreamLogsResponse]) error {
	entries, ended := make(chan *nodekeepv1.LogEntry, 1024), make(chan error, len(sources))
	for _, source := range sources {
		go func() {
			ended <- source.follow(ctx, filter, func(entry *nodekeepv1.LogEntry) {
				select {
				case entries <- entry:
				case <-ctx.Done():
				}
			})
		}()
	}
	for following := true; following || len(entries) > 0; {
		var batch []*nodekeepv1.LogEntry
		select {
		case entry := <-entries:
			batch = append(batch, entry)
		case err := <-ended:
			if err != nil && !errors.Is(err, context.Canceled) {
				return err
			}
			following = false
			continue
		case <-ctx.Done():
			return ctx.Err()
		}
		// Programs write many lines at once. One message for all of them is enough.
		time.Sleep(streamInterval)
		for len(entries) > 0 {
			batch = append(batch, <-entries)
		}
		slices.SortStableFunc(batch, byTime)
		if err := stream.Send(&nodekeepv1.StreamLogsResponse{Entries: batch}); err != nil {
			return err
		}
	}
	return nil
}
