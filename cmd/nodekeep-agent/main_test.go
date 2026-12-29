package main

import (
	"os"
	"slices"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent"
)

func TestParseConfig(t *testing.T) {
	own := uint32(os.Getuid())
	t.Setenv("NODEKEEP_AGENT_ALLOWED_GID", "2000")
	t.Setenv("NODEKEEP_AGENT_VERSION", "1.2.3") // not a setting

	cfg, err := parseConfig([]string{"--allowed-uid", "65532, 1234", "--allowed-uid", "5"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []uint32{65532, 1234, 5, own}; !slices.Equal(cfg.allowlist.UIDs, want) {
		t.Errorf("UIDs = %v, want %v", cfg.allowlist.UIDs, want)
	}
	if want := []uint32{2000}; !slices.Equal(cfg.allowlist.GIDs, want) {
		t.Errorf("GIDs = %v, want %v", cfg.allowlist.GIDs, want)
	}

	if len(cfg.allowlist.Peers) != 0 {
		t.Errorf("peers = %v, want none", cfg.allowlist.Peers)
	}
	t.Setenv("NODEKEEP_AGENT_ALLOWED_PEER", "65532:994, 1001:1001")
	if cfg, err = parseConfig(nil); err != nil || !slices.Equal(cfg.allowlist.Peers, []agent.PeerID{{UID: 65532, GID: 994}, {UID: 1001, GID: 1001}}) {
		t.Errorf("peers = %v, %v", cfg.allowlist.Peers, err)
	}
	if got := peerList(cfg.allowlist.Peers); !slices.Equal(got, []string{"65532:994", "1001:1001"}) {
		t.Errorf("peerList() = %v", got)
	}
	// A pair does not admit the user with any group, as --allowed-uid would.
	if !slices.Equal(cfg.allowlist.UIDs, []uint32{own}) {
		t.Errorf("UIDs = %v, want the agent's own user alone", cfg.allowlist.UIDs)
	}
	t.Setenv("NODEKEEP_AGENT_ALLOWED_PEER", "")
	for _, value := range []string{"65532", "65532:", "nodekeep:nodekeep", "65532:994:1"} {
		if _, err := parseConfig([]string{"--allowed-peer", value}); err == nil {
			t.Errorf("--allowed-peer %q was accepted", value)
		}
	}

	if cfg.configRepo != "" || cfg.configBranch != "main" {
		t.Errorf("configuration repository = %q on branch %q, want none on main", cfg.configRepo, cfg.configBranch)
	}
	t.Setenv("NODEKEEP_AGENT_CONFIG_REPO", "/srv/nodekeep-config")
	if cfg, err = parseConfig([]string{"--config-branch", "production"}); err != nil || cfg.configRepo != "/srv/nodekeep-config" || cfg.configBranch != "production" {
		t.Errorf("configuration repository = %q on branch %q, %v", cfg.configRepo, cfg.configBranch, err)
	}

	// Off by default. The variable has a name of its own, without AGENT.
	if len(cfg.envFileDirs) != 0 {
		t.Errorf("directories for env_file = %q, want none", cfg.envFileDirs)
	}
	t.Setenv("NODEKEEP_ENV_FILE_DIR", "/srv/env, /etc/stacks/env")
	if cfg, err = parseConfig(nil); err != nil || !slices.Equal(cfg.envFileDirs, []string{"/srv/env", "/etc/stacks/env"}) {
		t.Errorf("directories for env_file = %q, %v", cfg.envFileDirs, err)
	}
	if cfg, err = parseConfig([]string{"--env-file-dir", "/a", "--env-file-dir", "/b,/c"}); err != nil || !slices.Equal(cfg.envFileDirs, []string{"/a", "/b", "/c"}) {
		t.Errorf("directories for env_file = %q, %v; want those of the flags alone", cfg.envFileDirs, err)
	}
	t.Setenv("NODEKEEP_AGENT_CONFIG_REPO", "")
	if _, err := parseConfig(nil); err == nil {
		t.Error("a directory for env_file without a configuration repository was accepted")
	}
	t.Setenv("NODEKEEP_ENV_FILE_DIR", "")

	t.Setenv("NODEKEEP_AGENT_OPENBAO_ADDR", "unix:///run/openbao/openbao.sock")
	if cfg, err = parseConfig([]string{"--openbao-token-file", "/etc/nodekeep/openbao-token"}); err != nil || cfg.openbao.Address != "unix:///run/openbao/openbao.sock" || cfg.openbao.TokenFile != "/etc/nodekeep/openbao-token" {
		t.Errorf("OpenBao = %+v, %v", cfg.openbao, err)
	}
	t.Setenv("NODEKEEP_AGENT_OPENBAO_ADDR", "")

	t.Setenv("NODEKEEP_AGENT_RESTIC_REPOSITORY", "rest:https://backup.example.net/node")
	t.Setenv("NODEKEEP_AGENT_BACKUP_SCHEDULE", "Daily at 03:00")
	if cfg, err = parseConfig([]string{"--restic-password-file", "/etc/nodekeep/restic-password", "--backup-paths", "/srv/stacks, /etc", "--cache-dir", "/var/cache/nodekeep"}); err != nil ||
		cfg.backup.Repository != "rest:https://backup.example.net/node" || !slices.Equal(cfg.backup.Paths, []string{"/srv/stacks", "/etc"}) ||
		cfg.backup.TestDir != "/var/tmp" || cfg.backup.CacheDir != "/var/cache/nodekeep" || cfg.backup.Schedule != "Daily at 03:00" {
		t.Errorf("backups = %+v, %v", cfg.backup, err)
	}
	t.Setenv("NODEKEEP_AGENT_RESTIC_REPOSITORY", "")
	t.Setenv("NODEKEEP_AGENT_BACKUP_SCHEDULE", "")

	if cfg.baseline.Dir != "" || cfg.baseline.Playbook != "site.yml" {
		t.Errorf("baseline = %+v, want none", cfg.baseline)
	}
	t.Setenv("NODEKEEP_AGENT_BASELINE_DIR", "/etc/nodekeep/baseline")
	if cfg, err = parseConfig([]string{"--baseline-playbook", "host.yml"}); err != nil || cfg.baseline.Dir != "/etc/nodekeep/baseline" || cfg.baseline.Playbook != "host.yml" {
		t.Errorf("baseline = %+v, %v", cfg.baseline, err)
	}

	// What reaches further than the sandbox is off until somebody asks for it. The
	// questions to registries and to GitHub are on, and wait for network access.
	if cfg.secretsDir != "" || cfg.controlNetwork != "nodekeep-control" || cfg.scanHost || !cfg.imageUpdates || !cfg.releaseCheck || cfg.firewall || cfg.upgradeScript != "" || cfg.stateDir != "" {
		t.Errorf("defaults = %+v", cfg)
	}
	t.Setenv("NODEKEEP_AGENT_SECRETS_DIR", "/run/nodekeep/secrets")
	t.Setenv("NODEKEEP_AGENT_FIREWALL", "true")
	t.Setenv("NODEKEEP_AGENT_IMAGE_UPDATE_CHECK", "false")
	t.Setenv("NODEKEEP_AGENT_STATE_DIR", "/var/lib/nodekeep-agent")
	if cfg, err = parseConfig([]string{"--upgrade-script", "/usr/local/share/nodekeep/upgrade.sh", "--scan-host", "--release-check=false", "--control-network", ""}); err != nil ||
		cfg.secretsDir != "/run/nodekeep/secrets" || !cfg.firewall || cfg.imageUpdates || cfg.releaseCheck || !cfg.scanHost || cfg.controlNetwork != "" ||
		cfg.upgradeScript != "/usr/local/share/nodekeep/upgrade.sh" || cfg.stateDir != "/var/lib/nodekeep-agent" {
		t.Errorf("settings = %+v, %v", cfg, err)
	}
	for _, name := range []string{"SECRETS_DIR", "FIREWALL", "IMAGE_UPDATE_CHECK", "STATE_DIR"} {
		t.Setenv("NODEKEEP_AGENT_"+name, "")
	}
	for _, args := range [][]string{
		{"--secrets-dir", "run/secrets"}, {"--secrets-dir", "/run/nodekeep/../secrets"}, {"--upgrade-script", "upgrade.sh", "--state-dir", "/var/lib/nodekeep-agent"},
		{"--upgrade-script", "/usr/local/share/nodekeep/upgrade.sh"}, {"--state-dir", "/var/lib/nodekeep-agent/"}, {"--control-network", "a b"}, {"--control-network", "-host"}, {"--firewall=perhaps"},
	} {
		if _, err := parseConfig(args); err == nil {
			t.Errorf("parseConfig(%q) = nil error, want an error", args)
		}
	}

	for _, args := range [][]string{{"--backup-paths", "/srv"}, {"--restore-test-schedule", "Sundays"}, {"--openbao-token-file", "/etc/nodekeep/openbao-token"}, {"--allowed-uid", "root"}, {"--allowed-uid", "-1"}, {"--allowed-uid", ""}, {"extra"}} {
		if _, err := parseConfig(args); err == nil {
			t.Errorf("parseConfig(%q) = nil error, want an error", args)
		}
	}
}
