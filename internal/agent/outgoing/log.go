// Package outgoing remembers what apps connect to, for a month. nftables counts, so that no
// packet has to pass through the agent.
package outgoing

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
)

const (
	// Lifetime is how long an entry stays after its last connection.
	Lifetime = 30 * 24 * time.Hour
	// maxEntries bounds what there is about an app, and maxNames the names of an address.
	maxEntries = 200
	maxNames   = 16
	// saveInterval is how often the entries are written. More often would wear out an SD card.
	saveInterval = time.Hour
)

// Entry is where an app has connected to.
type Entry struct {
	// Names are all that the address is known to have. It is empty if nobody knows any.
	Names []string `json:"names,omitempty"`
	// Address is the latest one.
	Address  string `json:"address"`
	Port     uint16 `json:"port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	// Refused tells that the limit of the app did not allow it.
	Refused bool      `json:"refused,omitempty"`
	Times   uint64    `json:"times"`
	Last    time.Time `json:"last"`
}

// continues reports whether an entry is about the same thing as an earlier one. A name can
// have many addresses, and an address can get other names later.
func (e Entry) continues(earlier Entry) bool {
	if e.Port != earlier.Port || e.Protocol != earlier.Protocol || e.Refused != earlier.Refused {
		return false
	}
	known := func(name string) bool { return slices.Contains(earlier.Names, name) }
	return e.Address == earlier.Address || len(e.Names) > 0 && !slices.ContainsFunc(e.Names, func(name string) bool { return !known(name) })
}

// Union returns the names of both, sorted. The app may still use one that its address has
// lost.
func Union(names, earlier []string) []string {
	all := slices.Clone(names)
	for _, name := range earlier {
		if len(all) < maxNames && !slices.Contains(all, name) {
			all = append(all, name)
		}
	}
	slices.Sort(all)
	return all
}

// Log has the entries of all apps. It is safe for concurrent use.
type Log struct {
	// File keeps them.
	File string

	mu sync.Mutex
	content
	loaded bool
	// before is what nftables had counted at the last time.
	before map[firewall.Connection]uint64
	// saved is when the file was written, and changed tells that it lacks something.
	saved   time.Time
	changed bool
}

// content is what is in the file.
type content struct {
	// Until is when the last connection was counted.
	Until time.Time          `json:"until"`
	Apps  map[string][]Entry `json:"apps"`
}

// load reads the file once. A broken one is no reason to do without new entries.
func (l *Log) load() error {
	if l.loaded {
		return nil
	}
	l.loaded, l.saved, l.Apps = true, time.Now(), map[string][]Entry{}
	data, err := os.ReadFile(l.File)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var saved content
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	if saved.Apps != nil {
		l.content = saved
	}
	return nil
}

// Add counts what nftables has noticed since the last time. describe returns the app that a
// connection belongs to, or an empty text, and the names of its address.
func (l *Log) Add(noticed map[firewall.Connection]firewall.Noticed, describe func(firewall.Connection) (app string, names []string)) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.load()
	now := time.Now()
	counted := make(map[firewall.Connection]uint64, len(noticed))
	for connection, seen := range noticed {
		counted[connection] = seen.Times
		before, known := l.before[connection]
		if known && seen.Times >= before { // Otherwise, nftables has begun again after a while.
			seen.Times -= before
		} else if l.before == nil && !l.Until.IsZero() {
			seen.Times = 0 // After a start of the agent, nobody knows how many the file has already.
		}
		// One that is open for long has begun before, but it is still in use.
		if seen.Times == 0 && !seen.Last.After(l.Until) {
			continue
		}
		if app, names := describe(connection); app != "" {
			l.add(app, Entry{names, connection.Address.String(), connection.Port, connection.Protocol, connection.Refused, seen.Times, seen.Last})
		}
	}
	l.before, l.Until = counted, now
	for app, entries := range l.Apps {
		entries = slices.DeleteFunc(entries, func(e Entry) bool { return now.Sub(e.Last) > Lifetime })
		slices.SortFunc(entries, func(a, b Entry) int { return b.Last.Compare(a.Last) })
		l.Apps[app] = entries[:min(len(entries), maxEntries)]
	}
	if l.changed && now.Sub(l.saved) >= saveInterval {
		err = errors.Join(err, l.save())
	}
	return err
}

func (l *Log) add(app string, entry Entry) {
	l.changed = true
	entries := l.Apps[app]
	i := slices.IndexFunc(entries, entry.continues)
	if i < 0 {
		entry.Times = max(entry.Times, 1)
		l.Apps[app] = append(entries, entry)
		return
	}
	known := &entries[i]
	known.Times += entry.Times
	known.Names = Union(entry.Names, known.Names)
	if entry.Last.After(known.Last) {
		known.Last, known.Address = entry.Last, entry.Address
	}
}

// Of returns the entries of an app, with the latest first.
func (l *Log) Of(app string) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.load()
	return slices.Clone(l.Apps[app]), err
}

// Forget removes the entries of an app.
func (l *Log) Forget(app string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.load(); err != nil {
		return err
	}
	if _, ok := l.Apps[app]; !ok {
		return nil
	}
	delete(l.Apps, app)
	return l.save()
}

// Close writes what the file does not have yet.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.changed {
		return nil
	}
	return l.save()
}

func (l *Log) save() error {
	data, err := json.Marshal(l.content)
	if err != nil {
		return err
	}
	l.saved = time.Now()
	if err := atomicfile.Write(l.File, string(data), 0o600); err != nil {
		return err
	}
	l.changed = false
	return nil
}
