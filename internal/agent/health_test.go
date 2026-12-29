package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

			rec := httptest.NewRecorder()
			NewHandler(Options{Health: provider}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			if rec.Code != tt.wantCode {
				t.Errorf("status code = %d, want %d", rec.Code, tt.wantCode)
			}
			var got Health
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if got != want {
				t.Errorf("body = %+v, want %+v", got, want)
			}
		})
	}
}
