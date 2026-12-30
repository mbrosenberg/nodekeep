package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

func TestNewer(t *testing.T) {
	for _, test := range []struct {
		release, than string
		want          bool
	}{
		{"1.0.1", "1.0.0", true}, {"1.10.0", "1.9.9", true}, {"2.0.0", "1.99.99", true}, {"1.0.0", "1.0.0", false}, {"0.9.0", "1.0.0", false},
		{"1.0.0", "1.0.0-SNAPSHOT-abc", true}, {"1.0.0", "1.0.1-SNAPSHOT-abc", false}, {"1.0.0-rc1", "0.9.0", false}, {"", "1.0.0", false}, {"1.0.0", "dev", false},
	} {
		if got := Newer(test.release, test.than); got != test.want {
			t.Errorf("%q is newer than %q: %t", test.release, test.than, got)
		}
	}
}

// host answers for the new agent, and remembers what else has started.
type host struct {
	command.Runner
	version string
	started [][]string
}

func (h *host) Output(_ context.Context, c command.Command) ([]byte, error) {
	h.started = append(h.started, c.Args)
	return []byte("nodekeep-agent " + h.version + " (commit abc)\n"), nil
}
func (h *host) Stream(context.Context, command.Command, func(string)) error { return errors.New("no") }

func archive(t *testing.T, names ...string) []byte {
	t.Helper()
	var data bytes.Buffer
	zipped := gzip.NewWriter(&data)
	files := tar.NewWriter(zipped)
	for _, name := range names {
		if strings.HasSuffix(name, "/") {
			if err := files.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := files.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(name)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := files.Write([]byte(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(files.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestDownload(t *testing.T) {
	complete := []string{"./", "LICENSE", "./nodekeep-agent", "nodekeep-server", "nodekeepctl", "deploy/nodekeep-agent.service", "deploy/update.sh", "deploy/new"}
	for name, test := range map[string]struct {
		files   []string
		sum     string
		version string
		problem string
	}{
		"complete":          {files: complete, version: "1.1.0"},
		"wrong checksum":    {files: complete, version: "1.1.0", sum: strings.Repeat("0", 64), problem: "checksum"},
		"missing script":    {files: complete[:6], version: "1.1.0", problem: "not complete"},
		"file outside":      {files: append([]string{"../evil"}, complete...), version: "1.1.0", problem: "escapes"},
		"other than agreed": {files: complete, version: "1.0.5", problem: "named after"},
	} {
		t.Run(name, func(t *testing.T) {
			file := "nodekeep_1.1.0_linux_" + runtime.GOARCH + ".tar.gz"
			content := archive(t, test.files...)
			if test.sum == "" {
				test.sum = fmt.Sprintf("%x", sha256.Sum256(content))
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/latest":
					http.Redirect(w, r, "/tag/v1.1.0", http.StatusFound)
				case "/download/v1.1.0/" + file:
					_, _ = w.Write(content)
				case "/download/v1.1.0/checksums.txt":
					fmt.Fprintf(w, "%s  %s\n%064d  install.sh\n", test.sum, file, 1)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			node := &host{version: test.version}
			updater := &Updater{Runner: node, HTTP: server.Client(), Releases: server.URL, StateDir: t.TempDir()}
			if version, err := updater.Newest(t.Context()); err != nil || version != "1.1.0" {
				t.Fatalf("newest = %q, %v", version, err)
			}
			err := updater.Download(t.Context(), "1.1.0", func(string) {})
			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), test.problem) {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			entries, _ := os.ReadDir(filepath.Join(updater.dir(), "new"))
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			if !slices.Equal(names, []string{"LICENSE", "deploy", "nodekeep-agent", "nodekeep-server", "nodekeepctl"}) {
				t.Errorf("files = %v", names)
			}
			if err := updater.Swap(t.Context()); err != nil || !slices.Contains(node.started[1], "forth") || !slices.Contains(node.started[1], filepath.Join(updater.dir(), "new", "deploy", "update.sh")) {
				t.Errorf("started %v, %v", node.started, err)
			}
			if err := updater.GoBack(t.Context()); err == nil {
				t.Error("it goes back to nothing")
			}
			if updater.WentBack() {
				t.Error("it has gone back")
			}
			if err := os.WriteFile(filepath.Join(updater.dir(), "back"), nil, 0o600); err != nil || !updater.WentBack() {
				t.Errorf("it has not gone back, %v", err)
			}
			if err := updater.CleanUp(); err != nil || updater.WentBack() {
				t.Errorf("it is not clean, %v", err)
			}
		})
	}
	if err := (&Updater{StateDir: t.TempDir()}).Download(t.Context(), "../1", nil); err == nil {
		t.Error("it downloads something that is no version")
	}
}
