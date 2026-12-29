// Package demo provides synthetic data, so that Nodekeep can be tried without a
// host agent or an identity provider. Nothing here describes a real system.
package demo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	mib = 1 << 20
	gb  = 1_000_000_000

	adminEmail  = "alex@example.com"
	memberEmail = "sam@example.com"
)

// Identity returns the synthetic user for a role.
func Identity(role rbac.Role) store.Identity {
	identity := store.Identity{Method: "demo", AuthenticatedAt: time.Now()}
	if role == rbac.Admin {
		identity.Subject, identity.DisplayName, identity.Email = "demo-admin", "Alex", adminEmail
		identity.Groups = []string{rbac.DefaultAdminGroup}
	} else {
		identity.Subject, identity.DisplayName, identity.Email = "demo-member", "Sam", memberEmail
		identity.Groups = []string{"nodekeep-users"}
	}
	return identity
}

// Launcher returns the synthetic applications.
func Launcher() launcher.Config {
	app := func(id, name, description string) launcher.Application {
		return launcher.Application{ID: id, Name: name, Description: description, URL: "https://" + id + ".home.example.dev/", Icon: id}
	}
	return launcher.Config{
		BaseDomain: "home.example.dev",
		Applications: []launcher.Application{
			app("budget", "Budget", "Household budget"),
			app("photos", "Photos", "Family albums"),
			app("recipes", "Recipes", "Meal planner"),
			app("notes", "Notes", "Shared notes"),
			app("docs", "Docs", "Manuals and papers"),
		},
	}
}

// container describes a synthetic container.
type container struct {
	stack, service, version string
	memory, limit           uint64 // MiB
	cpu                     float64
	upDays                  int
	logs                    []string
}

var containers = []container{
	{"budget", "web", "1.4.2", 74, 128, 0.8, 9, []string{
		"INFO  GET /api/budgets 200 11ms",
		"INFO  GET /api/transactions?month=current 200 18ms",
		"INFO  POST /api/transactions 201 24ms",
		"INFO  recurring entries checked, none due",
	}},
	{"photos", "web", "2.4.1", 96, 128, 1.2, 2, []string{
		"INFO  GET /api/albums 200 12ms",
		"INFO  GET /api/assets/4821 200 9ms",
		"WARN  thumbnail cache 91% full",
		"INFO  POST /api/upload 201 418ms",
	}},
	{"photos", "worker", "2.4.1", 45, 64, 0.4, 2, []string{
		"INFO  worker started thumbnail #4822",
		"INFO  worker done thumbnail #4822 in 310ms",
		"INFO  queue is empty",
	}},
	{"recipes", "web", "0.9.6", 58, 96, 0.5, 12, []string{
		"INFO  GET /api/recipes 200 14ms",
		"INFO  GET /api/plan/week 200 8ms",
		"INFO  shopping list updated, 12 items",
	}},
	{"notes", "web", "3.1.0", 31, 64, 0.3, 12, []string{
		"INFO  GET /api/notes 200 6ms",
		"INFO  PUT /api/notes/118 200 15ms",
		"INFO  sync finished, 2 notes changed",
	}},
	// This one keeps running out of memory, to show what a failure looks like.
	{"docs", "web", "1.8.0", 64, 64, 0, 0, []string{
		"INFO  starting document index",
		"INFO  indexing 1,204 documents",
		"WARN  memory usage 96% of limit",
		"ERROR killed: out of memory (exit code 137)",
	}},
	{"traefik", "proxy", "3.8.1", 52, 96, 0.9, 12, []string{
		"INFO  configuration reloaded",
		"INFO  certificate for *.home.example.dev is valid for 61 days",
	}},
	{"pocket-id", "idp", "3.4.2", 44, 96, 0.2, 12, []string{
		"INFO  GET /.well-known/openid-configuration 200 2ms",
		"INFO  passkey sign-in succeeded",
	}},
	{"openbao", "server", "2.7.1", 40, 128, 0.6, 12, []string{
		"INFO  core: post-unseal setup complete",
		"INFO  expiration: revoked lease",
	}},
	{"coredns", "dns", "1.14.2", 12, 32, 0.1, 12, []string{
		"INFO  plugin/reload: running configuration unchanged",
		"INFO  zone home.example.dev loaded",
	}},
	{"nodekeep", "server", "0.2.0", 41, 64, 0.7, 12, []string{
		"INFO  event stream opened",
		"INFO  host status refreshed",
	}},
}

func (c container) name() string { return c.stack + "-" + c.service }

// id derives a container ID that stays the same between starts.
func (c container) id() string {
	sum := sha256.Sum256([]byte("nodekeep-demo/" + c.name()))
	return hex.EncodeToString(sum[:])
}

// Source is a synthetic telemetry.Source.
type Source struct {
	started time.Time
}

// NewSource returns a source for a demo that starts now.
func NewSource() *Source { return &Source{started: time.Now()} }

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
	list := telemetry.ContainerList{DockerAvailable: true, ObservedAt: time.Now().UTC()}
	apps := Launcher()
	for _, c := range containers {
		memory, limit, cpu := c.memory*mib, c.limit*mib, c.cpu
		item := telemetry.Container{
			ID: c.id(), Name: c.name(), Image: "demo/" + c.stack + ":" + c.version,
			Status: fmt.Sprintf("Up %d days (healthy)", c.upDays), State: "running", Health: "healthy",
			MemoryBytes: &memory, MemoryLimitBytes: &limit, CPUPercent: &cpu,
			CreatedAt: s.started.AddDate(0, 0, -c.upDays).UTC().Truncate(time.Second),
			Stack:     c.stack, Service: c.service, Group: apps.GroupOf(c.stack),
		}
		if c.stack == "docs" {
			item.Status, item.State, item.Health = "Restarting (137) 12 seconds ago", "restarting", "unhealthy"
		}
		list.Containers = append(list.Containers, item)
	}
	return list, nil
}

// logInterval is the time between two synthetic log lines.
const logInterval = 7 * time.Second

// Logs implements telemetry.Source. The lines depend only on the time, so
// repeated calls look like a log that grows.
func (s *Source) Logs(_ context.Context, id string, tail int) ([]telemetry.LogLine, error) {
	for _, c := range containers {
		if c.id() != id {
			continue
		}
		newest := time.Now().Unix() / int64(logInterval.Seconds())
		lines := make([]telemetry.LogLine, 0, tail)
		for slot := newest - int64(tail) + 1; slot <= newest; slot++ {
			at := time.Unix(slot*int64(logInterval.Seconds()), 0).UTC()
			line := telemetry.LogLine{Timestamp: &at, Stream: "stdout", Message: c.logs[slot%int64(len(c.logs))]}
			if line.Message[:5] == "ERROR" {
				line.Stream = "stderr"
			}
			lines = append(lines, line)
		}
		return lines, nil
	}
	return nil, telemetry.ErrNotFound
}

// Seed fills an empty store with synthetic history.
func Seed(ctx context.Context, db *store.Store) error {
	now := time.Now()
	for _, run := range []struct {
		kind, title, status, initiator, summary string
		ago, took                               time.Duration
	}{
		{"backup", "Nightly backup", "succeeded", "system", "5 volumes, 1.2 GB", 46 * time.Hour, 3 * time.Minute},
		{"deploy", "Deploy Photos 2.4.1", "succeeded", adminEmail, "2 containers recreated", 45 * time.Hour, 48 * time.Second},
		{"check", "Host baseline check", "failed", "system", "1 of 42 checks failed", 30 * time.Hour, 95 * time.Second},
		{"check", "Host baseline check", "succeeded", adminEmail, "42 checks passed", 29 * time.Hour, 91 * time.Second},
		{"backup", "Nightly backup", "succeeded", "system", "5 volumes, 1.2 GB", 22 * time.Hour, 161 * time.Second},
		{"restore-test", "Restore test: Notes", "succeeded", "system", "118 notes compared", 21 * time.Hour, 74 * time.Second},
		{"deploy", "Deploy Docs 1.8.0", "failed", adminEmail, "Container ran out of memory", 3 * time.Hour, 35 * time.Second},
		{"check", "Certificate check", "succeeded", "system", "Valid for 61 days", 40 * time.Minute, 2 * time.Second},
	} {
		started := now.Add(-run.ago)
		finished := started.Add(run.took)
		if _, err := db.AddRun(ctx, store.Run{
			Kind: run.kind, Title: run.title, Status: run.status, Initiator: run.initiator,
			StartedAt: started, FinishedAt: &finished, Summary: run.summary,
		}); err != nil {
			return err
		}
	}
	admin, member := Identity(rbac.Admin).Actor(), Identity(rbac.Member).Actor()
	for _, event := range []struct {
		actor, action, target, outcome, detail string
		ago                                    time.Duration
	}{
		{admin, "session.login", "nodekeep", store.OutcomeSuccess, "signed in with a passkey", 45*time.Hour + 5*time.Minute},
		{admin, "run.start", "photos", store.OutcomeSuccess, "Deploy Photos 2.4.1", 45 * time.Hour},
		{member, "session.login", "nodekeep", store.OutcomeSuccess, "signed in with a passkey", 31 * time.Hour},
		{member, "access.denied", "/api/v1/admin/host", store.OutcomeDenied, "requires the admin role", 30*time.Hour + 50*time.Minute},
		{admin, "run.start", "host", store.OutcomeSuccess, "Host baseline check", 29 * time.Hour},
		{admin, "session.logout", "nodekeep", store.OutcomeSuccess, "", 28 * time.Hour},
		{admin, "session.login", "nodekeep", store.OutcomeSuccess, "signed in with a passkey", 3*time.Hour + 10*time.Minute},
		{admin, "run.start", "docs", store.OutcomeFailure, "Deploy Docs 1.8.0", 3 * time.Hour},
	} {
		if err := db.AppendAudit(ctx, store.AuditRecord{
			OccurredAt: now.Add(-event.ago), Actor: event.actor, Action: event.action,
			Target: event.target, Outcome: event.outcome, Detail: event.detail,
		}); err != nil {
			return err
		}
	}
	return nil
}
