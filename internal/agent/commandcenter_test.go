package agent

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	"github.com/mbrosenberg/nodekeep/internal/agent/imageupdate"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

// commitFiles writes files of the repository, by their path within it, and
// commits them.
func commitFiles(t *testing.T, directory string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"add", "--all"},
		{"-c", "user.name=Alex", "-c", "user.email=alex@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--message=Change the configuration"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = directory
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
}

// serveRepository runs an agent like serveAgent does, for a repository with
// other files than the usual ones.
func serveRepository(t *testing.T, files map[string]string, change func(*Options)) nodekeepv1connect.AgentServiceClient {
	t.Helper()
	directory := newRepository(t)
	if len(files) > 0 {
		commitFiles(t, directory, files)
	}
	tracker := runs.NewTracker()
	config, err := gitops.New(gitops.Config{Directory: directory, Branch: "main", DockerCommand: "true"}, fakeEngine{}, tracker)
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: tracker, GitOps: config}
	addPosture(t, &opts)
	if change != nil {
		change(&opts)
	}
	client, _ := serveOptions(t, opts)
	return client
}

func TestStackClasses(t *testing.T) {
	platform := func(role stackclass.Role) stackclass.Class {
		return stackclass.Class{Scope: stackclass.Platform, Role: role}
	}
	app := stackclass.Class{Scope: stackclass.App, Role: stackclass.RoleApp}
	declared := stackclass.Classes{"edge": platform(stackclass.RoleIngress), "traefik": app}
	for name, tt := range map[string]struct {
		classes   stackclass.Classes
		container docker.Container
		want      stackclass.Class
	}{
		"a stack with a known name":            {nil, docker.Container{Name: "proxy-1", Stack: "traefik"}, platform(stackclass.RoleIngress)},
		"another stack":                        {nil, docker.Container{Name: "traefik", Stack: "notes"}, app},
		"a container without a stack":          {nil, docker.Container{Name: "openbao"}, platform(stackclass.RoleSecretStore)},
		"what the repository says":             {declared, docker.Container{Name: "edge-proxy-1", Stack: "edge"}, platform(stackclass.RoleIngress)},
		"the repository against the name":      {declared, docker.Container{Name: "traefik-1", Stack: "traefik"}, app},
		"a stack that the repository lacks":    {declared, docker.Container{Name: "dns-1", Stack: "coredns"}, platform(stackclass.RoleDNS)},
		"a repository that says nothing of it": {declared, docker.Container{Name: "photos-web-1", Stack: "photos"}, app},
	} {
		if got := tt.classes.Container(tt.container.Stack, tt.container.Name); got != tt.want {
			t.Errorf("%s: class = %+v, want %+v", name, got, tt.want)
		}
	}
	if got := Classes(nil).Stack("nodekeep"); got != platform(stackclass.RoleControlPlane) {
		t.Errorf("class without a repository = %+v", got)
	}
}

func TestScopeAndRole(t *testing.T) {
	client := serveRepository(t, map[string]string{
		"nodekeep.yaml":              "version: 1\nstacks:\n  - budget\n  - name: edge\n    scope: platform\n    role: ingress\n",
		"stacks/edge/compose.yaml":   "services:\n  proxy:\n    image: demo/proxy:3.1.0\n",
		"stacks/budget/compose.yaml": "services:\n  web:\n    image: demo/budget:1.4.2\n",
	}, nil)
	stacks, err := client.ListStacks(t.Context(), connect.NewRequest(&nodekeepv1.ListStacksRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, stack := range stacks.Msg.GetStacks() {
		got[stack.GetName()] = stack.GetScope().String() + " " + stack.GetRole().String()
	}
	if want := map[string]string{"budget": "STACK_SCOPE_APP STACK_ROLE_APP", "edge": "STACK_SCOPE_PLATFORM STACK_ROLE_INGRESS"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("stacks = %v, want %v", got, want)
	}
	containers, err := client.ListContainers(t.Context(), connect.NewRequest(&nodekeepv1.ListContainersRequest{}))
	if err != nil || len(containers.Msg.GetContainers()) != 1 {
		t.Fatalf("containers = %v, %v", containers, err)
	}
	if container := containers.Msg.GetContainers()[0]; container.GetScope() != nodekeepv1.StackScope_STACK_SCOPE_APP || container.GetRole() != nodekeepv1.StackRole_STACK_ROLE_APP {
		t.Errorf("container = %v", container)
	}
}

func TestContainerHardening(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	resp, err := client.GetContainerHardening(t.Context(), connect.NewRequest(&nodekeepv1.GetContainerHardeningRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Msg.GetDockerAvailable() || len(resp.Msg.GetContainers()) != 1 {
		t.Fatalf("response = %v", resp.Msg)
	}
	container := resp.Msg.GetContainers()[0]
	if container.GetContainerId() != testID || container.GetContainerName() != "budget-web" || container.GetStack() != "budget" ||
		container.GetScope() != nodekeepv1.StackScope_STACK_SCOPE_APP || container.GetRole() != nodekeepv1.StackRole_STACK_ROLE_APP || container.GetFindingCount() != 1 {
		t.Errorf("container = %v", container)
	}
	// One fact for each check, in the order of the contract.
	if len(container.GetFacts()) != len(nodekeepv1.HardeningCheck_name)-1 {
		t.Fatalf("facts = %v", container.GetFacts())
	}
	for index, fact := range container.GetFacts() {
		public := fact.GetCheck() == nodekeepv1.HardeningCheck_HARDENING_CHECK_NO_PUBLIC_PORTS
		if int(fact.GetCheck()) != index+1 || fact.GetPassed() == public || fact.GetExpected() || (fact.GetReason() != "") != public {
			t.Errorf("fact %d = %v", index, fact)
		}
	}

	offline, _ := serveAgent(t, ownUser(), fakeEngine{err: docker.ErrUnavailable})
	resp, err = offline.GetContainerHardening(t.Context(), connect.NewRequest(&nodekeepv1.GetContainerHardeningRequest{}))
	if err != nil || resp.Msg.GetDockerAvailable() || len(resp.Msg.GetContainers()) != 0 || resp.Msg.GetObserveTime() == nil {
		t.Errorf("response without the engine = %v, %v", resp, err)
	}
}

// A container that uses the network of another one is in the networks of that
// container, although the engine reports none for it.
func TestSharedNetworks(t *testing.T) {
	const control = "nodekeep-control"
	owner := strings.Repeat("a", 64)
	container := func(id, name, mode string, networks ...string) inspected {
		return inspected{
			Container: docker.Container{ID: id, Name: name},
			detail:    docker.Detail{Confinement: docker.Confinement{NetworkMode: mode, Networks: networks}},
		}
	}
	list := []inspected{
		container(owner, "nodekeep-server", control, control),
		container(strings.Repeat("b", 64), "by-id", "container:"+owner),
		container(strings.Repeat("c", 64), "by-short-id", "container:"+owner[:12]),
		container(strings.Repeat("d", 64), "by-name", "container:nodekeep-server"),
		container(strings.Repeat("e", 64), "of-the-host", "container:host-mode"),
		container(strings.Repeat("f", 64), "host-mode", "host", "host"),
		container(strings.Repeat("0", 64), "apart", "budget_default", "budget_default"),
		container(strings.Repeat("1", 64), "next-to-apart", "container:apart"),
		container(strings.Repeat("2", 64), "orphan", "container:"+strings.Repeat("9", 64)),
		container(strings.Repeat("3", 64), "itself", "container:itself"),
		container(strings.Repeat("4", 64), "chained", "container:by-name"),
		container(strings.Repeat("5", 64), "nameless", "container:"),
	}
	isolated := map[string]bool{}
	for _, item := range list {
		item.detail.Confinement = withSharedNetworks(item, list)
		for _, fact := range hardening.Evaluate(item.detail, stackclass.RoleApp, control) {
			if fact.Check == hardening.IsolatedFromControlNet {
				isolated[item.Name] = fact.Passed
			}
		}
	}
	want := map[string]bool{
		"nodekeep-server": false, "by-id": false, "by-short-id": false, "by-name": false, "of-the-host": false, "host-mode": false,
		"apart": true, "next-to-apart": true,
		// Nothing is known about these, so they do not count as isolated.
		"orphan": false, "itself": false, "chained": false, "nameless": false,
	}
	for name, passed := range want {
		if got, known := isolated[name]; !known || got != passed {
			t.Errorf("%s: isolated from the control network = %t, want %t", name, got, passed)
		}
	}
	// The settings of the containers themselves stay as the engine reports them.
	if list[1].detail.Confinement.NetworkMode != "container:"+owner || list[1].detail.Confinement.Networks != nil {
		t.Errorf("the list was changed: %+v", list[1].detail.Confinement)
	}
}

func TestWaivers(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	before, err := client.GetSecurityPosture(t.Context(), connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	// The waivers are known before the first scan.
	if list := before.Msg.GetWaivers(); len(list) != 2 || list[0].GetMatchCount() != 0 || before.Msg.GetWaiversMessage() != "" {
		t.Errorf("waivers before the first scan = %v", before.Msg)
	}

	started, err := client.RunSecurityScan(t.Context(), connect.NewRequest(&nodekeepv1.RunSecurityScanRequest{Container: "budget-web"}))
	if err != nil {
		t.Fatal(err)
	}
	if run, log := waitForRun(t, client, started.Msg.GetRun().GetId()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v\n%v", run, log)
	}
	after, err := client.GetSecurityPosture(t.Context(), connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	scan := after.Msg.GetLastScan()
	if scan.GetWaivedCount() != 1 || len(scan.GetVulnerabilities()) != 1 || len(scan.GetImages()) != 1 {
		t.Fatalf("scan = %v", scan)
	}
	found := scan.GetVulnerabilities()[0]
	if !found.GetWaived() || found.GetWaiver().GetReason() != "The service never calls the vulnerable function." || found.GetWaiver().GetExpired() ||
		!slices.Equal(found.GetContainerNames(), []string{"budget-web"}) || found.GetStackName() != "budget" || found.GetScope() != nodekeepv1.VulnerabilityScope_VULNERABILITY_SCOPE_APP {
		t.Errorf("vulnerability = %v", found)
	}
	if image := scan.GetImages()[0]; image.GetImage() != "demo/budget:1.4.2" || image.GetScanTime() == nil || image.GetFailed() || image.GetCounts().GetHigh() != 1 ||
		!slices.Equal(image.GetContainerNames(), []string{"budget-web"}) || image.GetStackName() != "budget" || image.GetScope() != nodekeepv1.VulnerabilityScope_VULNERABILITY_SCOPE_APP {
		t.Errorf("image = %v", image)
	}
	list := after.Msg.GetWaivers()
	if len(list) != 2 {
		t.Fatalf("waivers = %v", list)
	}
	if used := list[0]; used.GetCveId() != "CVE-2099-0001" || used.GetImage() != "demo/budget" || used.GetMatchCount() != 1 || used.GetExpired() ||
		!used.GetExpireTime().AsTime().Equal(time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("waiver in use = %v", used)
	}
	if old := list[1]; old.GetStack() != "notes" || old.GetMatchCount() != 0 || !old.GetExpired() {
		t.Errorf("expired waiver = %v", old)
	}
}

func TestWaiversThatCannotBeUsed(t *testing.T) {
	for name, tt := range map[string]struct {
		content string
		want    string
	}{
		// The message names the place, and repeats nothing of the file.
		"a literal that is no date": {"version: 1\nwaivers:\n  - cve_id: CVE-2099-0001\n    reason: Accepted.\n    expires_at: hunter2\n", "The file waivers.yaml cannot be used: "},
		"an unknown key":            {"version: 1\nwaivers:\n  - cve_id: CVE-2099-0001\n    reason: Accepted.\n    password: hunter2\n", "The file waivers.yaml cannot be used: "},
		// An expired waiver names the finding, and does not waive it.
		"an expired waiver": {"version: 1\nwaivers:\n  - cve_id: CVE-2099-0001\n    reason: Accepted for a while.\n    expires_at: 2020-01-31\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			client := serveRepository(t, map[string]string{"waivers.yaml": tt.content}, nil)
			started, err := client.RunSecurityScan(t.Context(), connect.NewRequest(&nodekeepv1.RunSecurityScanRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			waitForRun(t, client, started.Msg.GetRun().GetId())
			resp, err := client.GetSecurityPosture(t.Context(), connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			message, scan := resp.Msg.GetWaiversMessage(), resp.Msg.GetLastScan()
			if !strings.HasPrefix(message, tt.want) || (message == "") != (tt.want == "") || strings.Contains(resp.Msg.String(), "hunter2") {
				t.Errorf("message = %q", message)
			}
			if scan.GetWaivedCount() != 0 || len(scan.GetVulnerabilities()) != 1 || scan.GetVulnerabilities()[0].GetWaived() {
				t.Errorf("scan = %v", scan)
			}
			if expired := scan.GetVulnerabilities()[0].GetWaiver(); (expired != nil) != (tt.want == "") || expired != nil && !expired.GetExpired() {
				t.Errorf("waiver of the finding = %v", expired)
			}
		})
	}
}

func TestScopedScanIsChecked(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	for name, tt := range map[string]struct {
		request *nodekeepv1.RunSecurityScanRequest
		want    connect.Code
	}{
		"a shell command":            {&nodekeepv1.RunSecurityScanRequest{Image: "demo/budget:1.4.2; reboot"}, connect.CodeInvalidArgument},
		"an option":                  {&nodekeepv1.RunSecurityScanRequest{Image: "--config=/etc/shadow"}, connect.CodeInvalidArgument},
		"a path":                     {&nodekeepv1.RunSecurityScanRequest{Container: "../../etc/passwd"}, connect.CodeInvalidArgument},
		"a stack that is no name":    {&nodekeepv1.RunSecurityScanRequest{Stack: "Budget/../notes"}, connect.CodeInvalidArgument},
		"an image that is not here":  {&nodekeepv1.RunSecurityScanRequest{Image: "demo/notes:2.0.0"}, connect.CodeNotFound},
		"a container that is gone":   {&nodekeepv1.RunSecurityScanRequest{Container: "notes-web"}, connect.CodeNotFound},
		"a stack without containers": {&nodekeepv1.RunSecurityScanRequest{Stack: "notes"}, connect.CodeNotFound},
		"filters that exclude each other": {
			&nodekeepv1.RunSecurityScanRequest{Image: "demo/budget:1.4.2", Stack: "notes"}, connect.CodeNotFound,
		},
	} {
		if _, err := client.RunSecurityScan(t.Context(), connect.NewRequest(tt.request)); connect.CodeOf(err) != tt.want {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
	}
	runs, err := client.ListRuns(t.Context(), connect.NewRequest(&nodekeepv1.ListRunsRequest{}))
	if err != nil || len(runs.Msg.GetRuns()) != 0 {
		t.Errorf("runs after refused scans = %v, %v", runs, err)
	}
	started, err := client.RunSecurityScan(t.Context(), connect.NewRequest(&nodekeepv1.RunSecurityScanRequest{Image: "demo/budget:1.4.2", Stack: "budget", Container: testID}))
	if err != nil {
		t.Fatal(err)
	}
	if run, log := waitForRun(t, client, started.Msg.GetRun().GetId()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v\n%v", run, log)
	}
}

func TestRenderToProto(t *testing.T) {
	path := func(topic string) secrets.Path {
		return secrets.Path{Scope: secrets.ScopeApps, Target: "budget", Topic: topic}
	}
	at := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		render         gitops.Render
		saved          map[secrets.Path]uint32
		wantSaved      uint32
		wantRunning    uint32
		wantDrifted    bool
		wantRenderTime bool
	}{
		"no secrets":     {render: gitops.Render{Stack: "budget"}},
		"a file by hand": {render: gitops.Render{Stack: "budget", Mode: gitops.RenderEnvFile}},
		"the running version is the saved one": {
			render: gitops.Render{Stack: "budget", Mode: gitops.RenderTmpfs, RenderedAt: at, Sources: []gitops.RenderSource{{Path: path("db"), Version: 4}}},
			saved:  map[secrets.Path]uint32{path("db"): 4}, wantSaved: 4, wantRunning: 4, wantRenderTime: true,
		},
		"a newer version was saved": {
			render: gitops.Render{Stack: "budget", Mode: gitops.RenderTmpfs, RenderedAt: at, Sources: []gitops.RenderSource{{Path: path("db"), Version: 4}}},
			saved:  map[secrets.Path]uint32{path("db"): 5}, wantSaved: 5, wantRunning: 4, wantDrifted: true, wantRenderTime: true,
		},
		"the second secret differs": {
			render: gitops.Render{Stack: "budget", Mode: gitops.RenderTmpfs, RenderedAt: at, Sources: []gitops.RenderSource{{Path: path("db"), Version: 2}, {Path: path("mail"), Version: 7}}},
			saved:  map[secrets.Path]uint32{path("db"): 2, path("mail"): 9}, wantSaved: 9, wantRunning: 7, wantDrifted: true, wantRenderTime: true,
		},
		"the secret was deleted": {
			render:      gitops.Render{Stack: "budget", Mode: gitops.RenderTmpfs, RenderedAt: at, Sources: []gitops.RenderSource{{Path: path("db"), Version: 4}}},
			wantRunning: 4, wantDrifted: true, wantRenderTime: true,
		},
		// Nobody knows what the containers run with.
		"not written since the host started": {
			render: gitops.Render{Stack: "budget", Mode: gitops.RenderTmpfs, Sources: []gitops.RenderSource{{Path: path("db")}}},
			saved:  map[secrets.Path]uint32{path("db"): 5}, wantSaved: 5,
		},
		"the secret of another stack does not count": {
			render: gitops.Render{Stack: "budget", Mode: gitops.RenderTmpfs, RenderedAt: at, Sources: []gitops.RenderSource{{Path: path("db"), Version: 4}}},
			saved:  map[secrets.Path]uint32{path("db"): 4, {Scope: secrets.ScopeApps, Target: "notes", Topic: "db"}: 9}, wantSaved: 4, wantRunning: 4, wantRenderTime: true,
		},
	} {
		message := renderToProto(tt.render, tt.saved)
		if message.GetSavedVersion() != tt.wantSaved || message.GetRunningVersion() != tt.wantRunning || message.GetDrifted() != tt.wantDrifted ||
			(message.GetRenderTime() != nil) != tt.wantRenderTime || len(message.GetSources()) != len(tt.render.Sources) || message.GetMode() != renderModes[tt.render.Mode] {
			t.Errorf("%s: render = %v", name, message)
		}
	}
}

func TestSecretRenders(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	resp, err := client.ListSecrets(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if renders := resp.Msg.GetRenders(); len(renders) != 1 || renders[0].GetStack() != "budget" || renders[0].GetMode() != nodekeepv1.SecretRenderMode_SECRET_RENDER_MODE_NONE || renders[0].GetDrifted() {
		t.Errorf("renders = %v", renders)
	}
}

// registry answers the questions of the checker about the tags of demo/budget,
// and fails the test for any other request: no test may reach a real registry.
type registry struct{ t *testing.T }

func (r registry) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet || request.URL.Host != "registry-1.docker.io" || request.URL.Path != "/v2/demo/budget/tags/list" {
		r.t.Errorf("unexpected request to a registry: %s %s", request.Method, request.URL)
		return nil, fmt.Errorf("no such registry")
	}
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Request: request,
		Body: io.NopCloser(strings.NewReader(`{"name": "demo/budget", "tags": ["1.4.1", "1.4.2", "1.5.0", "latest"]}`)),
	}, nil
}

func TestImageUpdates(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	off, err := client.GetImageUpdates(t.Context(), connect.NewRequest(&nodekeepv1.GetImageUpdatesRequest{}))
	if err != nil || off.Msg.GetEnabled() || len(off.Msg.GetUpdates()) != 0 {
		t.Errorf("updates without the check = %v, %v", off, err)
	}

	checker := imageupdate.New(imageupdate.Config{Enabled: true, Transport: registry{t}})
	t.Cleanup(checker.Close)
	client = serveRepository(t, nil, func(opts *Options) { opts.Images = checker })
	var update *nodekeepv1.ImageUpdate
	// The first answer comes at once, and says that the registry was not asked yet.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		resp, err := client.GetImageUpdates(t.Context(), connect.NewRequest(&nodekeepv1.GetImageUpdatesRequest{}))
		if err != nil || !resp.Msg.GetEnabled() || !resp.Msg.GetDockerAvailable() || len(resp.Msg.GetUpdates()) != 1 {
			t.Fatalf("updates = %v, %v", resp, err)
		}
		if update = resp.Msg.GetUpdates()[0]; update.GetState() != nodekeepv1.ImageUpdateState_IMAGE_UPDATE_STATE_UNSPECIFIED {
			break
		}
	}
	if update.GetState() != nodekeepv1.ImageUpdateState_IMAGE_UPDATE_STATE_AVAILABLE || !update.GetUpdateAvailable() || update.GetCurrentTag() != "1.4.2" || update.GetAvailableTag() != "1.5.0" ||
		update.GetImage() != "demo/budget:1.4.2" || update.GetStack() != "budget" || update.GetService() != "web" || !update.GetManaged() || update.GetCheckTime() == nil ||
		!slices.Equal(update.GetContainerNames(), []string{"budget-web"}) || update.GetScope() != nodekeepv1.StackScope_STACK_SCOPE_APP {
		t.Errorf("update = %v", update)
	}

	review, err := client.ReviewImageUpdate(t.Context(), connect.NewRequest(&nodekeepv1.ReviewImageUpdateRequest{Stack: "budget", Service: "web", Tag: update.GetAvailableTag()}))
	if err != nil {
		t.Fatal(err)
	}
	if change := review.Msg; change.GetPath() != "stacks/budget/compose.yaml" || change.GetLine() != 3 || change.GetCurrentImage() != "demo/budget:1.4.2" ||
		change.GetProposedImage() != "demo/budget:1.5.0" || !gitops.ValidRevision(change.GetRevision()) || change.GetHasRemote() {
		t.Errorf("review = %v", change)
	}
	started, err := client.ApplyImageUpdate(t.Context(), connect.NewRequest(&nodekeepv1.ApplyImageUpdateRequest{
		Stack: "budget", Service: "web", Tag: "1.5.0", ExpectedRevision: review.Msg.GetRevision(), Initiator: "alex@example.com",
	}))
	if err != nil {
		t.Fatal(err)
	}
	run, log := waitForRun(t, client, started.Msg.GetRun().GetId())
	if run.GetKind() != nodekeepv1.RunKind_RUN_KIND_IMAGE_UPDATE || run.GetTarget() != "budget" || run.GetInitiator() != "alex@example.com" {
		t.Errorf("run = %v\n%v", run, log)
	}
	// The commit is made, whatever becomes of the containers that no engine runs
	// here, and the next review starts from it.
	next, err := client.ReviewImageUpdate(t.Context(), connect.NewRequest(&nodekeepv1.ReviewImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.1"}))
	if err != nil || next.Msg.GetCurrentImage() != "demo/budget:1.5.0" || next.Msg.GetRevision() == review.Msg.GetRevision() {
		t.Errorf("review after the update = %v, %v", next, err)
	}
}

func TestImageUpdateIsChecked(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	stale := strings.Repeat("0", 40)
	for name, tt := range map[string]struct {
		request *nodekeepv1.ApplyImageUpdateRequest
		want    connect.Code
	}{
		"a stack that is no name":    {&nodekeepv1.ApplyImageUpdateRequest{Stack: "../budget", Service: "web", Tag: "1.5.0"}, connect.CodeInvalidArgument},
		"a service that is no name":  {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web: {image: evil}", Tag: "1.5.0"}, connect.CodeInvalidArgument},
		"a tag with a shell command": {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0; reboot"}, connect.CodeInvalidArgument},
		"a tag with a line break":    {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0\n    privileged: true"}, connect.CodeInvalidArgument},
		"a tag that is a digest":     {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0@sha256:0123"}, connect.CodeInvalidArgument},
		"a tag that is an option":    {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "-rf"}, connect.CodeInvalidArgument},
		"no such stack":              {&nodekeepv1.ApplyImageUpdateRequest{Stack: "notes", Service: "web", Tag: "1.5.0"}, connect.CodeNotFound},
		"no such service":            {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "worker", Tag: "1.5.0"}, connect.CodeNotFound},
		"the tag in use":             {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.4.2"}, connect.CodeFailedPrecondition},
		"a revision that is none":    {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0", ExpectedRevision: "main"}, connect.CodeInvalidArgument},
		"another revision":           {&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0", ExpectedRevision: stale}, connect.CodeFailedPrecondition},
		"an initiator with a line break": {
			&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0", Initiator: "alex\nroot"}, connect.CodeInvalidArgument,
		},
	} {
		if _, err := client.ApplyImageUpdate(t.Context(), connect.NewRequest(tt.request)); connect.CodeOf(err) != tt.want {
			t.Errorf("%s: apply = %v, want %v", name, err, tt.want)
		}
		if tt.request.GetExpectedRevision() != "" || tt.request.GetInitiator() != "" {
			continue
		}
		review := &nodekeepv1.ReviewImageUpdateRequest{Stack: tt.request.GetStack(), Service: tt.request.GetService(), Tag: tt.request.GetTag()}
		if _, err := client.ReviewImageUpdate(t.Context(), connect.NewRequest(review)); connect.CodeOf(err) != tt.want {
			t.Errorf("%s: review = %v, want %v", name, err, tt.want)
		}
	}
	// Nothing was changed, and nothing started.
	review, err := client.ReviewImageUpdate(t.Context(), connect.NewRequest(&nodekeepv1.ReviewImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0"}))
	if err != nil || review.Msg.GetCurrentImage() != "demo/budget:1.4.2" {
		t.Errorf("review = %v, %v", review, err)
	}
	list, err := client.ListRuns(t.Context(), connect.NewRequest(&nodekeepv1.ListRunsRequest{}))
	if err != nil || len(list.Msg.GetRuns()) != 0 {
		t.Errorf("runs = %v, %v", list, err)
	}
}

// recorded returns the lines that a program which stands for one of the host
// has written about its calls.
func recorded(t *testing.T, path string) []string {
	t.Helper()
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

func TestFirewall(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	resp, err := client.GetFirewallStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetFirewallStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	status := resp.Msg
	if status.GetState() != nodekeepv1.ToolState_TOOL_STATE_READY || status.GetMessage() != "" || !status.GetEnabled() ||
		status.GetDefaultIncoming() != nodekeepv1.FirewallAction_FIREWALL_ACTION_DENY || status.GetDefaultOutgoing() != nodekeepv1.FirewallAction_FIREWALL_ACTION_ALLOW ||
		!slices.Equal(status.GetSshPorts(), []uint32{22}) || !gitops.ValidRevision(status.GetRevision()) || status.GetDesiredMessage() != "" {
		t.Errorf("status = %v", status)
	}
	// The host has a rule that the file lacks, and lacks one of the file.
	if status.GetSyncState() != nodekeepv1.FirewallSyncState_FIREWALL_SYNC_STATE_DRIFTED || len(status.GetRules()) != 2 || len(status.GetDesiredRules()) != 2 || len(status.GetChanges()) != 2 {
		t.Fatalf("status = %v", status)
	}
	if ssh := status.GetRules()[0]; !ssh.GetProtected() || ssh.GetPort() != "22" || ssh.GetProtocol() != "tcp" || ssh.GetAction() != nodekeepv1.FirewallAction_FIREWALL_ACTION_LIMIT ||
		ssh.GetDirection() != nodekeepv1.FirewallDirection_FIREWALL_DIRECTION_IN || ssh.GetComment() != "SSH" || !ssh.GetManaged() || ssh.GetSpec() != "limit 22/tcp comment 'SSH'" {
		t.Errorf("rule for SSH = %v", ssh)
	}
	if add := status.GetChanges()[0]; add.GetKind() != nodekeepv1.FirewallChangeKind_FIREWALL_CHANGE_KIND_ADD_RULE || add.GetRule().GetPort() != "80,443" {
		t.Errorf("first change = %v", add)
	}
	if remove := status.GetChanges()[1]; remove.GetKind() != nodekeepv1.FirewallChangeKind_FIREWALL_CHANGE_KIND_REMOVE_RULE || remove.GetRule().GetPort() != "9000" || remove.GetRule().GetProtected() {
		t.Errorf("second change = %v", remove)
	}

	stale := strings.Repeat("0", 40)
	if _, err := client.ApplyFirewall(t.Context(), connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{ExpectedRevision: stale})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("apply of another revision = %v, want a failed precondition", err)
	}
	if _, err := client.ApplyFirewall(t.Context(), connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{ExpectedRevision: "main"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("apply of something that is no revision = %v, want an invalid argument", err)
	}
	if _, err := client.ApplyFirewall(t.Context(), connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{Initiator: "alex\nroot"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("apply for an invalid initiator = %v, want an invalid argument", err)
	}
	if calls := recorded(t, firewallCalls); calls != nil {
		t.Fatalf("refused applies have changed the firewall: %q", calls)
	}

	started, err := client.ApplyFirewall(t.Context(), connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{ExpectedRevision: status.GetRevision(), Initiator: "alex@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	run, log := waitForRun(t, client, started.Msg.GetRun().GetId())
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetKind() != nodekeepv1.RunKind_RUN_KIND_FIREWALL_APPLY || run.GetRevision() != status.GetRevision() || run.GetInitiator() != "alex@example.com" {
		t.Errorf("run = %v\n%v", run, log)
	}
	// The rule for SSH is neither removed nor replaced.
	want := []string{"allow in from any to any port 80,443 proto tcp comment Reverse proxy", "--force delete allow in from any to any port 9000 proto tcp"}
	if calls := recorded(t, firewallCalls); !slices.Equal(calls, want) {
		t.Errorf("calls of UFW = %q, want %q", calls, want)
	}
}

// TestFirewallRefusesLockout checks that a file which would lock the
// administrator out is refused before a run starts, and changes nothing.
func TestFirewallRefusesLockout(t *testing.T) {
	for name, tt := range map[string]struct {
		file, status string
		want         string
	}{
		"a rule that blocks SSH": {
			"version: 1\nrules:\n  - {port: 443, proto: tcp, action: allow}\n  - {port: 22, proto: tcp, action: deny}\n", "",
			"blocks incoming connections to port 22",
		},
		"a range that contains the port": {"version: 1\nrules:\n  - {port: \"1:1024\", proto: tcp, action: reject}\n", "", "port 22"},
		"turning on without a rule for SSH": {
			"version: 1\nrules:\n  - {port: 443, proto: tcp, action: allow}\n", `printf 'Status: inactive\n'`,
			"does not turn the firewall on",
		},
		"a file that cannot be read": {"version: 1\nrules:\n  - {port: 22, proto: tcp, action: allow, password: hunter2}\n", "", "The file firewall.yaml cannot be used: "},
	} {
		t.Run(name, func(t *testing.T) {
			client := serveRepository(t, map[string]string{"firewall.yaml": tt.file}, nil)
			if tt.status != "" {
				faketool.Install(t, "ufw", `case "$*" in
"status verbose") `+tt.status+` ;;
"show added") printf "Added user rules (see 'ufw status' for running firewall):\n(None)\n" ;;
*) echo "$*" >> '`+firewallCalls+`' ;;
esac`)
			}
			status, err := client.GetFirewallStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetFirewallStatusRequest{}))
			if err != nil || !strings.Contains(status.Msg.GetDesiredMessage(), tt.want) || strings.Contains(status.Msg.String(), "hunter2") {
				t.Errorf("status = %v, %v; want the message %q", status, err, tt.want)
			}
			_, err = client.ApplyFirewall(t.Context(), connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{Initiator: "alex@example.com"}))
			if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("apply = %v, want a failed precondition with %q", err, tt.want)
			}
			list, err := client.ListRuns(t.Context(), connect.NewRequest(&nodekeepv1.ListRunsRequest{}))
			if err != nil || len(list.Msg.GetRuns()) != 0 {
				t.Errorf("runs = %v, %v", list, err)
			}
			if calls := recorded(t, firewallCalls); calls != nil {
				t.Errorf("the firewall was changed: %q", calls)
			}
		})
	}
}

func TestFirewallThatIsNotManaged(t *testing.T) {
	// No file: the firewall is shown, and nothing can be applied.
	directory := newRepository(t)
	if err := os.Remove(filepath.Join(directory, "firewall.yaml")); err != nil {
		t.Fatal(err)
	}
	commitFiles(t, directory, nil)
	tracker := runs.NewTracker()
	config, err := gitops.New(gitops.Config{Directory: directory, Branch: "main", DockerCommand: "true"}, fakeEngine{}, tracker)
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: tracker, GitOps: config}
	addPosture(t, &opts)
	client, _ := serveOptions(t, opts)
	status, err := client.GetFirewallStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetFirewallStatusRequest{}))
	if err != nil || status.Msg.GetSyncState() != nodekeepv1.FirewallSyncState_FIREWALL_SYNC_STATE_UNMANAGED || len(status.Msg.GetRules()) != 2 || len(status.Msg.GetChanges()) != 0 {
		t.Errorf("status without a file = %v, %v", status, err)
	}
	if _, err := client.ApplyFirewall(t.Context(), connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("apply without a file = %v, want a failed precondition", err)
	}

	// No permission: the agent runs no program at all.
	opts.Firewall = nil
	client, _ = serveOptions(t, opts)
	status, err = client.GetFirewallStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetFirewallStatusRequest{}))
	if err != nil || status.Msg.GetState() != nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE || status.Msg.GetMessage() != noFirewall || len(status.Msg.GetRules()) != 0 {
		t.Errorf("status without the permission = %v, %v", status, err)
	}
	if _, err := client.ApplyFirewall(t.Context(), connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("apply without the permission = %v, want a failed precondition", err)
	}
}

func TestSelfUpgrade(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	resp, err := client.GetSelfUpgradeStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetSelfUpgradeStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	// The search for releases is off in tests: no test may reach the network.
	if status := resp.Msg; status.GetState() != nodekeepv1.ToolState_TOOL_STATE_READY || status.GetCurrentVersion() != "v1.2.3" || status.GetLatestVersion() != "" ||
		status.GetUpdateAvailable() || status.GetCheckTime() != nil || status.GetLastUpgrade() != nil || status.GetMessage() == "" {
		t.Errorf("status = %v", status)
	}

	for name, tt := range map[string]struct {
		request *nodekeepv1.ApplySelfUpgradeRequest
		want    connect.Code
	}{
		"no version":                {&nodekeepv1.ApplySelfUpgradeRequest{}, connect.CodeInvalidArgument},
		"a version without a v":     {&nodekeepv1.ApplySelfUpgradeRequest{Version: "1.2.4"}, connect.CodeInvalidArgument},
		"a pre-release":             {&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.4-rc.1"}, connect.CodeInvalidArgument},
		"a shell command":           {&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.4; reboot"}, connect.CodeInvalidArgument},
		"an option of the script":   {&nodekeepv1.ApplySelfUpgradeRequest{Version: "--tarball=/tmp/evil.tar.gz"}, connect.CodeInvalidArgument},
		"a line break":              {&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.4\n"}, connect.CodeInvalidArgument},
		"the version that runs":     {&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.3"}, connect.CodeFailedPrecondition},
		"an older version":          {&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.1.9"}, connect.CodeFailedPrecondition},
		"an initiator that is none": {&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.4", Initiator: "alex\nroot"}, connect.CodeInvalidArgument},
	} {
		if _, err := client.ApplySelfUpgrade(t.Context(), connect.NewRequest(tt.request)); connect.CodeOf(err) != tt.want {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
	}
	if calls := recorded(t, upgradeCalls); calls != nil {
		t.Fatalf("refused upgrades have reached systemd: %q", calls)
	}

	started, err := client.ApplySelfUpgrade(t.Context(), connect.NewRequest(&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.4", Initiator: "alex@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	run, _ := waitForRun(t, client, started.Msg.GetRun().GetId())
	if run.GetKind() != nodekeepv1.RunKind_RUN_KIND_SELF_UPGRADE || run.GetInitiator() != "alex@example.com" {
		t.Errorf("run = %v", run)
	}
	// The version is one argument of its own, after the script, and nothing of
	// the request is part of any other.
	calls := recorded(t, upgradeCalls)
	if len(calls) < 2 || calls[len(calls)-1] != "v1.2.4" || !slices.Contains(calls, "--unit=nodekeep-self-upgrade") || strings.Contains(strings.Join(calls[:len(calls)-1], "\n"), "alex") {
		t.Errorf("arguments of systemd-run = %q", calls)
	}
	resp, err = client.GetSelfUpgradeStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetSelfUpgradeStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if last := resp.Msg.GetLastUpgrade(); last.GetRunId() != run.GetId() || last.GetTargetVersion() != "v1.2.4" || last.GetPreviousVersion() != "v1.2.3" || last.GetInitiator() != "alex@example.com" || last.GetStartTime() == nil {
		t.Errorf("last upgrade = %v", last)
	}
}

func TestSelfUpgradeIsUnavailable(t *testing.T) {
	client, _ := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: runs.NewTracker()})
	status, err := client.GetSelfUpgradeStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetSelfUpgradeStatusRequest{}))
	if err != nil || status.Msg.GetState() != nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE || status.Msg.GetMessage() != noSelfUpgrade {
		t.Errorf("status = %v, %v", status, err)
	}
	if _, err := client.ApplySelfUpgrade(t.Context(), connect.NewRequest(&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.4"})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("apply = %v, want a failed precondition", err)
	}
	// The same host shows no hardening facts and no updates of images, and fails
	// no request because of that.
	for _, action := range []string{"containers.hardening.read", "images.updates.read", "firewall.status.read"} {
		if err := calls(client)[action](t.Context()); err != nil {
			t.Errorf("%s = %v", action, err)
		}
	}
	for _, action := range []string{"images.update.review", "images.update.apply", "firewall.apply"} {
		if err := calls(client)[action](t.Context()); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("%s = %v, want a failed precondition", action, err)
		}
	}
}
