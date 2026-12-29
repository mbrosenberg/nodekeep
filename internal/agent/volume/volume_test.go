package volume

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVolume(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600))
	must(os.Symlink(outside, filepath.Join(dir, "away")))
	must(os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link")))
	must(os.Mkdir(filepath.Join(dir, "logs"), 0o750))
	must(os.WriteFile(filepath.Join(dir, "a.json"), []byte("{}"), 0o640))
	v, err := Open(dir)
	must(err)
	defer v.Close()

	files, more, err := v.List("")
	must(err)
	if len(files) != 4 || more || files[0].Name != "logs" || !files[0].Folder {
		t.Errorf("files = %v", files)
	}
	for _, name := range []string{"away/secret", "link", "../" + filepath.Base(outside) + "/secret", "logs", "", "missing"} {
		if text, err := v.Text(name); err == nil {
			t.Errorf("Text(%q) = %q", name, text)
		}
	}
	for _, name := range []string{"away/new", "link", "logs", "", "a.json/x"} {
		if v.Write(name, strings.NewReader("y")) == nil {
			t.Errorf("Write(%q) did not fail", name)
		}
	}

	must(v.Write("a.json", strings.NewReader("{1}")))
	if info, err := os.Stat(filepath.Join(dir, "a.json")); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("info = %v, %v", info, err)
	}
	must(v.Write("logs/new/b.txt", strings.NewReader("b")))
	if info, err := os.Stat(filepath.Join(dir, "logs/new")); err != nil || info.Mode().Perm() != 0o750 {
		t.Errorf("info = %v, %v", info, err)
	}
	if text, err := v.Text("/logs/new/b.txt"); text != "b" || err != nil {
		t.Errorf("Text() = %q, %v", text, err)
	}
	kept := filepath.Join(outside, "copy")
	must(v.Copy("a.json", kept))
	must(v.Remove("a.json"))
	if exists, err := v.Exists("a.json"); exists || err != nil {
		t.Errorf("Exists() = %v, %v", exists, err)
	}
	if content, _ := os.ReadFile(kept); string(content) != "{1}" {
		t.Errorf("the copy has %q", content)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".nodekeep-*")); len(left) > 0 {
		t.Errorf("%v is left", left)
	}
}
