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
	// broken disks cannot be mounted, and busy ones cannot be unmounted.
	broken, busy bool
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
		return output, set("/dev/sda1")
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
	path := m.system.path(m.disk.device())
	err := os.Remove(path)
	if connected {
		err = m.system.write(m.disk.device(), "")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestMountDisk(t *testing.T) {
	d := PlacedDisk{Name: "my-media", UUID: photos, FileSystem: "ext4"}
	s, runner := newSystem(t, nil, nil)
	m := &mounting{answers: runner, system: s, disk: d}
	s.Runner = m
	folder := s.path("/srv/my-media")
	calls := func(want ...string) {
		t.Helper()
		if !slices.Equal(m.calls, want) {
			t.Errorf("calls = %q", m.calls)
		}
		m.calls = nil
	}
	const unit, guard = `srv-my\x2dmedia.mount`, "nodekeep-disk-my-media.service"
	enable := "systemctl enable --quiet " + unit + " " + guard

	if err := s.Mount(t.Context(), d); err == nil || s.DiskState(d) != DiskMissing {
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
	if s.DiskState(d) != DiskConnected {
		t.Error("nobody has seen the disk")
	}
	for range 2 { // The second one has nothing to do.
		if err := s.Mount(t.Context(), d); err != nil || s.DiskState(d) != DiskMounted {
			t.Error(err)
		}
	}
	calls(enable, "systemctl stop "+unit, "systemctl start "+unit, enable)
	mount := s.content(t, "/etc/systemd/system/"+unit)
	for _, line := range []string{"What=/dev/disk/by-uuid/" + photos, "Where=/srv/my-media", "Type=ext4", "Options=nosuid,nodev,nofail", "Before=docker.service", `Requires=systemd-fsck@dev-disk-by\x2duuid-5a1e0f6c\x2d0000\x2d4000\x2d8000\x2d0000000000aa.service`} {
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
	s.Runner = &mounting{answers: runner, system: s, disk: d, broken: true}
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
