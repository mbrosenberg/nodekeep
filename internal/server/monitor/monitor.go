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

// Interval is the time between observations.
const Interval = 10 * time.Second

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

	statuses  map[string]string
	hostUp    bool
	engineUp  bool
	firstPoll bool
}

// New returns a monitor.
func New(source telemetry.Source, broker *sse.Broker, launcher launcher.Config) *Monitor {
	return &Monitor{source: source, broker: broker, launcher: launcher, statuses: map[string]string{}, firstPoll: true}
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
	m.broker.Forget("host")
	m.broker.Forget("containers")
	for id := range m.statuses {
		m.broker.Forget("app/" + id)
	}
	clear(m.statuses)
}

func (m *Monitor) poll(ctx context.Context) {
	host, hostErr := m.source.Host(ctx)
	list, listErr := m.source.Containers(ctx)
	if ctx.Err() != nil {
		return
	}
	m.logChange("host", &m.hostUp, hostErr)
	m.logChange("containers", &m.engineUp, listErr)
	m.firstPoll = false

	if hostErr == nil {
		m.publish("host.status", "host", true, host)
	} else {
		m.broker.Forget("host")
	}
	if listErr == nil {
		m.publish("containers.status", "containers", true, list)
	} else {
		m.broker.Forget("containers")
		list = telemetry.ContainerList{ObservedAt: time.Now().UTC()}
	}
	statuses := m.launcher.Statuses(list)
	// In the order of the launcher, because that of a map is random.
	for _, app := range m.launcher.Applications {
		if status := statuses[app.ID]; m.statuses[app.ID] != status {
			m.statuses[app.ID] = status
			m.publish("app.status", "app/"+app.ID, false, AppStatusEvent{AppID: app.ID, Status: status, ObservedAt: list.ObservedAt})
		}
	}
}

// logChange reports when a part of the source becomes available or fails.
func (m *Monitor) logChange(name string, up *bool, err error) {
	if now := err == nil; m.firstPoll || *up != now {
		*up = now
		if err != nil {
			slog.Warn("live state is unavailable", "source", name, "error", err)
		} else {
			slog.Info("live state is available", "source", name)
		}
	}
}

func (m *Monitor) publish(name, key string, adminOnly bool, data any) {
	if err := m.broker.Publish(name, key, adminOnly, data); err != nil {
		slog.Error("cannot publish event", "event", name, "error", err)
	}
}
