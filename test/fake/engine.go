package fake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Container is one container of the fake engine.
type Container struct {
	Name, Image, Project, Service string
	Running, Paused               bool
	// Broken containers become unhealthy after each start.
	Broken bool
	Memory uint64
	Limit  uint64

	started time.Time
	cpu     uint64
}

// ID returns the ID of the container.
func (c *Container) ID() string {
	return fmt.Sprintf("%x", c.Name) + strings.Repeat("0", 64-2*len(c.Name))
}

func (c *Container) health() string {
	switch {
	case !c.Running:
		return "none"
	case time.Since(c.started) < 300*time.Millisecond:
		return "starting"
	case c.Broken:
		return "unhealthy"
	}
	return "healthy"
}

func (c *Container) state() string {
	if c.Paused {
		return "paused"
	}
	if c.Running {
		return "running"
	}
	return "exited"
}

// Engine answers like the API of Docker.
type Engine struct {
	mu         sync.Mutex
	Containers []*Container
}

// NewEngine returns an engine with the platform of Nodekeep and two apps.
func NewEngine() *Engine {
	container := func(name, image, project, service string, memory uint64) *Container {
		return &Container{Name: name, Image: image, Project: project, Service: service, Running: true, Memory: memory << 20, Limit: 512 << 20}
	}
	return &Engine{Containers: []*Container{
		container("traefik", "traefik:v3.8.3", "traefik", "traefik", 62),
		container("coredns", "coredns/coredns:1.15.0", "coredns", "coredns", 28),
		container("pocket-id", "ghcr.io/pocket-id/pocket-id:v3.5.0", "pocket-id", "pocket-id", 54),
		container("openbao", "openbao/openbao:2.7.4", "openbao", "openbao", 148),
		container("nodekeep-server", "nodekeep-server:1.0.0", "nodekeep", "nodekeep", 31),
		container("photos-web", "ghcr.io/example/photos:2.4.0", "photos", "web", 180),
		container("photos-db", "postgres:18.1", "photos", "db", 96),
		container("recipes-web", "ghcr.io/example/recipes:1.9.2", "recipes", "web", 74),
	}}
}

// Find returns the container with a name.
func (e *Engine) Find(name string) *Container {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := slices.IndexFunc(e.Containers, func(c *Container) bool { return c.Name == name })
	if i < 0 {
		return nil
	}
	return e.Containers[i]
}

func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	reply := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) == 2 && parts[0] == "containers" && parts[1] == "json" {
		list := []map[string]any{}
		for _, c := range e.Containers {
			status := "Exited (0) 5 seconds ago"
			if c.Running {
				status = "Up 3 days (" + strings.Replace(c.health(), "starting", "health: starting", 1) + ")"
			}
			list = append(list, map[string]any{
				"Id": c.ID(), "Names": []string{"/" + c.Name}, "Image": c.Image, "Created": 1790000000, "State": c.state(), "Status": status,
				"Labels": map[string]string{"com.docker.compose.project": c.Project, "com.docker.compose.service": c.Service},
			})
		}
		reply(list)
		return
	}
	if len(parts) != 3 || parts[0] != "containers" {
		http.NotFound(w, r)
		return
	}
	i := slices.IndexFunc(e.Containers, func(c *Container) bool { return c.ID() == parts[1] })
	if i < 0 {
		w.WriteHeader(http.StatusNotFound)
		reply(map[string]string{"message": "No such container"})
		return
	}
	c := e.Containers[i]
	switch parts[2] {
	case "json":
		reply(map[string]any{"State": map[string]any{"Status": c.state(), "ExitCode": 0, "Health": map[string]string{"Status": c.health()}}})
	case "stats":
		c.cpu += uint64(c.Memory)
		reply(map[string]any{
			"read":         time.Now(),
			"memory_stats": map[string]any{"usage": c.Memory, "limit": c.Limit},
			"cpu_stats":    map[string]any{"cpu_usage": map[string]any{"total_usage": c.cpu}},
		})
	case "unpause":
		c.Paused, c.started = false, time.Now()
		w.WriteHeader(http.StatusNoContent)
	case "restart", "start", "stop":
		if c.Paused && parts[2] == "start" {
			w.WriteHeader(http.StatusConflict)
			reply(map[string]string{"message": "cannot start a paused container, try unpause instead"})
			return
		}
		c.Running, c.started = parts[2] != "stop", time.Now()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}
