package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// terminalLifetime is how long a terminal stays open.
	terminalLifetime = 15 * time.Minute
	// maxScreen bounds what a page sees again that connects a second time.
	maxScreen = 256 << 10
)

var errNoTerminal = connect.NewError(connect.CodeNotFound, errors.New("the terminal is closed"))

// terminals are the shells that are open, by the ID of their run.
type terminals struct {
	mu   sync.Mutex
	open map[string]*terminal
}

type terminal struct {
	subject string
	shell   *docker.Terminal
	// sessions are those in which the user has it on the screen. terminals.mu guards them.
	sessions map[string]bool

	mu sync.Mutex
	// output is the end of what the shell has written, and dropped how much came before.
	output  []byte
	dropped int
	changed chan struct{} // closed when there is more output
	ended   bool
}

func (t *terminals) add(id string, item *terminal) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open == nil {
		t.open = map[string]*terminal{}
	}
	t.open[id] = item
}

func (t *terminals) remove(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.open, id)
}

func (t *terminals) has(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.open[id] != nil
}

// of returns a terminal to the user who has opened it.
func (t *terminals) of(who caller, id string) (*terminal, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	item := t.open[id]
	if item == nil || item.subject != who.Subject {
		return nil, errNoTerminal
	}
	item.sessions[who.session] = true
	return item, nil
}

// end closes the terminals that were on the screen in some sessions only, which have ended.
func (t *terminals) end(sessions []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, item := range t.open {
		before := len(item.sessions)
		for _, session := range sessions {
			delete(item.sessions, session)
		}
		if before > 0 && len(item.sessions) == 0 {
			go func() { _ = item.shell.Close() }() // Docker may need a moment to end the program.
		}
	}
}

func (t *terminal) write(data []byte, ended bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.output = append(t.output, data...)
	// Copying at every write would be much work.
	if extra := len(t.output) - maxScreen; extra > maxScreen {
		t.output, t.dropped = append([]byte(nil), t.output[extra:]...), t.dropped+extra
	}
	t.ended = t.ended || ended
	close(t.changed)
	t.changed = make(chan struct{})
}

// since returns the output after a position, and the position after it.
func (t *terminal) since(position int) (data []byte, next int, changed <-chan struct{}, ended bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	start := max(position-t.dropped, 0)
	return bytes.Clone(t.output[min(start, len(t.output)):]), t.dropped + len(t.output), t.changed, t.ended
}

func (s *service) registerTerminal() {
	s.Changes.Handle("open_terminal", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		name := c.GetOpenTerminal().GetContainer()
		container, err := s.Docker.Named(ctx, name)
		if errors.Is(err, docker.ErrNotFound) {
			return nil, fault.Missing("There is no container named %s.", name)
		}
		if err != nil {
			return nil, err
		}
		if container.State != "running" {
			return nil, fault.Newf("%s does not run.", name)
		}
		return &change.Plan{
			Title: "Open a terminal in " + name, Summary: "The terminal is closed.",
			Warnings: []string{fmt.Sprintf("It ends after %d minutes. Everything it shows is recorded in the history.", int(terminalLifetime.Minutes()))},
			Steps: []change.Step{{Title: "Terminal in " + name, Do: func(ctx context.Context, run *change.Run) error {
				return s.runTerminal(ctx, run, user.Subject, container.ID)
			}}},
		}, nil
	})
}

// runTerminal keeps a shell open until it ends, or its time is over.
func (s *service) runTerminal(ctx context.Context, run *change.Run, subject, container string) error {
	shell, err := s.Docker.OpenTerminal(ctx, container)
	if err != nil {
		return err
	}
	item := &terminal{subject: subject, shell: shell, sessions: map[string]bool{}, changed: make(chan struct{})}
	s.terminals.add(run.ID(), item)
	run.Notify()
	defer s.terminals.remove(run.ID())
	ctx, cancel := context.WithTimeout(ctx, terminalLifetime)
	defer cancel()
	// Closing the connection also ends the read below.
	stop := context.AfterFunc(ctx, func() { _ = shell.Close() })
	defer stop()
	var written []string
	buffer, lines := make([]byte, 16<<10), &command.LineWriter{Yield: func(line string) { written = append(written, line) }}
	for {
		n, err := shell.Read(buffer)
		item.write(buffer[:n], err != nil)
		_, _ = lines.Write(buffer[:n])
		if err != nil {
			lines.Flush()
			run.LogAll(written)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				run.Warn("The time of the terminal is over.")
			}
			return shell.Close()
		}
		run.LogAll(written)
		written = written[:0]
	}
}

func (s *service) StreamTerminal(ctx context.Context, req *connect.Request[nodekeepv1.StreamTerminalRequest], stream *connect.ServerStream[nodekeepv1.StreamTerminalResponse]) error {
	item, err := s.terminals.of(callerFrom(ctx), req.Msg.GetRunId())
	if err != nil {
		return err
	}
	position := 0
	for {
		data, next, changed, ended := item.since(position)
		if len(data) > 0 {
			if err := stream.Send(&nodekeepv1.StreamTerminalResponse{Output: data}); err != nil {
				return err
			}
		}
		if position = next; ended {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *service) WriteTerminal(ctx context.Context, req *connect.Request[nodekeepv1.WriteTerminalRequest]) (*connect.Response[nodekeepv1.WriteTerminalResponse], error) {
	item, err := s.terminals.of(callerFrom(ctx), req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	if columns, rows := req.Msg.GetColumns(), req.Msg.GetRows(); columns > 0 && rows > 0 {
		if err := item.shell.Resize(ctx, int(min(columns, 1000)), int(min(rows, 1000))); err != nil {
			return nil, err
		}
	}
	if input := req.Msg.GetInput(); len(input) > 0 {
		if _, err := item.shell.Write(input); err != nil {
			return nil, errNoTerminal
		}
	}
	return connect.NewResponse(&nodekeepv1.WriteTerminalResponse{}), nil
}
