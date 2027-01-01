package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// testBackups returns those of a node that has no place for them yet. written is called after
// each secret that it writes.
func testBackups(t *testing.T, written func()) *Backups {
	t.Helper()
	dir, secret := t.TempDir(), fake.NewVault()
	db, err := store.Open(t.Context(), filepath.Join(dir, "nodekeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secret.ServeHTTP(w, r)
		if r.Method == http.MethodPost && r.URL.Path != "/v1/auth/approle/login" {
			written()
		}
	}))
	t.Cleanup(server.Close)
	access := filepath.Join(dir, "agent.json")
	if err := os.WriteFile(access, []byte(`{"role_id":"fake","secret_id":"fake"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Backups{Store: db, Runner: command.Host{}, CacheDir: filepath.Join(dir, "cache"), Platform: &platform.Platform{
		Dir: dir, Compose: &compose.Compose{RuntimeDir: dir}, Vault: vault.New(server.URL, access, (&net.Dialer{}).DialContext),
	}}
}

// TestNewFirstPlace checks that files are cut into the same parts in a new first place as in
// the second one. Otherwise, the second one would need the space of all files again.
func TestNewFirstPlace(t *testing.T) {
	b, dir := testBackups(t, func() {}), t.TempDir()
	if err := b.Platform.SetRecoveryKey("key"); err != nil {
		t.Fatal(err)
	}
	folder := func(name string) Target { return Target{Folder: &Folder{Path: filepath.Join(dir, name)}} }
	parts := func(target Target) (config struct {
		Polynomial string `json:"chunker_polynomial"`
	}) {
		if err := b.at(t.Context(), target, Login{}, func(r repository) error {
			output, err := r.query(t.Context(), "cat", "config")
			return errors.Join(err, json.Unmarshal(output, &config))
		}); err != nil {
			t.Fatal(err)
		}
		return config
	}
	one, two, three, four := folder("one"), folder("two"), folder("three"), folder("four")
	if err := errors.Join(
		b.Prepare(t.Context(), one, Login{}, ""), b.SetTarget(t.Context(), "alex", &one, Login{}),
		b.PrepareSecond(t.Context(), two, Login{}, ""), b.SetSecond(t.Context(), "alex", &two, Login{}),
		b.Prepare(t.Context(), three, Login{}, ""),
	); err != nil {
		t.Fatal(err)
	}
	if want := parts(two); want.Polynomial == "" || parts(three) != want {
		t.Errorf("the new place has %v, want %v", parts(three), want)
	}
	if err := b.Prepare(t.Context(), two, Login{}, ""); !errors.Is(err, errSame) {
		t.Errorf("Prepare() of the second place = %v", err)
	}
	// A broken second place keeps nobody from having another first one.
	if err := errors.Join(os.RemoveAll(two.Folder.Path), b.Prepare(t.Context(), four, Login{}, "")); err != nil {
		t.Error(err)
	}
}

// TestLoginsOfPlaces checks that each place has its own login after every change, also after
// one that ends halfway.
func TestLoginsOfPlaces(t *testing.T) {
	written := func() {}
	b := testBackups(t, func() { written() })

	place := func(name string) (*Target, Login) {
		return &Target{REST: "https://" + name + ".example.net"}, Login{name, "password of " + name}
	}
	check := func(when, first, second string) {
		t.Helper()
		target, err := b.Target(t.Context())
		login, problem := b.Login(t.Context())
		if want, opens := place(first); err != nil || problem != nil || target != *want || login != opens {
			t.Errorf("%s, the first place is %v with %v, %v, %v", when, target, login, err, problem)
		}
		other, err := b.Second(t.Context())
		if second == "" {
			if other != nil || err != nil {
				t.Errorf("%s, the second place is %v, %v", when, other, err)
			}
			return
		}
		login, problem = b.SecondLogin(t.Context())
		if want, opens := place(second); err != nil || problem != nil || other == nil || *other != *want || login != opens {
			t.Errorf("%s, the second place is %v with %v, %v, %v", when, other, login, err, problem)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	one, opensOne := place("one")
	two, opensTwo := place("two")
	must(b.SetTarget(t.Context(), "alex", one, opensOne))
	must(b.SetSecond(t.Context(), "alex", two, opensTwo))
	check("at first", "one", "two")
	must(b.Swap(t.Context(), "alex", *two))
	check("after the swap", "two", "one")
	must(b.Swap(t.Context(), "alex", *two))
	check("after the same swap", "two", "one")

	for name, set := range map[string]func(context.Context, string, *Target, Login) error{"first": b.SetTarget, "second": b.SetSecond} {
		ctx, cancel := context.WithCancel(t.Context())
		written = cancel
		target, login := place("the new " + name)
		if err := set(ctx, "alex", target, login); err == nil {
			t.Error("a change works that ends halfway")
		}
		written = func() {}
		check("after half a change of the "+name+" place", "two", "one")
	}

	must(b.Swap(t.Context(), "alex", *one))
	check("after the swap back", "one", "two")
	three, opensThree := place("three")
	must(b.SetTarget(t.Context(), "alex", three, opensThree))
	check("with another first place", "three", "two")
	must(b.SetSecond(t.Context(), "alex", nil, Login{}))
	check("without the second place", "three", "")
	must(b.SetTarget(t.Context(), "alex", nil, Login{}))
	for _, name := range secrets {
		if left, err := b.Platform.Vault.Values(t.Context(), vault.Service(name)); err != nil || len(left) > 0 {
			t.Errorf("%s still has %v, %v", name, left, err)
		}
	}
}

func copyAll(t *testing.T, log Log, from, to repository) error {
	t.Helper()
	wanted, _, err := from.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return to.copyFrom(t.Context(), log, from, wanted)
}

// TestCopyGoesOn copies the other backups if one of them is damaged.
func TestCopyGoesOn(t *testing.T) {
	folder, source := filepath.Join(t.TempDir(), "first"), filepath.Join(t.TempDir(), "file")
	from, to := testRepository(t, folder, "key"), testRepository(t, filepath.Join(t.TempDir(), "second"), "key")
	to.env = from.env
	if err := errors.Join(from.prepare(t.Context(), "", "", nil), to.prepare(t.Context(), "", "", &from)); err != nil {
		t.Fatal(err)
	}
	packs := func() map[string]bool {
		found, err := filepath.Glob(filepath.Join(folder, "data", "*", "*"))
		if err != nil {
			t.Fatal(err)
		}
		all := map[string]bool{}
		for _, pack := range found {
			all[pack] = true
		}
		return all
	}
	var log lines
	save := func(name string) {
		if err := os.WriteFile(source, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := from.save(t.Context(), &log, []string{source}, nil, []string{itemTag + name}, ""); err != nil {
			t.Fatal(err)
		}
	}
	save("recipes")
	good := packs()
	save("photos") // The newest one comes first.
	for pack := range packs() {
		if !good[pack] {
			if err := os.Remove(pack); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.RemoveAll(strings.TrimPrefix(from.env[0], "RESTIC_CACHE_DIR=")); err != nil {
		t.Fatal(err)
	}
	if err := copyAll(t, &log, from, to); err == nil || !strings.HasPrefix(err.Error(), "photos: ") {
		t.Errorf("copyFrom() = %v", err)
	}
	if backups, _, err := to.list(t.Context()); err != nil || len(backups) != 1 || backups[0].Item != "recipes" {
		t.Errorf("the copies are %+v, %v", backups, err)
	}
}

// TestCopyLeavesOutOld copies from a place that keeps everything. Of several backups of a day,
// the last one stays, and the oldest one of all.
func TestCopyLeavesOutOld(t *testing.T) {
	source := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(source, []byte("photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	from, to := testRepository(t, filepath.Join(t.TempDir(), "first"), "key"), testRepository(t, filepath.Join(t.TempDir(), "second"), "key")
	to.env = from.env
	if err := errors.Join(from.prepare(t.Context(), "", "", nil), to.prepare(t.Context(), "", "", &from)); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"2026-04-01 01:00:00", "2026-04-01 03:00:00", "2026-04-01 05:00:00", "2026-05-01 03:00:00"} {
		if _, err := from.query(t.Context(), "backup", "--host", hostname, "--tag", itemTag+"photos", "--time", at, source); err != nil {
			t.Fatal(err)
		}
	}
	var log lines
	if err := copyAll(t, &log, from, to); err != nil {
		t.Fatal(err)
	}
	backups, _, err := to.list(t.Context())
	if err != nil || len(backups) != 3 || backups[1].At.In(time.Local).Hour() != 5 {
		t.Errorf("the copies are %+v, %v", backups, err)
	}
}

// TestCopyToItself finds out that two addresses lead to one place.
func TestCopyToItself(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "backups")
	from := testRepository(t, folder, "key")
	if err := from.prepare(t.Context(), "", "", nil); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	to := from
	to.address = link
	if err := to.prepare(t.Context(), "", "", &from); !errors.Is(err, errSame) {
		t.Errorf("prepare() = %v", err)
	}
}

// TestLoginsOfCopy never lets restic use the login of one bucket for the other one.
func TestLoginsOfCopy(t *testing.T) {
	one, two := repository{env: []string{"RESTIC_CACHE_DIR=/x", "AWS_ACCESS_KEY_ID=one"}}, repository{env: []string{"RESTIC_CACHE_DIR=/x", "AWS_ACCESS_KEY_ID=two"}}
	if _, err := one.reading(two); !errors.Is(err, errLogins) {
		t.Errorf("reading() with another login = %v", err)
	}
	if _, err := one.reading(repository{env: []string{"RESTIC_CACHE_DIR=/x"}}); err != nil {
		t.Errorf("reading() = %v", err)
	}
}

// TestAttempts checks what the node remembers of the last nights, also of backups that are gone.
func TestAttempts(t *testing.T) {
	b, now := testBackups(t, func() {}), time.Now().UTC().Truncate(time.Second)
	night := func(ago int) time.Time { return now.AddDate(0, 0, -ago) }
	edit := func(change func(*Status)) {
		t.Helper()
		if err := b.update(t.Context(), change); err != nil {
			t.Fatal(err)
		}
	}
	saw := func(want ...string) {
		t.Helper()
		status, err := b.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		attempts, err := b.Attempts(t.Context(), status)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, attempt := range attempts {
			line := fmt.Sprintf("%s %d", attempt.Item, int(now.Sub(attempt.At).Hours()/24))
			if attempt.BeforeChange {
				line += " before"
			}
			if attempt.Problem != "" {
				line += " " + attempt.Problem
			}
			if attempt.Test != nil {
				line += " tested" + attempt.Test.Problem
			}
			got = append(got, line)
		}
		if !slices.Equal(got, want) {
			t.Errorf("attempts = %q, want %q", got, want)
		}
	}
	// An older Nodekeep has only noted which backups there are.
	if err := b.Store.SaveFact(t.Context(), kind, first.status, Status{
		Backups: []Backup{{ID: "b", Item: "photos", At: night(1), BeforeChange: true}, {ID: "a", Item: "photos", At: night(20)}, {ID: "old", Item: "photos", At: night(40)}},
		Tests:   map[string]Test{"a": {At: night(20)}},
	}); err != nil {
		t.Fatal(err)
	}
	saw("photos 20 tested", "photos 1 before")
	edit(func(status *Status) { status.Failures["photos"] = Failure{At: now, Problem: "full"} })
	// The next one works, and the old ones go away.
	edit(func(status *Status) { status.Failures, status.Tests, status.Backups = nil, nil, status.Backups[:1] })
	saw("photos 20 tested", "photos 1 before", "photos 0 full")
	// Another place has copies with IDs of their own.
	if err := b.Store.RemoveFact(t.Context(), kind, first.status); err != nil {
		t.Fatal(err)
	}
	edit(func(status *Status) {
		status.Backups = []Backup{{ID: "copy", Item: "photos", At: night(1), BeforeChange: true}}
	})
	edit(func(status *Status) { status.Tests["copy"] = Test{At: now, Problem: " damaged"} })
	saw("photos 20 tested", "photos 1 before tested damaged", "photos 0 full")
	// Another app with the same name did not fail.
	if err := b.Forget(t.Context(), "alex", "photos"); err != nil {
		t.Fatal(err)
	}
	saw("photos 20 tested", "photos 1 before tested damaged")
	// What says nothing new about them does not write them again.
	before := time.Now()
	edit(func(status *Status) { status.CleanedAt = now })
	if err := b.Store.ForgetFacts(t.Context(), kind, before); err != nil {
		t.Fatal(err)
	}
	if attempts, err := store.OptionalFact[[]Attempt](t.Context(), b.Store, kind, attemptsName); err != nil || attempts != nil {
		t.Errorf("the attempts were written again: %v, %v", attempts, err)
	}
}
