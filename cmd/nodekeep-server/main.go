// Command nodekeep-server is the unprivileged web gateway of Nodekeep.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/httpapi"
	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/maintenance"
	"github.com/mbrosenberg/nodekeep/internal/server/monitor"
	"github.com/mbrosenberg/nodekeep/internal/server/oidc"
	"github.com/mbrosenberg/nodekeep/internal/server/operations"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/session"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
	"github.com/mbrosenberg/nodekeep/internal/server/webui"
	"github.com/mbrosenberg/nodekeep/internal/version"
	"github.com/mbrosenberg/nodekeep/web"
)

// cacheAge is how long live state is shared between requests. It is shorter
// than the monitor's interval, so that each poll sees new data.
const cacheAge = monitor.Interval / 2

// auditCheckInterval is the time between two checks of the whole audit log
// while the server runs.
const auditCheckInterval = 15 * time.Minute

func main() {
	cfg, err := parseConfig(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "nodekeep-server:", err)
		os.Exit(2)
	}
	if cfg.showVersion {
		fmt.Println("nodekeep-server", version.Get())
		return
	}

	if cfg.verifyAudit {
		if err := verifyAudit(context.Background(), cfg.database, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "nodekeep-server:", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil {
		slog.Error("nodekeep-server failed", "error", err)
		os.Exit(1)
	}
}

// verifyAudit checks the audit log of an existing database.
func verifyAudit(ctx context.Context, database string, out io.Writer) error {
	// Opening the store would create a missing file.
	if _, err := os.Stat(database); err != nil {
		return fmt.Errorf("read database: %w", err)
	}
	db, err := store.Open(ctx, database)
	if err != nil {
		return err
	}
	defer db.Close()
	count, err := db.VerifyAudit(ctx)
	if err != nil {
		return fmt.Errorf("the audit log fails verification: %w", err)
	}
	fmt.Fprintf(out, "The audit log is intact (%d events)\n", count)
	return nil
}

func run(ctx context.Context, cfg config) error {
	info := version.Get()
	health := httpapi.NewHealth(info)
	opts := httpapi.Options{
		Version:      info.Version,
		Health:       health,
		Events:       sse.NewBroker(),
		PublicOrigin: cfg.origin(),
		Demo:         cfg.demo,
		StepUpWindow: cfg.stepUpWindow,
		UI:           webui.Handler(web.Dist()),
	}

	var target host
	var err error
	if cfg.demo {
		target, err = setUpDemo(ctx, cfg, &opts)
	} else {
		target, err = setUp(ctx, cfg, &opts)
	}
	if opts.Store != nil {
		defer opts.Store.Close()
	}
	if err != nil {
		return err
	}

	live := monitor.New(opts.Telemetry, opts.Events, opts.Launcher)
	opts.Maintenance = maintenance.New(target.maintenance, opts.Store)
	opts.Operations = operations.NewManager(opts.Store, target.executor, opts.Events, func(ctx context.Context, run runs.Run) {
		opts.Maintenance.Record(ctx, run)
		target.invalidate()
		live.Refresh()
	})
	// Deferred last, so it runs before the store is closed.
	defer opts.Operations.Close()

	handler, err := httpapi.New(opts)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return err
	}
	srv := lifecycle.NewServer(handler)
	// Event streams never finish by themselves.
	srv.RegisterOnShutdown(opts.Events.Close)
	// Neither do requests that wait for a sync, for a while.
	srv.RegisterOnShutdown(opts.Operations.Stop)

	monitorCtx, stopMonitor := context.WithCancel(ctx)
	defer stopMonitor()
	go live.Run(monitorCtx)
	go watchAudit(monitorCtx, opts.Store, auditCheckInterval)
	if err := opts.Operations.Resume(ctx); err != nil {
		return err
	}

	slog.Info("nodekeep-server started", "address", listener.Addr().String(), "version", info.Version, "demo", cfg.demo)
	return lifecycle.Serve(ctx, srv, listener, lifecycle.Options{
		Drain:   cfg.drainDelay,
		Timeout: lifecycle.ShutdownTimeout,
		OnShutdown: func() {
			slog.Info("nodekeep-server shutting down")
			health.SetReady(false)
		},
	})
}

// checkAudit verifies the whole audit log and reports whether it is intact. The
// store keeps the result for the administrators, who see it next to the events.
//
// The server keeps running if the chain is broken: administrators need the
// interface to investigate, and the evidence stays in place. A server that
// refused to start could not tell anyone why.
func checkAudit(ctx context.Context, db *store.Store) bool {
	check := db.CheckAudit(ctx)
	if check.Err != nil && ctx.Err() == nil {
		slog.Error("the audit log fails verification; do not trust its events until the cause is known", "error", check.Err, "intact_events", check.Events)
	}
	return check.Err == nil
}

// watchAudit checks the audit log again and again until ctx is done. A single
// check at the start would say nothing about what happens to the database while
// the server runs, and the page that shows the events verifies only those.
func watchAudit(ctx context.Context, db *store.Store, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkAudit(ctx, db)
		}
	}
}

// host is what performs the runs of this server.
type host struct {
	executor    operations.Executor
	maintenance telemetry.MaintenanceSource
	// invalidate drops cached state after a run.
	invalidate func()
}

func setUpDemo(ctx context.Context, cfg config, opts *httpapi.Options) (_ host, err error) {
	slog.Warn("demo mode: all data is synthetic, and every visitor is signed in as an administrator")
	if opts.Store, err = store.Open(ctx, store.Memory); err != nil {
		return host{}, err
	}
	if err := demo.Seed(ctx, opts.Store); err != nil {
		return host{}, fmt.Errorf("create demo data: %w", err)
	}
	checkAudit(ctx, opts.Store)
	opts.Sessions = session.NewManager(opts.Store, cfg.sessionLifetime, cfg.insecureCookies)
	// All visitors are the same two users.
	opts.Sessions.ShareUsers()
	opts.Roles = rbac.Mapper{AdminGroup: rbac.DefaultAdminGroup}
	opts.Launcher = demo.Launcher()
	source := demo.NewSource()
	opts.Telemetry, opts.Secrets = source, source
	return host{executor: source, maintenance: source, invalidate: func() {}}, nil
}

func setUp(ctx context.Context, cfg config, opts *httpapi.Options) (_ host, err error) {
	if cfg.launcherConfig != "" {
		if opts.Launcher, err = launcher.Load(cfg.launcherConfig); err != nil {
			return host{}, err
		}
	} else {
		slog.Warn("no applications are configured; set --launcher-config to add some")
	}
	if opts.Launcher.BaseDomain == "" {
		if public, err := url.Parse(cfg.publicURL); err == nil {
			opts.Launcher.BaseDomain = public.Hostname()
		}
	}
	if opts.Store, err = store.Open(ctx, cfg.database); err != nil {
		return host{}, err
	}
	if checkAudit(ctx, opts.Store) {
		slog.Info("audit log verified")
	}

	opts.Sessions = session.NewManager(opts.Store, cfg.sessionLifetime, cfg.insecureCookies)
	// The other users cannot use up the sessions of the administrators.
	opts.Sessions.ProtectGroup(cfg.adminGroup)
	opts.Roles = rbac.Mapper{AdminGroup: cfg.adminGroup}
	login, err := oidc.NewHandler(oidc.Config{
		Issuer:       cfg.issuer,
		ClientID:     cfg.clientID,
		ClientSecret: cfg.clientSecret,
		PublicURL:    cfg.publicURL,
		Scopes:       strings.Fields(cfg.scopes),
		GroupsClaim:  cfg.groupsClaim,
	}, opts.Sessions, opts.Store)
	if err != nil {
		return host{}, err
	}
	opts.Login, opts.Callback = http.HandlerFunc(login.Login), http.HandlerFunc(login.Callback)
	opts.StepUp = login.StepUp
	source := telemetry.NewAgentSource(agentclient.New(cfg.agentSocket), opts.Launcher.GroupOf)
	cache := telemetry.NewCache(source, cacheAge)
	opts.Telemetry, opts.Secrets = cache, source
	return host{executor: source, maintenance: source, invalidate: cache.Invalidate}, nil
}
