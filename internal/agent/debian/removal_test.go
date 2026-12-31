package debian

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// files answers dpkg and apt about some packages, and makes the files of dpkg-repack.
type files struct {
	runner
	fails map[string]error
}

func (f *files) Stream(ctx context.Context, c command.Command, _ func(string)) error {
	_, _ = f.Output(ctx, c)
	if c.Args[0] == "dpkg-repack" {
		for _, name := range c.Args[1:] {
			if !strings.HasPrefix(name, "-") {
				if err := os.WriteFile(filepath.Join(c.Dir, name+"_1.0-1_all.deb"), []byte(name), 0o600); err != nil {
					return err
				}
			}
		}
	}
	for part, err := range f.fails {
		if strings.Contains(strings.Join(c.Args, " "), part) {
			return err
		}
	}
	return nil
}

func line(status, want, name, version, source string) string {
	return strings.Join([]string{status, want, name, version, source, "100", "no", "no", "optional"}, "\t") + "\n"
}

func TestKnown(t *testing.T) {
	r := &runner{answers: map[string]string{
		"dpkg-query": line("installed", "install", "samba:"+runtime.GOARCH, "2:4.22-1", "samba") + line("installed", "hold", "attr", "1.0-1", "attr") +
			line("config-files", "deinstall", "rpcbind", "1.0-1", "rpcbind") + line("half-configured", "install", "bluez", "1.0-1", "bluez") +
			"installed\tinstall\tbash\t5.2-1\tbash\t7000\tyes\tno\trequired\n",
		"apt-mark": "samba\n",
	}}
	known, err := Packages{Runner: r}.Known(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := known["samba"]; !got.Whole || !got.Manual || got.Held || got.Basic || got.Version != "2:4.22-1" || got.Size != 100<<10 {
		t.Errorf("samba = %+v", got)
	}
	if got := known["attr"]; !got.Held || got.Manual {
		t.Errorf("attr = %+v", got)
	}
	if known["rpcbind"].Whole || known["bluez"].Whole || !known["bash"].Basic {
		t.Errorf("known = %+v", known)
	}
}

func TestOwnersAndUnits(t *testing.T) {
	r := &runner{answers: map[string]string{"dpkg-query": "samba: /usr/lib/systemd/system/smbd.service\nlibx:amd64: /usr/lib/systemd/system/x.service\na, b: /usr/lib/systemd/system\n"}}
	owners, err := Packages{Runner: r}.Owners(t.Context(), []string{"/usr/lib/systemd/system/smbd.service"})
	if err != nil || len(owners) != 2 || owners["/usr/lib/systemd/system/x.service"] != "libx" {
		t.Errorf("Owners() = %v, %v", owners, err)
	}
	r.answers["dpkg-query"] = "/usr/lib/systemd/system\n/usr/lib/systemd/system/rpcbind.socket\n/usr/lib/systemd/system/rpcbind.service\n/usr/lib/systemd/system/getty@.service\n/usr/lib/systemd/system/x.service.d/y.service\n/usr/lib/systemd/system/x.target\n"
	units, err := Packages{Runner: r}.Units(t.Context(), []string{"rpcbind"})
	if want := []string{"rpcbind.service", "rpcbind.socket"}; err != nil || !slices.Equal(units, want) {
		t.Errorf("Units() = %v, %v", units, err)
	}
}

// TestUnpack brings back packages from their files, and only from files that are as they were.
func TestUnpack(t *testing.T) {
	packages := []Package{{Name: "samba", Version: "1.0-1", Manual: true}, {Name: "attr", Version: "1.0-1"}}
	start := func(t *testing.T) (*files, string, []KeptPackage) {
		f, dir := &files{runner: runner{answers: map[string]string{}}}, t.TempDir()
		kept, err := Packages{Runner: f}.Pack(t.Context(), dir, packages, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		f.ran = nil
		return f, dir, kept
	}
	unpack := func(f *files, dir string, kept []KeptPackage) error {
		return Packages{Runner: f}.Unpack(t.Context(), dir, kept, func(string) {})
	}
	installs := func(f *files) []string {
		return slices.DeleteFunc(slices.Clone(f.ran), func(line string) bool { return !strings.Contains(line, " install ") })
	}
	t.Run("from the files", func(t *testing.T) {
		f, dir, kept := start(t)
		if err := unpack(f, dir, kept); err != nil {
			t.Fatal(err)
		}
		if got := installs(f); len(got) != 1 || !strings.Contains(got[0], filepath.Join(dir, "samba_1.0-1_all.deb")) || !strings.Contains(got[0], filepath.Join(dir, "attr_1.0-1_all.deb")) {
			t.Errorf("installs = %q", got)
		}
		if last := f.ran[len(f.ran)-1]; last != "apt-mark auto attr" {
			t.Errorf("the last program is %q", last)
		}
	})
	t.Run("a newer one stays", func(t *testing.T) {
		f, dir, kept := start(t)
		f.answers["dpkg-query"] = line("installed", "install", "attr", "1.0-2", "attr")
		if err := unpack(f, dir, kept); err != nil {
			t.Fatal(err)
		}
		if got := installs(f); len(got) != 1 || strings.Contains(got[0], "attr_") {
			t.Errorf("installs = %q", got)
		}
	})
	t.Run("a damaged file", func(t *testing.T) {
		f, dir, kept := start(t)
		if err := os.WriteFile(filepath.Join(dir, kept[1].File), []byte("else"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := unpack(f, dir, kept); err != nil {
			t.Fatal(err)
		}
		if got := installs(f); len(got) != 1 || strings.Contains(got[0], ".deb") || !strings.HasSuffix(got[0], " samba attr") {
			t.Errorf("installs = %q", got)
		}
		f.fails = map[string]error{" install ": errors.New("no internet")}
		if err := unpack(f, dir, kept); !errors.Is(err, errDamaged) {
			t.Errorf("Unpack() = %v", err)
		}
	})
	t.Run("a file is missing", func(t *testing.T) {
		f, dir, kept := start(t)
		if err := os.Remove(filepath.Join(dir, kept[0].File)); err != nil {
			t.Fatal(err)
		}
		if err := unpack(f, dir, kept); err != nil || strings.Contains(installs(f)[0], ".deb") {
			t.Errorf("Unpack() = %v, installs = %q", err, installs(f))
		}
	})
}
