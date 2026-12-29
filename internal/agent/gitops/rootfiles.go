package gitops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// Files at the root of the repository that describe more than stacks.
const (
	// WaiversFile lists the vulnerabilities that the administrators accept.
	WaiversFile = "waivers.yaml"
	// FirewallFile is the desired state of the firewall of the host.
	FirewallFile = "firewall.yaml"
)

// RootFile returns the content of WaiversFile or FirewallFile, and the commit
// that is checked out. found is false if the repository has no such file. A file
// that Git does not track is an error: nobody could review it.
func (e *Engine) RootFile(ctx context.Context, name string) (content []byte, revision string, found bool, err error) {
	if name != WaiversFile && name != FirewallFile {
		return nil, "", false, errors.New("not a file that Nodekeep reads")
	}
	e.files.RLock()
	defer e.files.RUnlock()
	head, err := e.head(ctx)
	if err != nil {
		return nil, "", false, err
	}
	files, err := openTree(e.config.Directory)
	if err != nil {
		return nil, "", false, err
	}
	content, path, err := files.read(files.root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, head.SHA, false, nil
	}
	if err != nil {
		return nil, "", false, fmt.Errorf("%s %w", name, err)
	}
	relative, err := filepath.Rel(files.root, path)
	if err != nil {
		return nil, "", false, fmt.Errorf("%s %w", name, errOutside)
	}
	// Without the first option, Git would read some names as patterns.
	tracked, err := e.git(ctx, gitTimeout, "--literal-pathspecs", "ls-files", "-z", "--", filepath.ToSlash(relative))
	if err != nil {
		return nil, "", false, err
	}
	if tracked == "" {
		return nil, "", false, fmt.Errorf("%s is not committed, so nobody could review it", name)
	}
	return content, head.SHA, true, nil
}

// Reviewed returns a BlockedError unless the files of the repository are those
// of the commit revision, without local changes, and expected, if it is set,
// names that commit: what is applied is then what somebody has seen.
func (e *Engine) Reviewed(ctx context.Context, revision, expected string) error {
	return e.applicable(ctx, revision, expected)
}
