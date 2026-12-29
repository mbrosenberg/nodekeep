package httpapi

import (
	"net/http"
	"sync/atomic"

	"github.com/mbrosenberg/nodekeep/internal/version"
)

// Health states reported by GET /healthz.
const (
	StatusOK          = "ok"
	StatusUnavailable = "unavailable"
)

// HealthResponse is the body of GET /healthz. It mirrors the HealthStatus
// schema in api/openapi.yaml.
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// Health serves GET /healthz. It reports ready until SetReady(false) is called
// at the start of a shutdown. A reverse proxy sees that only if the server keeps
// running for a while; see the --drain-delay flag of nodekeep-server.
type Health struct {
	info     version.Info
	notReady atomic.Bool
}

// NewHealth returns a Health handler that reports the given build metadata.
func NewHealth(info version.Info) *Health {
	return &Health{info: info}
}

// SetReady changes the readiness reported to clients.
func (h *Health) SetReady(ready bool) {
	h.notReady.Store(!ready)
}

// ServeHTTP implements http.Handler.
func (h *Health) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	status, code := StatusOK, http.StatusOK
	if h.notReady.Load() {
		status, code = StatusUnavailable, http.StatusServiceUnavailable
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, HealthResponse{Status: status, Version: h.info.Version, Commit: h.info.Commit})
}
