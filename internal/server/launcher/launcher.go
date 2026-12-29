// Package launcher describes the applications and administration areas on the
// start page.
package launcher

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// Application statuses, as defined by the AppStatus schema.
const (
	StatusRunning  = "running"
	StatusDegraded = "degraded"
	StatusStopped  = "stopped"
	StatusUnknown  = "unknown"
)

// Application is a link on the start page. Its ID is also the name of the
// Compose project whose containers determine its status.
type Application struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Icon        string `json:"icon"`
}

// Config lists the applications of an installation.
type Config struct {
	// BaseDomain is shown in the greeting.
	BaseDomain   string        `json:"baseDomain"`
	Applications []Application `json:"applications"`
	// AdminLinks are the addresses of the web interfaces of platform services, by
	// the ID of the service, such as "openbao". Only administrators see them.
	AdminLinks map[string]string `json:"adminLinks"`
}

var validID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Load reads and validates a JSON configuration file.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read launcher configuration: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse launcher configuration %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("launcher configuration %s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) validate() error {
	seen := map[string]bool{}
	for i, app := range c.Applications {
		if !validID.MatchString(app.ID) {
			return fmt.Errorf("application %d: id %q must consist of lowercase letters, digits, and single hyphens", i+1, app.ID)
		}
		if seen[app.ID] {
			return fmt.Errorf("application %q is listed twice", app.ID)
		}
		seen[app.ID] = true
		if app.Name == "" {
			return fmt.Errorf("application %q: name is missing", app.ID)
		}
		if err := validateURL(app.URL); err != nil {
			return fmt.Errorf("application %q: %w", app.ID, err)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(c.AdminLinks)) {
		if !validID.MatchString(id) {
			return fmt.Errorf("adminLinks: id %q must consist of lowercase letters, digits, and single hyphens", id)
		}
		if err := validateURL(c.AdminLinks[id]); err != nil {
			return fmt.Errorf("adminLinks: %q: %w", id, err)
		}
	}
	return nil
}

// validateURL rejects links that could run a script, such as javascript: URLs.
func validateURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return err
	}
	if (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return errors.New("url must be an absolute http or https URL")
	}
	return nil
}

// Tile is one entry of the start page.
type Tile struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	URL              string `json:"url"`
	Icon             string `json:"icon,omitempty"`
	PlannedMilestone string `json:"plannedMilestone,omitempty"`
	Status           string `json:"status"`
	RequiresStepUp   bool   `json:"requiresStepUp"`
}

// Group is a titled set of tiles.
type Group struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Tiles []Tile `json:"tiles"`
}

// adminTiles lead to the administration areas.
var adminTiles = []Tile{
	{ID: "apps", Name: "Apps", Description: "Stacks, containers, and logs", URL: "/admin/apps", Icon: "apps", Status: StatusUnknown},
	{ID: "host", Name: "Host", Description: "Resources and activity", URL: "/admin/host", Icon: "host", Status: StatusUnknown},
	{ID: "security", Name: "Security", Description: "Secrets and vulnerabilities", URL: "/admin/security", Icon: "security", Status: StatusUnknown},
	{ID: "automation", Name: "Automation", Description: "Backups and updates", URL: "/admin/automation", Icon: "automation", Status: StatusUnknown},
	{ID: "platform", Name: "Platform", Description: "Configuration and drift", URL: "/admin/platform", Icon: "platform", Status: StatusUnknown},
}

// Groups returns the tiles a user may see. Empty groups are left out.
func (c Config) Groups(admin bool, statuses map[string]string) []Group {
	groups := []Group{}
	if len(c.Applications) > 0 {
		tiles := make([]Tile, 0, len(c.Applications))
		for _, app := range c.Applications {
			status := cmp.Or(statuses[app.ID], StatusUnknown)
			tiles = append(tiles, Tile{ID: app.ID, Name: app.Name, Description: app.Description, URL: app.URL, Icon: app.Icon, Status: status})
		}
		groups = append(groups, Group{ID: "applications", Title: "Applications", Tiles: tiles})
	}
	if admin {
		groups = append(groups, Group{ID: "admin", Title: "Admin", Tiles: adminTiles})
	}
	return groups
}

// GroupOf returns the telemetry group of the containers in a Compose project,
// which belong to the application whose ID is the name of the project.
func (c Config) GroupOf(stack string) string {
	if slices.ContainsFunc(c.Applications, func(app Application) bool { return app.ID == stack }) {
		return telemetry.GroupApplication
	}
	return telemetry.GroupPlatform
}

// Statuses derives the status of every application from its containers. An
// application without containers, for example on another host, is unknown.
func (c Config) Statuses(list telemetry.ContainerList) map[string]string {
	total, healthy := map[string]int{}, map[string]int{}
	for _, container := range list.Containers {
		total[container.Stack]++
		if container.State == "running" && container.Health != "unhealthy" {
			healthy[container.Stack]++
		}
	}
	statuses := make(map[string]string, len(c.Applications))
	for _, app := range c.Applications {
		switch {
		case total[app.ID] == 0:
			statuses[app.ID] = StatusUnknown
		case healthy[app.ID] == 0:
			statuses[app.ID] = StatusStopped
		case healthy[app.ID] < total[app.ID]:
			statuses[app.ID] = StatusDegraded
		default:
			statuses[app.ID] = StatusRunning
		}
	}
	return statuses
}
