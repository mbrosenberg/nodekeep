package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/envflag"
	"github.com/mbrosenberg/nodekeep/internal/server/httpapi"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/session"
)

const defaultDatabase = "/var/lib/nodekeep/nodekeep.db"

type config struct {
	listen          string
	publicURL       string
	database        string
	agentSocket     string
	launcherConfig  string
	drainDelay      time.Duration
	sessionLifetime time.Duration
	stepUpWindow    time.Duration
	insecureCookies bool
	demo            bool
	showVersion     bool
	verifyAudit     bool

	issuer           string
	clientID         string
	clientSecretFile string
	clientSecret     string
	scopes           string
	groupsClaim      string
	adminGroup       string
}

func parseConfig(args []string) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("nodekeep-server", flag.ContinueOnError)
	flags.StringVar(&cfg.listen, "listen", "127.0.0.1:8080", "TCP address to listen on")
	flags.StringVar(&cfg.publicURL, "public-url", "", "URL under which browsers reach this server, for example https://nodekeep.home.example.dev")
	flags.StringVar(&cfg.database, "database", "", "path of the SQLite database (default "+defaultDatabase+")")
	flags.StringVar(&cfg.agentSocket, "agent-socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent")
	flags.StringVar(&cfg.launcherConfig, "launcher-config", "", "JSON file that lists the applications on the launcher")
	flags.DurationVar(&cfg.drainDelay, "drain-delay", 0, "how long to keep serving after a shutdown signal while /healthz reports 503; set it to the health check interval of the reverse proxy")
	flags.DurationVar(&cfg.sessionLifetime, "session-lifetime", session.DefaultLifetime, "time after which users must sign in again")
	flags.DurationVar(&cfg.stepUpWindow, "step-up-window", httpapi.DefaultStepUpWindow, "how long administrators may change secrets, apply host updates, and apply the host baseline after they have confirmed their identity")
	flags.BoolVar(&cfg.insecureCookies, "insecure-cookies", false, "allow sign-in over plain HTTP; for local development only")
	flags.BoolVar(&cfg.demo, "demo", false, "serve synthetic data without authentication; also set by NODEKEEP_DEMO_MODE")
	flags.StringVar(&cfg.issuer, "oidc-issuer", "", "issuer URL of the OIDC provider")
	flags.StringVar(&cfg.clientID, "oidc-client-id", "", "client ID registered at the OIDC provider")
	flags.StringVar(&cfg.clientSecretFile, "oidc-client-secret-file", "", "file with the client secret; NODEKEEP_OIDC_CLIENT_SECRET holds the secret itself; public clients need neither")
	flags.StringVar(&cfg.scopes, "oidc-scopes", "openid profile email groups", "scopes to request, separated by spaces")
	flags.StringVar(&cfg.groupsClaim, "oidc-groups-claim", "groups", "claim that lists the user's groups")
	flags.StringVar(&cfg.adminGroup, "oidc-admin-group", rbac.DefaultAdminGroup, "group whose members are administrators")
	flags.BoolVar(&cfg.verifyAudit, "verify-audit", false, "verify the hash chain of the audit log in the database, and exit; the server may be running")
	flags.BoolVar(&cfg.showVersion, "version", false, "print version information and exit")
	// Deployments often keep the version to install in NODEKEEP_VERSION.
	if err := envflag.Parse(flags, args, "NODEKEEP_", map[string]string{"demo": "NODEKEEP_DEMO_MODE", "version": "", "verify-audit": ""}); err != nil {
		return config{}, err
	}
	if cfg.showVersion {
		return cfg, nil
	}
	if cfg.verifyAudit {
		cfg.database = cmp.Or(cfg.database, defaultDatabase)
		return cfg, nil
	}
	return cfg, cfg.complete()
}

// complete validates the configuration and fills in what depends on the mode.
func (c *config) complete() error {
	if c.drainDelay < 0 || c.sessionLifetime < time.Minute {
		return errors.New("--drain-delay must not be negative, and --session-lifetime must be at least one minute")
	}
	if c.stepUpWindow < time.Minute || c.stepUpWindow > time.Hour {
		return errors.New("--step-up-window must be between one minute and one hour")
	}
	if c.insecureCookies && !c.demo && !isLoopback(c.listen) {
		return errors.New("--insecure-cookies requires a loopback address in --listen, or --demo")
	}
	// Without the flag, the session cookie has the Secure attribute and the __Host-
	// prefix, which a site that browsers reach over HTTPS must not lose.
	if public, err := url.Parse(c.publicURL); c.insecureCookies && err == nil && strings.EqualFold(public.Scheme, "https") {
		return errors.New("--insecure-cookies cannot be combined with an https address in --public-url")
	}
	if c.demo {
		if c.issuer != "" || c.clientID != "" {
			return errors.New("--demo disables authentication and cannot be combined with OIDC settings")
		}
		if c.database != "" || c.launcherConfig != "" {
			return errors.New("--demo keeps synthetic data in memory and cannot be combined with --database or --launcher-config")
		}
		return nil
	}

	if c.issuer == "" || c.clientID == "" || c.publicURL == "" {
		return errors.New("no way to sign in is configured: set --oidc-issuer, --oidc-client-id, and --public-url, or use --demo to explore Nodekeep with synthetic data")
	}
	if c.database == "" {
		c.database = defaultDatabase
	}
	if c.adminGroup == "" || c.groupsClaim == "" {
		return errors.New("--oidc-admin-group and --oidc-groups-claim must not be empty")
	}
	if !slices.Contains(strings.Fields(c.scopes), "openid") {
		return errors.New("--oidc-scopes must contain openid")
	}
	for name, value := range map[string]string{"--public-url": c.publicURL, "--oidc-issuer": c.issuer} {
		if err := validateURL(value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	public, _ := url.Parse(c.publicURL)
	if strings.Trim(public.Path, "/") != "" {
		return errors.New("--public-url must not contain a path")
	}
	if public.Scheme == "http" && !c.insecureCookies {
		return errors.New("--public-url with http also requires --insecure-cookies")
	}
	return c.readClientSecret()
}

func (c *config) readClientSecret() error {
	c.clientSecret = os.Getenv("NODEKEEP_OIDC_CLIENT_SECRET")
	if c.clientSecretFile == "" {
		return nil
	}
	if c.clientSecret != "" {
		return errors.New("set either --oidc-client-secret-file or NODEKEEP_OIDC_CLIENT_SECRET, not both")
	}
	data, err := os.ReadFile(c.clientSecretFile)
	if err != nil {
		return fmt.Errorf("read OIDC client secret: %w", err)
	}
	if c.clientSecret = strings.TrimSpace(string(data)); c.clientSecret == "" {
		return fmt.Errorf("OIDC client secret file %s is empty", c.clientSecretFile)
	}
	return nil
}

// origin returns the origin of the public URL, or an empty string.
func (c *config) origin() string {
	public, err := url.Parse(c.publicURL)
	if err != nil || public.Host == "" {
		return ""
	}
	return public.Scheme + "://" + public.Host
}

// validateURL accepts HTTPS, and plain HTTP to the local host only.
func validateURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return err
	}
	if parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("must be an absolute URL without credentials, query, or fragment")
	}
	if parsed.Scheme == "https" || (parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname())) {
		return nil
	}
	return errors.New("must use https unless it refers to localhost")
}

func isLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	return err == nil && isLoopbackHost(host)
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}
