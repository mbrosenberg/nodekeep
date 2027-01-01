// Package events tells views which data has changed.
package events

import (
	"slices"
	"sync"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// Bus passes topics to all who listen. The zero value is ready for use.
type Bus struct {
	mu        sync.Mutex
	listeners map[*Listener]struct{}
}

// Listener collects the topics that have changed since it was last asked. A slow
// one misses none, and takes no more memory than there are topics.
type Listener struct {
	// Changed has a value after each Publish, until somebody takes the topics.
	Changed <-chan struct{}

	bus     *Bus
	changed chan struct{}
	topics  []nodekeepv1.Topic
}

// Listen returns a new listener. The caller must close it.
func (b *Bus) Listen() *Listener {
	changed := make(chan struct{}, 1)
	listener := &Listener{Changed: changed, changed: changed, bus: b}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.listeners == nil {
		b.listeners = map[*Listener]struct{}{}
	}
	b.listeners[listener] = struct{}{}
	return listener
}

// Publish tells all listeners that the data of the topics has changed. Without topics, it only wakes
// them, because something else is different that they look at. It does not wait for anybody.
func (b *Bus) Publish(topics ...nodekeepv1.Topic) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for listener := range b.listeners {
		for _, topic := range topics {
			if !slices.Contains(listener.topics, topic) {
				listener.topics = append(listener.topics, topic)
			}
		}
		select {
		case listener.changed <- struct{}{}:
		default:
		}
	}
}

// Take returns the topics that have changed, and forgets them. What changes from now on wakes the
// listener again.
func (l *Listener) Take() []nodekeepv1.Topic {
	l.bus.mu.Lock()
	defer l.bus.mu.Unlock()
	select {
	case <-l.changed:
	default:
	}
	topics := l.topics
	l.topics = nil
	return topics
}

// Close ends the listener.
func (l *Listener) Close() {
	l.bus.mu.Lock()
	defer l.bus.mu.Unlock()
	delete(l.bus.listeners, l)
}
