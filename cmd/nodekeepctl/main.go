// Command nodekeepctl sets up Nodekeep, and examines it on the host itself, for when its
// web interface does not work.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const usage = `nodekeepctl sets up and examines Nodekeep on the host itself.

Usage:
  nodekeepctl setup [--domain DOMAIN] [OPTIONS]
  nodekeepctl restore [--from PLACE] [OPTIONS]
  nodekeepctl passkey [USERNAME] [--socket PATH]
  nodekeepctl doctor [--socket PATH]
  nodekeepctl history [--socket PATH] [--limit N]
  nodekeepctl version

Commands:
  setup     Install the platform, or continue an earlier attempt
  restore   Bring back a whole node from its backups, on a new one
  passkey   Let somebody who has lost all passkeys add a new one
  doctor    Show whether the parts of Nodekeep work
  history   Show the latest changes
  version   Print version information

Exit codes:
  0  Success
  1  The command failed, or a part of Nodekeep does not work
  2  Invalid usage
`

const timeout = 10 * time.Second

// errUsage marks errors caused by invalid arguments.
var errUsage = errors.New("invalid usage")

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return
	}
	// An error can repeat what another program has answered.
	fmt.Fprintln(os.Stderr, "nodekeepctl:", text.Clean(err.Error()))
	if errors.Is(err, errUsage) {
		os.Exit(2)
	}
	os.Exit(1)
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("%w: missing command", errUsage)
	}
	switch args[0] {
	case "setup":
		return setup(args[1:], os.Stdin, stdout, stderr)
	case "restore":
		return restore(args[1:], os.Stdin, stdout, stderr)
	case "passkey":
		return passkey(args[1:], stdout, stderr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	switch args[0] {
	case "version", "--version":
		_, err := fmt.Fprintln(stdout, "nodekeepctl", version.Get())
		return err
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	case "doctor":
		socket := flags.String("socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent")
		if err := parse(flags, args[1:]); err != nil {
			return err
		}
		return doctor(ctx, *socket, stdout)
	case "history":
		socket := flags.String("socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent")
		limit := flags.Uint("limit", 20, "number of entries to show, at most 200")
		if err := parse(flags, args[1:]); err != nil {
			return err
		}
		return history(ctx, *socket, uint32(min(*limit, 200)), stdout)
	}
	return fmt.Errorf("%w: unknown command %q", errUsage, args[0])
}

func parse(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, flags.Arg(0))
	}
	return nil
}

func doctor(ctx context.Context, socket string, stdout io.Writer) error {
	client := agentclient.NewLocal(socket)
	failed := 0
	report := func(name string, err error, detail, hint string) {
		if err == nil {
			fmt.Fprintf(stdout, "[ok]     %-12s %s\n", name, text.Clean(detail))
			return
		}
		failed++
		fmt.Fprintf(stdout, "[failed] %-12s %s\n%22s→ %s\n", name, text.Clean(reason(err)), "", hint)
	}
	session, err := client.GetSession(ctx, connect.NewRequest(&nodekeepv1.GetSessionRequest{}))
	version := ""
	if err == nil { // There is no session otherwise.
		version = session.Msg.GetVersion()
	}
	report("Agent", err, "Version "+version, "Run this as root, and read the log: journalctl -u nodekeep-agent")
	if err != nil {
		return errors.New("the agent does not answer")
	}
	workloads, err := client.ListWorkloads(ctx, connect.NewRequest(&nodekeepv1.ListWorkloadsRequest{}))
	report("Docker", err, "Answers", "Read the log: journalctl -u docker")
	if err == nil {
		for _, service := range workloads.Msg.GetPlatform() {
			detail, err := state(service)
			report(service.GetName(), err, detail, "Read the logs: docker compose -p "+service.GetName()+" logs")
		}
	}
	if failed > 0 {
		return fmt.Errorf("%s failed", text.Count(failed, "check", "checks"))
	}
	return nil
}

// state returns the state of a service of the platform, or what is wrong with it.
func state(service *nodekeepv1.Workload) (string, error) {
	if len(service.GetContainers()) == 0 {
		return "", errors.New("the container does not exist")
	}
	for _, container := range service.GetContainers() {
		if container.GetState() != nodekeepv1.ContainerState_CONTAINER_STATE_RUNNING || container.GetHealth() == nodekeepv1.ContainerHealth_CONTAINER_HEALTH_UNHEALTHY {
			return "", errors.New(container.GetStatus())
		}
	}
	return "Runs", nil
}

// reason returns the message of an error without its code.
func reason(err error) string {
	var remote *connect.Error
	if errors.As(err, &remote) {
		return remote.Message()
	}
	return err.Error()
}

func history(ctx context.Context, socket string, limit uint32, stdout io.Writer) error {
	response, err := agentclient.NewLocal(socket).ListHistory(ctx, connect.NewRequest(&nodekeepv1.ListHistoryRequest{PageSize: limit}))
	if err != nil {
		return errors.New(reason(err))
	}
	table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "TIME\tWHO\tWHAT\tRESULT")
	for _, entry := range response.Msg.GetEntries() {
		result := entry.GetDetail()
		if run := entry.GetRun(); run != nil {
			result = run.GetSummary()
		}
		if entry.GetDenied() {
			result = "Denied. " + result
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", entry.GetTime().AsTime().Local().Format("2006-01-02 15:04:05"), text.Clean(entry.GetActor()), text.Clean(entry.GetTitle()), text.Clean(result))
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if problem := response.Msg.GetIntegrityProblem(); problem != "" {
		return errors.New("the history has been changed: " + problem)
	}
	return nil
}
