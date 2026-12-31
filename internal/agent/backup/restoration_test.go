package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// TestCanRestoreNode lets a restoration begin only on a node that nobody has set up, and go on
// only with a key that belongs to it.
func TestCanRestoreNode(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "nodekeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	b := &Backups{Store: db, Platform: &platform.Platform{Store: db, Dir: t.TempDir()}}
	check := func(when, key string, wantGoesOn, wantError bool) {
		t.Helper()
		if goesOn, err := b.CanRestoreNode(t.Context(), key); goesOn != wantGoesOn || (err != nil) != wantError {
			t.Errorf("%s: CanRestoreNode(%q) = %v, %v", when, key, goesOn, err)
		}
	}
	check("an empty node", "typed", false, false)
	// The power can fail between the file and the settings.
	if err := b.SaveRestoration(t.Context(), &Restoration{Key: hashOf("typed"), Until: time.Now()}); err != nil {
		t.Fatal(err)
	}
	check("no settings", "other", false, false)
	if err := b.Platform.SaveSettings(t.Context(), "root", platform.Settings{Domain: "home.example.dev"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Platform.SetRecoveryKey("own"); err != nil {
		t.Fatal(err)
	}
	check("half of it", " typed\n", true, false)
	check("half of it", "own", true, false)
	check("half of it", "other", false, true)
	if err := os.WriteFile(b.restorationFile(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	check("a damaged file", "own", false, true)
	for range 2 {
		if err := b.EndRestoration(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	check("all of it", "own", false, true)
}
