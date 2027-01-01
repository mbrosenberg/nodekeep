package stack

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func cleanUp() *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_CleanUp{CleanUp: &nodekeepv1.CleanUp{}}}
}

func (b *browser) node() *nodekeepv1.GetNodeResponse {
	b.Helper()
	response, err := b.api.GetNode(b.Context(), connect.NewRequest(&nodekeepv1.GetNodeRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func TestNode(t *testing.T) {
	s, b := admin(t)
	node := b.node()
	if node.GetHostName() != "nodekeep" || node.GetModel() != "Raspberry Pi 4 Model B Rev 1.5" || node.GetTimeZone() != "Europe/Zurich" || node.GetNetwork().GetNow().GetAddress() != "192.168.1.20/24" || node.GetNetwork().GetBlocked() != "" || !node.GetWatchesPower() {
		t.Errorf("node = %v", node)
	}
	changed := func(name, zone string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeNode{ChangeNode: &nodekeepv1.ChangeNode{HostName: name, TimeZone: zone}}}
	}
	b.refused(changed("nodekeep", "Europe/Zurich"))
	b.refused(changed("node keep", "Europe/Zurich"))
	b.refused(changed("nodekeep", "../../etc/passwd"))
	run := b.must(changed("cellar", "Europe/Lisbon"))
	if node := b.node(); node.GetHostName() != "cellar" || node.GetTimeZone() != "Europe/Lisbon" {
		t.Errorf("node = %v", node)
	}
	b.must(undo(run))
	if node := b.node(); node.GetHostName() != "nodekeep" || node.GetTimeZone() != "Europe/Zurich" {
		t.Errorf("node = %v", node)
	}

	// A name that Nodekeep would not give may stay, but there is no way back to it.
	if err := os.WriteFile(filepath.Join(s.Host.Root, "etc/hostname"), []byte("Old.Name\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.must(undo(b.must(changed("Old.Name", "Europe/Lisbon"))))
	if b.must(changed("cellar", "Europe/Zurich")).GetCanUndo() {
		t.Error("a run offers to go back to a name that is not valid")
	}
}

func TestSSHKeys(t *testing.T) {
	s, b := admin(t)
	keys := func() []*nodekeepv1.SshKey {
		users := b.node().GetUsers()
		return users[slices.IndexFunc(users, func(u *nodekeepv1.NodeUser) bool { return u.GetName() == "alex" })].GetKeys()
	}
	add := func(user, key string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_AddSshKey{AddSshKey: &nodekeepv1.AddSshKey{User: user, PublicKey: key}}}
	}
	first := keys()[0]
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSshKey{RemoveSshKey: &nodekeepv1.RemoveSshKey{User: "alex", Fingerprint: first.GetFingerprint()}}})
	if left := keys(); len(left) != 0 {
		t.Errorf("keys = %v", left)
	}
	b.must(undo(run))
	if again := keys(); len(again) != 1 || again[0].GetFingerprint() != first.GetFingerprint() || again[0].GetComment() != "alex@laptop" {
		t.Errorf("keys = %v", again)
	}
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g"
	b.refused(add("alex", key)) // It is there already.
	b.refused(add("nobody", key))
	b.refused(add("alex", "ssh-ed25519 AAAA"))
	b.must(add("root", key))

	// A user can break the own file, but not the page for all others.
	file := filepath.Join(s.Host.Root, "home/alex/.ssh/authorized_keys")
	if err := errors.Join(os.Remove(file), os.Symlink("/etc/passwd", file)); err != nil {
		t.Fatal(err)
	}
	for _, user := range b.node().GetUsers() {
		if user.GetUnreadable() != (user.GetName() == "alex") {
			t.Errorf("user = %v", user)
		}
	}
	b.refused(add("alex", key))
}

func TestNodeServices(t *testing.T) {
	_, b := admin(t)
	state := func(name string) nodekeepv1.ServiceState {
		response, err := b.api.ListServices(t.Context(), connect.NewRequest(&nodekeepv1.ListServicesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		services := response.Msg.GetServices()
		if services[0].GetName() != "fancontrol" && name == "ssh" {
			t.Errorf("a problem comes first, not %s", services[0].GetName())
		}
		return services[slices.IndexFunc(services, func(s *nodekeepv1.NodeService) bool { return s.GetName() == name })].GetState()
	}
	control := func(name string, action nodekeepv1.ServiceAction) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_ControlService{ControlService: &nodekeepv1.ControlService{Name: name, Action: action}}}
	}
	const start, stop, restart = nodekeepv1.ServiceAction_SERVICE_ACTION_START, nodekeepv1.ServiceAction_SERVICE_ACTION_STOP, nodekeepv1.ServiceAction_SERVICE_ACTION_RESTART
	run := b.must(control("ssh", stop))
	if got := state("ssh"); got != nodekeepv1.ServiceState_SERVICE_STATE_STOPPED {
		t.Errorf("state = %v", got)
	}
	b.refused(control("ssh", restart))
	b.must(undo(run))
	if got := state("ssh"); got != nodekeepv1.ServiceState_SERVICE_STATE_RUNNING {
		t.Errorf("state = %v", got)
	}
	b.refused(control("ssh", start))
	b.refused(control("docker", stop))
	b.refused(control("nodekeep-agent", restart))
	b.refused(control("unknown", start))
	b.must(control("smbd", restart))
	if got := state("smbd"); got != nodekeepv1.ServiceState_SERVICE_STATE_RUNNING {
		t.Errorf("state = %v", got)
	}

	stream, err := b.api.StreamLogs(t.Context(), connect.NewRequest(&nodekeepv1.StreamLogsRequest{Node: true, Service: "smbd", Tail: 10}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	if entries := stream.Msg().GetEntries(); len(entries) != 1 || entries[0].GetSource() != "smbd" || !entries[0].GetProblem() {
		t.Errorf("entries = %v", entries)
	}
}

func TestStorage(t *testing.T) {
	_, b := admin(t)
	storage := func() *nodekeepv1.GetStorageResponse {
		response, err := b.api.GetStorage(t.Context(), connect.NewRequest(&nodekeepv1.GetStorageRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	before := storage()
	if disks := before.GetDisks(); len(disks) != 3 || disks[0].GetHealth() != nodekeepv1.DiskHealth_DISK_HEALTH_GOOD || disks[0].GetWornPercent() != 3 || len(disks[0].GetMounts()) != 1 {
		t.Errorf("disks = %v", before.GetDisks())
	}
	if len(before.GetRemovable()) != 3 || len(before.GetUses()) != 4 {
		t.Errorf("storage = %v", before)
	}
	var sum uint64
	for _, item := range before.GetRemovable() {
		sum += item.GetSizeBytes()
	}
	if before.GetRemovableOnSystemBytes() != sum {
		t.Errorf("a clean-up frees %d of %d on the disk of the system", before.GetRemovableOnSystemBytes(), sum)
	}
	b.must(cleanUp())
	if left := storage().GetRemovable(); len(left) > 0 {
		t.Errorf("removable = %v", left)
	}
	b.refused(cleanUp())
}

func TestAddressOfTheNode(t *testing.T) {
	s, b := admin(t)
	fixed := func(address string) *nodekeepv1.Change {
		addressing := &nodekeepv1.NodeAddressing{Address: address, Automatic: address == ""}
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeNodeAddress{ChangeNodeAddress: &nodekeepv1.ChangeNodeAddress{Addressing: addressing}}}
	}
	configured := func() string {
		data, err := os.ReadFile(filepath.Join(s.Host.Root, "etc/network/interfaces"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	first := configured()
	b.refused(fixed(""))
	b.refused(fixed("192.168.1.1"))
	b.refused(fixed("192.168.1.0/24"))

	// Before the next restart, it goes back exactly.
	run := b.must(fixed("192.168.1.21"))
	network := b.node().GetNetwork()
	if network.GetNow().GetAddress() != "192.168.1.20/24" || network.GetNext().GetAddress() != "192.168.1.21/24" || !strings.Contains(configured(), "address 192.168.1.21/24") {
		t.Errorf("network = %v, configured:\n%s", network, configured())
	}
	if got := b.network().GetSettings().GetAddress(); got != "192.168.1.21" {
		t.Errorf("the platform uses %s", got)
	}
	b.refused(fixed("192.168.1.22"))
	b.must(undo(run))
	if network := b.node().GetNetwork(); network.GetNext() != nil || configured() != first || b.network().GetSettings().GetAddress() != "192.168.1.20" {
		t.Errorf("network = %v, configured:\n%s", network, configured())
	}
	// One that the node had before stays when it goes back.
	if _, err := s.Host.Output(t.Context(), command.Command{Args: []string{"ip", "address", "add", "192.168.1.22/24", "dev", "end0"}}); err != nil {
		t.Fatal(err)
	}
	b.must(undo(b.must(fixed("192.168.1.22"))))
	if out, err := s.Host.Output(t.Context(), command.Command{Args: []string{"ip", "-json", "address", "show"}}); err != nil || !strings.Contains(string(out), "192.168.1.22") || strings.Contains(string(out), "192.168.1.21") {
		t.Errorf("addresses = %s, %v", out, err)
	}
	// The address of today can become a fixed one.
	b.must(fixed("192.168.1.20/24"))
	if !strings.Contains(configured(), "iface end0 inet static") {
		t.Errorf("configured:\n%s", configured())
	}
}

func TestAddressThatDoesNotWork(t *testing.T) {
	s, b := admin(t)
	interfaces := filepath.Join(s.Host.Root, "etc/network/interfaces")
	before, err := os.ReadFile(interfaces)
	if err != nil {
		t.Fatal(err)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeNodeAddress{ChangeNodeAddress: &nodekeepv1.ChangeNodeAddress{Addressing: &nodekeepv1.NodeAddressing{Address: "192.168.1.21"}}}})
	if err := s.Agent.FollowAddress(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(interfaces); err != nil || string(after) == string(before) {
		t.Fatalf("the node waits for its restart, but it has %s, %v", after, err)
	}

	// After its restart, the node does not have the address.
	first := filepath.Join(s.Host.Root, "proc/1/stat")
	if err := errors.Join(os.MkdirAll(filepath.Dir(first), 0o700), os.WriteFile(first, []byte("1 (systemd) S"+strings.Repeat(" 7", 30)), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent.FollowAddress(t.Context()); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); b.network().GetSettings().GetAddress() != "192.168.1.20"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the platform still uses the other address")
		}
	}
	if after, err := os.ReadFile(interfaces); err != nil || string(after) != string(before) {
		t.Errorf("the node has %s, %v", after, err)
	}
	if next := b.node().GetNetwork().GetNext(); next != nil {
		t.Errorf("the next address is %v", next)
	}
}

func TestFollowAddressAfterRestart(t *testing.T) {
	s, b := admin(t)
	if _, err := platform.HomeAddress(); err != nil {
		t.Skip("this computer has no network")
	}
	id := b.begin(b.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestartNode{RestartNode: &nodekeepv1.RestartNode{}}}))
	if err := s.Agent.FollowAddress(t.Context()); err != nil { // The new address has to stay for a while.
		t.Fatal(err)
	}
	// While the node restarts, nothing else may change it. That must not be the last try.
	for range 2 {
		if err := s.Agent.FollowAddress(t.Context()); err == nil || errors.Is(err, change.ErrBusy) {
			t.Errorf("FollowAddress() = %v during %s", err, id)
		}
	}
}

func TestLoad(t *testing.T) {
	_, b := admin(t)
	samples := func(days int32, containers ...string) []*nodekeepv1.Sample {
		response, err := b.api.ListSamples(b.Context(), connect.NewRequest(&nodekeepv1.ListSamplesRequest{Days: days, Containers: containers}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetSamples()
	}
	// The agent reads what it has saved while it starts.
	for end := time.Now().Add(10 * time.Second); len(samples(1)) < 20 && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	for days, want := range map[int32]int{0: 1, 1: 1, 7: 7, 30: 20, 1 << 30: 20} {
		got := samples(days)
		if len(got) == 0 || len(got) > 302 {
			t.Errorf("%d samples of %d days", len(got), days)
			continue
		}
		if since := time.Since(got[0].GetTime().AsTime()); since > time.Duration(want)*24*time.Hour+time.Minute || since < time.Duration(want)*24*time.Hour-2*time.Hour {
			t.Errorf("the samples of %d days begin %v ago, want %d days", days, since, want)
		}
	}
	old, now := samples(30)[0], samples(30)
	if old.GetTemperatureCelsius() < 44 || math.Round(float64(now[len(now)-1].GetTemperatureCelsius())) != 48 || samples(7, "photos-web")[0].TemperatureCelsius != nil {
		t.Errorf("the temperature was %v and is %v", old, now[len(now)-1])
	}
	app, web, database := samples(7, "photos-web", "photos-db"), samples(7, "photos-web"), samples(7, "photos-db")
	// The means of the load are rounded, each for itself.
	sameLoad := func(a, b float32) bool { return math.Abs(float64(a-b)) < 0.001 }
	if len(app) == 0 || app[0].GetMemoryBytes() != web[0].GetMemoryBytes()+database[0].GetMemoryBytes() || !sameLoad(app[0].GetCpuPercent(), web[0].GetCpuPercent()+database[0].GetCpuPercent()) {
		t.Errorf("an app has used %v, want the sum of %v and %v", app, web, database)
	}
}
