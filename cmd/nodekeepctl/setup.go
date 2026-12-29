package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

type setupOptions struct {
	socket, domain, address, resolver, name string
	method, email, provider, tokenFile      string
}

// setup installs the platform. It asks for what the arguments leave out.
func setup(args []string, stdin *os.File, stdout, stderr io.Writer) error {
	var opts setupOptions
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.socket, "socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent")
	flags.StringVar(&opts.domain, "domain", "", "domain of this node, such as home.example.dev; empty to continue an earlier attempt")
	flags.StringVar(&opts.name, "name", "", "name of the first administrator")
	flags.StringVar(&opts.address, "address", "", "IPv4 address of this node at home; found out if empty")
	flags.StringVar(&opts.resolver, "resolver", "", "DNS resolver for the internet: "+choices.Names(choices.Resolvers)+"; or its address")
	flags.StringVar(&opts.method, "certificate", "", "how to get a certificate: dns, https, or own")
	flags.StringVar(&opts.email, "email", "", "email address for Let's Encrypt")
	flags.StringVar(&opts.provider, "dns-provider", "", "DNS provider of the domain, for --certificate dns")
	flags.StringVar(&opts.tokenFile, "dns-token-file", "", "file with the token of the DNS provider")
	if err := parse(flags, args); err != nil {
		return err
	}
	request, err := setupRequest(opts, &asker{in: bufio.NewReader(stdin), out: stdout, enabled: isTerminal(stdin)})
	if err != nil {
		return err
	}
	// Only now, because a question does not end with the context: Ctrl+C has to end it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return perform(ctx, agentclient.NewLocal(opts.socket), &nodekeepv1.Change{Change: &nodekeepv1.Change_SetUp{SetUp: request}}, stdout)
}

func setupRequest(opts setupOptions, ask *asker) (*nodekeepv1.SetUp, error) {
	token := ""
	if opts.tokenFile != "" {
		data, err := os.ReadFile(opts.tokenFile)
		if err != nil {
			return nil, err
		}
		token = strings.TrimSpace(string(data))
	}
	opts.domain = ask.text(opts.domain, "Domain of this node, such as home.example.dev (empty to continue an earlier setup)", "")
	if opts.domain == "" {
		return &nodekeepv1.SetUp{AdminName: opts.name, DnsToken: token}, nil
	}
	opts.name = ask.text(opts.name, "Your name", "Admin")
	opts.method = ask.text(opts.method, "Certificate: dns (Let's Encrypt with a token of your DNS provider), https (Let's Encrypt, port 443 is open to the internet), or own (each device has to trust this node)", choices.CertificateDNS)
	if opts.method != choices.CertificateOwn {
		opts.email = ask.text(opts.email, "Email address for Let's Encrypt", "")
	}
	if opts.method == choices.CertificateDNS {
		opts.provider = ask.text(opts.provider, "DNS provider: "+choices.Names(choices.Providers), "")
		var err error
		if token, err = ask.secret(token, "Token of the DNS provider"); err != nil {
			return nil, err
		}
	}
	return &nodekeepv1.SetUp{AdminName: opts.name, DnsToken: token, Settings: &nodekeepv1.Settings{
		Domain: opts.domain, Address: opts.address, Resolver: opts.resolver,
		Certificate: &nodekeepv1.Certificate{Method: opts.method, Email: opts.email, Provider: opts.provider},
	}}, nil
}

// asker asks the user on a terminal. Without one, it uses the defaults.
type asker struct {
	in      *bufio.Reader
	out     io.Writer
	enabled bool
}

func (a *asker) text(given, question, standard string) string {
	if given != "" || !a.enabled {
		return cmp.Or(given, standard)
	}
	fmt.Fprintf(a.out, "%s", question)
	if standard != "" {
		fmt.Fprintf(a.out, " [%s]", standard)
	}
	fmt.Fprint(a.out, ": ")
	line, _ := a.in.ReadString('\n')
	return cmp.Or(strings.TrimSpace(line), standard)
}

// secret asks without showing what the user types.
func (a *asker) secret(given, question string) (string, error) {
	if given != "" || !a.enabled {
		return given, nil
	}
	restore, err := hideInput()
	if err != nil {
		return "", err
	}
	defer restore()
	value := a.text("", question+" (not shown)", "")
	fmt.Fprintln(a.out)
	return value, nil
}

// perform makes a change as root, and prints its log until it has ended.
func perform(ctx context.Context, client nodekeepv1connect.NodekeepServiceClient, change *nodekeepv1.Change, stdout io.Writer) error {
	plan, err := client.PlanChange(ctx, connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change}))
	if err != nil {
		return errors.New(reason(err))
	}
	applied, err := client.ApplyPlan(ctx, connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.Msg.GetPlan().GetId()}))
	if err != nil {
		return errors.New(reason(err))
	}
	id := applied.Msg.GetRun().GetId()
	stream, err := client.StreamRun(ctx, connect.NewRequest(&nodekeepv1.StreamRunRequest{RunId: id}))
	if err != nil {
		return errors.New(reason(err))
	}
	defer stream.Close()
	var run *nodekeepv1.Run
	for stream.Receive() {
		run = stream.Msg().GetRun()
		for _, line := range stream.Msg().GetLines() {
			marker := "  "
			if slices.ContainsFunc(run.GetSteps(), func(s *nodekeepv1.RunStep) bool { return s.GetTitle() == line.GetText() }) {
				marker = "→ "
			}
			fmt.Fprintln(stdout, marker+text.Clean(line.GetText()))
		}
	}
	if err := stream.Err(); err != nil {
		return fmt.Errorf("the run continues without this command: %s", reason(err))
	}
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		return errors.New(run.GetSummary())
	}
	fmt.Fprintln(stdout, "\n"+text.Clean(run.GetSummary()))
	result, err := client.GetRunResult(ctx, connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: id}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	if err != nil {
		return errors.New(reason(err))
	}
	fmt.Fprintf(stdout, "\n%s:\n\n  %s\n\n%s\n", text.Clean(result.Msg.GetLabel()), text.Clean(result.Msg.GetValue()), text.Clean(result.Msg.GetHint()))
	return nil
}
