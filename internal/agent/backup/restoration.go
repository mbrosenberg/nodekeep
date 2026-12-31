package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
)

// Restoration is what a node remembers of its restoration until all of it is back, so that
// another attempt goes on where the last one has stopped. It is a file, because the database
// itself comes from the backup.
type Restoration struct {
	// Key is the hash of the recovery key that root has entered. The backups can have several,
	// so it can be another one than the node has now.
	Key string `json:"key"`
	// Until is the time of the newest backup at the beginning. Later ones are from this node,
	// which did not have everything yet.
	Until time.Time `json:"until"`
	// Data are the apps whose data is back, and Apps those that also run again.
	Data []string `json:"data,omitempty"`
	Apps []string `json:"apps,omitempty"`
}

func (b *Backups) restorationFile() string {
	return filepath.Join(b.Platform.Dir, "restoration.json")
}

// Restoration returns the restoration of the node that has not ended, or nil.
func (b *Backups) Restoration() (*Restoration, error) {
	content, err := os.ReadFile(b.restorationFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	restoration := &Restoration{}
	if err := json.Unmarshal(content, restoration); err != nil {
		return nil, fault.Newf("The file %s is damaged: %w", b.restorationFile(), err)
	}
	return restoration, nil
}

// SaveRestoration remembers how far the restoration of the node is, also after a power failure.
func (b *Backups) SaveRestoration(ctx context.Context, restoration *Restoration) error {
	// What it says is done must not get lost.
	if err := b.Store.Sync(ctx); err != nil {
		return err
	}
	content, err := json.Marshal(restoration)
	if err != nil {
		return err
	}
	return atomicfile.Write(b.restorationFile(), string(content)+"\n", 0o600)
}

// AppRestored remembers that somebody has brought an app back on its own while the restoration of
// the node has not ended. at is the time of the backup. One that was made since the beginning
// may have only a part of the data.
func (b *Backups) AppRestored(ctx context.Context, name string, at time.Time) error {
	restoration, err := b.Restoration()
	if err != nil || restoration == nil || at.After(restoration.Until) || slices.Contains(restoration.Apps, name) {
		return err
	}
	restoration.Apps = append(restoration.Apps, name)
	return b.SaveRestoration(ctx, restoration)
}

// EndRestoration forgets the restoration of the node, if there is one. Nothing goes on after
// that, so all that it has stored has to be on the disk.
func (b *Backups) EndRestoration(ctx context.Context) error {
	if err := b.Store.Sync(ctx); err != nil {
		return err
	}
	if err := os.Remove(b.restorationFile()); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// CanRestoreNode returns an error if a restoration of the node with a recovery key can neither
// begin nor go on. goesOn tells that the settings are back already.
func (b *Backups) CanRestoreNode(ctx context.Context, key string) (goesOn bool, err error) {
	if _, err := b.Platform.Settings(ctx); errors.Is(err, platform.ErrNoSettings) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	restoration, err := b.Restoration()
	if err != nil {
		return false, err
	}
	if restoration == nil {
		return false, fault.New("This node is set up already. Restore single apps in its web interface.")
	}
	own, err := b.Platform.RecoveryKey()
	if err != nil {
		return false, err
	}
	if key = strings.TrimSpace(key); key != own && hashOf(key) != restoration.Key {
		return false, fault.New("The restoration of this node has begun with another recovery key. Enter that one to go on.")
	}
	return true, nil
}

func hashOf(key string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key)))
	return hex.EncodeToString(sum[:])
}

// Has reports whether the data of an app is back, and whether the app also runs again.
func (r *Restoration) Has(app string) (data, all bool) {
	return slices.Contains(r.Data, app), slices.Contains(r.Apps, app)
}
