// Command nodekeep-agent is the privileged host daemon of Nodekeep.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/email"
	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/identity"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/metrics"
	"github.com/mbrosenberg/nodekeep/internal/agent/names"
	"github.com/mbrosenberg/nodekeep/internal/agent/outgoing"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/update"
	"github.com/mbrosenberg/nodekeep/internal/agent/vpn"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const (
	// stateDir has all data. Only root can open it.
	stateDir      = "/var/lib/nodekeep"
	dockerSocket  = "/var/run/docker.sock"
	serverProgram = "/usr/local/bin/nodekeep-server"

	// pocketIDKeys is where Pocket ID publishes the keys that sign its tokens.
	pocketIDKeys = platform.InternalPocketID + "/.well-known/jwks.json"
	// runtimeDir has values that must not reach the disk. It is in memory, and not in the
	// directory of the socket, which the web interface can see.
	runtimeDir = "/run/nodekeep-agent"
	// runTimeout is how long the runs in progress may take to end when the agent stops.
	runTimeout = 90 * time.Second
	// auditInterval is how often the agent verifies the whole history.
	auditInterval = 6 * time.Hour
	// renewInterval is how often the agent looks whether its certificate ends soon.
	renewInterval = 24 * time.Hour
	// publicRecordInterval is how often the agent asks which address the router has on the
	// internet.
	publicRecordInterval = 10 * time.Minute
	// rotateInterval is how often the agent looks how large the log of OpenBao is.
	rotateInterval = time.Hour
	// copiesInterval is how often the agent looks for copies of files that are too old.
	copiesInterval = 24 * time.Hour
	// tidyInterval is how often the agent looks for old copies of data that has moved, and which images
	// are in use.
	tidyInterval = time.Hour
	// filesInterval is how often the agent looks for files that nobody has finished to add or to move.
	filesInterval = 10 * time.Minute
	// firewallInterval is how often the agent looks whether the firewall is as it should be, and what
	// it has counted.
	firewallInterval = time.Minute
	// networksInterval is how soon the agent listens to Docker again after it has ended.
	networksInterval = 5 * time.Second
	// outgoingInterval is how often the agent reads what apps have connected to. nftables
	// remembers it for 10 minutes.
	outgoingInterval = time.Minute
	// visitorsInterval is how soon the agent reads the log of Traefik again after a restart.
	visitorsInterval = 10 * time.Second
	// addressInterval is how often the agent looks whether the node has still its address.
	addressInterval = time.Minute
	// holdInterval is how soon an app works again after somebody has connected its disk.
	holdInterval = 10 * time.Second
	// repairInterval is how often the agent looks whether it is time to repair something again
	// that an interruption has left behind.
	repairInterval = 5 * time.Second
	// jobInterval is how often the agent looks whether a job is due.
	jobInterval = 30 * time.Second
	// watchInterval is how often the agent looks whether there is something to tell the user.
	watchInterval = time.Minute
	// disksInterval is how often the agent looks whether there are other disks, or whether it is
	// time to ask one how it is.
	disksInterval = time.Hour
	// signInterval is how often a service hears that the node lives. The page names it too.
	signInterval = 5 * time.Minute
	// relayInterval is how often the agent looks whether apps can hand their emails to it.
	relayInterval = time.Minute
	// releaseInterval is how often the agent looks for a new version of Nodekeep.
	releaseInterval = time.Hour
	// followInterval bounds how long the platform has another version than the agent.
	followInterval = time.Minute
	// learnInterval is how long the packages have to stay the same until the agent asks apt about them.
	learnInterval = 20 * time.Second
)

type config struct {
	unsignedReleases string
	showVersion      bool
}

func parseConfig(args []string) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("nodekeep-agent", flag.ContinueOnError)
	flags.StringVar(&cfg.unsignedReleases, "unsigned-releases", "", "for tests: take new versions from this address, whoever has built them")
	flags.BoolVar(&cfg.showVersion, "version", false, "print version information and exit")
	if err := flags.Parse(args); err != nil {
		return config{}, err
	}
	if flags.NArg() > 0 {
		return config{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return cfg, nil
}

func main() {
	cfg, err := parseConfig(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "nodekeep-agent:", err)
		os.Exit(2)
	}
	if cfg.showVersion {
		fmt.Println("nodekeep-agent", version.Get())
		return
	}
	// The history is part of the log, so all of it is structured.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil {
		slog.Error("nodekeep-agent failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config) error {
	collector := host.NewCollector()
	memory, err := collector.Memory()
	if err != nil {
		return fmt.Errorf("read host memory: %w", err)
	}
	if err := errors.Join(os.MkdirAll(stateDir, 0o700), os.MkdirAll(filepath.Dir(agentclient.DefaultSocket), 0o755)); err != nil {
		return err
	}
	db, err := store.Open(ctx, filepath.Join(stateDir, "nodekeep.db"))
	if err != nil {
		return err
	}
	defer db.Close()

	bus := &events.Bus{}
	runner := command.Host{}
	node := &system.System{Runner: runner, StartTime: 2 * time.Minute}
	changes, err := change.NewEngine(ctx, db, bus, node.Boot()+" "+version.Get().Version)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runTimeout)
		defer cancel()
		changes.Close(ctx)
	}()
	engine := docker.NewClient(dockerSocket, memory.Total)
	allowlist := agent.Allowlist{uint32(os.Geteuid()), platform.ServerUID}
	services := platform.New(platform.Platform{
		Dir: stateDir, Server: serverProgram, Version: version.Get().Version, SocketDir: filepath.Dir(agentclient.DefaultSocket),
		Store: db, Docker: engine, Runner: runner,
		Compose: &compose.Compose{Dir: filepath.Join(stateDir, "stacks"), RuntimeDir: runtimeDir, Runner: runner},
	})
	issuer := func(ctx context.Context) (string, error) {
		settings, err := services.Settings(ctx)
		return settings.Issuer(), err
	}
	recorder := &metrics.Recorder{Docker: engine, Host: host.NewCollector(), Temperature: node.Temperature, File: filepath.Join(stateDir, "load.jsonl")}
	defer recorder.Close()
	scanner := &scan.Scanner{
		Dir: filepath.Join(stateDir, "scanner"), DockerSocket: dockerSocket, Runner: runner, HTTP: &http.Client{Timeout: 30 * time.Minute},
		Access: func(ctx context.Context) ([]string, func() error, error) {
			return services.Compose.ProvideLogins(ctx, "scan")
		},
	}
	sigstore := signature.Sigstore(filepath.Join(stateDir, "sigstore"), &http.Client{Timeout: 10 * time.Second})
	updater := &update.Updater{Runner: runner, HTTP: &http.Client{}, Releases: update.Releases, StateDir: stateDir, Verifier: sigstore}
	if cfg.unsignedReleases != "" {
		updater.Releases, updater.Unsigned = cfg.unsignedReleases, true
	}
	connections := &outgoing.Log{File: filepath.Join(stateDir, "outgoing.json")}
	defer func() {
		if err := connections.Close(); err != nil {
			slog.Error("cannot save what apps connect to", "error", err)
		}
	}()
	known := &names.Names{Config: "/etc/resolv.conf"}
	packages := debian.Packages{Runner: runner}
	hosted := apps.New(services)
	backups := &backup.Backups{Store: db, Docker: engine, Platform: services, Apps: hosted, Runner: runner, CacheDir: "/var/cache/nodekeep/restic"}
	databases := &postgres.Mover{Docker: engine, Compose: services.Compose, Dir: filepath.Join(stateDir, "database-upgrade")}
	tailscale := vpn.Tailscale{Runner: runner, Root: "/"}
	srv := agent.NewServer(agent.Options{
		Version: version.Get(), Allowlist: allowlist,
		Store: db, Events: bus, Changes: changes, Docker: engine, Host: collector, Platform: services, Apps: hosted, Metrics: recorder, Backups: backups, Databases: databases,
		Messages: messages.New(db, services.Vault, services.FindName), HoldTime: 3 * time.Minute, StrainTime: 10 * time.Minute,
		ListenEmail: email.Listen, RelayPause: 2 * time.Second,
		Updater: updater,
		Scanner: scanner, Signed: &signature.Checker{Registry: hosted.Registry, Verifier: sigstore}, Packages: packages, Hardening: &hardening.Node{Runner: runner, Packages: packages}, Trial: 3 * time.Minute,
		Firewall: &firewall.Firewall{File: filepath.Join(stateDir, "firewall.nft"), Runner: runner, Bridges: engine.Bridges, Networks: homenet.Own},
		Names:    known, Outgoing: connections,
		VPN:        tailscale,
		Recordings: filepath.Join(stateDir, "terminal"), TerminalTime: 30 * time.Minute, TerminalCheck: 30 * time.Second, TerminalPatience: 30 * time.Second,
		System: node, Runner: runner, Socket: agentclient.DefaultSocket, TempDir: "/var/tmp",
		Identity: identity.NewVerifier(issuer, pocketIDKeySet(ctx, engine)),
	})
	if missing := changes.Missing(); len(missing) > 0 {
		return fmt.Errorf("nothing performs these changes: %v", missing)
	}

	// The rest of the start can take long, and the node lives already.
	go every(ctx, signInterval, "cannot give a sign of life", srv.SignOfLife)
	go every(ctx, addressInterval, "cannot let Traefik see who comes over the VPN", tailscale.KeepVisitors)
	if err := srv.EndShells(ctx); err != nil {
		slog.Error("cannot end the shells that were open", "error", err)
	}
	if err := backups.CleanUp(ctx); err != nil {
		slog.Error("cannot clean up after an interrupted backup", "error", err)
	}
	if err := databases.CleanUp(ctx); err != nil {
		slog.Error("cannot clean up after an interrupted update of a database", "error", err)
	}
	// The repairs come first, because no other run begins next to one that goes on.
	if err := changes.Recover(ctx); err != nil {
		slog.Error("cannot repair what an interrupted run has left behind", "error", err)
	}
	if err := changes.Resume(ctx); err != nil {
		slog.Error("cannot go on with a run after the restart of the node", "error", err)
	}

	listener, err := agent.Listen(agentclient.DefaultSocket, platform.ServerUID)
	if err != nil {
		return err
	}
	go every(ctx, repairInterval, "cannot repair what an interrupted run has left behind", changes.Retry)
	go every(ctx, repairInterval, "cannot let containers go on after a backup", backups.Wake)
	// A single check would say nothing about what happens to the database later.
	go every(ctx, auditInterval, "the history fails verification; do not trust it until the cause is known", db.CheckAudit)
	go every(ctx, renewInterval, "cannot renew the certificate of this node", services.RenewCertificate)
	go every(ctx, publicRecordInterval, "cannot keep the record on the internet current", services.UpdatePublicRecord)
	go every(ctx, rotateInterval, "cannot begin a new log for OpenBao", services.RotateVaultLog)
	go every(ctx, copiesInterval, "cannot remove old copies of files", func(context.Context) error { return agent.RemoveOldCopies(stateDir) })
	go every(ctx, filesInterval, "cannot clean up files that nobody has finished", srv.CleanFiles)
	go every(ctx, copiesInterval, "cannot remove old recordings", srv.ForgetRecordings)
	go every(ctx, tidyInterval, "cannot delete old copies of moved data", srv.TidyMoves)
	go every(ctx, tidyInterval, "cannot note which images are in use", srv.NoteImages)
	defer func() {
		if err := srv.SaveCounts(context.WithoutCancel(ctx)); err != nil {
			slog.Error("cannot save what the firewall has counted", "error", err)
		}
	}()
	go every(ctx, firewallInterval, "cannot keep the firewall as it should be", srv.HoldFirewall)
	go every(ctx, firewallInterval, "cannot count what the firewall does", srv.CountFirewall)
	go every(ctx, networksInterval, "cannot follow the networks of Docker", srv.FollowNetworks)
	go every(ctx, outgoingInterval, "cannot find out what apps connect to", srv.WatchOutgoing)
	go every(ctx, outgoingInterval, "cannot learn the names of addresses", func(ctx context.Context) error { return known.Listen(ctx, firewall.NamesGroup) })
	go every(ctx, visitorsInterval, "cannot look for attackers", srv.WatchVisitors)
	go every(ctx, holdInterval, "cannot keep the disks as they should be", srv.HoldDisks)
	go every(ctx, addressInterval, "cannot follow the address of the node", srv.FollowAddress)
	go every(ctx, addressInterval, "cannot lead the VPN to the address of the node", srv.HoldVPN)
	go every(ctx, jobInterval, "cannot start the jobs", srv.StartJobs)
	go every(ctx, followInterval, "cannot bring the platform to the version of the agent", srv.FollowVersion)
	go every(ctx, releaseInterval, "cannot look for a new version of Nodekeep", srv.FindRelease)
	go every(ctx, watchInterval, "cannot look for something to tell", srv.WatchNode)
	go every(ctx, watchInterval, "cannot tell who has signed in", srv.FollowAlarms)
	go every(ctx, relayInterval, "cannot take emails from apps", srv.HoldEmail)
	go every(ctx, disksInterval, "cannot ask the disks how they are", srv.WatchDisks)
	go every(ctx, learnInterval, "cannot find out who needs the services of the node", srv.LearnServices)
	go recorder.Run(ctx)
	if err := lifecycle.Ready(); err != nil {
		return err
	}
	slog.Info("nodekeep-agent started", "version", version.Get().Version, "address", agentclient.DefaultSocket)
	return lifecycle.Serve(ctx, srv.Server, agent.LimitPeers(listener, allowlist))
}

func pocketIDKeySet(ctx context.Context, engine *docker.Client) oidc.KeySet {
	return oidc.NewRemoteKeySet(oidc.ClientContext(ctx, rest.NewClient(engine.DialContext)), pocketIDKeys)
}

// every does something at the start and then again and again. problem says what is wrong if
// it fails.
func every(ctx context.Context, interval time.Duration, problem string, do func(context.Context) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := do(ctx); err != nil && ctx.Err() == nil {
			slog.Error(problem, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
