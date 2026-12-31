package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	// terminalLifetime is how long a terminal in a container stays open.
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

// program is a shell with a terminal. Closing it ends the shell, and reading then ends too.
type program interface {
	io.ReadWriteCloser
	Resize(ctx context.Context, columns, rows int) error
}

type terminal struct {
	subject string
	shell   program
	// node is the shell of root on the node that it belongs to, or nil for one in a container.
	node *nodeShell
	// sessions are those in which the user has a shell in a container on the screen. terminals.mu
	// guards them.
	sessions map[string]bool

	mu sync.Mutex
	// output is the end of what the shell has written, and dropped how much came before.
	output  []byte
	dropped int
	// shown is how much of all output a page has got.
	shown   int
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

// of returns a terminal to the user who has opened it, if allowed agrees.
func (t *terminals) of(who caller, id string, allowed func(*terminal) error) (*terminal, error) {
	t.mu.Lock()
	item := t.open[id]
	t.mu.Unlock()
	if item == nil || item.subject != who.Subject {
		return nil, errNoTerminal
	}
	if err := allowed(item); err != nil {
		return nil, err
	}
	if item.node == nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		item.sessions[who.session] = true
	}
	return item, nil
}

// end closes the terminals in containers that were on the screen in some sessions only, which have
// ended.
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

// show notes that a page gets all output up to a position, and returns up to where one had it before.
func (t *terminal) show(position int) (before int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	before = t.shown
	t.shown = max(t.shown, position)
	return before
}

func newTerminal(subject string, shell program) *terminal {
	return &terminal{subject: subject, shell: shell, sessions: map[string]bool{}, changed: make(chan struct{})}
}

func (s *service) registerTerminal() {
	s.Changes.Handle("open_terminal", s.planTerminal)
	s.Changes.Handle("set_node_terminal", s.planSetNodeTerminal)
}

func (s *service) planTerminal(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	if c.GetOpenTerminal().GetNode() {
		return s.planNodeTerminal(ctx)
	}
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
			return s.runContainerTerminal(ctx, run, user.Subject, container.ID)
		}}},
	}, nil
}

// runContainerTerminal keeps a shell in a container open. The log of the run has what it shows.
func (s *service) runContainerTerminal(ctx context.Context, run *change.Run, subject, container string) error {
	shell, err := s.Docker.OpenTerminal(ctx, container)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, terminalLifetime)
	defer cancel()
	var written []string
	lines := &command.LineWriter{Yield: func(line string) { written = append(written, line) }}
	err = s.runTerminal(ctx, run, newTerminal(subject, shell), func(data []byte) error {
		_, _ = lines.Write(data)
		run.LogAll(written)
		written = written[:0]
		return nil
	})
	lines.Flush()
	run.LogAll(written)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		run.Warn("The time of the terminal is over.")
	}
	return err
}

// runTerminal shows a shell until it ends, or ctx does. record gets what it writes before anybody
// sees that. After an error of record, nobody does.
func (s *service) runTerminal(ctx context.Context, run *change.Run, item *terminal, record func([]byte) error) error {
	s.terminals.add(run.ID(), item)
	run.Notify()
	defer s.terminals.remove(run.ID())
	stop := context.AfterFunc(ctx, func() { _ = item.shell.Close() })
	defer stop()
	buffer := make([]byte, 16<<10)
	for {
		n, err := item.shell.Read(buffer)
		if record(buffer[:n]) != nil {
			n = 0
		}
		item.write(buffer[:n], err != nil)
		if err != nil {
			return item.shell.Close()
		}
	}
}

func (s *service) StreamTerminal(ctx context.Context, req *connect.Request[nodekeepv1.StreamTerminalRequest], stream *connect.ServerStream[nodekeepv1.StreamTerminalResponse]) error {
	who := callerFrom(ctx)
	item, err := s.terminals.of(who, req.Msg.GetRunId(), func(item *terminal) error { return s.mayUse(ctx, who, item) })
	if err != nil {
		return err
	}
	var check <-chan time.Time
	if item.node != nil {
		item.node.show()
		defer item.node.hide()
		ticker := time.NewTicker(s.TerminalCheck)
		defer ticker.Stop()
		check = ticker.C
	}
	position, before := 0, item.show(0)
	for {
		data, next, changed, ended := item.since(position)
		item.show(next)
		if shown := min(before-(next-len(data)), len(data)); shown > 0 {
			if err := stream.Send(&nodekeepv1.StreamTerminalResponse{Output: data[:shown], Shown: true}); err != nil {
				return err
			}
			data = data[shown:]
		}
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
		case <-check:
			if err := s.stillAdmin(ctx, who); err != nil {
				if errors.Is(err, errSignIn) && who.session == item.node.on.session {
					s.turnOffLater(item.node.on, "The person is not signed in as an administrator any more.")
				}
				return err
			}
			if err := s.mayUse(ctx, who, item); err != nil {
				return err
			}
			// Proxies close connections that stay silent.
			if err := stream.Send(&nodekeepv1.StreamTerminalResponse{}); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *service) WriteTerminal(ctx context.Context, req *connect.Request[nodekeepv1.WriteTerminalRequest]) (*connect.Response[nodekeepv1.WriteTerminalResponse], error) {
	who := callerFrom(ctx)
	item, err := s.terminals.of(who, req.Msg.GetRunId(), func(item *terminal) error {
		if item.node != nil && item.node.admits(who.visitor()) {
			return nil // Another look at each key would let them wait.
		}
		return s.mayUse(ctx, who, item)
	})
	if err != nil {
		return nil, err
	}
	if columns, rows := req.Msg.GetColumns(), req.Msg.GetRows(); columns > 0 && rows > 0 {
		// Nobody can read what a program draws in a window without space.
		if err := item.shell.Resize(ctx, int(min(max(columns, 20), 1000)), int(min(max(rows, 5), 1000))); err != nil {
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
