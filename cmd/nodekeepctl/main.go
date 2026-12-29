// Command nodekeepctl is the local break-glass CLI of Nodekeep.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const usage = `nodekeepctl is the local break-glass CLI of Nodekeep.

Usage:
  nodekeepctl version
  nodekeepctl health [--server URL | --socket PATH] [--timeout DURATION]
  nodekeepctl status [--socket PATH] [--timeout DURATION] [--json]
  nodekeepctl audit  [--socket PATH] [--timeout DURATION] [--json] [--limit N]
  nodekeepctl doctor [--socket PATH] [--timeout DURATION] [--json]
  nodekeepctl baseline check [--socket PATH] [--timeout DURATION] [--json]

Commands:
  version   Print version information
  health    Check nodekeep-server, or nodekeep-agent when --socket is set
  status    Show host resources and containers as seen by nodekeep-agent
  audit     Show recent authorization decisions of nodekeep-agent
  doctor    Find problems of nodekeep-agent and what it depends on
  baseline  Compare the host with its Ansible playbook, which changes nothing

Exit codes:
  0  Success
  1  The command failed, the checked component is unhealthy, or the host differs
     from its baseline
  2  Invalid usage
`

// errUsage marks errors caused by invalid arguments.
var errUsage = errors.New("invalid usage")

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return
	}
	fmt.Fprintln(os.Stderr, "nodekeepctl:", err)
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
	case "version", "--version":
		_, err := fmt.Fprintln(stdout, "nodekeepctl", version.Get())
		return err
	case "health":
		return health(args[1:], stdout, stderr)
	case "status":
		return status(args[1:], stdout, stderr)
	case "audit":
		return auditEvents(args[1:], stdout, stderr)
	case "doctor":
		return doctor(args[1:], stdout, stderr)
	case "baseline":
		if len(args) < 2 || args[1] != "check" {
			return fmt.Errorf("%w: use nodekeepctl baseline check", errUsage)
		}
		return baselineCheck(args[2:], stdout, stderr)
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	default:
		return fmt.Errorf("%w: unknown command %q", errUsage, args[0])
	}
}

// parse parses the arguments of a subcommand.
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

func health(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("health", flag.ContinueOnError)
	flags.SetOutput(stderr)
	serverURL := flags.String("server", "http://127.0.0.1:8080", "base URL of nodekeep-server")
	socket := flags.String("socket", "", "check nodekeep-agent on this Unix socket instead of the server")
	timeout := flags.Duration("timeout", 5*time.Second, "maximum time to wait for a response")
	if err := parse(flags, args); err != nil {
		return err
	}

	client := &http.Client{
		// /healthz never redirects. Following one could end at the login page of a
		// proxy, whose 200 response would look healthy.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	target := strings.TrimRight(*serverURL, "/") + "/healthz"
	if *socket != "" {
		client = agentclient.NewHTTPClient(*socket)
		target = "http://agent/healthz"
	}
	client.Timeout = *timeout

	resp, err := client.Get(target)
	if err != nil {
		return fmt.Errorf("health check failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("read health response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	_, err = fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
	return err
}
