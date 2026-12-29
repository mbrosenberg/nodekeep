package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

const (
	// DefaultStepUpWindow is how long a step-up stays active.
	DefaultStepUpWindow = 5 * time.Minute

	stepUpPath = "/api/v1/auth/step-up"
)

// stepUpExpiry returns when the step-up of a session expires, or nil if none is
// active.
func stepUpExpiry(session store.Session, window time.Duration) *time.Time {
	// A step-up in the future means that the clock was set back. It does not
	// count, because it would stay active for too long.
	if age := time.Since(session.StepUpAt); session.StepUpAt.IsZero() || age < 0 || age >= window {
		return nil
	}
	expiry := session.StepUpAt.Add(window).UTC()
	return &expiry
}

// requireStepUp calls next only if the user has confirmed their identity within
// StepUpWindow. Otherwise, the response tells the client how to do that.
func (a *API) requireStepUp(next handler) handler {
	return func(w http.ResponseWriter, r *http.Request, u user) error {
		if stepUpExpiry(u.Session, a.StepUpWindow) != nil {
			return next(w, r, u)
		}
		w.Header().Set("Content-Type", "application/problem+json")
		writeBody(w, http.StatusForbidden, struct {
			problemDetails
			Code          string `json:"code"`
			StepUpURL     string `json:"step_up_url"`
			StepUpMethod  string `json:"step_up_method"`
			WindowSeconds int    `json:"window_seconds"`
		}{
			problemDetails{"about:blank", http.StatusText(http.StatusForbidden), http.StatusForbidden, "Confirm your identity with your passkey to continue."},
			"step_up_required", stepUpPath, http.MethodPost, int(a.StepUpWindow.Seconds()),
		})
		return nil
	}
}

// startStepUp tells the client where the OIDC provider confirms the identity of
// the user. The request has to change state, and so cannot come from another
// site: a step-up that a user did not ask for could serve someone who has
// stolen the session.
func (a *API) startStepUp(w http.ResponseWriter, r *http.Request, u user) error {
	if a.Demo {
		return problem{http.StatusNotFound, "The demo has no identity provider."}
	}
	location, err := a.StepUp(w, r, u.Session)
	if err != nil {
		slog.Warn("cannot start a step-up", "error", err)
		return problem{http.StatusServiceUnavailable, "The identity provider cannot be reached."}
	}
	writeJSON(w, http.StatusOK, struct {
		RedirectURL string `json:"redirect_url"`
	}{location})
	return nil
}

// setDemoStepUp simulates what the OIDC provider and the callback do.
func (a *API) setDemoStepUp(w http.ResponseWriter, r *http.Request, u user) error {
	stepped, err := a.Sessions.StepUp(r.Context(), u.Session, "simulated in demo mode")
	if err != nil {
		return err
	}
	u.Session = stepped
	writeJSON(w, http.StatusOK, a.describe(u))
	return nil
}
