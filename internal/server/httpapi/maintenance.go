package httpapi

import (
	"context"
	"net/http"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// read returns a handler that responds with what get returns.
func read[T any](get func(context.Context) (T, error)) handler {
	return func(w http.ResponseWriter, r *http.Request, _ user) error {
		value, err := get(r.Context())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, value)
		return nil
	}
}

// startRun returns a handler that begins a run without parameters.
func startRun(begin func(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error)) handler {
	return func(w http.ResponseWriter, r *http.Request, u user) error {
		run, _, err := begin(r.Context(), u.Actor())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusAccepted, run)
		return nil
	}
}
