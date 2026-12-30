package backup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanPath(t *testing.T) {
	for name, want := range map[string]string{
		"": "", "/": "", ".": "", "albums/": "albums", "/albums//2024/./a.jpg": "albums/2024/a.jpg", "../../etc/passwd": "etc/passwd", "..": "",
	} {
		if got, err := CleanPath(name); got != want || err != nil {
			t.Errorf("CleanPath(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, wrong := range []string{"a\x00b", "a\xff", "caf\uFFFD.txt"} {
		if _, err := CleanPath(wrong); err == nil {
			t.Errorf("CleanPath(%q) is no error", wrong)
		}
	}
}

func TestFirstNew(t *testing.T) {
	folder, outside := t.TempDir(), t.TempDir()
	if err := errors.Join(
		os.MkdirAll(filepath.Join(folder, "albums", "2024"), 0o700),
		os.WriteFile(filepath.Join(folder, "file"), nil, 0o600),
		os.Symlink("albums", filepath.Join(folder, "inside")),
		os.Symlink(outside, filepath.Join(folder, "outside")),
	); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"albums": "albums", "new": "new", "albums/2024/a.jpg": "albums/2024/a.jpg", "albums/2025/06/a.jpg": "albums/2025", "new/a/b": "new",
		// restic replaces what is at the path itself, and follows no link there.
		"outside": "outside",
	} {
		if got, err := FirstNew(folder, name); got != want || err != nil {
			t.Errorf("FirstNew(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"outside/a", "inside/2024", "file/a"} {
		if got, err := FirstNew(folder, name); err == nil || !strings.Contains(err.Error(), "is not a folder any more") {
			t.Errorf("FirstNew(%q) = %q, %v", name, got, err)
		}
	}
}

// TestNamesWithSecret lists a file whose name has the password of the place in it.
func TestNamesWithSecret(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "db-backup.tar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := testRepository(t, filepath.Join(t.TempDir(), "place"), "key")
	r.secrets = []string{"backup"}
	if err := r.prepare(t.Context(), "", "", nil); err != nil {
		t.Fatal(err)
	}
	var log lines
	id, err := r.save(t.Context(), &log, []string{folder}, nil, []string{itemTag + "photos"}, "")
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := r.nodes(t.Context(), id, func(n node) bool { return filepath.Dir(n.Path) == folder }, folder)
	if err != nil || len(nodes) != 1 || nodes[0].Name != "db-backup.tar" {
		t.Errorf("nodes = %v, %v", nodes, err)
	}
}
