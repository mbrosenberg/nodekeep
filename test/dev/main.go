// Command dev runs Nodekeep with stand-ins for everything around it, for development and
// for the tests in the browser. Nobody has to sign in with a passkey, and nothing
// changes on this computer.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/daemons"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
	"github.com/mbrosenberg/nodekeep/test/stack"
	"github.com/mbrosenberg/nodekeep/web"
)

func main() {
	address := flag.String("listen", "127.0.0.1:8080", "TCP address of the web interface")
	slow := flag.Duration("slow", 0, "how long each change of a container takes, to look at a run in progress")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *address, *slow); err != nil {
		fmt.Fprintln(os.Stderr, "dev:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, address string, slow time.Duration) error {
	dir, err := os.MkdirTemp("", "nodekeep-dev-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	running, err := stack.Start(ctx, dir, address, web.Dist())
	if err != nil {
		return err
	}
	defer running.Close()
	if err := errors.Join(addSudoer(running.Host.Root), addDevices(ctx, running.Store), addHome(ctx, running), addAutomation(ctx, running), addCounts(ctx, running.Store), addRisk(ctx, running.Store), addNights(ctx, running.Store), addFiles(running), addImages(ctx, running), addRemoved(ctx, running), removeService(ctx, running, filepath.Join(dir, "state", "copies")), running.Host.Plug(fake.Disk{
		Name: "sdb", Model: "Example Films", Bus: "usb", Serial: "EX-2000-01", Size: 2 << 40, FileSystem: "ext4", Label: "films", UUID: "0b1c2d3e-4f50-4617-8293-a4b5c6d7e8f9", Used: 340 << 30,
	})); err != nil {
		return err
	}
	// This computer may have no space left, but the example has.
	running.Host.SetSpace("/srv/media", 2<<40, 2<<40-340<<30)
	running.Slow(slow)
	fmt.Println("Nodekeep runs at", running.URL)
	<-ctx.Done()
	return nil
}

// addCounts has an example of what the firewall has counted in the last day.
func addCounts(ctx context.Context, state *store.Store) error {
	now := time.Now()
	refused := []uint64{3, 2, 5, 4, 3, 1, 2, 0, 1, 1, 0, 2, 4, 3, 1, 2, 6, 9, 3, 2, 1, 2, 1, 1}
	tally := firewall.Tally{Since: now.Add(-48 * time.Hour)}
	hour := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())
	for i, attempts := range refused {
		start := hour.Add(-time.Duration(len(refused)-1-i) * time.Hour)
		tally.Hours = append(tally.Hours, firewall.Hour{Start: start, Refused: attempts, Connections: map[string]uint64{"web": 20 + uint64(i*7%13), "dns": 90 + uint64(i*31%70), "ssh": uint64(i % 9 / 8)}}) //nolint:gosec // Small numbers.
	}
	return state.SaveFact(ctx, "firewall-tally", "@node", tally)
}

// addRisk has an example of the risk of the last weeks. It shows once somebody has scanned.
func addRisk(ctx context.Context, state *store.Store) error {
	now := time.Now()
	day := func(ago int, risk, vulnerabilities int, others map[string]any) map[string]any {
		maps.Copy(others, map[string]any{"at": now.AddDate(0, 0, -ago), "risk": risk, "vulnerabilities": vulnerabilities})
		return others
	}
	return state.SaveFact(ctx, "days", "all", []map[string]any{
		day(70, 34, 6, map[string]any{}),
		day(45, 61, 9, map[string]any{"found": "CVE-2099-0701"}),
		day(23, 55, 7, map[string]any{"patched": []map[string]any{{"title": "curl", "risk": 61}, {"title": "libxml2", "risk": 58}}}),
		day(14, 30, 6, map[string]any{"patched": []map[string]any{{"title": "openssl", "risk": 55}}}),
		day(8, 42, 7, map[string]any{"found": "CVE-2099-0201"}),
		day(1, 42, 7, map[string]any{}),
	})
}

// addNights has an example of the backups of the last nights. It shows once somebody has chosen a place for them.
func addNights(ctx context.Context, state *store.Store) error {
	now := time.Now()
	var attempts []backup.Attempt
	for ago := 29; ago > 0; ago-- {
		night := time.Date(now.Year(), now.Month(), now.Day()-ago, 3, 0, 0, 0, now.Location())
		for i, item := range []string{"photos", "recipes", backup.Node} {
			attempt := backup.Attempt{Item: item, At: night.Add(time.Duration(i) * time.Minute)}
			switch {
			case ago == 18 && item == "recipes":
				attempt.Problem = "The disk with the backups is not there. Connect it."
			case (ago+i)%3 == 0:
				attempt.Test = &backup.Test{At: night.Add(20 * time.Minute)}
			}
			attempts = append(attempts, attempt)
		}
		if ago == 11 {
			attempts = append(attempts, backup.Attempt{Item: "photos", At: night.Add(11*time.Hour + 35*time.Minute), BeforeChange: true})
		}
	}
	return state.SaveFact(ctx, "backup", "attempts", attempts)
}

// addFiles puts films on the disk of the system, which an app can read.
func addFiles(running *stack.Stack) error {
	folder := filepath.Join(running.Host.Root, "srv", "library", "films")
	now := time.Now()
	for _, sample := range []struct {
		name, content string
		size          int64
		ago           time.Duration
	}{
		{"Documentaries/the-deep-sea.mkv", "", 30 << 20, 13 * 24 * time.Hour},
		{"Holidays 2026/beach.txt", "Sand, sun, and rain.\n", 0, 6 * time.Hour},
		{"the-long-river.mkv", "", 84 << 20, 4 * 24 * time.Hour},
		{"the-long-river.srt", "1\n00:00:12,000 --> 00:00:15,000\nIt began in the hills.\n", 0, 4 * 24 * time.Hour},
		{"winter-garden.mkv", "", 51 << 20, 58 * 24 * time.Hour},
	} {
		name, at := filepath.Join(folder, sample.name), now.Add(-sample.ago)
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(sample.content), 0o644)); err != nil {
			return err
		}
		if sample.size > 0 { // It has nothing in it, and takes no space.
			if err := os.Truncate(name, sample.size); err != nil {
				return err
			}
		}
		if err := errors.Join(os.Chtimes(name, at, at), os.Chtimes(filepath.Dir(name), at, at)); err != nil {
			return err
		}
	}
	running.Engine.Mount("photos-web", "/srv/library/films")
	return nil
}

// addImages has the older versions of some images, and one that somebody has built here.
func addImages(ctx context.Context, running *stack.Stack) error {
	const day = 24 * time.Hour
	now, used := time.Now(), map[string]time.Time{}
	running.Engine.Sizes, running.Engine.Made = map[string]uint64{"ghcr.io/example/photos:2.4.0": 1454 << 20}, map[string]time.Time{}
	for _, image := range []struct {
		name       string
		size       uint64
		made, used time.Duration
	}{
		{"ghcr.io/example/photos:2.3.2", 1444 << 20, 50 * day, 20 * day},
		{"ghcr.io/example/photos:2.3.1", 1443 << 20, 93 * day, 42 * day},
		{"ghcr.io/example/photos:2.2.0", 1423 << 20, 120 * day, 91 * day},
		{"ghcr.io/example/tools:0.3.0", 612 << 20, 400 * day, 180 * day},
		{"nodekeep-server:1.17.0", 281 << 20, 32 * day, 11 * day},
		{"nodekeep-server:1.16.3", 277 << 20, 60 * day, 32 * day},
		{"recipes-dev:local", 310 << 20, 27 * day, 26 * day},
	} {
		if !slices.Contains(running.Engine.Images, image.name) {
			running.Engine.Images = append(running.Engine.Images, image.name)
		}
		running.Engine.Sizes[image.name], running.Engine.Made[image.name] = image.size, now.Add(-image.made)
		used[fake.ImageID(image.name)] = now.Add(-image.used)
	}
	running.Engine.Built = append(running.Engine.Built, "recipes-dev:local")
	return running.Store.SaveFact(ctx, "images-used", "all", used)
}

// removeService removes a service that the node does not need, so that somebody can bring it back.
func removeService(ctx context.Context, running *stack.Stack, copies string) error {
	node := &daemons.Daemons{System: &system.System{Runner: running.Host, Root: running.Host.Root, Statfs: running.Host.Statfs}, Packages: debian.Packages{Runner: running.Host}}
	list, err := node.List(ctx, daemons.Around{})
	if err != nil {
		return err
	}
	service := list[slices.IndexFunc(list, func(d daemons.Daemon) bool { return d.Name == "ModemManager" })]
	dir, log := filepath.Join(copies, change.NewID()), func(string) {}
	return errors.Join(node.Keep(ctx, dir, service, log), node.Remove(ctx, dir, log))
}

// addRemoved removes a file and a group, which can come back for a few more days.
func addRemoved(ctx context.Context, running *stack.Stack) error {
	const file = "trailer.mkv"
	now := time.Now()
	removed := func(kind nodekeepv1.KeptKind, title string, ago time.Duration, rest map[string]any) map[string]any {
		maps.Copy(rest, map[string]any{"kind": kind, "title": title, "actor": "Alex Example", "at": now.Add(-ago), "until": now.Add(7*24*time.Hour - ago), "counted": true})
		return rest
	}
	sum := sha256.Sum256([]byte(file))
	waits := filepath.Join("srv", "nodekeep-volumes", ".removed", "example-file")
	at := filepath.Join(running.Host.Root, waits)
	return errors.Join(
		os.MkdirAll(at, 0o700), os.WriteFile(filepath.Join(at, hex.EncodeToString(sum[:16])), make([]byte, 3<<20), 0o600),
		running.Store.SaveFact(ctx, "kept", "example-file", removed(nodekeepv1.KeptKind_KEPT_KIND_FILES, file, 26*time.Hour, map[string]any{
			"place": "System/library/films", "size": 3 << 20,
			"files": map[string]any{"from": map[string]any{"folder": "/srv", "path": "library/films"}, "names": []string{file}, "folder": "/srv/library/films", "top": "/srv", "to": "/" + waits},
		})),
		running.Store.SaveFact(ctx, "kept", "example-group", removed(nodekeepv1.KeptKind_KEPT_KIND_GROUP, "Neighbors", 50*time.Hour, map[string]any{
			"key": "neighbors", "group": map[string]any{"name": "neighbors", "title": "Neighbors"},
		})),
	)
}

// addSudoer lets somebody use sudo without a password, which only the user can take back.
func addSudoer(root string) error {
	dir := filepath.Join(root, "etc/sudoers.d")
	return errors.Join(os.MkdirAll(dir, 0o750), os.WriteFile(filepath.Join(dir, "updates"), []byte("sam ALL=(root) NOPASSWD: /usr/bin/apt-get\n"), 0o600))
}

// addHome connects a doorbell that has an address, and shows another certificate than before, and a
// NAS that has none yet.
func addHome(ctx context.Context, running *stack.Stack) error {
	_, before := fake.DeviceCertificate("doorbell.lan")
	now, _ := fake.DeviceCertificate("doorbell.lan")
	nas, _ := fake.DeviceCertificate("nas.lan")
	running.Home.Put("192.168.1.41:443", fake.HomeDevice{Certificate: now})
	running.Home.Put("192.168.1.30:5001", fake.HomeDevice{Certificate: nas})
	doorbell := platform.Route{
		Host: "doorbell.home.example.dev", Port: 443, Scheme: "https", Access: platform.AccessGroups, Groups: []string{"family"},
		Device: &platform.Device{Title: "Doorbell", Address: "192.168.1.41", Certificate: &platform.DeviceCertificate{PEM: before}},
	}
	return errors.Join(store.Save(ctx, running.Store, "Alex Example", platform.KindRoute, doorbell.Host, doorbell), running.Agent.WatchNode(ctx))
}

// addDevices signs Sam in with two browsers, of which nobody has seen the second one before, and
// lets a tunnel and a container ask for addresses for home.
func addDevices(ctx context.Context, state *store.Store) error {
	now := time.Now()
	for _, sample := range []struct {
		device store.Device
		ago    time.Duration
	}{
		{store.Device{Token: "phone", Browser: "Safari on iPhone", Address: "100.64.0.7", Origin: "vpn"}, 59 * 24 * time.Hour},
		{store.Device{Token: "phone", Browser: "Safari on iPhone", Address: "100.64.0.7", Origin: "vpn"}, 11 * time.Hour},
		{store.Device{Token: "laptop", Browser: "Firefox on Windows", Address: "203.0.113.24", Origin: "internet"}, 40 * time.Minute},
	} {
		at := now.Add(-sample.ago)
		sample.device.Domain = "home.example.dev"
		session := store.Session{
			ID: rand.Text(), Host: "photos.home.example.dev", User: store.User{Subject: fake.Sam.Subject, Name: fake.Sam.Name, Username: fake.Sam.Username, Email: fake.Sam.Email, Groups: fake.Sam.Groups},
			IdleAt: at.Add(7 * 24 * time.Hour), ExpiresAt: at.Add(30 * 24 * time.Hour),
		}
		if _, err := state.CreateSession(ctx, session, sample.device, at); err != nil {
			return err
		}
	}
	for host, refused := range map[string]map[string]time.Time{
		"photos.home.example.dev": {"tunnel": now.Add(-10 * time.Minute), "container": now.Add(-3 * time.Hour)},
		"id.home.example.dev":     {"container": now.Add(-5 * time.Hour)},
	} {
		if err := state.SaveFact(ctx, "refused", host, refused); err != nil {
			return err
		}
	}
	return nil
}
