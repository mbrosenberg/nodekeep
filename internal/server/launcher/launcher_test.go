package launcher

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name, content string
		valid         bool
	}{
		{"valid", `{"baseDomain":"home.example.dev","applications":[{"id":"photos-app","name":"Photos","url":"https://photos.home.example.dev/"}]}`, true},
		{"empty", `{}`, true},
		{"script URL", `{"applications":[{"id":"a","name":"A","url":"javascript:alert(1)"}]}`, false},
		{"relative URL", `{"applications":[{"id":"a","name":"A","url":"//example.net/"}]}`, false},
		{"bad ID", `{"applications":[{"id":"A b","name":"A","url":"https://example.net/"}]}`, false},
		{"duplicate ID", `{"applications":[{"id":"a","name":"A","url":"https://example.net/"},{"id":"a","name":"B","url":"https://example.net/"}]}`, false},
		{"missing name", `{"applications":[{"id":"a","url":"https://example.net/"}]}`, false},
		{"unknown field", `{"apps":[]}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "launcher.json")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); (err == nil) != tt.valid {
				t.Errorf("Load() = %v, want valid %t", err, tt.valid)
			}
		})
	}
}

func TestGroups(t *testing.T) {
	cfg := Config{Applications: []Application{{ID: "budget", Name: "Budget"}}}
	for _, group := range cfg.Groups(false, nil) {
		if group.ID != "applications" {
			t.Errorf("a member sees the group %q", group.ID)
		}
	}
	groups := cfg.Groups(true, map[string]string{"budget": StatusRunning})
	if len(groups) != 2 || groups[0].Tiles[0].Status != StatusRunning || len(groups[1].Tiles) != 5 {
		t.Errorf("admin groups = %+v", groups)
	}
	if groups := (Config{}).Groups(false, nil); len(groups) != 0 {
		t.Errorf("empty groups are not left out: %+v", groups)
	}
}

func TestStatuses(t *testing.T) {
	cfg := Config{}
	for _, id := range []string{"running", "degraded", "stopped", "unhealthy", "absent"} {
		cfg.Applications = append(cfg.Applications, Application{ID: id})
	}
	got := cfg.Statuses(telemetry.ContainerList{Containers: []telemetry.Container{
		{Stack: "running", State: "running", Health: "healthy"}, {Stack: "running", State: "running", Health: "none"},
		{Stack: "degraded", State: "running"}, {Stack: "degraded", State: "exited"},
		{Stack: "stopped", State: "restarting"},
		{Stack: "unhealthy", State: "running", Health: "unhealthy"},
		{Stack: "", State: "running"},
	}})
	want := map[string]string{"running": StatusRunning, "degraded": StatusDegraded, "stopped": StatusStopped, "unhealthy": StatusStopped, "absent": StatusUnknown}
	if !maps.Equal(got, want) {
		t.Errorf("Statuses() = %v, want %v", got, want)
	}
}
