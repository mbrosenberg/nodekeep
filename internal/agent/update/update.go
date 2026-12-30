// Package update replaces the programs of Nodekeep with those of another release.
package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
)

const (
	// Releases is where the releases of Nodekeep are.
	Releases = "https://github.com/mbrosenberg/nodekeep/releases"

	// script replaces the programs while the agent does not run. Each release has its own, so
	// that it can bring what the one before does not know.
	script = "deploy/update.sh"
	// signatureFile says which files the release workflow has built. All of them share it.
	signatureFile = "nodekeep.sigstore.json"
	// maxFile bounds the archive and each file in it, and maxNote the files about it.
	maxFile = 200 << 20
	maxNote = 1 << 20
	timeout = 30 * time.Minute
	// answerTimeout is how long the page with the releases may take to answer.
	answerTimeout = 30 * time.Second
)

// workflow is the only one that builds releases. Every node keeps to this until its next
// update, so nothing of it may change from one release to the next.
var workflow = signature.Workflow{Repository: "https://github.com/mbrosenberg/nodekeep", ID: "1515805627", File: ".github/workflows/release.yml"}

// needed are files that every release has.
var needed = []string{"nodekeep-agent", "nodekeep-server", "nodekeepctl", "deploy/nodekeep-agent.service", script}

var validVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})(\.(0|[1-9][0-9]{0,5})){2}$`)

// Newer reports whether a release is newer than a version. Nobody knows that of one without
// a number, such as "dev".
func Newer(release, than string) bool {
	number, _, _ := strings.Cut(than, "-")
	if !validVersion.MatchString(release) || !validVersion.MatchString(number) {
		return false
	}
	// What follows after the number is not released yet. Debian writes a tilde for that.
	return debian.Compare(release, strings.Replace(than, "-", "~", 1)) > 0
}

// look says what is wrong most often. With a wrong clock, no certificate counts.
const look = "Look whether the node reaches the internet and whether its clock is right"

var (
	errNoAnswer = fault.New("The page with the releases of Nodekeep does not answer. " + look + ".")
	errUnsigned = fault.New("The release has no right signature, so somebody else may have built it. Nothing was installed. " +
		"Do not install it in another way before you have checked it by hand. The installation guide says how.")
)

// Updater replaces Nodekeep.
type Updater struct {
	Runner command.Runner
	HTTP   *http.Client
	// Releases is the address of the releases.
	Releases string
	// Verifier returns what knows whose certificates and logs count.
	Verifier func() (*verify.Verifier, error)
	// Unsigned accepts releases that nobody has signed. It is for tests, which have releases of their own.
	Unsigned bool
	// StateDir has the database. The new release, and the one from before, are in a directory
	// below it.
	StateDir string
}

func (u *Updater) dir() string { return filepath.Join(u.StateDir, "update") }

// Notes returns the address of a page that says what is new in a version.
func (u *Updater) Notes(version string) string { return u.Releases + "/tag/v" + version }

// Newest returns the version of the latest release.
func (u *Updater) Newest(ctx context.Context) (string, error) {
	// The scan that asks for it holds up all other jobs.
	limited, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	client := *u.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request, err := http.NewRequestWithContext(limited, http.MethodHead, u.Releases+"/latest", nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "nodekeep")
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errNoAnswer
	}
	defer response.Body.Close()
	// The address of the latest release leads to the page of its tag.
	_, version, _ := strings.Cut(response.Header.Get("Location"), "/tag/v")
	if !validVersion.MatchString(version) {
		return "", fault.New("There is no release of Nodekeep yet.")
	}
	return version, nil
}

// Download gets a release, and checks it. Nothing changes until Swap.
func (u *Updater) Download(ctx context.Context, version string, log func(string)) error {
	if !validVersion.MatchString(version) {
		return fault.New("This is no version of Nodekeep.")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fresh := filepath.Join(u.dir(), "new")
	if err := errors.Join(os.RemoveAll(u.dir()), os.MkdirAll(fresh, 0o700)); err != nil {
		return err
	}
	name := fmt.Sprintf("nodekeep_%s_linux_%s.tar.gz", version, runtime.GOARCH)
	address := u.Releases + "/download/v" + version + "/"
	log("Download " + address + name)
	archive := filepath.Join(u.dir(), name)
	sum, err := u.fetch(ctx, address, archive, maxFile)
	if err != nil {
		return err
	}
	if err := u.compare(ctx, address, name, sum); err != nil {
		return err
	}
	if !u.Unsigned {
		if err := u.checkSignature(ctx, address, name, sum, version, log); err != nil {
			return err
		}
	}
	if err := errors.Join(extract(archive, fresh), os.Remove(archive)); err != nil {
		return err
	}
	answer, err := u.Runner.Output(ctx, command.Command{Args: []string{filepath.Join(fresh, "nodekeep-agent"), "--version"}})
	if err != nil {
		return fmt.Errorf("start the new version: %w", err)
	}
	if fields := strings.Fields(string(answer)); len(fields) < 2 || fields[1] != version {
		return fault.New("The release does not contain the version that it is named after.")
	}
	return nil
}

// fetch downloads the file of a release that has the same name.
func (u *Updater) fetch(ctx context.Context, address, file string, limit int64) (sum string, err error) {
	name := filepath.Base(file)
	sum, err = rest.Download(ctx, u.HTTP, address+name, file, limit)
	switch {
	case errors.Is(err, rest.ErrUnreachable):
		return "", errNoAnswer
	case errors.Is(err, rest.ErrMissing) && name == signatureFile:
		return "", errUnsigned
	case errors.Is(err, rest.ErrMissing):
		return "", fault.Newf("The release does not have the file %s. Nothing was installed.", name)
	}
	return sum, err
}

// read downloads a small file of a release that says something about the others.
func (u *Updater) read(ctx context.Context, address, name string) ([]byte, error) {
	file := filepath.Join(u.dir(), name)
	if _, err := u.fetch(ctx, address, file, maxNote); err != nil {
		return nil, err
	}
	return os.ReadFile(file)
}

// compare compares a checksum with the one in the list of the release, to detect a damaged
// download.
func (u *Updater) compare(ctx context.Context, address, name, sum string) error {
	content, err := u.read(ctx, address, "checksums.txt")
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(content)) {
		if fields := strings.Fields(line); len(fields) == 2 && fields[1] == name && fields[0] == sum {
			return nil
		}
	}
	return fault.New("The checksum of the release is wrong. Nothing was installed.")
}

// checkSignature checks that the release workflow has built an archive, from the main branch
// or from the tag of the version.
func (u *Updater) checkSignature(ctx context.Context, address, name, sum, version string, log func(string)) error {
	signed, err := u.read(ctx, address, signatureFile)
	if err != nil {
		return err
	}
	verifier, err := u.Verifier()
	if err != nil {
		return fault.Newf("Nodekeep cannot check who has built this release, because %w. Nothing was installed. "+look+
			", and try again in some minutes. The installation guide says how to check and install a release by hand.", err)
	}
	commit, err := workflow.Built(verifier, signed, name, sum, "refs/heads/main", "refs/tags/v"+version)
	if err != nil {
		log("The signature is not right: " + err.Error())
		return errUnsigned
	}
	log("The release workflow of Nodekeep has built it from the commit " + commit)
	return nil
}

// extract unpacks a release into a directory. No file ends up outside of it.
func extract(archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	content, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for reader := tar.NewReader(content); ; {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if header.Size > maxFile {
			return fmt.Errorf("%s is too large", header.Name)
		}
		if err := write(root, path.Clean(header.Name), io.LimitReader(reader, maxFile)); err != nil {
			return err
		}
	}
	for _, name := range needed {
		if _, err := root.Stat(name); err != nil {
			return fault.New("The release is not complete.")
		}
	}
	return nil
}

func write(root *os.Root, name string, content io.Reader) error {
	if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
		return err
	}
	file, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, content)
	return errors.Join(err, file.Sync(), file.Close())
}

// Swap lets systemd stop the agent, replace the programs, and start the new agent. If that
// one does not start, the programs and the database from before come back. It returns before
// anything happens.
func (u *Updater) Swap(ctx context.Context) error { return u.start(ctx, "forth", "1s") }

// GoBack does the opposite after a Swap whose agent runs, but whose platform does not.
func (u *Updater) GoBack(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(u.dir(), "old", "nodekeep-agent")); err != nil {
		return err
	}
	return u.start(ctx, "back", "3s")
}

// WentBack reports whether an update has brought back this version. The other one may have
// changed the platform before.
func (u *Updater) WentBack() bool {
	_, err := os.Stat(filepath.Join(u.dir(), "back"))
	return err == nil
}

// CleanUp removes what an update has left behind.
func (u *Updater) CleanUp() error { return os.RemoveAll(u.dir()) }

func (u *Updater) start(ctx context.Context, direction, delay string) error {
	// The script outlives the agent, because it does not belong to its service.
	_, err := u.Runner.Output(ctx, command.Command{Args: []string{
		"systemd-run", "--quiet", "--collect", "--unit", "nodekeep-update-" + direction, "--on-active", delay, "--timer-property", "AccuracySec=100ms",
		"/bin/sh", filepath.Join(u.dir(), "new", script), direction, u.StateDir,
	}})
	return err
}
