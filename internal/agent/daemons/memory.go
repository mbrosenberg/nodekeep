package daemons

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
)

// memory has what dpkg and apt say about the packages, for as long as these are the same. It takes a
// small computer many seconds to find out.
type memory struct {
	mu sync.Mutex
	// at is the stamp of what follows.
	at       string
	packages map[string]debian.Package
	answers  map[string]*answer
	// turn is locked while apt works, because several at once would leave the apps too little.
	turn sync.Mutex
}

// answer is complete as soon as done is closed.
type answer struct {
	done  chan struct{}
	names []string
	err   error
}

// gentle runs programs when nobody else needs the processors or the disk.
type gentle struct{ command.Runner }

func (g gentle) Output(ctx context.Context, c command.Command) ([]byte, error) {
	c.Args = append([]string{"nice", "ionice", "--class", "idle"}, c.Args...)
	c.Timeout = 5 * time.Minute
	return g.Runner.Output(ctx, c)
}

// Stamp is another one as soon as a package has changed. It is empty if nobody can tell.
func (d *Daemons) Stamp() string {
	var stamp strings.Builder
	// dpkg writes its status at the end, and until then what it does into updates. apt writes the
	// last file only once a package has come along with another one.
	for _, name := range []string{"/var/lib/dpkg/status", "/var/lib/dpkg/updates", "/var/lib/apt/extended_states"} {
		info, err := os.Stat(filepath.Join(d.System.Root, name))
		switch {
		case err == nil:
			stamp.WriteString(info.ModTime().String())
		case !errors.Is(err, fs.ErrNotExist) || strings.HasSuffix(name, "/status"):
			return ""
		}
		stamp.WriteString(";")
	}
	return stamp.String()
}

// renew forgets everything if the packages have changed since. The caller holds mu.
func (m *memory) renew(stamp string) {
	if m.answers == nil || stamp != m.at {
		m.at, m.packages, m.answers = stamp, nil, map[string]*answer{}
	}
}

// known returns all packages. Nobody changes the map.
func (d *Daemons) known(ctx context.Context) (map[string]debian.Package, error) {
	m, stamp := &d.memory, d.Stamp()
	m.mu.Lock()
	m.renew(stamp)
	packages := m.packages
	m.mu.Unlock()
	if packages != nil {
		return packages, nil
	}
	packages, err := d.Packages.Known(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if stamp != "" && stamp == m.at && stamp == d.Stamp() {
		m.packages = packages
	}
	return packages, nil
}

// remember returns what find has returned for a key. Whoever asks the same meanwhile gets the same
// answer, and find goes on if nobody waits for it any more.
func (d *Daemons) remember(ctx context.Context, key string, find func(context.Context, debian.Packages) ([]string, error)) ([]string, error) {
	m, stamp := &d.memory, d.Stamp()
	m.mu.Lock()
	m.renew(stamp)
	found := m.answers[key]
	if found == nil {
		found = &answer{done: make(chan struct{})}
		m.answers[key] = found
		go func() {
			m.turn.Lock()
			found.names, found.err = find(context.WithoutCancel(ctx), debian.Packages{Runner: gentle{d.Packages.Runner}})
			m.turn.Unlock()
			m.mu.Lock()
			if m.answers[key] == found && (found.err != nil || stamp == "" || stamp != d.Stamp()) {
				delete(m.answers, key)
			}
			m.mu.Unlock()
			close(found.done)
		}()
	}
	m.mu.Unlock()
	select {
	case <-found.done:
		return found.names, found.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// unneeded returns the packages of no use. apt would remove them by itself.
func (l *look) unneeded() ([]string, error) {
	return l.check(l.remember(l.ctx, "unneeded", func(ctx context.Context, p debian.Packages) ([]string, error) { return p.Unneeded(ctx) }))
}

// needing returns a package with all others that need it.
func (l *look) needing(name string) ([]string, error) {
	return l.check(l.remember(l.ctx, "needing "+name, func(ctx context.Context, p debian.Packages) ([]string, error) { return p.Needing(ctx, name) }))
}

// leftWithout is like needing, with those that nothing needs any more then. stay are packages that do
// not go in any case.
func (l *look) leftWithout(name string, stay []string) ([]string, error) {
	key := "left without " + name + ", with " + strings.Join(stay, " ")
	return l.check(l.remember(l.ctx, key, func(ctx context.Context, p debian.Packages) ([]string, error) { return p.LeftWithout(ctx, name, stay) }))
}

// check returns an error if an answer is about other packages than those that l knows.
func (l *look) check(names []string, err error) ([]string, error) {
	if err == nil && slices.ContainsFunc(names, func(name string) bool { _, ok := l.packages[name]; return !ok }) {
		err = errors.New("the packages have changed in the meantime")
	}
	return names, err
}
