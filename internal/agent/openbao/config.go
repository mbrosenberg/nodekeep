package openbao

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// maxCredentialBytes bounds the credentials file.
	maxCredentialBytes = 16 << 10
	// renewBefore is how long before its end a token is replaced.
	renewBefore = 30 * time.Second
)

// Config tells how to reach OpenBao. Exactly one of the credential files is set.
type Config struct {
	// Address is https://host:port, http://localhost:port, or unix:///path.
	Address string
	// CAFile contains the certificates that TLS connections trust instead of
	// those of the system.
	CAFile string
	// TokenFile contains a token. It is read for each request, so that another
	// program can replace the token.
	TokenFile string
	// AppRoleFile contains {"role_id": "...", "secret_id": "..."}.
	AppRoleFile string
}

// New returns a client. It reads the credentials once to report mistakes early,
// but does not contact OpenBao. A token file may appear later.
func New(cfg Config) (*Client, error) {
	transport := &http.Transport{
		// No proxy: the token must not reach another program.
		Proxy:                  nil,
		DialContext:            (&net.Dialer{Timeout: requestTimeout}).DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    requestTimeout,
		MaxIdleConns:           4,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	base, socket, err := parseAddress(cfg.Address)
	if err != nil {
		return nil, err
	}
	if socket != "" {
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: requestTimeout}).DialContext(ctx, "unix", socket)
		}
	}
	if cfg.CAFile != "" {
		if !strings.HasPrefix(base, "https://") {
			return nil, errors.New("a CA file requires an https address")
		}
		data, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("CA file %s contains no certificate", cfg.CAFile)
		}
		transport.TLSClientConfig.RootCAs = pool
	}

	client := &Client{base: base, login: credentials{tokenFile: cfg.TokenFile, appRoleFile: cfg.AppRoleFile}, http: &http.Client{
		Transport: transport,
		Timeout:   requestTimeout,
		// A redirect could send the token and the secret to another server.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	switch {
	case (cfg.TokenFile == "") == (cfg.AppRoleFile == ""):
		return nil, errors.New("either a token file or an AppRole file is required")
	case cfg.TokenFile != "":
		// The program that writes the file may not have started yet, or may be
		// waiting until OpenBao is unsealed. The rest of the agent must work anyway.
		if _, err = readToken(cfg.TokenFile); errors.Is(err, fs.ErrNotExist) {
			slog.Warn("the OpenBao token file does not exist yet", "path", cfg.TokenFile)
			err = nil
		}
	default:
		_, err = readAppRole(cfg.AppRoleFile)
	}
	if err != nil {
		return nil, err
	}
	return client, nil
}

// parseAddress returns the URL that paths are appended to, and the Unix socket to
// connect to, if there is one. Plain HTTP is limited to this host.
func parseAddress(address string) (base, socket string, err error) {
	errInvalid := errors.New("the address of OpenBao must be https://host:port, http://localhost:port, or unix:///path, without credentials or a path on the server")
	parsed, err := url.Parse(address)
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", errInvalid
	}
	if parsed.Scheme == "unix" {
		if parsed.Host != "" || !filepath.IsAbs(parsed.Path) {
			return "", "", errInvalid
		}
		return "http://openbao", parsed.Path, nil
	}
	if parsed.Hostname() == "" || strings.Trim(parsed.Path, "/") != "" {
		return "", "", errInvalid
	}
	ip := net.ParseIP(parsed.Hostname())
	local := parsed.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !local) {
		return "", "", errInvalid
	}
	return parsed.Scheme + "://" + parsed.Host, "", nil
}

// readPrivate reads a file that only root, or the user of this process, can read
// or replace. Errors contain its path, but none of its content.
func readPrivate(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read OpenBao credentials: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("read OpenBao credentials: %w", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || (owner.Uid != 0 && int(owner.Uid) != os.Geteuid()) || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must be a regular file that belongs to root and that nobody else can access (mode 0600 or 0400)", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxCredentialBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read OpenBao credentials: %w", err)
	}
	if len(data) > maxCredentialBytes {
		return nil, fmt.Errorf("%s is too large", path)
	}
	return data, nil
}

func readToken(path string) (string, error) {
	data, err := readPrivate(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	// Other characters cannot be part of a header.
	if token == "" || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("%s does not contain a token", path)
	}
	return token, nil
}

type appRole struct {
	RoleID   string `json:"role_id"`
	SecretID string `json:"secret_id"`
}

func readAppRole(path string) (appRole, error) {
	data, err := readPrivate(path)
	if err != nil {
		return appRole{}, err
	}
	var role appRole
	if json.Unmarshal(data, &role) != nil || role.RoleID == "" || role.SecretID == "" {
		return appRole{}, fmt.Errorf(`%s must contain {"role_id": "...", "secret_id": "..."}`, path)
	}
	return role, nil
}

// credentials provide the token for requests.
type credentials struct {
	tokenFile, appRoleFile string

	mu      sync.Mutex
	current string    // from the last AppRole login
	ends    time.Time // zero if it does not end
}

// token returns a token. It is reused if an earlier request may have used it as
// well. The one given as rejected is not returned again.
func (c *Client) token(ctx context.Context, rejected string) (token string, reused bool, err error) {
	login := &c.login
	if login.tokenFile != "" {
		if token, err = readToken(login.tokenFile); err != nil {
			return "", false, ErrCredentials
		}
		return token, false, nil
	}

	login.mu.Lock()
	defer login.mu.Unlock()
	if login.current != "" && login.current != rejected && (login.ends.IsZero() || time.Now().Before(login.ends)) {
		return login.current, true, nil
	}
	login.current = ""
	role, err := readAppRole(login.appRoleFile)
	if err != nil {
		return "", false, ErrCredentials
	}
	resp, err := c.send(ctx, http.MethodPost, "auth/approle/login", "", role)
	switch {
	case err != nil:
		return "", false, err
	case resp.status >= 500:
		// The credentials are not to blame.
		return "", false, resp.failure()
	}
	var result struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int64  `json:"lease_duration"`
		} `json:"auth"`
	}
	if resp.status != http.StatusOK || json.Unmarshal(resp.body, &result) != nil || result.Auth.ClientToken == "" {
		return "", false, ErrCredentials
	}
	login.current, login.ends = result.Auth.ClientToken, time.Time{}
	if lease := time.Duration(result.Auth.LeaseDuration) * time.Second; lease > 0 {
		login.ends = time.Now().Add(max(lease-renewBefore, lease/2))
	}
	return login.current, false, nil
}
