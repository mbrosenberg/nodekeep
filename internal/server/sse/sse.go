// Package sse distributes live updates as Server-Sent Events.
package sse

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"
)

const (
	// heartbeatInterval keeps proxies from closing a quiet stream.
	heartbeatInterval = 15 * time.Second
	// writeTimeout ends streams whose client stopped reading.
	writeTimeout = 10 * time.Second
	// queueLength is how many events a slow client may fall behind.
	queueLength = 64
	// maxSubscribers bounds open streams.
	maxSubscribers = 256
	// maxPerUser keeps one user from taking all of them.
	maxPerUser = 32
)

// errUnavailable means that no more streams can be opened.
var errUnavailable = errors.New("no more event streams available")

// Event is one update. AdminOnly events never reach other users.
type Event struct {
	ID        uint64
	Name      string
	AdminOnly bool
	Data      json.RawMessage
}

type subscriber struct {
	user  string
	admin bool
	queue chan Event // closed when the stream must end
}

// Broker passes events on to subscribers. It remembers the latest event for
// each key and sends these to new subscribers.
type Broker struct {
	// Joined receives a value after a subscriber joins.
	Joined chan struct{}

	heartbeat time.Duration

	mu          sync.Mutex
	closed      bool
	lastID      uint64
	keys        []string // in order of first publication
	latest      map[string]Event
	subscribers map[*subscriber]struct{}
}

// NewBroker returns a broker without subscribers.
func NewBroker() *Broker {
	return &Broker{
		Joined:      make(chan struct{}, 1),
		heartbeat:   heartbeatInterval,
		latest:      map[string]Event{},
		subscribers: map[*subscriber]struct{}{},
	}
}

// Publish sends data to all permitted subscribers. The key identifies what the
// event describes; a later event with the same key replaces it. An event with an
// empty key is not remembered for new subscribers.
func (b *Broker) Publish(name, key string, adminOnly bool, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastID++
	event := Event{ID: b.lastID, Name: name, AdminOnly: adminOnly, Data: payload}
	if key != "" {
		if _, ok := b.latest[key]; !ok {
			b.keys = append(b.keys, key)
		}
		b.latest[key] = event
	}
	for sub := range b.subscribers {
		if event.AdminOnly && !sub.admin {
			continue
		}
		select {
		case sub.queue <- event:
		default:
			// The client is too slow. It reconnects and gets the current state.
			b.remove(sub)
		}
	}
	return nil
}

// Forget drops the latest event for key, because it is no longer true.
func (b *Broker) Forget(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.latest[key]; ok {
		delete(b.latest, key)
		b.keys = slices.DeleteFunc(b.keys, func(k string) bool { return k == key })
	}
}

// Active reports whether anyone is listening.
func (b *Broker) Active() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subscribers) > 0
}

// AdminActive reports whether an administrator is listening.
func (b *Broker) AdminActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subscribers {
		if sub.admin {
			return true
		}
	}
	return false
}

// Close ends all streams and refuses new ones.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for sub := range b.subscribers {
		b.remove(sub)
	}
}

// remove ends a stream. The caller holds the lock.
func (b *Broker) remove(sub *subscriber) {
	if _, ok := b.subscribers[sub]; ok {
		delete(b.subscribers, sub)
		close(sub.queue)
	}
}

// subscribe registers a subscriber and returns the current state.
func (b *Broker) subscribe(user string, admin bool) (*subscriber, []Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || len(b.subscribers) >= maxSubscribers {
		return nil, nil, errUnavailable
	}
	open := 0
	for sub := range b.subscribers {
		if sub.user == user {
			open++
		}
	}
	if open >= maxPerUser {
		return nil, nil, errUnavailable
	}
	sub := &subscriber{user: user, admin: admin, queue: make(chan Event, queueLength)}
	b.subscribers[sub] = struct{}{}
	var current []Event
	for _, key := range b.keys {
		if event := b.latest[key]; admin || !event.AdminOnly {
			current = append(current, event)
		}
	}
	select {
	case b.Joined <- struct{}{}:
	default:
	}
	return sub, current, nil
}

// Stream describes the user of a stream.
type Stream struct {
	// User identifies whose streams are counted together.
	User  string
	Admin bool
	// Roles is sent with the first event.
	Roles []string
	// Valid reports whether the user may still receive events with these roles.
	// It is called again before each event and heartbeat.
	Valid func() bool
}

// Serve streams events until the client disconnects, the broker closes, or the
// stream is no longer valid. It returns an error only if nothing was sent.
func (b *Broker) Serve(w http.ResponseWriter, r *http.Request, stream Stream) error {
	sub, current, err := b.subscribe(stream.User, stream.Admin)
	if err != nil {
		return err
	}
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.remove(sub)
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	// Ask nginx-compatible proxies not to buffer the stream.
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	send := func(text string) bool {
		// Not every ResponseWriter supports deadlines; the ones in tests do not.
		_ = controller.SetWriteDeadline(time.Now().Add(writeTimeout))
		if _, err := w.Write([]byte(text)); err != nil {
			return false
		}
		return controller.Flush() == nil
	}

	roles, err := json.Marshal(map[string][]string{"roles": stream.Roles})
	if err != nil {
		return err
	}
	if !send(fmt.Sprintf("retry: 3000\nid: 0\nevent: connected\ndata: %s\n\n", roles)) {
		return nil
	}
	for _, event := range current {
		if !send(format(event)) {
			return nil
		}
	}

	heartbeat := time.NewTicker(b.heartbeat)
	defer heartbeat.Stop()
	for {
		text := ": heartbeat\n\n"
		select {
		case <-r.Context().Done():
			return nil
		case event, ok := <-sub.queue:
			if !ok {
				return nil
			}
			text = format(event)
		case <-heartbeat.C:
		}
		if !stream.Valid() || !send(text) {
			return nil
		}
	}
}

// format encodes an event. JSON output contains no line breaks, which would end
// the data field.
func format(event Event) string {
	return fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", event.ID, event.Name, event.Data)
}
