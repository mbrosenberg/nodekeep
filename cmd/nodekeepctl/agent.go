package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// agentFlags are shared by the commands that call the agent.
type agentFlags struct {
	*flag.FlagSet
	socket  *string
	timeout *time.Duration
	json    *bool
}

func newAgentFlags(name string, timeout time.Duration, stderr io.Writer) agentFlags {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	return agentFlags{
		FlagSet: flags,
		socket:  flags.String("socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent"),
		timeout: flags.Duration("timeout", timeout, "maximum time to wait for a response"),
		json:    flags.Bool("json", false, "print JSON"),
	}
}

// writeJSON prints each message under its key.
func writeJSON(w io.Writer, messages map[string]proto.Message) error {
	fields := map[string]json.RawMessage{}
	for key, message := range messages {
		data, err := protojson.MarshalOptions{EmitDefaultValues: true}.Marshal(message)
		if err != nil {
			return err
		}
		fields[key] = data
	}
	return encodeJSON(w, fields)
}

func encodeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func status(args []string, stdout, stderr io.Writer) error {
	flags := newAgentFlags("status", 10*time.Second, stderr)
	if err := parse(flags.FlagSet, args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *flags.timeout)
	defer cancel()

	client := agentclient.New(*flags.socket)
	host, err := client.GetHostStatus(ctx, connect.NewRequest(&nodekeepv1.GetHostStatusRequest{}))
	if err != nil {
		return fmt.Errorf("read host status: %w", err)
	}
	containers, err := client.ListContainers(ctx, connect.NewRequest(&nodekeepv1.ListContainersRequest{}))
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	if *flags.json {
		return writeJSON(stdout, map[string]proto.Message{"host": host.Msg, "containers": containers.Msg})
	}

	// Print only complete reports.
	var out bytes.Buffer
	printHost(&out, host.Msg)
	fmt.Fprintln(&out)
	printContainers(&out, containers.Msg)
	_, err = out.WriteTo(stdout)
	return err
}

func printHost(w io.Writer, host *nodekeepv1.GetHostStatusResponse) {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	defer table.Flush()
	row := func(name, format string, args ...any) { fmt.Fprintf(table, name+"\t"+format+"\n", args...) }

	load, memory := host.GetLoadAverage(), host.GetMemory()
	row("Host", "%s", printable(host.GetHostname()))
	row("System", "%s, kernel %s, %s", printable(host.GetOsName()), printable(host.GetKernelVersion()), printable(host.GetArchitecture()))
	row("Uptime", "%s", days(host.GetUptime().AsDuration()))
	row("CPU", "%.0f%% of %d CPUs, load %.2f %.2f %.2f", host.GetCpuUsagePercent(), host.GetCpuCount(), load.GetOneMinute(), load.GetFiveMinutes(), load.GetFifteenMinutes())
	row("Memory", "%s", used(memory.GetTotalBytes()-memory.GetAvailableBytes(), memory.GetTotalBytes()))
	for _, swap := range host.GetSwapDevices() {
		row("Swap", "%s on %s", used(swap.GetUsedBytes(), swap.GetTotalBytes()), printable(swap.GetPath()))
	}
	for _, disk := range host.GetFilesystems() {
		row("Disk", "%s on %s", used(disk.GetTotalBytes()-disk.GetAvailableBytes(), disk.GetTotalBytes()), printable(disk.GetMountPoint()))
	}
}

func printContainers(w io.Writer, list *nodekeepv1.ListContainersResponse) {
	if !list.GetDockerAvailable() {
		fmt.Fprintln(w, "Containers: the container engine is unavailable")
		return
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	defer table.Flush()
	fmt.Fprintln(table, "CONTAINER\tSTATUS\tCPU\tMEMORY\tIMAGE")
	for _, container := range list.GetContainers() {
		cpu, memory := "-", "-"
		if container.CpuPercent != nil {
			cpu = fmt.Sprintf("%.1f%%", container.GetCpuPercent())
		}
		if container.MemoryBytes != nil {
			memory = mebibytes(container.GetMemoryBytes())
			if container.MemoryLimitBytes != nil {
				memory += " / " + mebibytes(container.GetMemoryLimitBytes())
			}
		}
		// Names and images are what the engine reports.
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", printable(container.GetName()), printable(container.GetStatus()), cpu, memory, printable(container.GetImage()))
	}
}

func auditEvents(args []string, stdout, stderr io.Writer) error {
	flags := newAgentFlags("audit", 10*time.Second, stderr)
	limit := flags.Uint("limit", 20, "number of events to show, at most 500")
	notable := flags.Bool("notable", false, "show changes and denied requests only; the agent keeps them longer than reads, and they do not follow each other without gaps")
	if err := parse(flags.FlagSet, args); err != nil {
		return err
	}
	if *limit < 1 || *limit > 500 {
		return fmt.Errorf("%w: --limit must be between 1 and 500", errUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *flags.timeout)
	defer cancel()

	resp, err := agentclient.New(*flags.socket).ListAuditEvents(ctx, connect.NewRequest(&nodekeepv1.ListAuditEventsRequest{Limit: uint32(*limit), NotableOnly: *notable}))
	if err != nil {
		return fmt.Errorf("read audit events: %w", err)
	}
	events := make([]audit.Event, 0, len(resp.Msg.GetEvents()))
	for _, event := range resp.Msg.GetEvents() {
		events = append(events, audit.FromProto(event))
	}

	if *flags.json {
		err = writeJSON(stdout, map[string]proto.Message{"audit": resp.Msg})
	} else {
		err = printAudit(stdout, events)
	}
	// Between changes and denials, the reads are missing. Each event is then
	// checked by itself.
	verify := audit.Verify
	if *notable {
		verify = audit.VerifyEach
	}
	if err := errors.Join(err, verify(events)); err != nil {
		return fmt.Errorf("audit log: %w", err)
	}
	return nil
}

func printAudit(w io.Writer, events []audit.Event) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "SEQ\tTIME\tPEER\tACTION\tDECISION\tHASH")
	for _, event := range events {
		peer, decision := "unknown", "allow"
		if event.Peer != nil {
			peer = fmt.Sprintf("uid=%d gid=%d pid=%d", event.Peer.UID, event.Peer.GID, event.Peer.PID)
		}
		switch {
		case !event.Allowed:
			decision = "deny: " + event.Reason
		case event.Reason != "":
			// An event that stands for many tells how many.
			decision = "allow: " + event.Reason
		}
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%.12s\n", event.Sequence, event.Time.Format(time.RFC3339), peer, printable(event.Action), printable(decision), printable(event.Hash))
	}
	return table.Flush()
}

func used(part, total uint64) string {
	percent := 0.0
	if total > 0 {
		percent = 100 * float64(part) / float64(total)
	}
	return fmt.Sprintf("%s / %s (%.0f%%)", mebibytes(part), mebibytes(total), percent)
}

func mebibytes(bytes uint64) string {
	if bytes >= 10<<30 {
		return fmt.Sprintf("%.1f GiB", float64(bytes)/(1<<30))
	}
	return fmt.Sprintf("%d MiB", bytes>>20)
}

func days(d time.Duration) string {
	hours := int(d.Hours())
	if hours < 24 {
		return strings.TrimSuffix(d.Truncate(time.Minute).String(), "0s")
	}
	return fmt.Sprintf("%dd %dh", hours/24, hours%24)
}
