package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// mounting is a node with a disk, on which systemd mounts and unmounts.
type mounting struct {
	*answers
	system *System
	disk   PlacedDisk
	// broken disks cannot be mounted, and busy ones cannot be unmounted. checking ones have a file
	// system that the node looks at for longer than the unit waits.
	broken, busy, checking bool
	// as is the device of the disk.
	as string
}

func (m *mounting) Output(ctx context.Context, c command.Command) ([]byte, error) {
	output, err := m.answers.Output(ctx, c)
	set := func(source string) error {
		return m.system.write("/proc/self/mounts", source+" "+m.disk.Folder()+" ext4 rw 0 0\n")
	}
	switch line := strings.Join(c.Args, " "); {
	case line == "systemctl start "+m.disk.mountUnit():
		if m.broken {
			return nil, errors.New("wrong fs type, bad superblock")
		}
		return output, set(m.as)
	case line == "umount --lazy "+m.disk.Folder():
		return output, m.system.write("/proc/self/mounts", "")
	case strings.HasPrefix(line, "systemctl show") && m.checking:
		return []byte("activating\n"), nil
	case line == "systemctl start "+m.disk.guardUnit():
		return output, set(missingSource)
	case line == "systemctl stop "+m.disk.mountUnit():
		if m.busy {
			return nil, errors.New("target is busy")
		}
		return output, m.system.write("/proc/self/mounts", "")
	}
	return output, err
}

func (m *mounting) connect(t *testing.T, connected bool) {
	t.Helper()
	for _, name := range []string{m.disk.device(), m.as} {
		err := os.Remove(m.system.path(name))
		if connected {
			err = m.system.write(name, "")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
}

func TestMountDisk(t *testing.T) {
	d := PlacedDisk{Name: "my-media", UUID: photos, FileSystem: "ext4"}
	s, runner := newSystem(t, nil, nil)
	m := &mounting{answers: runner, system: s, disk: d, as: "/dev/sda1"}
	s.Runner = m
	folder := s.path("/srv/my-media")
	calls := func(want ...string) {
		t.Helper()
		got := slices.DeleteFunc(m.calls, func(call string) bool { return strings.HasPrefix(call, "systemctl show") }) // It changes nothing.
		if !slices.Equal(got, want) {
			t.Errorf("calls = %q", got)
		}
		m.calls = nil
	}
	const unit, guard = `srv-my\x2dmedia.mount`, "nodekeep-disk-my-media.service"
	enable := "systemctl enable --quiet " + unit + " " + guard

	if err := s.Mount(t.Context(), d); err == nil || s.DiskState(t.Context(), d) != DiskMissing {
		t.Errorf("Mount() = %v", err)
	}
	calls("chattr +i "+folder, "systemctl daemon-reload", enable)
	if err := s.Guard(t.Context(), d); err != nil {
		t.Error(err)
	}
	calls("chattr +i "+folder, enable, "systemctl start "+guard)
	if err := s.Guard(t.Context(), d); err != nil || s.CheckDiskFolder(d.Name) == nil {
		t.Error(err)
	}
	calls()

	m.connect(t, true)
	if s.DiskState(t.Context(), d) != DiskConnected {
		t.Error("nobody has seen the disk")
	}
	for range 2 { // The second one has nothing to do.
		if err := s.Mount(t.Context(), d); err != nil || s.DiskState(t.Context(), d) != DiskMounted {
			t.Error(err)
		}
	}
	calls(enable, "systemctl stop "+unit, "systemctl start "+unit, enable)
	mount := s.content(t, "/etc/systemd/system/"+unit)
	for _, line := range []string{"What=/dev/disk/by-uuid/" + photos, "Where=/srv/my-media", "Type=ext4", "Options=nosuid,nodev,nofail", "Before=docker.service", "JobTimeoutSec=2min", `Requires=systemd-fsck@dev-disk-by\x2duuid-5a1e0f6c\x2d0000\x2d4000\x2d8000\x2d0000000000aa.service`} {
		if !strings.Contains(mount, line+"\n") {
			t.Errorf("no %s in %s", line, mount)
		}
	}
	if wait := s.content(t, `/etc/systemd/system/dev-disk-by\x2duuid-5a1e0f6c\x2d0000\x2d4000\x2d8000\x2d0000000000aa.device.d/nodekeep.conf`); !strings.Contains(wait, "JobRunningTimeoutSec=30s") {
		t.Errorf("wait = %q", wait)
	}

	m.busy = true
	if err := s.Unmount(t.Context(), d); err == nil || s.content(t, "/etc/systemd/system/"+unit) != mount {
		t.Errorf("Unmount() = %v", err)
	}
	m.busy, m.calls = false, nil
	for range 2 {
		if err := s.Unmount(t.Context(), d); err != nil {
			t.Error(err)
		}
	}
	calls("systemctl stop "+unit, "systemctl disable --quiet "+unit+" "+guard, "systemctl daemon-reload", "chattr -i "+folder, "systemctl daemon-reload")
	if left, _ := filepath.Glob(s.path("/etc/systemd/system/*")); len(left) > 0 {
		t.Errorf("left = %q", left)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is there: %v", err)
	}
}

func TestBrokenDisk(t *testing.T) {
	d := PlacedDisk{Name: "media", UUID: photos, FileSystem: "xfs"}
	s, runner := newSystem(t, map[string]string{d.device(): ""}, nil)
	s.Runner = &mounting{answers: runner, system: s, disk: d, as: "/dev/sda1", broken: true}
	if err := s.Mount(t.Context(), d); err == nil || !strings.Contains(err.Error(), "damaged") || s.mountedAt(d.Folder()) != missingSource {
		t.Errorf("Mount() = %v", err)
	}
	if strings.Contains(s.content(t, "/etc/systemd/system/srv-media.mount"), "fsck") {
		t.Error("xfs has no program for that")
	}
}

func TestFolderInTheWay(t *testing.T) {
	d := PlacedDisk{Name: "media", UUID: photos, FileSystem: "xfs"}
	s, runner := newSystem(t, map[string]string{d.device(): "", "/srv/media/photo": ""}, nil)
	if err := s.Mount(t.Context(), d); err == nil || len(runner.calls) > 0 {
		t.Errorf("Mount() = %v, calls = %q", err, runner.calls)
	}
}

// TestPulledDisk pulls a disk while a program has something open on it, so its mount stays. The
// disk then comes back as another device.
func TestPulledDisk(t *testing.T) {
	d := PlacedDisk{Name: "media", UUID: photos, FileSystem: "ext4"}
	for _, back := range []bool{false, true} {
		s, runner := newSystem(t, nil, nil)
		m := &mounting{answers: runner, system: s, disk: d, as: "/dev/sda1"}
		s.Runner = m
		m.connect(t, true)
		if err := s.Mount(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		m.connect(t, false)
		if state := s.DiskState(t.Context(), d); state != DiskMissing {
			t.Errorf("state = %d", state)
		}
		if back {
			m.as = "/dev/sdc1"
			m.connect(t, true)
			if state := s.DiskState(t.Context(), d); state != DiskConnected {
				t.Errorf("state = %d", state)
			}
			if err := s.Mount(t.Context(), d); err != nil || s.mountedAt(d.Folder()) != m.as || s.DiskState(t.Context(), d) != DiskMounted {
				t.Errorf("Mount() = %v", err)
			}
		} else if err := s.Guard(t.Context(), d); err != nil || s.mountedAt(d.Folder()) != missingSource {
			t.Errorf("Guard() = %v", err)
		}
		if !slices.Contains(m.calls, "umount --lazy "+d.Folder()) {
			t.Errorf("calls = %q", m.calls)
		}
	}
}

// TestLongCheck has a disk whose check takes longer than the start of the node waits.
func TestLongCheck(t *testing.T) {
	d := PlacedDisk{Name: "media", UUID: photos, FileSystem: "ext4"}
	s, runner := newSystem(t, nil, nil)
	m := &mounting{answers: runner, system: s, disk: d, as: "/dev/sda1", checking: true}
	s.Runner = m
	m.connect(t, true)
	if err := s.Mount(t.Context(), d); !errors.Is(err, ErrChecking) || s.DiskState(t.Context(), d) != DiskChecking || s.mountedAt(d.Folder()) != missingSource {
		t.Errorf("Mount() = %v", err)
	}
	m.checking = false
	if err := s.Mount(t.Context(), d); err != nil || s.DiskState(t.Context(), d) != DiskMounted {
		t.Errorf("Mount() = %v", err)
	}
}

func TestRepairDisk(t *testing.T) {
	const uuid = "/dev/disk/by-uuid/" + photos
	for kind, want := range map[string][]string{"ext4": {"e2fsck -f -y " + uuid}, "xfs": {"xfs_repair " + uuid}, "exfat": {"fsck.exfat -y " + uuid}, "btrfs": nil} {
		s, runner := newSystem(t, nil, nil)
		if err := s.Repair(t.Context(), PlacedDisk{Name: "media", UUID: photos, FileSystem: kind}); err != nil || !slices.Equal(runner.calls, want) {
			t.Errorf("%s: Repair() = %v, calls = %q", kind, err, runner.calls)
		}
	}
	for code, ok := range map[int]bool{1: true, 4: false, 8: false} {
		s := &System{Root: t.TempDir(), Runner: fails{code: code}}
		if err := s.Repair(t.Context(), PlacedDisk{Name: "media", UUID: photos, FileSystem: "ext4"}); (err == nil) != ok {
			t.Errorf("code %d: Repair() = %v", code, err)
		}
	}
	if err := (&System{Runner: fails{code: 1}}).Repair(t.Context(), PlacedDisk{Name: "media", UUID: photos, FileSystem: "xfs"}); err == nil {
		t.Error("xfs_repair ends with this code only if it has repaired nothing")
	}
}

// fails is a node on which each program ends with a code.
type fails struct {
	command.Runner
	code int
}

func (f fails) Output(context.Context, command.Command) ([]byte, error) {
	return nil, &command.ExitError{Code: f.code}
}

func TestLinkOffDisk(t *testing.T) {
	s, _ := newSystem(t, map[string]string{"/srv/films/good/photo": "", "/etc/passwd": ""}, nil)
	for name, target := range map[string]string{"inside": "good", "outside": "../../etc", "far": "/etc", "circle": "circle"} {
		if err := os.Symlink(target, s.path("/srv/films/"+name)); err != nil {
			t.Fatal(err)
		}
	}
	for folder, want := range map[string]string{"/srv/films": "", "/srv/films/good": "", "/srv/films/new/one": "", "/srv/films/inside/photo": "", "/srv/films/circle": "", "/srv/films/outside": "/etc", "/srv/films/far/ssh": "/etc/ssh"} {
		if got := s.OffDisk(PlacedDisk{Name: "films"}, folder); got != want {
			t.Errorf("OffDisk(%s) = %q", folder, got)
		}
	}
}

func TestSameFileSystem(t *testing.T) {
	s, _ := newSystem(t, map[string]string{"/proc/self/mounts": "/dev/nvme0n1p2 / ext4 rw 0 0\n/dev/sdb1 /srv/my\\040films ext4 rw 0 0\n/dev/sdb1 /mnt/again ext4 rw 0 0\nnas:/films /mnt/nas nfs rw 0 0\ntank/apps /tank/apps zfs rw 0 0\ntank /tank zfs rw 0 0\n"}, nil)
	table, err := s.MountTable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		folder, path string
		same         bool
	}{
		{"/opt/x", "/", true}, {"/srv/my films/x", "/srv/my films", true}, {"/mnt/again/x", "/srv/my films", true}, {"/srv/my films/x", "/", false},
		{"/mnt/nas/x", "/", false}, {"/mnt/x", "/", true}, {"/tank/apps/x", "/tank", true}, {"/tank/apps/x", "/", false},
	} {
		if got := table.Same(test.folder, test.path); got != test.same {
			t.Errorf("Same(%s, %s) = %v", test.folder, test.path, got)
		}
	}
}
