package demo

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	mib = 1 << 20
	gb  = 1_000_000_000
)

// container describes a synthetic container.
type container struct {
	stack, service string
	// named is the name of the container, if the Compose file sets one.
	named          string
	image, version string
	memory, limit  uint64 // MiB
	cpu            float64
	upDays         int
	ports, env     []string
	logs           []string
	// weak lists the hardening checks that the container does not pass. Those
	// about ports and networks follow from the fields above, and from the role.
	weak []string
	// broken containers run out of memory again and again.
	broken bool
	// update is how the configuration repository describes the container, if it
	// differs from the running one.
	update *container
}

var containers = []container{
	{
		stack: "budget", service: "web", image: "demo/budget", version: "1.4.2", memory: 74, limit: 128, cpu: 0.8, upDays: 9,
		ports: []string{"127.0.0.1:8101:8080/tcp"}, env: []string{"DATABASE_URL", "DB_PASSWORD", "TZ"},
		logs: []string{
			"INFO  GET /api/budgets 200 11ms",
			"INFO  GET /api/transactions?month=current 200 18ms",
			"INFO  POST /api/transactions 201 24ms",
			"INFO  recurring entries checked, none due",
		},
	},
	{
		stack: "photos", service: "web", image: "demo/photos", version: "2.4.1", memory: 96, limit: 128, cpu: 1.2, upDays: 2, weak: []string{"read_only_rootfs"},
		ports: []string{"127.0.0.1:8102:8080/tcp"}, env: []string{"DATABASE_URL", "DB_PASSWORD", "TZ", "UPLOAD_LIMIT"},
		logs: []string{
			"INFO  GET /api/albums 200 12ms",
			"INFO  GET /api/assets/4821 200 9ms",
			"WARN  thumbnail cache 91% full",
			"INFO  POST /api/upload 201 418ms",
		},
	},
	{
		stack: "photos", service: "worker", image: "demo/photos", version: "2.4.1", memory: 45, limit: 64, cpu: 0.4, upDays: 2, weak: []string{"non_root", "caps_dropped", "no_new_privileges"},
		env: []string{"DATABASE_URL", "DB_PASSWORD", "TZ"},
		logs: []string{
			"INFO  worker started thumbnail #4822",
			"INFO  worker done thumbnail #4822 in 310ms",
			"INFO  queue is empty",
		},
	},
	{
		stack: "recipes", service: "web", image: "demo/recipes", version: "0.9.6", memory: 58, limit: 96, cpu: 0.5, upDays: 12, weak: []string{"isolated_from_control_net"},
		ports: []string{"127.0.0.1:8103:3000/tcp"}, env: []string{"OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "TZ"},
		logs: []string{
			"INFO  GET /api/recipes 200 14ms",
			"INFO  GET /api/plan/week 200 8ms",
			"INFO  shopping list updated, 12 items",
		},
	},
	{
		stack: "notes", service: "web", image: "demo/notes", version: "3.1.0", memory: 31, limit: 64, cpu: 0.3, upDays: 12, weak: []string{"read_only_rootfs", "no_new_privileges"},
		ports: []string{"127.0.0.1:8104:8080/tcp"}, env: []string{"SYNC_KEY", "TZ"},
		logs: []string{
			"INFO  GET /api/notes 200 6ms",
			"INFO  PUT /api/notes/118 200 15ms",
			"INFO  sync finished, 2 notes changed",
		},
	},
	// This one shows what a failure looks like. The repository already contains
	// the fix, which nobody has applied yet.
	{
		stack: "docs", service: "web", image: "demo/docs", version: "1.8.0", memory: 64, limit: 64, broken: true,
		ports: []string{"127.0.0.1:8105:8080/tcp"}, env: []string{"INDEX_PATH", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "TZ"},
		logs: []string{
			"INFO  starting document index",
			"INFO  indexing 1,204 documents",
			"WARN  memory usage 96% of limit",
			"ERROR killed: out of memory (exit code 137)",
		},
		update: &container{
			stack: "docs", service: "web", image: "demo/docs", version: "1.8.1", memory: 83, limit: 128, cpu: 0.6,
			ports: []string{"127.0.0.1:8105:8080/tcp"}, env: []string{"INDEX_PATH", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "TZ"},
			logs: []string{
				"INFO  GET /api/documents 200 13ms",
				"INFO  index is up to date, 1,204 documents",
				"INFO  GET /api/search?q=manual 200 21ms",
			},
		},
	},
	{
		stack: "traefik", service: "traefik", named: "traefik", image: "demo/traefik", version: "3.8.1", memory: 52, limit: 96, cpu: 0.9, upDays: 12,
		ports: []string{"443:443/tcp", "80:80/tcp"}, env: []string{"CF_DNS_API_TOKEN"},
		logs: []string{
			"INFO  configuration reloaded",
			"INFO  certificate for *.home.example.dev is valid for 61 days",
		},
	},
	{
		stack: "pocket-id", service: "pocket-id", named: "pocket-id", image: "demo/pocket-id", version: "3.4.2", memory: 44, limit: 96, cpu: 0.2, upDays: 12,
		env: []string{"APP_URL", "ENCRYPTION_KEY"},
		logs: []string{
			"INFO  GET /.well-known/openid-configuration 200 2ms",
			"INFO  passkey sign-in succeeded",
		},
	},
	{
		stack: "openbao", service: "openbao", named: "openbao", image: "demo/openbao", version: openbaoVersion, memory: 40, limit: 128, cpu: 0.6, upDays: 12,
		env: []string{"BAO_ADDR"},
		logs: []string{
			"INFO  core: post-unseal setup complete",
			"INFO  expiration: revoked lease",
		},
	},
	{
		stack: "coredns", service: "coredns", named: "coredns", image: "demo/coredns", version: "1.14.2", memory: 12, limit: 32, cpu: 0.1, upDays: 12,
		ports: []string{"53:53/tcp", "53:53/udp"},
		logs: []string{
			"INFO  plugin/reload: running configuration unchanged",
			"INFO  zone home.example.dev loaded",
		},
	},
	{
		stack: "nodekeep", service: "nodekeep", named: "nodekeep-server", image: "demo/nodekeep", version: "0.4.0", memory: 41, limit: 64, cpu: 0.7, upDays: 12,
		env: []string{"NODEKEEP_OIDC_CLIENT_ID", "NODEKEEP_OIDC_ISSUER", "NODEKEEP_PUBLIC_URL"},
		logs: []string{
			"INFO  event stream opened",
			"INFO  host status refreshed",
		},
	},
}

func (c *container) name() string { return cmp.Or(c.named, c.stack+"-"+c.service) }

func (c *container) reference() string { return c.image + ":" + c.version }

// desired returns the container as the configuration repository describes it.
func (c *container) desired() *container { return cmp.Or(c.update, c) }

// id derives a container ID that stays the same between starts. Applying a
// change creates another container, as it does in reality.
func (c *container) id() string {
	sum := sha256.Sum256([]byte("nodekeep-demo/" + c.name() + "/" + c.version))
	return hex.EncodeToString(sum[:])
}

// Source is a synthetic telemetry.Source, telemetry.SecretStore,
// telemetry.MaintenanceSource, and operations.Executor.
type Source struct {
	started time.Time
	tracker *runs.Tracker
	// pause is the time between two steps of a simulated run.
	pause time.Duration

	mu   sync.Mutex
	live []container
	// startedAt overrides when containers were started, by name.
	startedAt map[string]time.Time
	syncedAt  time.Time
	// head is the latest commit of the configuration repository.
	head    commit
	secrets map[secrets.Path]telemetry.Secret
	// rendered tells with which versions of their secrets the stacks run.
	rendered map[string]rendered

	maintenance maintenance
	baseline    baseline
	firewall    firewall
	upgrade     upgrade
}

// NewSource returns a source for a demo that starts now.
func NewSource() *Source {
	now := time.Now()
	return &Source{
		started: now, tracker: runs.NewTracker(), pause: 350 * time.Millisecond,
		live: slices.Clone(containers), startedAt: map[string]time.Time{}, syncedAt: now.Add(-14 * time.Minute).UTC(),
		head:    commit{sha: headSHA, message: "Update Docs to 1.8.1 and raise its memory limit", at: now.Add(-2 * time.Hour).UTC().Truncate(time.Second)},
		secrets: initialSecrets(now), rendered: initialRenders(now),
		maintenance: initialMaintenance(now), baseline: initialBaseline(now), firewall: initialFirewall(), upgrade: initialUpgrade(now),
	}
}

// Host implements telemetry.Source.
func (s *Source) Host(context.Context) (telemetry.Host, error) {
	now := time.Now()
	uptime := 12*24*time.Hour + 4*time.Hour + now.Sub(s.started)
	return telemetry.Host{
		Hostname:      "node.example.net",
		OS:            "Debian 13",
		Kernel:        "6.12.0",
		Arch:          "arm64",
		UptimeSeconds: int64(uptime.Seconds()),
		CPUPercent:    12,
		CPUCount:      4,
		LoadAverage:   [3]float64{0.42, 0.38, 0.31},
		Memory:        telemetry.Usage{TotalBytes: 1840 * mib, UsedBytes: 1012 * mib, AvailableBytes: 828 * mib},
		Swap:          telemetry.SwapUsage{TotalBytes: 1840 * mib, UsedBytes: 212 * mib, Zram: true},
		RootDisk:      telemetry.Usage{TotalBytes: 916 * gb, UsedBytes: 24 * gb, AvailableBytes: 892 * gb},
		ObservedAt:    now.UTC(),
	}, nil
}

// Containers implements telemetry.Source.
func (s *Source) Containers(context.Context) (telemetry.ContainerList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := telemetry.ContainerList{DockerAvailable: true, ObservedAt: time.Now().UTC()}
	apps := Launcher()
	for _, c := range s.live {
		memory, limit, cpu := c.memory*mib, c.limit*mib, c.cpu
		started, ok := s.startedAt[c.name()]
		if !ok {
			started = s.started.AddDate(0, 0, -c.upDays)
		}
		item := telemetry.Container{
			ID: c.id(), Name: c.name(), Image: c.reference(),
			Status: "Up " + age(time.Since(started)) + " (healthy)", State: "running", Health: "healthy",
			MemoryBytes: &memory, MemoryLimitBytes: &limit, CPUPercent: &cpu,
			CreatedAt: started.UTC().Truncate(time.Second),
			Stack:     c.stack, Service: c.service, Group: apps.GroupOf(c.stack),
		}
		item.Scope, item.Role = telemetry.Class(c.stack, c.name())
		if c.broken {
			item.Status, item.State, item.Health = "Restarting (137) 12 seconds ago", "restarting", "unhealthy"
		}
		list.Containers = append(list.Containers, item)
	}
	slices.SortFunc(list.Containers, func(a, b telemetry.Container) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// age formats a duration the way the engine does.
func age(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	case d >= 2*time.Minute:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
	return fmt.Sprintf("%d seconds", max(1, int(d.Seconds())))
}

// logInterval is the time between two synthetic log lines.
const logInterval = 7 * time.Second

// Logs implements telemetry.Source. The lines depend only on the time, so
// repeated calls look like a log that grows.
func (s *Source) Logs(_ context.Context, id string, tail int) ([]telemetry.LogLine, error) {
	c := s.find(func(c *container) bool { return strings.HasPrefix(c.id(), id) })
	if c == nil {
		return nil, telemetry.ErrNotFound
	}
	newest := time.Now().Unix() / int64(logInterval.Seconds())
	lines := make([]telemetry.LogLine, 0, tail)
	for slot := newest - int64(tail) + 1; slot <= newest; slot++ {
		at := time.Unix(slot*int64(logInterval.Seconds()), 0).UTC()
		line := telemetry.LogLine{Timestamp: &at, Stream: "stdout", Message: c.logs[slot%int64(len(c.logs))]}
		if strings.HasPrefix(line.Message, "ERROR") {
			line.Stream = "stderr"
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// find returns a copy of the first running container that matches, or nil.
func (s *Source) find(match func(*container) bool) *container {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.live {
		if match(&c) {
			return &c
		}
	}
	return nil
}
