package stack

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// Parts of the calls of programs.
const (
	composeUp   = " up "
	composeDown = " down "
	resticSave  = " backup "
	resticBack  = " restore "
)

// errKilled is what a watcher returns to end the agent at once, as a power failure does.
var errKilled = errors.New("the agent is killed")

// life is the time from a start of the agent to its end. All that the agent asks for goes
// through it: programs, Docker, and OpenBao. After a kill, nothing answers any more, so that
// what was in progress never goes on.
type life struct {
	// stop ends what belongs to the agent alone, in reverse order.
	stop []func()
	// killed is closed after a kill.
	killed chan struct{}
	// programs are those that run.
	programs sync.WaitGroup
	// loops are what the agent does again and again until end.
	loops sync.WaitGroup
	end   context.CancelFunc

	// watching lets watch learn about one call after the other.
	watching sync.Mutex
	mu       sync.Mutex
	// watch learns about each call before it happens. It can let it fail, or kill the agent.
	watch func(event string) error
	// pace is how long each change of a container takes, and each program that changes some.
	pace atomic.Int64
}

func newLife() *life { return &life{killed: make(chan struct{})} }

// onEvent sets who learns about the calls of the agent. Events begin with "run", "docker",
// "openbao", or "read".
func (l *life) onEvent(watch func(event string) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.watch = watch
}

// meet tells about a call. It does not return if the agent is dead.
func (l *life) meet(event string) error {
	if pace := time.Duration(l.pace.Load()); pace > 0 && slow(event) {
		select {
		case <-time.After(pace):
		case <-l.killed:
		}
	}
	l.mu.Lock()
	watch := l.watch
	l.mu.Unlock()
	var err error
	if watch != nil {
		l.watching.Lock()
		if !l.dead() {
			err = watch(event)
		}
		if errors.Is(err, errKilled) {
			l.kill()
		}
		l.watching.Unlock()
	}
	if l.dead() {
		select {}
	}
	return err
}

// slow reports whether a call is one that takes a while on a real node.
func slow(event string) bool {
	if strings.HasPrefix(event, "docker POST ") {
		return true
	}
	return strings.HasPrefix(event, "run ") && slices.ContainsFunc([]string{composeUp, composeDown, " pull ", resticSave, resticBack}, func(part string) bool { return strings.Contains(event+" ", part) })
}

func (l *life) dead() bool {
	select {
	case <-l.killed:
		return true
	default:
		return false
	}
}

// finish ends the loops and waits for them. Otherwise, a query of them could still write files of
// the database after its end. After a kill, they never return, so that nobody waits for them.
func (l *life) finish() {
	l.end()
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.loops.Wait()
	}()
	select {
	case <-done:
	case <-l.killed:
	}
}

func (l *life) kill() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dead() {
		return
	}
	close(l.killed)
	for i := len(l.stop) - 1; i >= 0; i-- {
		l.stop[i]()
	}
}

// handler is a service that only this agent asks.
func (l *life) handler(name string, service http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := l.meet(name + " " + r.Method + " " + r.URL.Path); err != nil {
			http.Error(w, `{"message":"`+err.Error()+`","errors":["`+err.Error()+`"]}`, http.StatusServiceUnavailable)
			return
		}
		service.ServeHTTP(w, r)
	})
}

// read reads a file whose folder goes to another disk. Its events begin with "read".
func (l *life) read(file *os.File, data []byte, at int64) (int, error) {
	if err := l.meet("read " + file.Name()); err != nil {
		return 0, err
	}
	return file.ReadAt(data, at)
}

// runner is the host for this agent.
type runner struct {
	*fake.Host
	life *life
}

// begin counts a program that is about to run. It does not return if the agent is dead.
func (l *life) begin() {
	l.mu.Lock()
	if l.dead() {
		l.mu.Unlock()
		select {}
	}
	l.programs.Add(1)
	l.mu.Unlock()
}

// wait returns when nothing of a dead agent goes on. Its programs would end together with it,
// which these stand-ins cannot do.
func (l *life) wait() {
	<-l.killed
	l.mu.Lock() // The kill has it until all is stopped.
	defer l.mu.Unlock()
	l.programs.Wait()
}

func (r runner) run(c command.Command, do func() error) error {
	if err := r.life.meet("run " + strings.Join(c.Args, " ")); err != nil {
		return err
	}
	r.life.begin()
	defer r.life.programs.Done()
	return do()
}

func (r runner) Output(ctx context.Context, c command.Command) ([]byte, error) {
	var output []byte
	err := r.run(c, func() (err error) {
		output, err = r.Host.Output(ctx, c)
		return err
	})
	return output, err
}

func (r runner) Pipe(ctx context.Context, c command.Command, to io.Writer) error {
	return r.run(c, func() error { return r.Host.Pipe(ctx, c, to) })
}

func (r runner) Stream(ctx context.Context, c command.Command, yield func(string)) error {
	return r.run(c, func() error { return r.Host.Stream(ctx, c, yield) })
}

// every does something again and again until the agent ends.
func every(ctx context.Context, do func(context.Context) error) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		_ = do(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
