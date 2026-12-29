// Command nodekeep-agent is the privileged host daemon of Nodekeep. It listens
// only on a local Unix socket.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/baseline"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/envflag"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

// auditCapacity is the number of audit events kept in memory, and of changes and
// denials beyond them.
const auditCapacity = 1024

type config struct {
	socket       string
	dockerSocket string
	configRepo   string
	configBranch string
	envFileDirs  []string
	openbao      openbao.Config
	certificate  string
	backup       backup.Config
	updates      posture.UpdaterConfig
	baseline     baseline.Config
	cacheDir     string
	allowlist    agent.Allowlist
	showVersion  bool
}

func parseConfig(args []string) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("nodekeep-agent", flag.ContinueOnError)
	flags.StringVar(&cfg.socket, "socket", agentclient.DefaultSocket, "Unix socket path to listen on; ignored with systemd socket activation")
	flags.StringVar(&cfg.dockerSocket, "docker-socket", "/var/run/docker.sock", "Unix socket of the Docker Engine")
	flags.StringVar(&cfg.configRepo, "config-repo", "", "absolute path of the local clone of the configuration repository; without it, stacks cannot be compared or applied")
	flags.StringVar(&cfg.configBranch, "config-branch", "main", "branch of the configuration repository that defines the desired state")
	flags.Func("env-file-dir", "absolute paths of directories outside the configuration repository, separated by commas; the env_file setting of a stack, and no other, may name files in them by their absolute path; without it, stacks can use files of the repository only", pathList(&cfg.envFileDirs))
	flags.StringVar(&cfg.openbao.Address, "openbao-addr", "", "address of OpenBao: https://host:port, http://localhost:port, or unix:///path; without it, secrets cannot be managed")
	flags.StringVar(&cfg.openbao.CAFile, "openbao-ca-file", "", "PEM file with the certificates to trust for OpenBao instead of those of the system")
	flags.StringVar(&cfg.openbao.TokenFile, "openbao-token-file", "", "file with the OpenBao token; must belong to root and be accessible to nobody else")
	flags.StringVar(&cfg.openbao.AppRoleFile, "openbao-approle-file", "", "JSON file with role_id and secret_id, instead of a token; same requirements")
	flags.StringVar(&cfg.certificate, "certificate-file", "", "TLS certificate whose expiry is shown: a PEM file, or the acme.json of Traefik")
	flags.StringVar(&cfg.backup.Repository, "restic-repository", "", "restic repository for backups; if it contains credentials, use the environment variable, because every user can see arguments")
	flags.StringVar(&cfg.backup.PasswordFile, "restic-password-file", "", "file with the password of the repository; must belong to root and be accessible to nobody else")
	flags.Func("backup-paths", "absolute paths to back up, separated by commas", pathList(&cfg.backup.Paths))
	flags.StringVar(&cfg.backup.TestDir, "restore-test-dir", "/var/tmp", "directory where restore tests write temporary files; needs space for a complete snapshot")
	flags.StringVar(&cfg.backup.Schedule, "backup-schedule", "", `when a timer of the host makes backups, for example "Daily at 03:00"; shown to administrators, not executed`)
	flags.StringVar(&cfg.backup.TestSchedule, "restore-test-schedule", "", "when restores are tested; shown to administrators, not executed")
	flags.StringVar(&cfg.updates.Schedule, "update-schedule", "", "when the host is updated; shown to administrators, not executed")
	flags.StringVar(&cfg.updates.RebootSchedule, "reboot-schedule", "", "when the host is rebooted after updates; shown to administrators, not executed")
	flags.StringVar(&cfg.baseline.Dir, "baseline-dir", "", "absolute path of the directory with the Ansible playbook for this host; must belong to root and be writable by nobody else; without it, the host baseline cannot be checked or applied")
	flags.StringVar(&cfg.baseline.Playbook, "baseline-playbook", "site.yml", "playbook in the baseline directory")
	flags.StringVar(&cfg.cacheDir, "cache-dir", "", "directory for the caches of Trivy and restic instead of their own defaults")
	flags.Func("allowed-uid", "numeric user IDs that may call the agent, separated by commas; the agent's own user is always allowed", idList(&cfg.allowlist.UIDs))
	flags.Func("allowed-gid", "numeric group IDs whose members may call the agent, separated by commas; the effective group of the caller counts, which every member of a group can choose, so this admits all of them", idList(&cfg.allowlist.GIDs))
	flags.Func("allowed-peer", "pairs UID:GID that may call the agent, separated by commas; stricter than --allowed-uid, because the caller needs both the user and the effective group", func(value string) error {
		for field := range strings.SplitSeq(value, ",") {
			peer, err := agent.ParsePeerID(field)
			if err != nil {
				return err
			}
			cfg.allowlist.Peers = append(cfg.allowlist.Peers, peer)
		}
		return nil
	})
	flags.BoolVar(&cfg.showVersion, "version", false, "print version information and exit")
	if err := envflag.Parse(flags, args, "NODEKEEP_AGENT_", map[string]string{"version": "", "env-file-dir": "NODEKEEP_ENV_FILE_DIR"}); err != nil {
		return config{}, err
	}
	if cfg.configRepo == "" && len(cfg.envFileDirs) > 0 {
		return config{}, errors.New("--env-file-dir requires --config-repo")
	}
	if cfg.openbao.Address == "" && cfg.openbao != (openbao.Config{}) {
		return config{}, errors.New("the other --openbao settings require --openbao-addr")
	}
	if cfg.backup.Repository == "" && (cfg.backup.PasswordFile != "" || len(cfg.backup.Paths) > 0 || cfg.backup.Schedule != "" || cfg.backup.TestSchedule != "") {
		return config{}, errors.New("the settings for backups require --restic-repository")
	}
	cfg.backup.CacheDir = cfg.cacheDir
	cfg.allowlist.UIDs = append(cfg.allowlist.UIDs, uint32(os.Getuid()))
	return cfg, nil
}

// pathList returns a flag parser that adds comma-separated paths to target.
func pathList(target *[]string) func(string) error {
	return func(value string) error {
		for path := range strings.SplitSeq(value, ",") {
			*target = append(*target, strings.TrimSpace(path))
		}
		return nil
	}
}

// idList returns a flag parser that adds comma-separated numeric IDs to target.
func idList(target *[]uint32) func(string) error {
	return func(value string) error {
		for field := range strings.SplitSeq(value, ",") {
			id, err := strconv.ParseUint(strings.TrimSpace(field), 10, 32)
			if err != nil {
				return fmt.Errorf("%q is not a numeric ID", field)
			}
			*target = append(*target, uint32(id))
		}
		return nil
	}
}

// peerList returns peers in the form of the setting.
func peerList(peers []agent.PeerID) []string {
	list := make([]string, 0, len(peers))
	for _, peer := range peers {
		list = append(list, fmt.Sprintf("%d:%d", peer.UID, peer.GID))
	}
	return list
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

	// The audit trail is part of the log, so all of it is structured.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, logger); err != nil {
		slog.Error("nodekeep-agent failed", "error", err)
		os.Exit(1)
	}
}

func listen(path string) (net.Listener, error) {
	listener, err := agent.Activated()
	if listener != nil || err != nil {
		return listener, err
	}
	return agent.Listen(path)
}

func run(ctx context.Context, cfg config, logger *slog.Logger) error {
	collector := host.NewCollector()
	memory, err := collector.Memory()
	if err != nil {
		return fmt.Errorf("read host memory: %w", err)
	}
	engine := docker.NewClient(cfg.dockerSocket, memory.Total)
	tracker := runs.NewTracker()
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lifecycle.ShutdownTimeout)
		defer cancel()
		tracker.Close(ctx)
	}()
	var config *gitops.Engine
	if cfg.configRepo != "" {
		config, err = gitops.New(gitops.Config{Directory: cfg.configRepo, Branch: cfg.configBranch, EnvFileDirs: cfg.envFileDirs, DockerSocket: cfg.dockerSocket}, engine, tracker)
		if err != nil {
			return fmt.Errorf("configuration repository: %w", err)
		}
	} else {
		slog.Warn("no configuration repository is set up; use --config-repo to compare and apply stacks")
	}
	var store *openbao.Client
	if cfg.openbao.Address != "" {
		if store, err = openbao.New(cfg.openbao); err != nil {
			return fmt.Errorf("OpenBao: %w", err)
		}
	} else {
		slog.Warn("OpenBao is not set up; use --openbao-addr to manage secrets")
	}
	var backups *backup.Restic
	if cfg.backup.Repository != "" {
		if backups, err = backup.New(cfg.backup, tracker); err != nil {
			return fmt.Errorf("backups: %w", err)
		}
	} else {
		slog.Warn("backups are not set up; use --restic-repository to make and test them")
	}
	if cfg.baseline.Dir == "" {
		slog.Warn("no host baseline is set up; use --baseline-dir to check and apply an Ansible playbook")
	}
	listener, err := listen(cfg.socket)
	if err != nil {
		return err
	}
	// Not earlier: only the socket shows that no other agent performs a test.
	if backups != nil {
		if count, err := backups.RemoveLeftovers(); err != nil {
			slog.Error("cannot delete the files of an interrupted restore test", "error", err)
		} else if count > 0 {
			slog.Warn("deleted the files of an interrupted restore test")
		}
	}

	trail := audit.NewLog(logger, auditCapacity)
	// At the end, the trail tells how many reads and denials it has only counted.
	defer trail.Close()
	listener = agent.LimitPeers(listener, cfg.allowlist, trail)

	info := version.Get()
	srv := agent.NewServer(agent.Options{
		Health:    agent.NewHealthProvider(info, time.Now()),
		Host:      collector,
		Engine:    engine,
		Audit:     trail,
		Allowlist: cfg.allowlist,
		Runs:      tracker,
		GitOps:    config,
		Secrets:   store,
		Scanner:   posture.NewScanner(posture.ScannerConfig{DockerSocket: cfg.dockerSocket, CacheDir: cfg.cacheDir}, engine, tracker),
		Backups:   backups,
		Updates:   posture.NewUpdater(cfg.updates, tracker),
		Baseline:  baseline.New(cfg.baseline, tracker),

		CertificateFile: cfg.certificate,
	})

	slog.Info("nodekeep-agent started", "socket", listener.Addr().String(), "version", info.Version,
		"allowed_uids", cfg.allowlist.UIDs, "allowed_gids", cfg.allowlist.GIDs, "allowed_peers", peerList(cfg.allowlist.Peers))
	return lifecycle.Serve(ctx, srv, listener, lifecycle.Options{
		Timeout:    lifecycle.ShutdownTimeout,
		OnShutdown: func() { slog.Info("nodekeep-agent shutting down") },
	})
}
