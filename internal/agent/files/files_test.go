package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, parts ...string) string {
	t.Helper()
	name, content := filepath.Join(parts[:len(parts)-1]...), parts[len(parts)-1]
	must(t, os.MkdirAll(filepath.Dir(name), 0o755))
	must(t, os.WriteFile(name, []byte(content), 0o600))
	return name
}

func open(t *testing.T, dir string) Place {
	t.Helper()
	p, err := OpenVolume(dir)
	must(t, err)
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func same(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

// trap returns a folder with all that an app can put into it, and one outside that must stay as it
// is.
func trap(t *testing.T) (dir, outside string) {
	t.Helper()
	dir, outside = t.TempDir(), t.TempDir()
	write(t, outside, "secret", "x")
	must(t, os.Symlink(outside, filepath.Join(dir, "away")))
	must(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link")))
	must(t, os.Symlink("inside", filepath.Join(dir, "near")))
	write(t, dir, "inside", "a.txt", "a")
	must(t, unix.Mkfifo(filepath.Join(dir, "pipe"), 0o600))
	socket, err := net.Listen("unix", filepath.Join(dir, "socket"))
	must(t, err)
	t.Cleanup(func() { _ = socket.Close() })
	return dir, outside
}

// TestNeverLeaves tries every way out of the place with everything that can be done there.
func TestNeverLeaves(t *testing.T) {
	dir, outside := trap(t)
	p, ctx := open(t, dir), t.Context()
	bad := []string{"away/secret", "link", "near/a.txt", "../" + filepath.Base(outside) + "/secret", "pipe", "socket", "inside", "", "missing", "a\x00b", Drafts + "x"}
	for _, name := range bad {
		if text, err := p.Text(name); err == nil {
			t.Errorf("Text(%q) = %q", name, text)
		}
		if file, _, err := p.OpenFile(name); err == nil {
			t.Errorf("OpenFile(%q) = %v", name, file)
		}
		if p.Copy(name, filepath.Join(t.TempDir(), "copy")) == nil {
			t.Errorf("Copy(%q) did not fail", name)
		}
	}
	for _, name := range []string{"away/new", "near/new", "link", "pipe", "inside", "", "inside/a.txt/new", Drafts + "x"} {
		if p.Write(name, strings.NewReader("y"), nil) == nil {
			t.Errorf("Write(%q) did not fail", name)
		}
		if p.Mkdir(name) == nil {
			t.Errorf("Mkdir(%q) did not fail", name)
		}
	}
	for _, name := range []string{"away", "near", "away/secret", "link", "pipe"} {
		if _, _, err := p.List(name, Query{Limit: 10}); err == nil {
			t.Errorf("List(%q) did not fail", name)
		}
	}
	draft, err := p.NewDraft("", Drafts+"1")
	must(t, err)
	must(t, draft.Close())
	for _, name := range []string{"away/new", "near/new"} {
		if p.Settle("", Drafts+"1", name, true, time.Now(), func(string) error { return nil }) == nil {
			t.Errorf("Settle(%q) did not fail", name)
		}
	}
	if p.Settle("", Drafts+"1", "link", true, time.Now(), func(string) error { return nil }) == nil {
		t.Error("a file has replaced a link")
	}
	must(t, p.RemoveDraft(ctx, "", Drafts+"1"))
	if p.Move(ctx, "inside/a.txt", p, "away/a.txt") == nil || p.Move(ctx, "away/secret", p, "secret") == nil {
		t.Error("a file has moved through a link")
	}

	// A visit leaves out all links, and what is no file.
	var seen []string
	must(t, p.Mkdir("all"))
	for _, name := range []string{"away", "link", "near", "pipe", "socket", "inside"} {
		must(t, p.Move(ctx, name, p, "all/"+name))
	}
	must(t, p.Visit(ctx, "all", func(name string, _ fs.FileInfo, _ io.ReadSeeker) error {
		seen = append(seen, name)
		return nil
	}))
	same(t, "what a visit has seen", seen, "all", "all/inside", "all/inside/a.txt")
	if _, err := p.Measure(ctx, "all", true); err == nil {
		t.Error("a pipe can go to another disk")
	}
	amount, err := p.Measure(ctx, "all", false)
	if err != nil || amount.Files != 6 || amount.Folders != 2 || amount.Bytes != 1 {
		t.Errorf("Measure() = %+v, %v", amount, err)
	}

	// Links go away, and what they lead to stays.
	must(t, p.Remove(ctx, "all"))
	same(t, "the place", namesIn(t, dir))
	same(t, "the folder outside", namesIn(t, outside), "secret")
}

// TestWhileAnAppChanges swaps a folder for a link again and again while Nodekeep works in it.
func TestWhileAnAppChanges(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	write(t, outside, "a.txt", "secret")
	write(t, dir, "real", "a.txt", "harmless")
	must(t, os.Symlink(outside, filepath.Join(dir, "trick")))
	swap := func(a, b string) error {
		return unix.Renameat2(unix.AT_FDCWD, filepath.Join(dir, a), unix.AT_FDCWD, filepath.Join(dir, b), unix.RENAME_EXCHANGE)
	}
	must(t, os.Mkdir(filepath.Join(dir, "x"), 0o755))
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			_ = swap("real", "trick")
		}
	}()
	defer func() { stop(); <-done }()
	p := open(t, dir)
	hits := 0
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); {
		if text, err := p.Text("real/a.txt"); err == nil {
			hits++
			if text != "harmless" {
				t.Fatalf("Text() = %q", text)
			}
		}
		_ = p.Write("real/new.txt", strings.NewReader("y"), nil)
		_ = p.Mkdir("real/folder")
		_ = p.Remove(ctx, "real/folder")
		_ = p.Remove(ctx, "real/new.txt")
		must(t, p.Mkdir("x/copy"))
		_ = p.CopyTo(ctx, "real", p, "x/copy", Drafts+"1", func(int64) error { return nil })
		must(t, p.Remove(ctx, "x/copy"))
	}
	if hits == 0 {
		t.Error("the file was never there")
	}
	stop()
	<-done
	same(t, "the folder outside", namesIn(t, outside), "a.txt")
}

func TestOpen(t *testing.T) {
	root := t.TempDir()
	write(t, root, "srv/films/a.txt", "a")
	must(t, os.Symlink("films", filepath.Join(root, "srv/link")))
	p, err := Open(root, "/srv/films")
	must(t, err)
	if text, err := p.Text("/a.txt"); text != "a" || err != nil {
		t.Errorf("Text() = %q, %v", text, err)
	}
	must(t, p.Close())
	for _, folder := range []string{"/srv/link", "/srv/films/a.txt", "/srv/missing"} {
		if _, err := Open(root, folder); err == nil {
			t.Errorf("Open(%q) did not fail", folder)
		}
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "b.txt", "a text")
	write(t, dir, "A.bin", "\x00\x01")
	write(t, dir, "c.jpg", "no picture")
	write(t, dir, Drafts+"x", "")
	write(t, dir, "films", "x", "")
	write(t, dir, "zoo", "x", "")
	write(t, dir, "\xff", "")
	write(t, dir, "long.txt", strings.Repeat("a", 511)+"ä")
	must(t, os.Chtimes(filepath.Join(dir, "c.jpg"), time.Time{}, time.Now().Add(-time.Hour)))
	p := open(t, dir)
	list := func(query Query) (names []string, total int) {
		t.Helper()
		entries, total, err := p.List("", query)
		must(t, err)
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		return names, total
	}
	names, total := list(Query{Limit: 100, Hidden: []string{"zoo"}})
	same(t, "the names", names, "films", "A.bin", "b.txt", "c.jpg", "long.txt", "�")
	if total != 6 {
		t.Errorf("total = %d", total)
	}
	names, _ = list(Query{Limit: 100, Order: BySize, Descending: true, Search: ".T"})
	same(t, "the texts by size", names, "long.txt", "b.txt")
	names, _ = list(Query{Limit: 3, Order: ByTime})
	same(t, "the oldest", names, "films", "zoo", "c.jpg")
	names, total = list(Query{Limit: 1})
	same(t, "the first", names, "films")
	if total != 7 {
		t.Errorf("total = %d", total)
	}
	entries, _, err := p.List("", Query{Limit: 100})
	must(t, err)
	texts := []string{}
	for _, entry := range entries {
		if entry.Text {
			texts = append(texts, entry.Name)
		}
		if entry.Name == "�" && entry.Kind != Other {
			t.Error("a name that is no text can be used")
		}
	}
	same(t, "the texts", texts, "b.txt", "long.txt")
}

func TestWrite(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "logs"), 0o750))
	must(t, os.Chmod(filepath.Join(dir, "logs"), 0o770)) // more than the usual mask allows
	must(t, os.WriteFile(filepath.Join(dir, "a.json"), []byte("{}"), 0o640))
	p := open(t, dir)
	rights := func(name string, want fs.FileMode) {
		t.Helper()
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s has %v, %v", name, info, err)
		}
	}
	must(t, p.Write("a.json", strings.NewReader("{1}"), nil))
	rights("a.json", 0o640)
	must(t, p.Write("logs/new/b.txt", strings.NewReader("b"), nil))
	rights("logs/new", 0o770)
	rights("logs/new/b.txt", 0o660)
	if text, err := p.Text("/logs/new/b.txt"); text != "b" || err != nil {
		t.Errorf("Text() = %q, %v", text, err)
	}

	kept := filepath.Join(outside, "copy")
	must(t, p.Copy("a.json", kept))
	must(t, p.Remove(t.Context(), "a.json"))
	from, err := os.Open(kept)
	must(t, err)
	defer from.Close()
	like, err := from.Stat()
	must(t, err)
	must(t, p.Write("a.json", from, like))
	rights("a.json", 0o640)
	must(t, p.Remove(t.Context(), "a.json"))
	if _, exists, err := p.Size("a.json"); exists || err != nil {
		t.Errorf("Size() = %v, %v", exists, err)
	}
	if content, _ := os.ReadFile(kept); string(content) != "{1}" {
		t.Errorf("the copy has %q", content)
	}
	same(t, "the place", namesIn(t, dir), "logs")
}

func TestSettle(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0o775))
	write(t, dir, "film.mkv", "old")
	write(t, dir, ".env", "old")
	p, changed := open(t, dir), time.Now().Add(-time.Hour).Truncate(time.Second)
	add := func(name string, replace bool) (final string) {
		t.Helper()
		file, err := p.NewDraft("", Drafts+"1")
		must(t, err)
		_, err = file.WriteString("new")
		must(t, errors.Join(err, file.Close()))
		must(t, p.Settle("", Drafts+"1", name, replace, changed, func(name string) error {
			final = name
			return nil
		}))
		return final
	}
	for name, want := range map[string]string{"film.mkv": "film (2).mkv", ".env": ".env (2)", "2024/may/a.jpg": "2024/may/a.jpg"} {
		if got := add(name, false); got != want {
			t.Errorf("%s has got the name %s", name, got)
		}
		info, err := os.Stat(filepath.Join(dir, want))
		if err != nil || info.Mode().Perm() != 0o664 || !info.ModTime().Equal(changed) {
			t.Errorf("%s is %v, %v", want, info, err)
		}
	}
	if got := add("film.mkv", true); got != "film.mkv" {
		t.Errorf("the name is %s", got)
	}
	if text, _ := p.Text("film.mkv"); text != "new" {
		t.Errorf("the file has %q", text)
	}
	if info, _ := os.Stat(filepath.Join(dir, "film.mkv")); info.Mode().Perm() != 0o600 {
		t.Errorf("the file has the rights %v", info.Mode())
	}
}

func TestMove(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	write(t, one, "films", "a.mkv", "a")
	write(t, two, "there", "x")
	p, q, ctx := open(t, one), open(t, two), t.Context()
	if err := p.Move(ctx, "films", q, "there"); err == nil {
		t.Error("something was replaced")
	}
	if os.Geteuid() == 0 {
		must(t, os.Chown(two, 1000, 1000))
	}
	must(t, p.Move(ctx, "films", q, "films"))
	same(t, "the first place", namesIn(t, one))
	info, err := os.Stat(filepath.Join(two, "films", "a.mkv"))
	must(t, err)
	if uid, _ := owner.Of(info); os.Geteuid() == 0 && uid != 1000 {
		t.Errorf("the file belongs to %d", uid)
	}
	if q.Move(ctx, "films", q, "films/films") == nil {
		t.Error("a folder is in itself")
	}

	// The copy is what a move to another disk needs.
	must(t, os.Symlink("a.mkv", filepath.Join(two, "films", "link")))
	must(t, os.Chmod(filepath.Join(two, "films", "a.mkv"), 0o640))
	var written int64
	must(t, q.CopyTo(ctx, "films", p, "", Drafts+"1", func(n int64) error { written += n; return nil }))
	must(t, p.Reveal("", Drafts+"1", "films"))
	if written != 1 {
		t.Errorf("written = %d", written)
	}
	if link, err := os.Readlink(filepath.Join(one, "films", "link")); link != "a.mkv" || err != nil {
		t.Errorf("the link leads to %q, %v", link, err)
	}
	after, err := os.Stat(filepath.Join(one, "films", "a.mkv"))
	must(t, err)
	before, err := os.Stat(filepath.Join(two, "films", "a.mkv"))
	must(t, err)
	if after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the copy is %v, and not %v", after, before)
	}
	full := errors.New("full")
	if err := q.CopyTo(ctx, "films", p, "", Drafts+"2", func(int64) error { return full }); !errors.Is(err, full) {
		t.Errorf("CopyTo() = %v", err)
	}
	must(t, p.RemoveDraft(ctx, "", Drafts+"2"))
	must(t, p.RemoveDraft(ctx, "gone", Drafts+"2"))
	same(t, "the first place", namesIn(t, one), "films")
	if p.RemoveEmpty("films") == nil {
		t.Error("a folder with files is gone")
	}
}

func TestCheckName(t *testing.T) {
	for _, name := range []string{"", ".", "..", "a/b", "a\nb", "a\x00", "\xff", strings.Repeat("a", 256), Drafts + "a"} {
		if CheckName(name) == nil {
			t.Errorf("CheckName(%q) did not fail", name)
		}
	}
	for _, name := range []string{"a", ".env", "Größe 2.txt", "...", strings.Repeat("a", 255)} {
		must(t, CheckName(name))
	}
}
