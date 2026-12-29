package gitops

import (
	"errors"
	"strings"
	"testing"
)

func TestRootFile(t *testing.T) {
	r := newRepository(t)
	e, _ := r.engine(&fakeDocker{}, "")
	head := git(t, r.local, "rev-parse", "HEAD")

	content, revision, found, err := e.RootFile(t.Context(), WaiversFile)
	if err != nil || found || content != nil || revision != head {
		t.Errorf("without the file = %q, %s, %t, %v", content, revision, found, err)
	}

	commit := r.push("Accept a vulnerability", map[string]string{"waivers.yaml": "version: 1\n", "firewall.yaml": "version: 1\nrules: []\n"})
	git(t, r.local, "pull", "--quiet")
	content, revision, found, err = e.RootFile(t.Context(), WaiversFile)
	if err != nil || !found || string(content) != "version: 1\n" || revision != commit {
		t.Errorf("RootFile = %q, %s, %t, %v", content, revision, found, err)
	}
	if content, _, found, err := e.RootFile(t.Context(), FirewallFile); err != nil || !found || !strings.Contains(string(content), "rules") {
		t.Errorf("firewall.yaml = %q, %t, %v", content, found, err)
	}

	// Only the two files, whatever the caller asks for.
	for _, name := range []string{"nodekeep.yaml", "stacks/docs/compose.yaml", "../other", ".git/config", "/etc/passwd", ""} {
		if content, _, found, err := e.RootFile(t.Context(), name); err == nil || found || content != nil {
			t.Errorf("RootFile(%q) = %q, %t, %v", name, content, found, err)
		}
	}
}

// A file that .gitignore hides is in no commit, and takes no effect.
func TestRootFileMustBeCommitted(t *testing.T) {
	r := newRepository(t)
	r.push("Ignore the firewall", map[string]string{".gitignore": "firewall.yaml\n"})
	git(t, r.local, "pull", "--quiet")
	writeFiles(t, r.local, map[string]string{"firewall.yaml": "version: 1\ndefault_incoming: allow\n"})
	e, _ := r.engine(&fakeDocker{}, "")
	if content, _, found, err := e.RootFile(t.Context(), FirewallFile); err == nil || found || content != nil || !strings.Contains(err.Error(), "firewall.yaml is not committed") {
		t.Errorf("RootFile = %q, %t, %v", content, found, err)
	}

	// A link out of the repository is no way around it.
	link := newRepository(t)
	symlink(t, "/etc/hostname", link.local+"/waivers.yaml")
	e, _ = link.engine(&fakeDocker{}, "")
	if content, _, found, err := e.RootFile(t.Context(), WaiversFile); err == nil || found || content != nil {
		t.Errorf("RootFile through a link = %q, %t, %v", content, found, err)
	}
}

func TestReviewed(t *testing.T) {
	r := newRepository(t)
	e, _ := r.engine(&fakeDocker{}, "")
	head := git(t, r.local, "rev-parse", "HEAD")
	if err := e.Reviewed(t.Context(), head, head); err != nil {
		t.Errorf("Reviewed = %v", err)
	}
	if err := e.Reviewed(t.Context(), head, ""); err != nil {
		t.Errorf("Reviewed without an expectation = %v", err)
	}
	var blocked *BlockedError
	if err := e.Reviewed(t.Context(), head, strings.Repeat("0", 40)); !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "Review the changes again") {
		t.Errorf("Reviewed with another commit = %v", err)
	}
	writeFiles(t, r.local, map[string]string{"firewall.yaml": "version: 1\n"})
	if err := e.Reviewed(t.Context(), head, head); !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "not committed") {
		t.Errorf("Reviewed with local changes = %v", err)
	}
}
