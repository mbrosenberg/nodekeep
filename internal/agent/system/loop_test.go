package system

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// loops is the real host, on which the loop devices of a test are the only disks.
type loops struct {
	command.Host
	paths []string
}

func (l loops) Output(ctx context.Context, c command.Command) ([]byte, error) {
	data, err := l.Host.Output(ctx, c)
	if err == nil && c.Args[0] == "sfdisk" { // Not each kernel for tests can read a partition table.
		return l.Host.Output(ctx, command.Command{Args: []string{"partx", "--update", l.paths[0]}})
	}
	if err != nil || c.Args[0] != "lsblk" {
		return data, err
	}
	var list struct {
		Devices []map[string]any `json:"blockdevices"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	list.Devices = slices.DeleteFunc(list.Devices, func(device map[string]any) bool {
		path, _ := device["path"].(string)
		device["type"] = "disk"
		return !slices.Contains(l.paths, path)
	})
	// In a container there is no udev to tell lsblk what is on a disk.
	for _, device := range list.Devices {
		children, _ := device["children"].([]any)
		for _, child := range children {
			part, _ := child.(map[string]any)
			path, _ := part["path"].(string)
			output, _ := exec.Command("blkid", "--probe", "--output", "export", path).Output()
			for line := range strings.Lines(string(output)) {
				name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
				if field := map[string]string{"TYPE": "fstype", "UUID": "uuid", "LABEL": "label"}[name]; field != "" {
					part[field] = value
				}
			}
		}
	}
	return json.Marshal(fields{"blockdevices": list.Devices})
}

// loop makes a disk out of a file, if this user may do that.
func loop(t *testing.T) string {
	t.Helper()
	for _, program := range []string{"losetup", "lsblk", "sfdisk", "udevadm", "mkfs.ext4", "mount"} {
		if _, err := exec.LookPath(program); err != nil || os.Geteuid() != 0 {
			t.Skipf("root and %s are needed", program)
		}
	}
	image := filepath.Join(t.TempDir(), "disk")
	if err := errors.Join(os.WriteFile(image, nil, 0o600), os.Truncate(image, 2<<30)); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("losetup", "--find", "--show", "--partscan", image).CombinedOutput()
	if err != nil {
		t.Skipf("no loop device for a test: %s", output)
	}
	path := strings.TrimSpace(string(output))
	t.Cleanup(func() {
		if output, err := exec.Command("losetup", "--detach", path).CombinedOutput(); err != nil {
			t.Errorf("losetup: %s", output)
		}
	})
	return path
}

func TestEraseLoop(t *testing.T) {
	path := loop(t)
	s := &System{Runner: loops{paths: []string{path}}}
	look := func() Disk {
		t.Helper()
		disks, err := s.Layout(t.Context(), nil)
		if err != nil || len(disks) != 1 {
			t.Fatalf("disks = %+v, %v", disks, err)
		}
		return disks[0]
	}
	mount := func(source string) (folder string, unmount func()) {
		t.Helper()
		folder = t.TempDir()
		if output, err := exec.Command("mount", source, folder).CombinedOutput(); err != nil {
			t.Fatalf("mount: %s", output)
		}
		return folder, func() {
			if output, err := exec.Command("umount", folder).CombinedOutput(); err != nil {
				t.Errorf("umount: %s", output)
			}
		}
	}
	first := look()
	if first.Fingerprint == "" || len(first.Parts) != 0 {
		t.Fatalf("disk = %+v", first)
	}
	for _, kind := range []string{"xfs", "btrfs", "ext4"} {
		if _, err := exec.LookPath("mkfs." + kind); err != nil {
			continue
		}
		before := look()
		uuid, err := s.Erase(t.Context(), before.Fingerprint, nil, kind, "films-and-series", func(string) {})
		if err != nil {
			t.Fatalf("Erase(%s) = %v", kind, err)
		}
		after := look()
		if after.Fingerprint == before.Fingerprint || len(after.Parts) != 1 {
			t.Fatalf("disk = %+v", after)
		}
		if part := after.Parts[0]; part.FileSystem != kind || part.UUID != uuid || part.Used == nil || *part.Used > 200<<20 || !strings.HasPrefix(part.Label, "films-and-se") {
			t.Errorf("%s: part = %+v", kind, part)
		}
		// The page is old now.
		if _, err := s.Erase(t.Context(), before.Fingerprint, nil, "ext4", "x", func(string) {}); !errors.Is(err, ErrOtherDisk) {
			t.Errorf("Erase() = %v", err)
		}
		if disk, _, err := s.FindPart(t.Context(), uuid, nil); err != nil || disk.Fingerprint != after.Fingerprint {
			t.Errorf("FindPart() = %+v, %v", disk, err)
		}
	}
	kept := look()
	folder, unmount := mount(path + "p1")
	if used := look(); used.Fingerprint != "" || len(used.Parts) != 0 || len(used.Mounts) != 1 || used.Mounts[0].Path != folder {
		t.Errorf("disk = %+v", used)
	}
	if err := os.WriteFile(folder+"/photo", []byte("x"), 0o600); err != nil {
		t.Error(err)
	}
	unmount()
	if _, err := s.Erase(t.Context(), kept.Fingerprint, nil, "ext4", "x", func(string) {}); !errors.Is(err, ErrOtherDisk) {
		t.Errorf("a disk that somebody has written to: Erase() = %v", err)
	}
	// A program that has the disk for itself, which lsblk does not show.
	alone, err := os.OpenFile(path+"p1", os.O_RDONLY|syscall.O_EXCL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Erase(t.Context(), look().Fingerprint, nil, "ext4", "x", func(string) {}); !errors.Is(err, errInUse) {
		t.Errorf("Erase() = %v", err)
	}
	alone.Close()
	folder, unmount = mount(path + "p1")
	defer unmount()
	if _, err := os.Stat(folder + "/photo"); err != nil {
		t.Error(err)
	}
}

// TestEraseInterrupted ends right after the partition table, as when the power fails.
func TestEraseInterrupted(t *testing.T) {
	path := loop(t)
	s := &System{Runner: loops{paths: []string{path}}}
	disks, err := s.Layout(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if _, err := s.Erase(ctx, disks[0].Fingerprint, nil, "ext4", "x", func(step string) {
		if strings.HasPrefix(step, "Make the file system") {
			cancel()
		}
	}); err == nil {
		t.Fatal("it goes on")
	}
	disks, err = s.Layout(t.Context(), nil)
	if err != nil || disks[0].Fingerprint == "" || len(disks[0].Parts) != 1 || disks[0].Parts[0].UUID != "" {
		t.Fatalf("disks = %+v, %v", disks, err)
	}
	if _, err := s.Erase(t.Context(), disks[0].Fingerprint, nil, "ext4", "x", func(string) {}); err != nil {
		t.Errorf("Erase() = %v", err)
	}
}
