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

// again starts the agent once more, which then has to look at everything itself.
func (s *Stack) again(b *browser) {
	b.Helper()
	s.Agent.Close()
	s.life.kill()
	b.restart(nil)
}

// quiet waits until nothing about the containers of the tests goes on any more.
func (b *browser) quiet() {
	b.Helper()
	b.eventually("the runs are over", func() bool { return !b.stack.changes.Locked("workload/photos", "container/wiki") })
}

func (s *Stack) unplug(b *browser) {
	b.Helper()
	if err := s.Host.Unplug("sdb"); err != nil {
		b.Fatal(err)
	}
}

func (s *Stack) replug(b *browser) {
	b.Helper()
	if err := s.Host.Replug("sdb"); err != nil {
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
	if backup.GetId() != "" || len(backup.GetParts()) > 0 || !slices.Equal(backup.GetUses(), []string{"Backups"}) || backup.GetBlocked() != "" ||
		len(backup.GetMounts()) != 1 || backup.GetMounts()[0].GetPath() != "" || backup.GetMounts()[0].GetTotalBytes() == 0 || backup.GetMounts()[0].GetUsedBytes() == 0 {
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
	if err := os.Mkdir(filepath.Join(b.stack.Host.Root, "srv/portable/links"), 0o755); err != nil {
		t.Fatal(err)
	}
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

	s.unplug(b)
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
	b.quiet()
	if got := s.told(b); !slices.Equal(got, []string{"The disk films is missing"}) {
		t.Errorf("the phone has %q", got)
	}
	// It does not stop again and again, and not start without the disk.
	s.holdDisks(b)
	if times := b.times("Stop Photos", "Stop wiki", "Start Photos", "Start wiki"); times != 2 {
		t.Errorf("there are %d runs", times)
	}

	// The agent remembers it after a restart, and Docker has tried in vain to start one more.
	s.replug(b)
	s.again(b)
	s.holdDisks(b)
	b.eventually("all runs again", func() bool { return s.Engine.Runs("photos-web") && s.Engine.Runs("wiki") })
	b.quiet()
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
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Running = false })
	s.unplug(b)
	s.holdDisks(b)
	s.Engine.TryStart("photos-web")
	s.again(b)
	s.holdDisks(b)
	if got := b.problemOf("photos"); got != "photos-web waits for the disk films, which is missing." {
		t.Errorf("problem = %q", got)
	}
	s.replug(b)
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
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Running = false })
	s.unplug(b)
	s.holdDisks(b)
	s.Engine.TryStart("photos-web")
	s.Engine.SetBusy(true)
	s.replug(b)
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
		s.unplug(b)
		b.eventually("Photos stands still", func() bool {
			s.holdDisks(b)
			return !s.Engine.Runs("photos-web")
		})
		s.replug(b)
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
	s.unplug(b)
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

// TestSlowStop has a container that does not stop while its disk is away, and somebody who connects
// the disk again right then. What runs has the old mount open, and must stop before the new one.
func TestSlowStop(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Engine.Settle()
	s.Engine.Stick("photos-web", true)
	s.unplug(b)
	s.holdDisks(b)
	b.quiet()
	s.replug(b)
	s.holdDisks(b)
	b.quiet()
	if disk := b.disks()["Films"]; !s.Engine.Runs("photos-web") || disk.GetMissing() || disk.GetRepair() != "" || disk.GetBlocked() != "The node mounts it as soon as nothing uses its folder any more." {
		t.Errorf("disk = %v", disk)
	}
	if got := b.problemOf("photos"); got != "photos-web waits for the disk films, which is not ready yet." {
		t.Errorf("problem = %q", got)
	}
	s.Engine.Stick("photos-web", false)
	s.again(b)
	b.eventually("the disk is mounted", func() bool {
		s.holdDisks(b)
		return b.disks()["Films"].GetBlocked() == ""
	})
	b.eventually("Photos runs again", func() bool { return s.Engine.Runs("photos-web") })
	b.quiet()
	if times := b.times("Start Photos"); times != 1 {
		t.Errorf("Photos has started %d times", times)
	}
}

// TestPulledDisk has a program that keeps something open on a disk that somebody pulls. The mount
// then stays, and the disk comes back as another device.
func TestPulledDisk(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Host.Change("sdb", func(disk *fake.Disk) { disk.Open = true })
	s.unplug(b)
	s.holdDisks(b)
	b.eventually("Photos stands still", func() bool { return !s.Engine.Runs("photos-web") })
	b.quiet()
	if disk := b.disks()["Films"]; !disk.GetMissing() {
		t.Errorf("disk = %v", disk)
	}
	s.replug(b)
	s.holdDisks(b)
	b.eventually("Photos runs again", func() bool { return s.Engine.Runs("photos-web") })
	if disk := b.disks()["Films"]; disk.GetMissing() || disk.GetBlocked() != "" {
		t.Errorf("disk = %v", disk)
	}
}

// TestStartAfterDisk has containers that do not start right away when their disk is back.
func TestStartAfterDisk(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Engine.Mount("wiki", "/srv/films")
	name, _, _ := strings.Cut(s.Engine.Find("photos-web").Image, "@")
	s.unplug(b)
	s.holdDisks(b)
	b.eventually("nothing uses the disk", func() bool { return !s.Engine.Runs("photos-web") && !s.Engine.Runs("wiki") })
	b.quiet()

	// Docker refuses one. The other one is not worse off for it, and nobody forgets the first one.
	s.Engine.Fail(name, fake.Failure{Refused: "port is already allocated"})
	s.replug(b)
	s.holdDisks(b)
	b.eventually("the wiki runs again", func() bool { return s.Engine.Runs("wiki") })
	b.quiet()
	s.holdDisks(b)
	if times := b.times("Start Photos"); times != 1 || s.Engine.Runs("photos-web") {
		t.Errorf("Photos has started %d times", times)
	}

	// It starts then, but ends at once. That is no question of the disk any more.
	s.Engine.Fail(name, fake.Failure{ExitCode: 1})
	s.again(b)
	for range 3 {
		s.holdDisks(b)
		b.quiet()
	}
	if times := b.times("Start Photos"); times != 2 {
		t.Errorf("Photos has started %d times", times)
	}
	s.again(b)
	s.holdDisks(b)
	b.quiet()
	if times := b.times("Start Photos"); times != 2 {
		t.Errorf("Photos has started %d times", times)
	}
	if times := b.times("Stop Photos"); times != 1 {
		t.Errorf("a failed start has stopped Photos: %d", times)
	}
}

// TestTwoPartsInUse has a disk with two partitions, each with its own name.
func TestTwoPartsInUse(t *testing.T) {
	const music = "5a1e0f6c-0000-4000-8000-0000000000cc"
	s, b := withFilms(t)
	if err := s.Host.Plug(fake.Disk{Name: "sdb2", On: "sdb", Size: 1 << 40, FileSystem: "ext4", Label: "music", UUID: music}); err != nil {
		t.Fatal(err)
	}
	b.must(keepDisk("films", films))
	b.must(keepDisk("music", music))
	for range 5 { // Not only by chance.
		disks := b.disks()
		for _, name := range []string{"films", "music"} {
			disk := disks[strings.ToUpper(name[:1])+name[1:]]
			if disk.GetName() != name || disk.GetMissing() || disk.GetBlocked() != "" || len(disk.GetMounts()) != 1 || disk.GetMounts()[0].GetPath() != "/srv/"+name {
				t.Fatalf("%s = %v", name, disk)
			}
		}
		if len(disks) != 4 || disks["Music"].GetSizeBytes() >= disks["Films"].GetSizeBytes() {
			t.Fatalf("disks = %v", disks)
		}
	}
	b.must(removeDisk("music"))
	if disks := b.disks(); disks["Films"].GetBlocked() != "" || disks["Music"] != nil {
		t.Errorf("disks = %v", disks)
	}
}

// TestRepairDisk has a disk that is connected, but that the node cannot mount.
func TestRepairDisk(t *testing.T) {
	s, b := withFilms(t)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic}, "secret-token"))
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Engine.Settle()
	s.holdDisks(b)
	s.Internet.Messages()
	s.told(b)
	if got := b.refused(keepDisk("films", films)); !strings.Contains(got, "The disk films works.") {
		t.Errorf("refused = %q", got)
	}
	s.Host.Change("sdb", func(disk *fake.Disk) { disk.Damaged, disk.Hopeless = true, true })
	s.unplug(b)
	s.holdDisks(b)
	b.eventually("Photos stands still", func() bool { return !s.Engine.Runs("photos-web") })
	b.quiet()
	if got := b.refused(keepDisk("films", films)); !strings.Contains(got, "The disk films is not connected.") {
		t.Errorf("refused = %q", got)
	}
	s.replug(b)
	if err := s.Agent.HoldDisks(t.Context()); err == nil {
		t.Error("nobody has noticed it")
	}
	disk := b.disks()["Films"]
	if disk.GetMissing() || disk.GetRepair() != films || !strings.Contains(disk.GetBlocked(), "may be damaged") || !slices.Equal(disk.GetUses(), []string{"Photos"}) {
		t.Errorf("disk = %v", disk)
	}
	if got := b.problemOf("photos"); got != "photos-web waits for the disk films, which does not work." {
		t.Errorf("problem = %q", got)
	}
	if got := s.told(b); !slices.Contains(got, "The disk films does not work") {
		t.Errorf("the phone has %q", got)
	}
	// The user hears nothing new when the agent starts again and has not tried it yet.
	s.again(b)
	if got := s.told(b); len(got) > 0 {
		t.Errorf("the phone has %q", got)
	}
	if err := s.Agent.HoldDisks(t.Context()); err == nil {
		t.Error("nobody has noticed it")
	}
	if got := s.told(b); len(got) > 0 {
		t.Errorf("the phone has %q", got)
	}

	fix := keepDisk("films", disk.GetRepair())
	run, _ := b.apply(fix)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "Nobody can repair") {
		t.Errorf("run = %v", run)
	}
	s.Host.Change("sdb", func(disk *fake.Disk) { disk.Hopeless = false })
	if plan := b.plan(fix); plan.GetTitle() != "Fix the disk films" || len(plan.GetWarnings()) != 2 {
		t.Errorf("plan = %v", plan)
	}
	b.must(fix)
	s.holdDisks(b)
	b.eventually("Photos runs again", func() bool { return s.Engine.Runs("photos-web") })
	b.quiet()
	if disk := b.disks()["Films"]; disk.GetBlocked() != "" || disk.GetRepair() != "" {
		t.Errorf("disk = %v", disk)
	}
	if got := s.told(b); !slices.Equal(got, []string{"The disk films works again"}) {
		t.Errorf("the phone has %q", got)
	}
}

// TestReplaceDisk has a disk that is gone for good, and another one that gets its name.
func TestReplaceDisk(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.unplug(b)
	s.holdDisks(b)
	b.eventually("Photos stands still", func() bool { return !s.Engine.Runs("photos-web") })
	b.quiet()

	// It does not work the first time. The missing disk is then still the one with the name.
	b.refused(eraseDisk("films", strings.Repeat("0", 64), "ext4"))
	s.Host.Change("sda", func(disk *fake.Disk) { disk.Damaged = true })
	if run, _ := b.apply(keepDisk("films", portable)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if disk := b.disks()["Films"]; !disk.GetMissing() || disk.GetModel() != "Example Films" {
		t.Errorf("disk = %v", disk)
	}
	s.Host.Change("sda", func(disk *fake.Disk) { disk.Damaged = false })

	change := eraseDisk("films", b.model("Example Portable").GetId(), "ext4")
	if warnings := strings.Join(b.plan(change).GetWarnings(), "\n"); !strings.Contains(warnings, "It takes the place of the missing disk films, the USB disk Example Films with 2.0 TB.") || !strings.Contains(warnings, "stays stopped: Photos. Restore the backups next.") {
		t.Errorf("warnings = %s", warnings)
	}
	if run := b.must(change); run.GetCanUndo() {
		t.Errorf("run = %v", run)
	}
	for range 2 {
		s.holdDisks(b)
		b.quiet()
	}
	// It has none of the files yet, so an app that starts would make new ones.
	if disk := b.disks()["Films"]; disk.GetModel() != "Example Portable" || disk.GetBlocked() != "" || s.Engine.Runs("photos-web") {
		t.Errorf("disk = %v, Photos runs: %v", disk, s.Engine.Runs("photos-web"))
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
}

// TestLongCheck has a disk whose file system the node checks for hours after a power failure.
func TestLongCheck(t *testing.T) {
	s, b := withFilms(t)
	checking := func(is bool) { s.Host.Change("sdb", func(disk *fake.Disk) { disk.Checking = is }) }
	checking(true)
	run, lines := b.apply(keepDisk("films", films))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(strings.Join(lines, "\n"), "still checks the file system") {
		t.Errorf("run = %v, log = %q", run, lines)
	}
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.holdDisks(b)
	b.eventually("Photos stands still", func() bool { return !s.Engine.Runs("photos-web") })
	b.quiet()
	s.holdDisks(b)
	if disk := b.disks()["Films"]; disk.GetMissing() || disk.GetRepair() != "" || !strings.Contains(disk.GetBlocked(), "can take hours") {
		t.Errorf("disk = %v", disk)
	}
	checking(false)
	s.holdDisks(b)
	b.eventually("Photos runs again", func() bool { return s.Engine.Runs("photos-web") })
}

// TestLinkOnDisk has a disk that somebody has had at another computer, and put a link on it that
// leads to the files of the node.
func TestLinkOnDisk(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.unplug(b)
	s.holdDisks(b)
	b.eventually("Photos stands still", func() bool { return !s.Engine.Runs("photos-web") })
	b.quiet()
	if err := os.Symlink("/etc", s.Host.Unmounted(films, "holidays")); err != nil {
		t.Fatal(err)
	}
	s.replug(b)
	s.holdDisks(b)
	b.quiet()
	if disk := b.disks()["Films"]; disk.GetBlocked() != "" || s.Engine.Runs("photos-web") {
		t.Errorf("disk = %v, Photos runs: %v", disk, s.Engine.Runs("photos-web"))
	}
	if got := b.problemOf("photos"); got != "photos-web must not start, because /srv/films/holidays leads to /etc." {
		t.Errorf("problem = %q", got)
	}
	for _, change := range []*nodekeepv1.Change{
		{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}},
		{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos", Containers: []string{"photos-web"}}}},
	} {
		if got := b.refused(change); !strings.Contains(got, "/srv/films/holidays leads to /etc") {
			t.Errorf("refused = %q", got)
		}
	}
	if err := os.Remove(filepath.Join(s.Host.Root, "srv/films/holidays")); err != nil {
		t.Fatal(err)
	}
	s.holdDisks(b)
	b.eventually("Photos runs again", func() bool { return s.Engine.Runs("photos-web") })
}

// TestBackupsBesideApps keeps the apps away from the backups on a disk in use, whoever comes first.
func TestBackupsBesideApps(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	to := func(path string) *nodekeepv1.Change {
		return setTarget(&nodekeepv1.SetBackupTarget{Target: &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Disk: films, Path: path}}}})
	}
	links := func(volume string) *nodekeepv1.Change {
		return addApp(&nodekeepv1.AddApp{Name: "links", Title: "Links", Compose: "services:\n  web:\n    image: ghcr.io/example/links:1.0.0\n    volumes: ['" + volume + "']\n"})
	}
	b.must(to("/nodekeep"))
	withApps := func() bool {
		b.Helper()
		response, err := b.api.GetBackups(t.Context(), connect.NewRequest(&nodekeepv1.GetBackupsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetTarget().GetWithApps()
	}
	if withApps() {
		t.Error("no app is on the disk")
	}
	for _, volume := range []string{"/srv/films/nodekeep:/data", "/srv/films/nodekeep/photos:/data", "/srv/films:/data", "/srv:/data"} {
		if got := b.refused(links(volume)); !strings.Contains(got, "because the backups are in /srv/films/nodekeep") {
			t.Errorf("%s: refused = %q", volume, got)
		}
	}
	b.plan(links("/srv/films/nodekeep:/data:ro"))
	const together = "The backups are only on the disk films, where the files of the app go too. If the disk breaks, both are gone."
	if plan := b.plan(links("/srv/films/links:/data")); !slices.Contains(plan.GetWarnings(), together) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	if plan := b.plan(links("/srv/films-of-others:/data")); slices.Contains(plan.GetWarnings(), together) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	if !withApps() {
		t.Error("an app is on the disk")
	}
	if plan := b.plan(to("/other")); !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.Contains(warning, "on the same disk as the apps") }) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	for _, path := range []string{"/holidays", "/holidays/backups", "/"} {
		if got := b.refused(to(path)); !strings.Contains(got, "Photos can change files in /srv/films/holidays.") {
			t.Errorf("%s: refused = %q", path, got)
		}
	}
}

// TestEditWithoutDisk changes an app whose disk is missing. What it says stays known, but nothing starts.
func TestEditWithoutDisk(t *testing.T) {
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	const file = "services:\n  web:\n    image: ghcr.io/example/links:1.0.0\n    volumes: [/srv/films/links:/data]\n"
	b.must(addApp(&nodekeepv1.AddApp{Name: "links", Title: "Links", Compose: file}))
	s.unplug(b)
	s.holdDisks(b)
	b.eventually("Links stands still", func() bool { return !s.Engine.Runs("links-web") })
	b.eventually("the run is over", func() bool { return !b.stack.changes.Locked("workload/links") })
	if got := b.app("links").GetComposition(); got.GetError() != "" || len(got.GetServices()) != 1 {
		t.Errorf("composition = %v", got)
	}
	if got := b.refused(removeDisk("films")); !strings.Contains(got, "Links uses this disk") {
		t.Errorf("refused = %q", got)
	}
	if got := b.refused(editApp(b.app("links"), strings.Replace(file, "1.0.0", "1.1.0", 1))); !strings.Contains(got, "The app needs the disk films, which is missing. Connect it again.") {
		t.Errorf("refused = %q", got)
	}
	// It can go on without the disk.
	b.must(editApp(b.app("links"), strings.Replace(file, "/srv/films/links", "data", 1)+"volumes: {data: {}}\n"))
	if got := b.problemOf("links"); got != "" || !s.Engine.Runs("links-web") {
		t.Errorf("problem = %q", got)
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
