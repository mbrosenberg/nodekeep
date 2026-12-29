// Command dev runs Nodekeep with stand-ins for everything around it, for development and
// for the tests in the browser. Nobody has to sign in with a passkey, and nothing
// changes on this computer.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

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
	fmt.Println("Nodekeep runs at", running.URL)
	<-ctx.Done()
	return nil
}
