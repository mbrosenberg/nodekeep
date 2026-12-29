// Package agent implements the privileged Nodekeep host daemon.
package agent

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/version"
)

// Status is the serving state of the agent. Values match the HealthStatus enum
// in proto/nodekeep/v1/agent.proto.
type Status string

// Serving states.
const (
	StatusServing    Status = "HEALTH_STATUS_SERVING"
	StatusNotServing Status = "HEALTH_STATUS_NOT_SERVING"
)

// Health is a point-in-time health report of the agent. Callers that are not on
// the allowlist get the status alone.
type Health struct {
	Status    Status    `json:"status"`
	Version   string    `json:"version,omitempty"`
	Commit    string    `json:"commit,omitempty"`
	StartTime time.Time `json:"startTime,omitzero"`
}

// Check reports whether one of the agent's dependencies is usable.
type Check func() error

// HealthProvider produces health reports for the agent.
type HealthProvider struct {
	info      version.Info
	startTime time.Time
	checks    []Check
}

// NewHealthProvider returns a provider for an agent started at startTime. The
// agent counts as serving while every check returns nil.
func NewHealthProvider(info version.Info, startTime time.Time, checks ...Check) *HealthProvider {
	return &HealthProvider{info: info, startTime: startTime.UTC(), checks: checks}
}

// Health runs all checks and returns the current report.
func (p *HealthProvider) Health() Health {
	status := StatusServing
	for _, check := range p.checks {
		if check() != nil {
			status = StatusNotServing
			break
		}
	}
	return Health{Status: status, Version: p.info.Version, Commit: p.info.Commit, StartTime: p.startTime}
}

// NewHandler returns the HTTP routes served on the agent's Unix socket: the
// ConnectRPC AgentService and GET /healthz. Every request to the service is
// checked against the allowlist and the policy, and recorded, before any of its
// body is read.
//
// The health check is open to every process that can open the socket, and is
// not recorded: the installer and monitoring of the host use it. Such a process
// learns whether the agent is serving. Only the allowlist also gets the version
// and the start time, which would tell others what to look for.
func NewHandler(opts Options) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(newServiceHandler(opts))
	mux.HandleFunc("GET "+healthPath, func(w http.ResponseWriter, r *http.Request) {
		health := opts.Health.Health()
		if !opts.Allowlist.allows(peerFrom(r.Context())) {
			health = Health{Status: health.Status}
		}
		w.Header().Set("Content-Type", "application/json")
		if health.Status != StatusServing {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(health)
	})
	return newGate(opts, mux)
}
