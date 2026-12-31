package stack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const films = "5a1e0f6c-0000-4000-8000-0000000000bb"

func eraseDisk(name, id, kind string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_UseDisk{UseDisk: &nodekeepv1.UseDisk{Name: name, Content: &nodekeepv1.UseDisk_Erase{Erase: &nodekeepv1.EraseDisk{Id: id, FileSystem: kind}}}}}
}

func keepDisk(name, uuid string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_UseDisk{UseDisk: &nodekeepv1.UseDisk{Name: name, Content: &nodekeepv1.UseDisk_Keep{Keep: uuid}}}}
}

func removeDisk(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveDisk{RemoveDisk: &nodekeepv1.RemoveDisk{Name: name}}}
}

func (b *browser) disks() map[string]*nodekeepv1.Disk {
	b.Helper()
	response, err := b.api.GetStorage(b.Context(), connect.NewRequest(&nodekeepv1.GetStorageRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	disks := map[string]*nodekeepv1.Disk{}
	for _, disk := range response.Msg.GetDisks() {
		disks[disk.GetDisplayName()] = disk
	}
	return disks
}

// filmsDisk is one that somebody has used at another computer.
var filmsDisk = fake.Disk{Name: "sdb", Model: "Example Films", Serial: "EX-2000-01", Bus: "usb", Size: 2 << 40, FileSystem: "ext4", Label: "films", UUID: films, Used: 340 << 30}

// withFilms is a node with a disk that is full of films, which nobody uses yet.
func withFilms(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := admin(t)
	if err := s.Host.Plug(filmsDisk); err != nil {
		t.Fatal(err)
	}
	return s, b
}

// model returns a disk by its model, because several of them can be new.
func (b *browser) model(model string) *nodekeepv1.Disk {
	b.Helper()
	response, err := b.api.GetStorage(b.Context(), connect.NewRequest(&nodekeepv1.GetStorageRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, disk := range response.Msg.GetDisks() {
		if disk.GetModel() == model {
			return disk
		}
	}
	return nil
}

func (s *Stack) holdDisks(b *browser) {
	b.Helper()
	if err := s.Agent.HoldDisks(b.Context()); err != nil {
		b.Fatal(err)
	}
}

// times returns how often the history has one of these titles.
func (b *browser) times(titles ...string) int {
	b.Helper()
	response, err := b.api.ListHistory(b.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{PageSize: 200}))
	if err != nil {
		b.Fatal(err)
	}
	count := 0
	for _, entry := range response.Msg.GetEntries() {
		if slices.Contains(titles, entry.GetTitle()) {
			count++
		}
	}
	return count
}

func TestEraseDisk(t *testing.T) {
	s, b := withFilms(t)
	card := b.model("")
	for name, change := range map[string]*nodekeepv1.Change{
		"no name":           eraseDisk("", card.GetId(), "ext4"),
		"a path":            eraseDisk("../etc", card.GetId(), "ext4"),
		"no disk":           eraseDisk("media", "", "ext4"),
		"another disk":      eraseDisk("media", strings.Repeat("0", 64), "ext4"),
		"ntfs":              eraseDisk("media", card.GetId(), "ntfs"),
		"nothing":           {Change: &nodekeepv1.Change_UseDisk{UseDisk: &nodekeepv1.UseDisk{Name: "media"}}},
		"the system":        keepDisk("media", "5a1e0f6c-0000-4000-8000-000000000001"),
		"a disk of no name": removeDisk("media"),
	} {
		if got := b.refused(change); got == "" {
			t.Errorf("%s is not refused", name)
		}
	}
	if b.disks()["System"].GetId() != "" {
		t.Error("somebody could erase the system")
	}

	change := eraseDisk(" Media ", card.GetId(), "xfs")
	plan := b.plan(change)
	if want := []string{
		"This is the SD card, 30 GB, with the serial number 0x1f2e3d4c.", "On it now: nothing that Nodekeep knows. Everything on it is gone then, and nobody can bring it back.",
	}; !plan.GetFinal() || !slices.Equal(plan.GetWarnings(), want) {
		t.Errorf("plan = %v", plan)
	}
	if got := b.plan(eraseDisk("media", b.model("Example Films").GetId(), "ext4")).GetWarnings(); got[0] != "This is the USB disk Example Films, 2.0 TB, with the serial number EX-2000-01." || !strings.Contains(got[1], "ext4 “films” with 340 GB of files.") {
		t.Errorf("warnings = %q", got)
	}
	run := b.must(change)
	if run.GetCanUndo() || s.Host.Package("xfsprogs") == "" {
		t.Errorf("run = %v", run)
	}
	media := b.disks()["Media"]
	if media.GetName() != "media" || media.GetMounts()[0].GetPath() != "/srv/media" || media.GetId() != "" || media.GetMissing() || media.GetBlocked() != "" {
		t.Errorf("disk = %v", media)
	}
	if got := b.refused(change); !strings.Contains(got, "There is a disk with the name media already") {
		t.Errorf("refused = %q", got)
	}
	// Whoever still has the page from before cannot erase it again.
	b.refused(eraseDisk("other", card.GetId(), "ext4"))
	b.must(removeDisk("media"))
	if left, _ := filepath.Glob(filepath.Join(s.Host.Root, "etc/systemd/system/*")); len(left) > 0 {
		t.Errorf("left = %q", left)
	}
	if again := b.model(""); len(again.GetParts()) != 1 || again.GetParts()[0].GetFileSystem() != "xfs" || again.GetParts()[0].GetLabel() != "media" {
		t.Errorf("disk = %v", again)
	}
}

// TestSwapDisk changes the disk between the plan and the run.
func TestSwapDisk(t *testing.T) {
	s, b := withFilms(t)
	plan := b.plan(eraseDisk("media", b.model("Example Films").GetId(), "ext4"))
	if err := s.Host.Plug(fake.Disk{Name: "sdb", Model: "Example Films", Serial: "EX-2000-02", Bus: "usb", Size: 2 << 40, FileSystem: "ext4", Label: "films", UUID: films, Used: 340 << 30}); err != nil {
		t.Fatal(err)
	}
	run, lines := b.follow(b.begin(plan))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(strings.Join(lines, "\n"), "Nothing was erased") {
		t.Errorf("run = %v", run)
	}
	b.must(keepDisk("films", films))
}

func TestKeepDisk(t *testing.T) {
	s, b := withFilms(t)
	run := b.must(keepDisk("films", films))
	b.refused(keepDisk("other", films))
	b.must(undo(run))
	if got := b.disks(); got["Films"] != nil {
		t.Errorf("disks = %v", got)
	}
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	if got := b.disks()["Films"].GetUses(); !slices.Equal(got, []string{"Photos"}) {
		t.Errorf("uses = %q", got)
	}
	if got := b.refused(removeDisk("films")); !strings.Contains(got, "Photos uses this disk") {
		t.Errorf("refused = %q", got)
	}
	sizes, err := b.api.GetAppSizes(t.Context(), connect.NewRequest(&nodekeepv1.GetAppSizesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := sizes.Msg.GetSizes()[0]; got.GetApp() != "photos" || !slices.Equal(got.GetDisks(), []string{"System", "Films"}) && !slices.Equal(got.GetDisks(), []string{"Films", "System"}) || got.GetFilesBytes() < 340000000000 || got.GetSystemBytes() >= got.GetFilesBytes() {
		t.Errorf("sizes = %v", sizes.Msg)
	}
}

func TestDiskInUse(t *testing.T) {
	_, b := withFilms(t)
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: onDisk("/nodekeep")}))
	backup := b.disks()["Backup"]
	if backup.GetId() != "" || len(backup.GetParts()) > 0 || !slices.Equal(backup.GetUses(), []string{"Backups"}) {
		t.Errorf("disk = %v", backup)
	}
	if got := b.refused(keepDisk("backup", portable)); !strings.Contains(got, "The backups go to it.") {
		t.Errorf("refused = %q", got)
	}
	// A disk in use can take the backups too.
	b.must(keepDisk("films", films))
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Disk: films, Path: "/nodekeep"}}}}))
	options, err := b.api.GetBackupOptions(t.Context(), connect.NewRequest(&nodekeepv1.GetBackupOptionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(options.Msg.GetDisks(), func(disk *nodekeepv1.BackupDisk) bool { return disk.GetId() == films && disk.GetTitle() == "Films" }) {
		t.Errorf("disks for backups = %v", options.Msg.GetDisks())
	}
	if got := b.refused(removeDisk("films")); !strings.Contains(got, "backups go to this disk") {
		t.Errorf("refused = %q", got)
	}
	// A volume of Docker can be on a disk too, and an app can wait for one without a container.
	b.must(keepDisk("portable", portable))
	b.must(addApp(&nodekeepv1.AddApp{Name: "links", Title: "Links", Compose: "services:\n  web:\n    image: ghcr.io/example/links:1.0.0\n    volumes: [data:/data]\nvolumes:\n  data:\n    driver_opts: {type: none, o: bind, device: /srv/portable/links}\n"}))
	if got := b.refused(removeDisk("portable")); !strings.Contains(got, "Links uses this disk") {
		t.Errorf("refused = %q", got)
	}
}

func TestMissingDisk(t *testing.T) {
	s, b := withFilms(t)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic}, "secret-token"))
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Engine.Mount("wiki", "/srv/films")
	s.Engine.Settle()
	s.holdDisks(b)
	s.Internet.Messages()
	s.told(b)

	if err := s.Host.Unplug("sdb"); err != nil {
		t.Fatal(err)
	}
	s.holdDisks(b)
	b.eventually("nothing uses the disk", func() bool { return !s.Engine.Runs("photos-web") && !s.Engine.Runs("wiki") })
	if !s.Engine.Runs("photos-db") {
		t.Error("the database does not need the disk")
	}
	disk := b.disks()["Films"]
	if !disk.GetMissing() || disk.GetBlocked() != "It is not connected." || !slices.Equal(disk.GetUses(), []string{"Photos", "wiki"}) || disk.GetSizeBytes() == 0 {
		t.Errorf("disk = %v", disk)
	}
	if got := b.problemOf("photos"); got != "photos-web waits for the disk films, which is missing." {
		t.Errorf("problem = %q", got)
	}
	start := &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}}
	if got := b.refused(start); !strings.Contains(got, "needs the disk films") {
		t.Errorf("refused = %q", got)
	}
	b.eventually("the runs are over", func() bool { return !b.stack.changes.Locked("workload/photos", "container/wiki") })
	if got := s.told(b); !slices.Equal(got, []string{"The disk films is missing"}) {
		t.Errorf("the phone has %q", got)
	}
	// It does not stop again and again, and not start without the disk.
	s.holdDisks(b)
	if times := b.times("Stop Photos", "Stop wiki", "Start Photos", "Start wiki"); times != 2 {
		t.Errorf("there are %d runs", times)
	}

	// The agent remembers it after a restart, and Docker has tried in vain to start one more.
	s.Agent.Close()
	if err := s.Host.Replug("sdb"); err != nil {
		t.Fatal(err)
	}
	s.life.kill()
	b.restart(nil)
	s.holdDisks(b)
	b.eventually("all runs again", func() bool { return s.Engine.Runs("photos-web") && s.Engine.Runs("wiki") })
	b.eventually("the runs are over", func() bool { return !b.stack.changes.Locked("workload/photos", "container/wiki") })
	if got := s.told(b); !slices.Equal(got, []string{"The disk films is back"}) {
		t.Errorf("the phone has %q", got)
	}
	s.holdDisks(b)
	s.holdDisks(b)
	if times := b.times("Start Photos", "Start wiki"); times != 2 {
		t.Errorf("there are %d runs", times)
	}
	if disk := b.disks()["Films"]; disk.GetMissing() || b.problemOf("photos") != "" {
		t.Errorf("disk = %v, problem = %q", disk, b.problemOf("photos"))
	}
}

// TestDiskMissingAtStart is a start of the node without the disk: Docker could not start what
// needs it, and somebody has stopped another container before.
func TestDiskMissingAtStart(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Engine.Mount("wiki", "/srv/films")
	b.must(stop("", "wiki"))
	s.Engine.Find("photos-web").Running = false
	if err := s.Host.Unplug("sdb"); err != nil {
		t.Fatal(err)
	}
	s.holdDisks(b)
	s.Engine.TryStart("photos-web")
	s.holdDisks(b)
	if got := b.problemOf("photos"); got != "photos-web waits for the disk films, which is missing." {
		t.Errorf("problem = %q", got)
	}
	if err := s.Host.Replug("sdb"); err != nil {
		t.Fatal(err)
	}
	s.holdDisks(b)
	b.eventually("Photos runs again", func() bool { return s.Engine.Runs("photos-web") })
	time.Sleep(50 * time.Millisecond)
	if s.Engine.Runs("wiki") {
		t.Error("somebody has stopped the wiki")
	}
}

// TestDiskBackBeforeDocker has a disk that is there again before Docker says who waits for it.
func TestDiskBackBeforeDocker(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Engine.Find("photos-web").Running = false
	if err := s.Host.Unplug("sdb"); err != nil {
		t.Fatal(err)
	}
	s.holdDisks(b)
	s.Engine.TryStart("photos-web")
	s.Engine.SetBusy(true)
	if err := s.Host.Replug("sdb"); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent.HoldDisks(t.Context()); err == nil {
		t.Error("nothing says that Docker does not answer")
	}
	s.Engine.SetBusy(false)
	s.holdDisks(b)
	b.eventually("Photos runs again", func() bool { return s.Engine.Runs("photos-web") })
}

// TestDiskGoesAgain has a disk that goes again before Nodekeep sees that everything runs, as with
// a loose cable.
func TestDiskGoesAgain(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	for range 2 {
		if err := s.Host.Unplug("sdb"); err != nil {
			t.Fatal(err)
		}
		b.eventually("Photos stands still", func() bool {
			s.holdDisks(b)
			return !s.Engine.Runs("photos-web")
		})
		if err := s.Host.Replug("sdb"); err != nil {
			t.Fatal(err)
		}
		b.eventually("Photos runs again", func() bool {
			if s.Engine.Runs("photos-web") {
				return true
			}
			s.holdDisks(b)
			return false
		})
	}
}

func TestDamagedDisk(t *testing.T) {
	s, b := withFilms(t)
	damaged := fake.Disk{Name: "sdb", Model: "Example Films", Bus: "usb", Size: 2 << 40, FileSystem: "ext4", UUID: films, Damaged: true}
	if err := s.Host.Plug(damaged); err != nil {
		t.Fatal(err)
	}
	run, _ := b.apply(keepDisk("films", films))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "damaged") || b.disks()["Films"] != nil {
		t.Errorf("run = %v, disks = %v", run, b.disks())
	}
	if left, _ := filepath.Glob(filepath.Join(s.Host.Root, "srv/*")); len(left) > 0 {
		t.Errorf("left = %q", left)
	}
	damaged.Damaged = false
	if err := s.Host.Plug(damaged); err != nil {
		t.Fatal(err)
	}
	b.must(keepDisk("films", films))
	damaged.Damaged = true
	if err := s.Host.Unplug("sdb"); err != nil {
		t.Fatal(err)
	}
	if err := s.Host.Plug(damaged); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent.HoldDisks(t.Context()); err == nil {
		t.Error("nobody has noticed it")
	}
	if disk := b.disks()["Films"]; disk.GetMissing() || !strings.Contains(disk.GetBlocked(), "damaged") {
		t.Errorf("disk = %v", disk)
	}
	b.must(removeDisk("films"))
}

// TestInterruptedDisk ends the agent at each moment that matters. The disk is then in use, or it
// is not and somebody can use it.
func TestInterruptedDisk(t *testing.T) {
	for _, at := range []string{"run sfdisk", "run mkfs.ext4", "run chattr +i", "run systemctl daemon-reload", "run systemctl enable", "run systemctl start"} {
		t.Run(at, func(t *testing.T) {
			s, b := withFilms(t)
			b.killDuring(eraseDisk("media", b.model("Example Films").GetId(), "ext4"), func(event string) bool { return strings.HasPrefix(event, at) })
			b.restart(nil)
			s.holdDisks(b)
			if used := b.disks()["Media"]; used != nil {
				if used.GetMissing() || len(used.GetMounts()) != 1 {
					t.Errorf("disk = %v", used)
				}
				return
			}
			b.must(eraseDisk("media", b.model("Example Films").GetId(), "ext4"))
			if used := b.disks()["Media"]; used == nil || used.GetMissing() {
				t.Errorf("disk = %v", used)
			}
		})
	}
	for _, at := range []string{"run systemctl stop", "run systemctl disable", "run systemctl daemon-reload", "run chattr -i"} {
		t.Run("remove at "+at, func(t *testing.T) {
			s, b := withFilms(t)
			b.must(keepDisk("films", films))
			b.killDuring(removeDisk("films"), func(event string) bool { return strings.HasPrefix(event, at) })
			b.restart(nil)
			s.holdDisks(b)
			// Nobody has forgotten it yet, so it works as before.
			if disk := b.disks()["Films"]; disk == nil || disk.GetMissing() {
				t.Errorf("disk = %v", disk)
			}
			b.must(removeDisk("films"))
		})
	}
}

func TestTwoDisksAtOnce(t *testing.T) {
	_, b := withFilms(t)
	first, second := b.plan(keepDisk("films", films)), b.plan(keepDisk("films", portable))
	b.follow(b.begin(first))
	if run, _ := b.follow(b.begin(second)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if disk := b.disks()["Films"]; disk.GetModel() != "Example Films" {
		t.Errorf("disk = %v", disk)
	}
}

func TestVisitorsUseNoDisk(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Sam)
	b.visit("/auth/login")
	_, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: keepDisk("films", portable)}))
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("PlanChange() = %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Host.Root, "srv")); err == nil {
		t.Error("something is there")
	}
}
