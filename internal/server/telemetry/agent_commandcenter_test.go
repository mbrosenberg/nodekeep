package telemetry

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao/openbaotest"
	"github.com/mbrosenberg/nodekeep/internal/agent/selfupgrade"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// commandHost runs an agent on a host with a firewall and an upgrade script,
// which are scripts, and with a repository that describes two stacks, the
// firewall, and the stacks themselves.
func commandHost(t *testing.T, change func(*agent.Options)) *AgentSource {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "nodekeep-config")
	for path, content := range map[string]string{
		"stacks/budget/compose.yaml":  "services:\n  web:\n    image: demo/budget:1.4.2\n",
		"stacks/openbao/compose.yaml": "services:\n  openbao:\n    image: demo/openbao:2.7.4\n",
		"nodekeep.yaml":               "version: 1\nstacks:\n  - {name: budget, scope: platform, role: identity}\n  - openbao\n",
		"firewall.yaml": `version: 1
default_incoming: deny
default_outgoing: allow
rules:
  - {port: 22, proto: tcp, action: limit, comment: SSH}
  - {port: 53, source: 192.168.1.0/24, action: allow, comment: DNS for the home network}
`,
	} {
		path = filepath.Join(directory, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main"},
		{"add", "--all"},
		{"-c", "user.name=Alex", "-c", "user.email=alex@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--message=Describe the host"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = directory
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	tracker := runs.NewTracker()
	config, err := gitops.New(gitops.Config{Directory: directory, Branch: "main", DockerCommand: "true"}, fakeEngine{}, tracker)
	if err != nil {
		t.Fatal(err)
	}

	// A firewall that is on, with the rule for SSH and one that the file lacks.
	faketool.Install(t, "ufw", `case "$*" in
"status verbose") printf 'Status: active\nDefault: deny (incoming), allow (outgoing), disabled (routed)\n' ;;
"show added") printf "Added user rules (see 'ufw status' for running firewall):\nufw limit 22/tcp comment 'SSH'\nufw allow 9000/tcp\n" ;;
*) echo "Rules updated" ;;
esac`)
	faketool.Install(t, "sshd", `echo "port 22"`)
	// An upgrade script that never runs: systemd takes the unit, and then reports
	// that it is not active.
	state := t.TempDir()
	script := filepath.Join(state, "upgrade.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	faketool.Install(t, "systemd-run", "exit 0")
	faketool.Install(t, "systemctl", "exit 3")
	opts := agent.Options{
		Runs: tracker, GitOps: config, Firewall: firewall.New(firewall.Config{}, tracker),
		SelfUpgrade: selfupgrade.New(selfupgrade.Config{Version: "1.2.3", Script: script, StateDir: filepath.Join(state, "self-upgrade")}, tracker),
	}
	if change != nil {
		change(&opts)
	}
	return serve(t, opts)
}

// ended waits until a run has ended, with whatever result.
func ended(t *testing.T, source *AgentSource, run runs.Run, err error) runs.Run {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); run.Status == runs.StatusRunning && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if run, err = source.Run(t.Context(), run.ID); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

func TestClassFrom(t *testing.T) {
	const noScope, noRole = nodekeepv1.StackScope_STACK_SCOPE_UNSPECIFIED, nodekeepv1.StackRole_STACK_ROLE_UNSPECIFIED
	for name, tt := range map[string]struct {
		scope            nodekeepv1.StackScope
		role             nodekeepv1.StackRole
		stack, container string
		want             [2]string
	}{
		"as the agent says":   {nodekeepv1.StackScope_STACK_SCOPE_PLATFORM, nodekeepv1.StackRole_STACK_ROLE_SECRET_STORE, "vault", "", [2]string{"platform", "secret-store"}},
		"against the name":    {nodekeepv1.StackScope_STACK_SCOPE_APP, nodekeepv1.StackRole_STACK_ROLE_APP, "traefik", "", [2]string{"app", "app"}},
		"control plane":       {nodekeepv1.StackScope_STACK_SCOPE_PLATFORM, nodekeepv1.StackRole_STACK_ROLE_CONTROL_PLANE, "nodekeep", "", [2]string{"platform", "control-plane"}},
		"older agent":         {noScope, noRole, "openbao", "", [2]string{"platform", "secret-store"}},
		"older agent, app":    {noScope, noRole, "budget", "budget-web", [2]string{"app", "app"}},
		"container, no stack": {noScope, noRole, "", "coredns", [2]string{"platform", "dns"}},
		// A scope or a role that this version does not know.
		"newer agent": {nodekeepv1.StackScope(99), nodekeepv1.StackRole(99), "pocket-id", "", [2]string{"platform", "identity"}},
	} {
		if scope, role := classFrom(tt.scope, tt.role, tt.stack, tt.container); [2]string{scope, role} != tt.want {
			t.Errorf("%s: classFrom() = %s, %s; want %v", name, scope, role, tt.want)
		}
	}
}

func TestClassesOfAgent(t *testing.T) {
	source := commandHost(t, nil)
	list, err := source.Stacks(t.Context())
	if err != nil || len(list.Stacks) != 2 {
		t.Fatalf("Stacks() = %+v, %v", list, err)
	}
	// What nodekeep.yaml says, and what the name says.
	if budget, openbao := list.Stacks[0], list.Stacks[1]; budget.Scope != ScopePlatform || budget.Role != "identity" || openbao.Scope != ScopePlatform || openbao.Role != "secret-store" {
		t.Errorf("classes = %s %s and %s %s", budget.Scope, budget.Role, openbao.Scope, openbao.Role)
	}
	containers, err := source.Containers(t.Context())
	if err != nil || containers.Containers[0].Scope != ScopePlatform || containers.Containers[0].Role != "identity" || containers.Containers[1].Scope != ScopeApp {
		t.Errorf("Containers() = %+v, %v", containers, err)
	}
}

func TestHardeningOfAgent(t *testing.T) {
	source := commandHost(t, func(opts *agent.Options) { opts.ControlNetwork = "nodekeep-control" })
	list, err := source.Hardening(t.Context())
	if err != nil || !list.DockerAvailable || len(list.Containers) != 1 || list.ObservedAt.IsZero() {
		t.Fatalf("Hardening() = %+v, %v", list, err)
	}
	container := list.Containers[0]
	if container.ContainerID != testID || container.ContainerName != "budget-web" || container.Stack != "budget" || container.Scope != ScopePlatform || container.Role != "identity" {
		t.Errorf("container = %+v", container)
	}
	var checks, failed []string
	for _, fact := range container.Facts {
		checks = append(checks, fact.Check)
		if !fact.Passed {
			failed = append(failed, fact.Check)
			if fact.Reason == "" || fact.Expected {
				t.Errorf("fact = %+v, want a finding with a reason", fact)
			}
		}
	}
	// The engine of the test reports a container without any confinement, in no
	// network, and without ports.
	want := []string{"non_root", "read_only_rootfs", "caps_dropped", "no_new_privileges", "memory_limit_set"}
	if !slices.Equal(checks, HardeningChecks) || !slices.Equal(failed, want) || container.FindingCount != len(want) {
		t.Errorf("checks = %q, failed = %q with %d findings; want %q", checks, failed, container.FindingCount, want)
	}
}

func TestImageUpdatesOfAgent(t *testing.T) {
	source := commandHost(t, nil)
	// This agent asks no registry.
	if list, err := source.ImageUpdates(t.Context()); err != nil || list.Enabled || list.Updates == nil || len(list.Updates) != 0 {
		t.Errorf("ImageUpdates() = %+v, %v", list, err)
	}
	git, err := source.Git(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	change, err := source.ImageUpdate(t.Context(), "budget", "web", "1.5.0")
	want := ImageChange{
		Stack: "budget", Service: "web", Path: "stacks/budget/compose.yaml", Line: 3,
		CurrentImage: "demo/budget:1.4.2", ProposedImage: "demo/budget:1.5.0", CommitSHA: git.Commit.SHA,
	}
	if err != nil || change != want {
		t.Errorf("ImageUpdate() = %+v, %v; want %+v", change, err, want)
	}
	var conflict *ConflictError
	for name, tt := range map[string]struct {
		stack, service, tag string
		is                  error
	}{
		"unknown stack":   {"photos", "web", "1.5.0", ErrNoStack},
		"unknown service": {"budget", "worker", "1.5.0", ErrNoService},
		"invalid tag":     {"budget", "web", "-1.5.0", ErrInvalid},
		"invalid service": {"budget", "web;reboot", "1.5.0", ErrInvalid},
	} {
		if _, err := source.ImageUpdate(t.Context(), tt.stack, tt.service, tt.tag); !errors.Is(err, tt.is) {
			t.Errorf("review of an %s = %v, want %v", name, err, tt.is)
		}
		if _, err := source.StartImageUpdate(t.Context(), tt.stack, tt.service, tt.tag, "", "alex"); !errors.Is(err, tt.is) {
			t.Errorf("update of an %s = %v, want %v", name, err, tt.is)
		}
	}
	if _, err := source.ImageUpdate(t.Context(), "budget", "web", "1.4.2"); !errors.As(err, &conflict) {
		t.Errorf("review of the tag that is there = %v, want a conflict", err)
	}
	if _, err := source.StartImageUpdate(t.Context(), "budget", "web", "1.5.0", strings.Repeat("a", 40), "alex"); !errors.As(err, &conflict) {
		t.Errorf("update after another commit = %v, want a conflict", err)
	}

	started, err := source.StartImageUpdate(t.Context(), "budget", "web", "1.5.0", change.CommitSHA, "alex")
	// The run commits the change. Then it fails, because the engine of the test
	// is none that Compose could ask. The commit stays, and the run names it.
	run := ended(t, source, started, err)
	after, err := source.Git(t.Context())
	if err != nil || after.Commit.SHA == git.Commit.SHA || after.Commit.Message != "Update budget/web to 1.5.0" {
		t.Fatalf("commit after the update = %+v, %v", after.Commit, err)
	}
	if run.Status != runs.StatusFailed || run.Target != "budget" || run.Actor != "alex" || run.CommitSHA != after.Commit.SHA {
		t.Errorf("run = %+v, want the commit %s", run, after.Commit.SHA)
	}
}

func TestFirewallOfAgent(t *testing.T) {
	source := commandHost(t, nil)
	status, err := source.Firewall(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	git, err := source.Git(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	deny, allow := "deny", "allow"
	ssh := FirewallRule{Port: "22", Proto: "tcp", Direction: "in", Action: "limit", Comment: "SSH", Protected: true, Spec: "limit 22/tcp comment 'SSH'", Managed: true}
	stray := FirewallRule{Port: "9000", Proto: "tcp", Direction: "in", Action: "allow", Spec: "allow 9000/tcp", Managed: true}
	dns := FirewallRule{Port: "53", Direction: "in", Source: "192.168.1.0/24", Action: "allow", Comment: "DNS for the home network", Managed: true}
	want := Firewall{
		ToolStatus: ToolStatus{Status: ToolReady}, Enabled: true, DefaultIncoming: &deny, DefaultOutgoing: &allow,
		Rules: []FirewallRule{ssh, stray}, SSHPorts: []int{22}, SyncState: FirewallDrifted,
		Desired: &FirewallDesired{DefaultIncoming: deny, DefaultOutgoing: allow, Rules: []FirewallRule{
			{Port: "22", Proto: "tcp", Direction: "in", Action: "limit", Comment: "SSH", Managed: true}, dns,
		}},
		Changes:   []FirewallChange{{Kind: "add_rule", Rule: &dns}, {Kind: "remove_rule", Rule: &stray}},
		CommitSHA: git.Commit.SHA, ObservedAt: status.ObservedAt,
	}
	if !reflect.DeepEqual(status, want) || status.ObservedAt.IsZero() {
		t.Errorf("Firewall() = %+v\nwant %+v", status, want)
	}

	var conflict *ConflictError
	if _, err := source.StartFirewallApply(t.Context(), strings.Repeat("a", 40), "alex"); !errors.As(err, &conflict) {
		t.Errorf("apply after another commit = %v, want a conflict", err)
	}
	if _, err := source.StartFirewallApply(t.Context(), "main", "alex"); !errors.Is(err, ErrInvalid) {
		t.Errorf("apply of something that is no commit = %v, want ErrInvalid", err)
	}
	started, err := source.StartFirewallApply(t.Context(), status.CommitSHA, "alex")
	if run := ended(t, source, started, err); run.Status != runs.StatusSucceeded || run.Target != runs.TargetHost || run.CommitSHA != status.CommitSHA || run.Summary != "Added 1 rule, removed 1 rule" {
		t.Errorf("run = %+v", run)
	}
}

func TestHostWithoutCommandCenter(t *testing.T) {
	source := newAgentSource(t)
	firewall, err := source.Firewall(t.Context())
	if err != nil || firewall.Status != ToolUnavailable || firewall.Message == "" || firewall.SyncState != FirewallUnknown || firewall.Desired != nil ||
		firewall.DefaultIncoming != nil || firewall.Rules == nil || firewall.Changes == nil || firewall.SSHPorts == nil {
		t.Errorf("Firewall() = %+v, %v", firewall, err)
	}
	upgrade, err := source.SelfUpgrade(t.Context())
	if err != nil || upgrade.Status != ToolUnavailable || upgrade.Message == "" || upgrade.LatestVersion != nil || upgrade.LastUpgrade != nil || upgrade.UpdateAvailable {
		t.Errorf("SelfUpgrade() = %+v, %v", upgrade, err)
	}
	var conflict *ConflictError
	if _, err := source.StartFirewallApply(t.Context(), "", "alex"); !errors.As(err, &conflict) {
		t.Errorf("StartFirewallApply() = %v, want a conflict", err)
	}
	if _, err := source.StartSelfUpgrade(t.Context(), "v1.3.0", "alex"); !errors.As(err, &conflict) {
		t.Errorf("StartSelfUpgrade() = %v, want a conflict", err)
	}
	if _, err := source.ImageUpdate(t.Context(), "budget", "web", "1.5.0"); !errors.As(err, &conflict) {
		t.Errorf("ImageUpdate() without a repository = %v, want a conflict", err)
	}
	if _, err := source.Upgrade(t.Context(), "unknown"); !errors.Is(err, runs.ErrNotFound) {
		t.Errorf("Upgrade() = %v, want ErrNotFound", err)
	}
}

func TestSelfUpgradeOfAgent(t *testing.T) {
	source := commandHost(t, nil)
	status, err := source.SelfUpgrade(t.Context())
	// This agent does not look for releases, and says so.
	if err != nil || status.Status != ToolReady || status.Message == "" || status.CurrentVersion != "v1.2.3" || status.LatestVersion != nil || status.UpdateAvailable ||
		status.PublishedAt != nil || status.CheckedAt != nil || status.LastUpgrade != nil {
		t.Errorf("SelfUpgrade() = %+v, %v", status, err)
	}
	var conflict *ConflictError
	if _, err := source.StartSelfUpgrade(t.Context(), "v1.2.3", "alex"); !errors.As(err, &conflict) {
		t.Errorf("upgrade to the running version = %v, want a conflict", err)
	}
	for _, version := range []string{"1.3.0", "v1.3", "v1.3.0; reboot", "v1.3.0-rc1", ""} {
		if _, err := source.StartSelfUpgrade(t.Context(), version, "alex"); !errors.Is(err, ErrInvalid) {
			t.Errorf("upgrade to %q = %v, want ErrInvalid", version, err)
		}
	}
	if _, err := source.Upgrade(t.Context(), "unknown"); !errors.Is(err, runs.ErrNotFound) {
		t.Errorf("Upgrade() of a run that began none = %v, want ErrNotFound", err)
	}

	// The script of the test ends at once, and the same version still runs.
	started, err := source.StartSelfUpgrade(t.Context(), "v1.3.0", "alex")
	run := ended(t, source, started, err)
	if run.Status != runs.StatusFailed || run.Target != runs.TargetHost || !strings.Contains(run.Summary, "v1.2.3 is still running") {
		t.Errorf("run = %+v", run)
	}
	recorded, err := source.Upgrade(t.Context(), run.ID)
	if err != nil || recorded.Status != runs.StatusFailed || recorded.Summary == "" || recorded.FinishedAt == nil {
		t.Errorf("Upgrade() = %+v, %v", recorded, err)
	}
	status, err = source.SelfUpgrade(t.Context())
	if last := status.LastUpgrade; err != nil || last == nil || last.AgentRunID != run.ID || last.Status != runs.StatusFailed || last.TargetVersion != "v1.3.0" ||
		last.PreviousVersion != "v1.2.3" || last.Actor != "alex" || last.StartedAt.IsZero() || last.FinishedAt == nil || last.Message != recorded.Summary {
		t.Errorf("last upgrade = %+v, %v", last, err)
	}
}

func TestSecretRendersOfAgent(t *testing.T) {
	server := openbaotest.New(t)
	client, err := openbao.New(openbao.Config{Address: server.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
	if err != nil {
		t.Fatal(err)
	}
	source := commandHost(t, func(opts *agent.Options) { opts.Secrets = client })
	list, err := source.Secrets(t.Context())
	// Neither stack has a secrets.yaml.
	want := []SecretRender{
		{Stack: "budget", RenderMode: RenderNone, SecretKeys: []string{}, Sources: []SecretRenderSource{}},
		{Stack: "openbao", RenderMode: RenderNone, SecretKeys: []string{}, Sources: []SecretRenderSource{}},
	}
	if err != nil || !reflect.DeepEqual(list.Renders, want) {
		t.Errorf("renders = %+v, %v; want %+v", list.Renders, err, want)
	}
}

func TestRenderFromProto(t *testing.T) {
	path := func(topic string) *nodekeepv1.SecretPath {
		return &nodekeepv1.SecretPath{Scope: nodekeepv1.SecretScope_SECRET_SCOPE_APPS, Target: "budget", Topic: topic}
	}
	got := renderFromProto(&nodekeepv1.SecretRender{
		Stack: "budget", Mode: nodekeepv1.SecretRenderMode_SECRET_RENDER_MODE_TMPFS, SavedVersion: 5, RunningVersion: 4, Drifted: true,
		SecretKeys: []string{"DATABASE_URL", "DB_PASSWORD", "SMTP_PASSWORD"},
		Sources: []*nodekeepv1.SecretRenderSource{
			{Path: path("db"), SavedVersion: 5, RunningVersion: 4},
			// Deleted from the store, and not written since the host started.
			{Path: path("smtp")},
		},
	})
	five, four := 5, 4
	want := SecretRender{
		Stack: "budget", RenderMode: RenderTmpfs, SavedVersion: &five, RunningVersion: &four, Drifted: true,
		SecretKeys: []string{"DATABASE_URL", "DB_PASSWORD", "SMTP_PASSWORD"},
		Sources: []SecretRenderSource{
			{Path: "secret/apps/budget/db", SavedVersion: &five, RunningVersion: &four},
			{Path: "secret/apps/budget/smtp"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("renderFromProto() = %+v, want %+v", got, want)
	}
	// A mode that this version does not know.
	if got := renderFromProto(&nodekeepv1.SecretRender{Stack: "notes", Mode: 99}); got.RenderMode != RenderNone || got.SecretKeys == nil || got.Sources == nil {
		t.Errorf("render of an unknown mode = %+v", got)
	}
}

// nilSlices returns the paths of all slices in value that are nil, which JSON
// would show as null where the contract promises a list.
func nilSlices(value reflect.Value, path string) []string {
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface:
		if value.IsNil() {
			return nil
		}
		return nilSlices(value.Elem(), path)
	case reflect.Struct:
		var found []string
		for i := range value.NumField() {
			if field := value.Type().Field(i); field.IsExported() && field.Tag.Get("json") != "-" {
				found = append(found, nilSlices(value.Field(i), path+"."+field.Name)...)
			}
		}
		return found
	case reflect.Slice:
		if value.IsNil() {
			return []string{path}
		}
		var found []string
		for i := range value.Len() {
			found = append(found, nilSlices(value.Index(i), path+"[]")...)
		}
		return found
	}
	return nil
}

// TestListsAreNeverNull checks the answers of a host that has nothing of the
// command center, and of one that has all of it.
func TestListsAreNeverNull(t *testing.T) {
	for name, source := range map[string]*AgentSource{"bare": newAgentSource(t), "complete": commandHost(t, nil)} {
		answers := map[string]func() (any, error){
			"Containers":   func() (any, error) { return source.Containers(t.Context()) },
			"Stacks":       func() (any, error) { return source.Stacks(t.Context()) },
			"Hardening":    func() (any, error) { return source.Hardening(t.Context()) },
			"ImageUpdates": func() (any, error) { return source.ImageUpdates(t.Context()) },
			"Firewall":     func() (any, error) { return source.Firewall(t.Context()) },
			"SelfUpgrade":  func() (any, error) { return source.SelfUpgrade(t.Context()) },
		}
		for method, call := range answers {
			answer, err := call()
			if err != nil {
				t.Errorf("%s host: %s() = %v", name, method, err)
				continue
			}
			if found := nilSlices(reflect.ValueOf(answer), method); len(found) > 0 {
				t.Errorf("%s host: nil lists %q", name, found)
			}
		}
	}
}
