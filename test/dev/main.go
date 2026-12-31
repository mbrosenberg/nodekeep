// Command dev runs Nodekeep with stand-ins for everything around it, for development and
// for the tests in the browser. Nobody has to sign in with a passkey, and nothing
// changes on this computer.
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/test/fake"
	"github.com/mbrosenberg/nodekeep/test/stack"
	"github.com/mbrosenberg/nodekeep/web"
)

func main() {
	address := flag.String("listen", "127.0.0.1:8080", "TCP address of the web interface")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *address); err != nil {
		fmt.Fprintln(os.Stderr, "dev:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, address string) error {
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
	if err := addDevices(ctx, running.Store); err != nil {
		return err
	}
	fmt.Println("Nodekeep runs at", running.URL)
	<-ctx.Done()
	return nil
}

// addDevices signs Sam in with two browsers, of which nobody has seen the second one before, and
// lets a tunnel lead to an address for home.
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
		session := store.Session{
			ID: rand.Text(), Host: "photos.home.example.dev", User: store.User{Subject: fake.Sam.Subject, Name: fake.Sam.Name, Username: fake.Sam.Username, Email: fake.Sam.Email, Groups: fake.Sam.Groups},
			IdleAt: at.Add(7 * 24 * time.Hour), ExpiresAt: at.Add(30 * 24 * time.Hour),
		}
		if _, err := state.CreateSession(ctx, session, sample.device, at); err != nil {
			return err
		}
	}
	return state.SaveFact(ctx, "refused", "photos.home.example.dev", map[string]time.Time{"tunnel": now.Add(-10 * time.Minute), "container": now.Add(-3 * time.Hour)})
}
