package platform

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
)

const (
	// ClientID identifies Nodekeep at Pocket ID.
	ClientID = "nodekeep"
	// AdminGroup has the people who can change the node.
	AdminGroup = "nodekeep-admins"
	// SetupLifetime is how long a link works that lets someone add a passkey.
	SetupLifetime = 24 * time.Hour
)

func randomBytes(size int) []byte {
	data := make([]byte, size)
	_, _ = rand.Read(data) // never fails
	return data
}

// RandomSecret returns a value that nobody can guess.
func RandomSecret() string { return hex.EncodeToString(randomBytes(24)) }

// unsealKey creates the key that opens OpenBao. It never replaces the key of existing
// data, which nobody could read any more.
func (p *Platform) unsealKey() error {
	path := filepath.Join(p.keys(), "unseal.key")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if entries, err := os.ReadDir(filepath.Join(p.data(OpenBao), "storage")); err == nil && len(entries) > 0 {
		return errors.New(path + " is missing, and OpenBao has data that needs it; restore the key from a backup")
	}
	if err := os.MkdirAll(p.keys(), 0o700); err != nil {
		return err
	}
	temporary := path + ".new"
	if err := os.WriteFile(temporary, randomBytes(32), 0o400); err != nil {
		return err
	}
	return errors.Join(owner.Set(temporary, openbaoUID, openbaoUID), os.Rename(temporary, path))
}

// SetUpVault starts OpenBao, and prepares it if it is new.
func (p *Platform) SetUpVault(ctx context.Context, log func(string)) error {
	rootFile := filepath.Join(p.keys(), "root-token")
	root, _ := os.ReadFile(rootFile) // left by an attempt that stopped halfway
	// As long as the root token is there, it may still have to be revoked.
	if len(root) == 0 && p.Vault.Ready(ctx) == nil {
		return p.Deploy(ctx, OpenBao, log)
	}
	if err := p.start(ctx, OpenBao, log); err != nil {
		return err
	}
	// It counts as unhealthy until it is initialized, so ask it directly.
	status, err := p.vaultStatus(ctx, func(vault.Status) bool { return true })
	if err != nil {
		return err
	}
	if !status.Initialized {
		token, recovery, err := p.Vault.Initialize(ctx)
		if err != nil {
			return err
		}
		root = []byte(token)
		if err := errors.Join(os.WriteFile(rootFile, root, 0o600), os.WriteFile(filepath.Join(p.keys(), "recovery.key"), []byte(recovery+"\n"), 0o600)); err != nil {
			return err
		}
	}
	// Docker may still call it unhealthy from the time before it was initialized.
	if _, err := p.vaultStatus(ctx, func(s vault.Status) bool { return s.Initialized && !s.Sealed && !s.Standby }); err != nil {
		return err
	}
	if len(root) == 0 {
		return p.Vault.Ready(ctx)
	}
	if err := p.Vault.Configure(ctx, string(root)); err != nil {
		// OpenBao denies a token that an earlier attempt has revoked already.
		if !errors.Is(err, vault.ErrDenied) || p.Vault.Ready(ctx) != nil {
			return err
		}
	}
	return os.Remove(rootFile)
}

// vaultStatus asks OpenBao for its state until it is as wanted.
func (p *Platform) vaultStatus(ctx context.Context, wanted func(vault.Status) bool) (vault.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	for {
		status, err := p.Vault.Status(ctx)
		if err == nil && wanted(status) {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return vault.Status{}, cmp.Or(err, vault.ErrSealed)
		case <-time.After(time.Second):
		}
	}
}

func (p *Platform) pocketIDValues(ctx context.Context) (map[string]string, error) {
	return p.Vault.Ensure(ctx, vault.Service(PocketID), map[string]func() string{
		"ENCRYPTION_KEY": func() string { return base64.StdEncoding.EncodeToString(randomBytes(32)) },
		"API_KEY":        RandomSecret,
	})
}

// SetUpSignIn prepares Pocket ID for Nodekeep.
func (p *Platform) SetUpSignIn(ctx context.Context) error {
	settings, err := p.Settings(ctx)
	if err != nil {
		return err
	}
	if err := p.People.Configure(ctx); err != nil {
		return err
	}
	if err := p.People.SaveApp(ctx, pocketid.App{ID: ClientID, Name: "Nodekeep", CallbackURL: settings.URL() + "/auth/callback", LaunchURL: settings.URL()}); err != nil {
		return err
	}
	_, err = p.adminGroup(ctx)
	return err
}

func (p *Platform) adminGroup(ctx context.Context) (pocketid.Group, error) {
	groups, err := p.People.Groups(ctx)
	if err != nil {
		return pocketid.Group{}, err
	}
	for _, group := range groups {
		if group.Name == AdminGroup {
			return group, nil
		}
	}
	return p.People.CreateGroup(ctx, AdminGroup, "Administrators")
}

// AddFirstAdmin creates the first person if there is nobody yet, and returns a link with
// which an administrator without a passkey can add one. It returns no link if every
// administrator has a passkey.
func (p *Platform) AddFirstAdmin(ctx context.Context, name string) (link string, err error) {
	settings, err := p.Settings(ctx)
	if err != nil {
		return "", err
	}
	group, err := p.adminGroup(ctx)
	if err != nil {
		return "", err
	}
	if len(group.Users) == 0 {
		user, err := p.People.CreateUser(ctx, pocketid.User{Username: Username(name), DisplayName: name}, []string{group.ID})
		if err != nil {
			return "", err
		}
		return p.SetupLink(ctx, settings, user.ID)
	}
	for _, user := range group.Users {
		passkeys, err := p.People.Passkeys(ctx, user.ID)
		if err != nil {
			return "", err
		}
		if len(passkeys) == 0 && !user.Disabled {
			return p.SetupLink(ctx, settings, user.ID)
		}
	}
	return "", nil
}

// SetupLink returns a link that lets a person add a passkey. It works once.
func (p *Platform) SetupLink(ctx context.Context, settings Settings, userID string) (string, error) {
	code, err := p.People.SetupCode(ctx, userID, SetupLifetime)
	if err != nil {
		return "", err
	}
	return settings.Issuer() + pocketid.SetupPath(code), nil
}

// Username makes a user name for Pocket ID from the name of a person.
func Username(name string) string {
	var username []rune
	for _, r := range name {
		switch {
		case r >= 'A' && r <= 'Z':
			username = append(username, r+'a'-'A')
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			username = append(username, r)
		case len(username) > 0 && username[len(username)-1] != '-':
			username = append(username, '-')
		}
	}
	for len(username) > 0 && username[len(username)-1] == '-' {
		username = username[:len(username)-1]
	}
	if len(username) == 0 {
		return "user-" + RandomSecret()[:6]
	}
	// Pocket ID refuses a name that ends with a dash.
	return strings.TrimRight(string(username[:min(len(username), 40)]), "-")
}

// RecoveryKey returns the key that opens the backups, and OpenBao on another node.
func (p *Platform) RecoveryKey() (string, error) {
	key, err := os.ReadFile(filepath.Join(p.keys(), "recovery.key"))
	return strings.TrimSpace(string(key)), err
}

// VaultLog is the file in which OpenBao records every request.
func (p *Platform) VaultLog() string { return filepath.Join(p.data(OpenBao), "audit", "audit.log") }

// OldVaultLog is the file with the requests before those in VaultLog.
func (p *Platform) OldVaultLog() string { return p.VaultLog() + ".1" }

// maxVaultLog is how large the log of OpenBao gets before a new one begins.
const maxVaultLog = 20 << 20

// RotateVaultLog begins a new log if the current one has become too large. OpenBao
// refuses every request if it cannot write its log, so the disk must never be full of it.
func (p *Platform) RotateVaultLog(ctx context.Context) error {
	info, err := os.Stat(p.VaultLog())
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.Size() < maxVaultLog {
		return nil
	}
	if err != nil {
		return err
	}
	container, err := p.Docker.Named(ctx, OpenBao)
	if err != nil {
		return err
	}
	if err := os.Rename(p.VaultLog(), p.OldVaultLog()); err != nil {
		return err
	}
	// OpenBao opens its log again after this signal.
	return p.Docker.Signal(ctx, container.ID, "SIGHUP")
}
