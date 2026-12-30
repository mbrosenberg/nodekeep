package main

import (
	"context"
	"flag"
	"io"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// passkey makes a link with which somebody adds a passkey, for when they have lost all of
// theirs. Without a user name, it is for the only administrator.
func passkey(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("passkey", flag.ContinueOnError)
	flags.SetOutput(stderr)
	socket := flags.String("socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent")
	username := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		username, args = args[0], args[1:]
	}
	if err := parse(flags, args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return perform(ctx, agentclient.NewLocal(*socket), &nodekeepv1.Change{Change: &nodekeepv1.Change_MakePasskeyLink{MakePasskeyLink: &nodekeepv1.MakePasskeyLink{Person: username}}}, stdout)
}
