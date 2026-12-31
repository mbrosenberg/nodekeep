package agent

import (
	"context"
	"slices"
	"sync"
	"time"
)

// endedTime is how long a call can take from the look at its session until it is in the list.
const endedTime = time.Minute

// calls are those that somebody makes right now. A page keeps some open for hours, such as the
// one that tells it what has changed, so a sign-out has to end them.
type calls struct {
	mu   sync.Mutex
	open map[*call]struct{}
	// ended are the sessions that were signed out lately.
	ended map[string]time.Time
}

type call struct {
	session string
	end     context.CancelCauseFunc
}

// begin adds a call of a session. The context ends with the session, and done has to follow.
func (c *calls) begin(ctx context.Context, session string) (_ context.Context, done func()) {
	ctx, end := context.WithCancelCause(ctx)
	item := &call{session, end}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ended := c.ended[session]; ended {
		end(errSignIn)
	}
	if c.open == nil {
		c.open = map[*call]struct{}{}
	}
	c.open[item] = struct{}{}
	return ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.open, item)
		end(nil)
	}
}

// end ends all calls of some sessions.
func (c *calls) end(sessions []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended == nil {
		c.ended = map[string]time.Time{}
	}
	now := time.Now()
	for session, at := range c.ended {
		if now.Sub(at) > endedTime {
			delete(c.ended, session)
		}
	}
	for _, session := range sessions {
		c.ended[session] = now
	}
	for item := range c.open {
		if slices.Contains(sessions, item.session) {
			item.end(errSignIn)
		}
	}
}
