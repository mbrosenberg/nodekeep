package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseConfig(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oidc := []string{"--oidc-issuer", "https://id.home.example.dev", "--oidc-client-id", "nodekeep", "--public-url", "https://node.home.example.dev"}
	with := func(args ...string) []string { return append(args, oidc...) }

	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string // empty if valid
	}{
		{"nothing configured", nil, nil, "no way to sign in"},
		{"incomplete OIDC", oidc[:4], nil, "no way to sign in"},
		{"demo flag", []string{"--demo"}, nil, ""},
		{"demo variable", nil, map[string]string{"NODEKEEP_DEMO_MODE": "true"}, ""},
		{"demo disabled by variable", nil, map[string]string{"NODEKEEP_DEMO_MODE": "false"}, "no way to sign in"},
		{"invalid demo variable", nil, map[string]string{"NODEKEEP_DEMO_MODE": "maybe"}, "NODEKEEP_DEMO_MODE"},
		{"demo and OIDC", with("--demo"), nil, "cannot be combined"},
		{"demo and database", []string{"--demo", "--database", "x.db"}, nil, "cannot be combined"},
		{"OIDC", oidc, nil, ""},
		{"OIDC from environment", oidc[:4], map[string]string{"NODEKEEP_PUBLIC_URL": "https://node.home.example.dev"}, ""},
		{"secret file", with("--oidc-client-secret-file", secret), nil, ""},
		{"two secrets", with("--oidc-client-secret-file", secret), map[string]string{"NODEKEEP_OIDC_CLIENT_SECRET": "x"}, "not both"},
		{"missing secret file", with("--oidc-client-secret-file", secret+"x"), nil, "read OIDC client secret"},
		{"insecure issuer", append(oidc[2:6:6], "--oidc-issuer", "http://id.home.example.dev"), nil, "must use https"},
		{"local development", append(oidc[:4:4], "--public-url", "http://localhost:8080", "--insecure-cookies"), nil, ""},
		{"plain HTTP without consent", append(oidc[:4:4], "--public-url", "http://localhost:8080"), nil, "--insecure-cookies"},
		{"insecure cookies on the network", with("--insecure-cookies", "--listen", ":8080"), nil, "loopback"},
		{"insecure cookies for an HTTPS site", with("--insecure-cookies"), nil, "https address"},
		{"insecure cookies for an HTTPS demo", []string{"--demo", "--insecure-cookies", "--public-url", "HTTPS://demo.example.dev"}, nil, "https address"},
		{"insecure cookies for a demo", []string{"--demo", "--insecure-cookies", "--listen", ":8080"}, nil, ""},
		{"public URL with path", append(oidc[:4:4], "--public-url", "https://home.example.dev/nodekeep"), nil, "path"},
		{"scopes without openid", with("--oidc-scopes", "profile"), nil, "openid"},
		{"step-up window", with("--step-up-window", "10m"), nil, ""},
		{"short step-up window", with("--step-up-window", "10s"), nil, "--step-up-window"},
		{"long step-up window", with("--step-up-window", "24h"), nil, "--step-up-window"},
		{"unrelated version variable", []string{"--demo"}, map[string]string{"NODEKEEP_VERSION": "1.2.3"}, ""},
		{"extra argument", []string{"--demo", "extra"}, nil, "unexpected argument"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			cfg, err := parseConfig(tt.args)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("parseConfig() = %v, want an error with %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConfig() = %v", err)
			}
			if cfg.clientSecretFile != "" && cfg.clientSecret != "s3cret" {
				t.Errorf("client secret = %q", cfg.clientSecret)
			}
			if !cfg.demo && cfg.database != defaultDatabase {
				t.Errorf("database = %q", cfg.database)
			}
		})
	}
}
