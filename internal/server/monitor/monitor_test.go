package monitor

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

type failingSource struct{ telemetry.Source }

func (failingSource) Host(context.Context) (telemetry.Host, error) {
	return telemetry.Host{}, telemetry.ErrUnavailable
}

func (failingSource) Containers(context.Context) (telemetry.ContainerList, error) {
	return telemetry.ContainerList{}, telemetry.ErrUnavailable
}

// firstEvents runs a monitor and returns the first count events that a new
// subscriber receives.
func firstEvents(t *testing.T, source telemetry.Source, admin bool, count int) []string {
	t.Helper()
	broker := sse.NewBroker()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go New(source, broker, demo.Launcher()).Run(ctx)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = broker.Serve(w, r, sse.Stream{Admin: admin, Valid: func() bool { return true }})
	}))
	defer srv.Close()
	defer broker.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var events []string
	for lines := bufio.NewScanner(resp.Body); len(events) < count && lines.Scan(); {
		if name, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			events = append(events, name)
		} else if strings.HasPrefix(lines.Text(), "data: ") && len(events) > 0 {
			events[len(events)-1] += " " + lines.Text()
		}
	}
	return events
}

func TestMonitorPublishesForNewSubscribers(t *testing.T) {
	// One more than the events before the last one, so that its data is read too.
	admin := strings.Join(firstEvents(t, demo.NewSource(), true, 8), "\n")
	for _, want := range []string{"connected", "host.status", "containers.status", `"group":"application"`, `"appId":"budget"`} {
		if !strings.Contains(admin, want) {
			t.Errorf("events for administrators lack %s", want)
		}
	}
	member := strings.Join(firstEvents(t, demo.NewSource(), false, 6), "\n")
	if strings.Contains(member, "host.status") || strings.Contains(member, "containers.status") {
		t.Errorf("a member received telemetry: %s", member)
	}
}

func TestMonitorReportsOutage(t *testing.T) {
	for _, event := range firstEvents(t, failingSource{}, true, 6)[1:5] {
		if !strings.HasPrefix(event, "app.status") || !strings.Contains(event, `"status":"unknown"`) {
			t.Errorf("event without an agent = %q, want app.status unknown", event)
		}
	}
}

// TestMonitorForgetsWhileIdle checks that a new subscriber is not told an
// outdated state as if it were current.
func TestMonitorForgetsWhileIdle(t *testing.T) {
	broker := sse.NewBroker()
	m := New(demo.NewSource(), broker, demo.Launcher())
	m.poll(t.Context())
	m.observe(t.Context()) // nobody is listening
	m.source = failingSource{}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	stream := func() string {
		rec := httptest.NewRecorder()
		_ = broker.Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), sse.Stream{Admin: true, Valid: func() bool { return true }})
		return rec.Body.String()
	}
	if got := stream(); strings.Count(got, "event: ") != 1 {
		t.Errorf("a new subscriber received outdated events:\n%s", got)
	}
	// Every status is published again, whether it changed or not.
	m.poll(t.Context())
	if got := stream(); strings.Count(got, `"status":"unknown"`) != len(demo.Launcher().Applications) {
		t.Errorf("events after the next observation:\n%s", got)
	}
}
