// Package monitor watches live state and publishes it to open event streams.
package monitor

import (
	"context"
	"log/slog"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	// Interval is the time between observations.
	Interval = 10 * time.Second
	// gitInterval is the time between observations of the configuration
	// repository, which cost the agent more than the others. The half makes it
	// every third tick, even if one is a little early.
	gitInterval = 2*Interval + Interval/2
)

// AppStatusEvent is the payload of an app.status event.
type AppStatusEvent struct {
	AppID      string    `json:"appId"`
	Status     string    `json:"status"`
	ObservedAt time.Time `json:"observedAt"`
}

// Monitor publishes the state of source to broker.
type Monitor struct {
	source   telemetry.Source
	broker   *sse.Broker
	launcher launcher.Config
	refresh  chan struct{}

	statuses map[string]string
	// up tells which parts of the source answered the last time they were asked.
	up    map[string]bool
	gitAt time.Time // zero if its state is not known
}

// New returns a monitor.
func New(source telemetry.Source, broker *sse.Broker, launcher launcher.Config) *Monitor {
	return &Monitor{
		source: source, broker: broker, launcher: launcher, refresh: make(chan struct{}, 1),
		statuses: map[string]string{}, up: map[string]bool{},
	}
}

// Refresh requests an observation of everything, because the host has probably
// changed. It does not wait for it.
func (m *Monitor) Refresh() {
	select {
	case m.refresh <- struct{}{}:
	default:
	}
}

// Run observes the source until ctx is canceled. It pauses while nobody is
// listening, so an idle server leaves the agent alone. What it knew is forgotten
// then, because the next subscriber would take it for the current state.
func (m *Monitor) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.broker.Joined:
		case <-m.refresh:
			m.gitAt = time.Time{}
		}
		m.observe(ctx)
	}
}

func (m *Monitor) observe(ctx context.Context) {
	if m.broker.Active() {
		m.poll(ctx)
	} else {
		m.forget()
	}
}

func (m *Monitor) forget() {
	m.forgetAdmin()
	for id := range m.statuses {
		m.broker.Forget("app/" + id)
	}
	clear(m.statuses)
}

// forgetAdmin drops what only administrators receive.
func (m *Monitor) forgetAdmin() {
	m.broker.Forget("host")
	m.broker.Forget("containers")
	m.broker.Forget("git")
	m.gitAt = time.Time{}
}

// poll asks the source for what the current subscribers may see. The launcher of
// a member needs the containers only, to derive the statuses of applications.
func (m *Monitor) poll(ctx context.Context) {
	admin := m.broker.AdminActive()
	if admin {
		m.pollHost(ctx)
	} else {
		m.forgetAdmin()
	}
	list, err := m.source.Containers(ctx)
	if ctx.Err() != nil {
		return
	}
	m.logChange("containers", err)
	if err != nil {
		m.broker.Forget("containers")
		list = telemetry.ContainerList{ObservedAt: time.Now().UTC()}
	} else if admin {
		m.publish("containers.status", "containers", true, list)
	}
	statuses := m.launcher.Statuses(list)
	// In the order of the launcher, because that of a map is random.
	for _, app := range m.launcher.Applications {
		if status := statuses[app.ID]; m.statuses[app.ID] != status {
			m.statuses[app.ID] = status
			m.publish("app.status", "app/"+app.ID, false, AppStatusEvent{AppID: app.ID, Status: status, ObservedAt: list.ObservedAt})
		}
	}
	if admin && time.Since(m.gitAt) >= gitInterval {
		m.pollGit(ctx)
	}
}

func (m *Monitor) pollHost(ctx context.Context) {
	host, err := m.source.Host(ctx)
	if ctx.Err() != nil {
		return
	}
	m.logChange("host", err)
	if err != nil {
		m.broker.Forget("host")
		return
	}
	m.publish("host.status", "host", true, host)
}

func (m *Monitor) pollGit(ctx context.Context) {
	status, err := m.source.Git(ctx)
	if ctx.Err() != nil {
		return
	}
	m.logChange("git", err)
	if err != nil {
		m.broker.Forget("git")
		m.gitAt = time.Time{}
		return
	}
	m.gitAt = time.Now()
	m.publish("git.status", "git", true, status)
}

// logChange reports when a part of the source becomes available or fails.
func (m *Monitor) logChange(name string, err error) {
	if up, known := m.up[name]; known && up == (err == nil) {
		return
	}
	m.up[name] = err == nil
	if err != nil {
		slog.Warn("live state is unavailable", "source", name, "error", err)
	} else {
		slog.Info("live state is available", "source", name)
	}
}

func (m *Monitor) publish(name, key string, adminOnly bool, data any) {
	if err := m.broker.Publish(name, key, adminOnly, data); err != nil {
		slog.Error("cannot publish event", "event", name, "error", err)
	}
}
