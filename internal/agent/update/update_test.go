package update

import (
	"archive/tar"
	"bytes"
	"cmp"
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

	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/test/fake"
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

// TestWorkflow checks that the workflow is where every node expects it, and gives the
// signature the right name. Otherwise, no node could install the next release.
func TestWorkflow(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("../../..", workflow.File))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), signatureFile) {
		t.Errorf("%s has no %s", workflow.File, signatureFile)
	}
}

func TestDownload(t *testing.T) {
	complete := []string{"./", "LICENSE", "./nodekeep-agent", "nodekeep-server", "nodekeepctl", "deploy/nodekeep-agent.service", "deploy/update.sh", "deploy/new"}
	file := "nodekeep_1.1.0_linux_" + runtime.GOARCH + ".tar.gz"
	from := func(ref string) certificate.Summary {
		return fake.Workflow(workflow.Repository, workflow.ID, workflow.File, ref)
	}
	noKeys := func() (*verify.Verifier, error) { return nil, fault.New("the keys of Sigstore cannot be downloaded") }
	for name, test := range map[string]struct {
		files []string
		sum   string
		// signer has signed the archive, or another one with the name signed. By default, a
		// release from the main branch is right.
		signer   certificate.Summary
		signed   string
		unsigned bool
		verifier func() (*verify.Verifier, error)
		version  string
		problem  string
	}{
		"complete":             {files: complete},
		"from the tag":         {files: complete, signer: from("refs/tags/v1.1.0")},
		"wrong checksum":       {files: complete, sum: strings.Repeat("0", 64), problem: "checksum"},
		"missing script":       {files: complete[:6], problem: "not complete"},
		"file outside":         {files: append([]string{"../evil"}, complete...), problem: "escapes"},
		"other than agreed":    {files: complete, version: "1.0.5", problem: "named after"},
		"not signed":           {files: complete, signed: "none", problem: "does not have the file nodekeep.sigstore.json"},
		"not signed in a test": {files: complete, signed: "none", unsigned: true},
		"from another tag":     {files: complete, signer: from("refs/tags/v1.0.0"), problem: "signature"},
		"from somebody else":   {files: complete, signer: fake.Account("release@example.com"), problem: "signature"},
		"an older release":     {files: complete, signed: strings.Replace(file, "1.1.0", "1.0.0", 1), problem: "signature"},
		"without keys":         {files: complete, verifier: noKeys, problem: "because the keys of Sigstore cannot be downloaded"},
	} {
		t.Run(name, func(t *testing.T) {
			content := archive(t, test.files...)
			sum := fmt.Sprintf("%x", sha256.Sum256(content))
			signature, err := fake.Signature(cmp.Or(test.signer, from("refs/heads/main")), cmp.Or(test.signed, file), sum, fake.Built)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/latest":
					http.Redirect(w, r, "/tag/v1.1.0", http.StatusFound)
				case r.URL.Path == "/download/v1.1.0/"+file:
					_, _ = w.Write(content)
				case r.URL.Path == "/download/v1.1.0/checksums.txt":
					fmt.Fprintf(w, "%s  %s\n%064d  install.sh\n", cmp.Or(test.sum, sum), file, 1)
				case r.URL.Path == "/download/v1.1.0/nodekeep.sigstore.json" && test.signed != "none":
					_, _ = w.Write(signature)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			node := &host{version: cmp.Or(test.version, "1.1.0")}
			updater := &Updater{Runner: node, HTTP: server.Client(), Releases: server.URL, StateDir: t.TempDir(), Verifier: test.verifier, Unsigned: test.unsigned}
			if updater.Verifier == nil {
				updater.Verifier = fake.Verifier
			}
			if version, err := updater.Newest(t.Context()); err != nil || version != "1.1.0" {
				t.Fatalf("newest = %q, %v", version, err)
			}
			err = updater.Download(t.Context(), "1.1.0", func(string) {})
			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), test.problem) {
					t.Fatalf("error = %v", err)
				}
				if test.version == "" && len(node.started) > 0 {
					t.Errorf("started %v", node.started)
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
