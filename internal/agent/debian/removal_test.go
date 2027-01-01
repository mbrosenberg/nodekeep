package debian

import (
	"context"
	"errors"
	"maps"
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
		if strings.Contains(strings.Join(c.Args, " ")+"$", part) { // The dollar sign stands for the end.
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
	r := &runner{answers: map[string]string{"dpkg-query": "samba: /usr/lib/systemd/system/smbd.service\ntailscale: /lib/systemd/system/tailscaled.service\nlibx:" + runtime.GOARCH + ": /usr/lib/systemd/system/x.service\na, b: /usr/lib/systemd/system\n"}}
	paths := []string{"/usr/lib/systemd/system/smbd.service", "/usr/lib/systemd/system/tailscaled.service", "/usr/lib/systemd/system/x.service", "/etc/systemd/system/own.service"}
	owners, err := Packages{Runner: r}.Owners(t.Context(), paths)
	if want := map[string]string{paths[0]: "samba", paths[1]: "tailscale", paths[2]: "libx"}; err != nil || !maps.Equal(owners, want) {
		t.Errorf("Owners() = %v, %v", owners, err)
	}
	if !strings.Contains(r.ran[0], " /usr/lib/systemd/system/tailscaled.service /lib/systemd/system/tailscaled.service ") {
		t.Errorf("dpkg does not hear both names of the folder: %q", r.ran)
	}
	r.answers["dpkg-query"] = "/usr/lib/systemd/system\n/usr/lib/systemd/system/rpcbind.socket\n/lib/systemd/system/rpcbind.service\n/usr/lib/systemd/system/getty@.service\n/usr/lib/systemd/system/x.service.d/y.service\n/usr/lib/systemd/system/x.target\n"
	units, err := Packages{Runner: r}.Units(t.Context(), []string{"rpcbind"})
	if want := []string{"rpcbind.service", "rpcbind.socket"}; err != nil || !slices.Equal(units, want) {
		t.Errorf("Units() = %v, %v", units, err)
	}
}

func TestNeededBy(t *testing.T) {
	r := &runner{answers: map[string]string{"dpkg-query": "installed\tsamba:" + runtime.GOARCH + "\tinit-system-helpers (>= 1.54~), samba-libs (= 1.0-1), mail-transport-agent | default-mta, python3:any\t\n" +
		"installed\tsamba-libs\t, libtirpc3t64 (>= 1.3)\t\ninstalled\texim\t, \tmail-transport-agent, other (= 2)\ninstalled\tlibtirpc3t64\t, samba-libs\t\n" +
		"installed\tpython3\t, \t\ninstalled\telse\t, samba\t\nconfig-files\tinit-system-helpers\t, else\t\n"}}
	got, err := Packages{Runner: r}.NeededBy(t.Context(), []string{"samba"})
	slices.Sort(got)
	if want := []string{"exim", "libtirpc3t64", "python3", "samba-libs"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("NeededBy() = %q, %v", got, err)
	}
}

// TestUnpack brings back packages from their files, and only from files that are as they were.
func TestUnpack(t *testing.T) {
	stored := func(t *testing.T, packages ...Package) (*files, []Stored) {
		t.Helper()
		f, dir := &files{runner: runner{answers: map[string]string{}}}, t.TempDir()
		kept, err := Packages{Runner: f}.Pack(t.Context(), dir, packages, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var list []Stored
		for _, item := range kept {
			list = append(list, Stored{item, dir})
		}
		f.ran = nil
		return f, list
	}
	start := func(t *testing.T) (*files, Comeback) {
		f, list := stored(t, Package{Name: "samba", Version: "1.0-1", Manual: true}, Package{Name: "attr", Version: "1.0-1"})
		return f, Comeback{Packages: list}
	}
	var warnings []string
	unpack := func(f *files, back Comeback) error {
		warnings = nil
		return Packages{Runner: f}.Unpack(t.Context(), back, func(string) {}, func(text string) { warnings = append(warnings, text) })
	}
	installs := func(f *files) []string {
		return slices.DeleteFunc(slices.Clone(f.ran), func(line string) bool { return !strings.Contains(line, " install ") })
	}
	file := func(item Stored) string { return filepath.Join(item.Dir, item.File) }
	damage := func(t *testing.T, item Stored) {
		t.Helper()
		if err := os.WriteFile(file(item), []byte("else"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("from the files", func(t *testing.T) {
		f, back := start(t)
		if err := unpack(f, back); err != nil {
			t.Fatal(err)
		}
		if got := installs(f); len(got) != 1 || !strings.HasSuffix(got[0], " "+file(back.Packages[0])+" "+file(back.Packages[1])) {
			t.Errorf("installs = %q", got)
		}
		if last := f.ran[len(f.ran)-1]; last != "apt-mark auto attr" {
			t.Errorf("the last program is %q", last)
		}
	})
	t.Run("a newer one stays", func(t *testing.T) {
		f, back := start(t)
		f.answers["dpkg-query"] = line("installed", "install", "attr", "1.0-2", "attr")
		if err := unpack(f, back); err != nil {
			t.Fatal(err)
		}
		if got := installs(f); len(got) != 1 || strings.Contains(got[0], "attr_") {
			t.Errorf("installs = %q", got)
		}
	})
	t.Run("a damaged file", func(t *testing.T) {
		f, back := start(t)
		damage(t, back.Packages[1])
		if err := unpack(f, back); err != nil {
			t.Fatal(err)
		}
		if got := installs(f); len(got) != 1 || strings.Contains(got[0], ".deb") || !strings.HasSuffix(got[0], " samba attr") {
			t.Errorf("installs = %q", got)
		}
		f.fails = map[string]error{" install ": errors.New("no internet")}
		if err := unpack(f, back); !errors.Is(err, errDamaged) {
			t.Errorf("Unpack() = %v", err)
		}
	})
	t.Run("a file is missing", func(t *testing.T) {
		f, back := start(t)
		if err := os.Remove(file(back.Packages[0])); err != nil {
			t.Fatal(err)
		}
		if err := unpack(f, back); err != nil || strings.Contains(installs(f)[0], ".deb") {
			t.Errorf("Unpack() = %v, installs = %q", err, installs(f))
		}
	})
	t.Run("another removal has taken what it needs", func(t *testing.T) {
		f, back := start(t)
		_, back.Missing = stored(t, Package{Name: "libtirpc3t64", Version: "1.0-1"}, Package{Name: "libbad", Version: "1.0-1"})
		damage(t, back.Missing[1])
		if err := unpack(f, back); err != nil {
			t.Fatal(err)
		}
		if got := installs(f); len(got) != 1 || !strings.Contains(got[0], "samba_") || !strings.HasSuffix(got[0], file(back.Missing[0])) {
			t.Errorf("installs = %q", got)
		}
		if last := f.ran[len(f.ran)-1]; last != "apt-mark auto attr libtirpc3t64" {
			t.Errorf("the last program is %q", last)
		}
	})
	t.Run("a library has got a patch", func(t *testing.T) {
		f, back := start(t)
		_, back.Siblings = stored(t, Package{Name: "samba-libs", Version: "1.0-1"}, Package{Name: "smbclient", Version: "1.0-1", Manual: true}, Package{Name: "libgone", Version: "1.0-1"}, Package{Name: "libsame", Version: "1.0-1"})
		f.answers["dpkg-query"] = line("installed", "install", "samba-libs", "1.0-2", "samba") + line("installed", "install", "smbclient", "1.0-2", "samba") + line("installed", "install", "libsame", "1.0-1", "samba")
		// The files alone do not fit, and Debian is not there.
		f.fails = map[string]error{file(back.Packages[1]): errors.New("unmet dependencies"), " samba attr": errors.New("no internet")}
		if err := unpack(f, back); err == nil || !strings.Contains(err.Error(), "Connect the node to the internet") || !strings.Contains(err.Error(), "unmet dependencies") {
			t.Errorf("Unpack() = %v", err)
		}
		if got := installs(f); len(got) != 3 || strings.Contains(got[0], "samba-libs_") || !strings.HasSuffix(got[1], " samba attr") || !strings.HasSuffix(got[2], " "+file(back.Siblings[0])+" "+file(back.Siblings[1])) {
			t.Errorf("installs = %q", got)
		}
		f.fails = map[string]error{file(back.Packages[1]) + "$": errors.New("unmet dependencies"), " samba attr": errors.New("no internet")}
		if err := unpack(f, back); err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "samba-libs, smbclient") {
			t.Errorf("Unpack() = %v, warnings = %q", err, warnings)
		}
		if last := f.ran[len(f.ran)-1]; last != "apt-mark auto attr samba-libs" {
			t.Errorf("the last program is %q", last)
		}
	})
}
