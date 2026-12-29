package sse

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// connect opens a stream and returns a function that reads the next event or
// comment.
func connect(t *testing.T, ctx context.Context, broker *Broker, stream Stream) func() (string, bool) {
	t.Helper()
	if stream.Valid == nil {
		stream.Valid = func() bool { return true }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := broker.Serve(w, r, stream); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode == http.StatusOK && resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("Content-Type = %q", resp.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(resp.Body)
	return func() (string, bool) {
		var block strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return block.String(), false
			}
			if line == "\n" {
				return block.String(), true
			}
			block.WriteString(line)
		}
	}
}

func publish(t *testing.T, broker *Broker, name, key string, adminOnly bool, data any) {
	t.Helper()
	if err := broker.Publish(name, key, adminOnly, data); err != nil {
		t.Fatal(err)
	}
}

func waitUntil(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !condition(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func TestStreamsAreScopedToRoles(t *testing.T) {
	broker := NewBroker()
	publish(t, broker, "host.status", "host", true, "before")
	publish(t, broker, "app.status", "app/budget", false, "outdated")
	publish(t, broker, "app.status", "app/budget", false, "before")

	admin := connect(t, t.Context(), broker, Stream{Admin: true, Roles: []string{"admin"}})
	member := connect(t, t.Context(), broker, Stream{Roles: []string{"member"}})
	expect := func(who string, next func() (string, bool), want ...string) {
		t.Helper()
		got, ok := next()
		for _, part := range want {
			if !ok || !strings.Contains(got, part) {
				t.Errorf("%s received %q, want %q", who, got, want)
			}
		}
	}
	expect("admin", admin, "event: connected\n", `data: {"roles":["admin"]}`)
	expect("member", member, "event: connected\n", `data: {"roles":["member"]}`)
	expect("admin", admin, "event: host.status\n", `data: "before"`)
	expect("admin", admin, "id: 3\n", "event: app.status\n", `data: "before"`)
	expect("member", member, "id: 3\n", "event: app.status\n", `data: "before"`)

	publish(t, broker, "host.status", "host", true, "after")
	publish(t, broker, "app.status", "app/budget", false, "after")
	expect("admin", admin, "event: host.status\n", `data: "after"`)
	expect("admin", admin, "event: app.status\n", `data: "after"`)
	// The next event a member sees is not the one for administrators.
	expect("member", member, "event: app.status\n", `data: "after"`)
}

func TestHeartbeatAndRevocation(t *testing.T) {
	broker := NewBroker()
	broker.heartbeat = 5 * time.Millisecond
	var revoked atomic.Bool
	next := connect(t, t.Context(), broker, Stream{Admin: true, Valid: func() bool { return !revoked.Load() }})
	next()
	if got, ok := next(); !ok || !strings.HasPrefix(got, ":") {
		t.Errorf("received %q, want a heartbeat", got)
	}
	revoked.Store(true)
	publish(t, broker, "host.status", "host", true, "secret")
	for {
		got, ok := next()
		if strings.Contains(got, "secret") {
			t.Error("a revoked stream received an event")
		}
		if !ok {
			break
		}
	}
	waitUntil(t, "the revoked stream is removed", func() bool { return !broker.Active() })
}

func TestDisconnect(t *testing.T) {
	broker := NewBroker()
	ctx, cancel := context.WithCancel(t.Context())
	next := connect(t, ctx, broker, Stream{})
	next()
	if !broker.Active() {
		t.Error("Active() = false with an open stream")
	}
	cancel()
	waitUntil(t, "the stream is removed", func() bool { return !broker.Active() })
}

func TestCloseEndsStreams(t *testing.T) {
	broker := NewBroker()
	next := connect(t, t.Context(), broker, Stream{})
	next()
	broker.Close()
	if _, ok := next(); ok {
		t.Error("stream is still open after Close()")
	}
	if _, _, err := broker.subscribe("", true); err == nil {
		t.Error("a closed broker accepted a subscriber")
	}
}

func TestSlowSubscribersAreDropped(t *testing.T) {
	broker := NewBroker()
	sub, _, err := broker.subscribe("", false)
	if err != nil {
		t.Fatal(err)
	}
	for range queueLength + 1 {
		publish(t, broker, "app.status", "app", false, "x")
	}
	if broker.Active() {
		t.Error("the slow subscriber is still registered")
	}
	received := 0
	for range sub.queue {
		received++
	}
	if received != queueLength {
		t.Errorf("received %d events before the end, want %d", received, queueLength)
	}
}

func TestForget(t *testing.T) {
	broker := NewBroker()
	publish(t, broker, "host.status", "host", true, "x")
	broker.Forget("host")
	if _, current, _ := broker.subscribe("", true); len(current) != 0 {
		t.Errorf("current state = %v, want none", current)
	}
}

func TestEventsWithoutKeyAreNotKept(t *testing.T) {
	broker := NewBroker()
	sub, _, err := broker.subscribe("", true)
	if err != nil {
		t.Fatal(err)
	}
	publish(t, broker, "run.updated", "", true, "x")
	if len(sub.queue) != 1 {
		t.Errorf("the subscriber received %d events, want 1", len(sub.queue))
	}
	if _, current, _ := broker.subscribe("", true); len(current) != 0 {
		t.Errorf("current state = %v, want none", current)
	}
}

func TestAdminActive(t *testing.T) {
	broker := NewBroker()
	if _, _, err := broker.subscribe("sam", false); err != nil {
		t.Fatal(err)
	}
	if !broker.Active() || broker.AdminActive() {
		t.Errorf("with a member: Active() = %t, AdminActive() = %t", broker.Active(), broker.AdminActive())
	}
	if _, _, err := broker.subscribe("alex", true); err != nil {
		t.Fatal(err)
	}
	if !broker.AdminActive() {
		t.Error("AdminActive() = false with an administrator")
	}
}

func TestOneUserCannotTakeAllStreams(t *testing.T) {
	broker := NewBroker()
	for range maxPerUser {
		if _, _, err := broker.subscribe("sam", false); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := broker.subscribe("sam", false); err == nil {
		t.Errorf("one user opened more than %d streams", maxPerUser)
	}
	if _, _, err := broker.subscribe("alex", true); err != nil {
		t.Errorf("another user was refused: %v", err)
	}
}
