package main

import (
	"os"
	"slices"
	"testing"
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

	if cfg.configRepo != "" || cfg.configBranch != "main" {
		t.Errorf("configuration repository = %q on branch %q, want none on main", cfg.configRepo, cfg.configBranch)
	}
	t.Setenv("NODEKEEP_AGENT_CONFIG_REPO", "/srv/nodekeep-config")
	if cfg, err = parseConfig([]string{"--config-branch", "production"}); err != nil || cfg.configRepo != "/srv/nodekeep-config" || cfg.configBranch != "production" {
		t.Errorf("configuration repository = %q on branch %q, %v", cfg.configRepo, cfg.configBranch, err)
	}

	t.Setenv("NODEKEEP_AGENT_OPENBAO_ADDR", "unix:///run/openbao/openbao.sock")
	if cfg, err = parseConfig([]string{"--openbao-token-file", "/etc/nodekeep/openbao-token"}); err != nil || cfg.openbao.Address != "unix:///run/openbao/openbao.sock" || cfg.openbao.TokenFile != "/etc/nodekeep/openbao-token" {
		t.Errorf("OpenBao = %+v, %v", cfg.openbao, err)
	}
	t.Setenv("NODEKEEP_AGENT_OPENBAO_ADDR", "")

	for _, args := range [][]string{{"--openbao-token-file", "/etc/nodekeep/openbao-token"}, {"--allowed-uid", "root"}, {"--allowed-uid", "-1"}, {"--allowed-uid", ""}, {"extra"}} {
		if _, err := parseConfig(args); err == nil {
			t.Errorf("parseConfig(%q) = nil error, want an error", args)
		}
	}
}
