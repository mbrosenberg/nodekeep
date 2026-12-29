package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

func TestHealth(t *testing.T) {
	pass := func() error { return nil }
	fail := func() error { return errors.New("engine unreachable") }
	tests := []struct {
		name       string
		checks     []Check
		wantStatus Status
		wantCode   int
	}{
		{"no checks", nil, StatusServing, http.StatusOK},
		{"all checks pass", []Check{pass, pass}, StatusServing, http.StatusOK},
		{"one check fails", []Check{pass, fail}, StatusNotServing, http.StatusServiceUnavailable},
	}
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := NewHealthProvider(version.Info{Version: "1.2.3", Commit: "abc1234"}, start, tt.checks...)
			want := Health{Status: tt.wantStatus, Version: "1.2.3", Commit: "abc1234", StartTime: start}
			if got := provider.Health(); got != want {
				t.Errorf("Health() = %+v, want %+v", got, want)
			}

			// Callers on the allowlist get all of it, others the status alone.
			handler := NewHandler(Options{Health: provider, Allowlist: Allowlist{UIDs: []uint32{65532}}})
			for uid, want := range map[uint32]Health{65532: want, 1001: {Status: tt.wantStatus}} {
				ctx := context.WithValue(t.Context(), peerKey{}, &audit.Peer{UID: uid, GID: uid})
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil).WithContext(ctx))
				if rec.Code != tt.wantCode {
					t.Errorf("status code for user %d = %d, want %d", uid, rec.Code, tt.wantCode)
				}
				var got Health
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("decode body: %v", err)
				}
				if got != want {
					t.Errorf("body for user %d = %+v, want %+v", uid, got, want)
				}
				if uid != 65532 && (strings.Contains(rec.Body.String(), "version") || strings.Contains(rec.Body.String(), "startTime")) {
					t.Errorf("body for user %d = %s, want the status alone", uid, rec.Body)
				}
			}
		})
	}
}
