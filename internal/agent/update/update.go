// Package update replaces the programs of Nodekeep with those of another release.
package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const (
	// Releases is where the releases of Nodekeep are.
	Releases = "https://github.com/mbrosenberg/nodekeep/releases"

	unitFile = "nodekeep-agent.service"
	// maxProgram bounds each program, and maxChecksums the list of checksums.
	maxProgram   = 200 << 20
	maxChecksums = 1 << 20
	timeout      = 30 * time.Minute
)

// programs are the files of an archive that Nodekeep needs, with their names in the new
// directory.
var programs = map[string]string{
	"nodekeep-agent": "nodekeep-agent", "nodekeep-server": "nodekeep-server", "nodekeepctl": "nodekeepctl",
	"deploy/" + unitFile: unitFile,
}

// swap replaces the programs while the agent does not run.
//
//go:embed swap.sh
var swap string

var (
	validVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)
	// snapshot is what follows after the number of a version that is not released yet.
	snapshot = regexp.MustCompile(`-.*$`)
)

// Newer reports whether a release is newer than a version. Nobody knows that of one without
// a number, such as "dev".
func Newer(release, than string) bool {
	number := snapshot.ReplaceAllString(than, "")
	a, b := validVersion.FindStringSubmatch(release), validVersion.FindStringSubmatch(number)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i < len(a); i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return number != than
}

var errNoAnswer = fault.New("The page with the releases of Nodekeep does not answer.")

// Updater replaces Nodekeep.
type Updater struct {
	Runner command.Runner
	HTTP   *http.Client
	// Releases is the address of the releases.
	Releases string
	// StateDir has the database. The new programs, and the ones from before, are in a
	// directory below it.
	StateDir string
}

func (u *Updater) dir() string { return filepath.Join(u.StateDir, "update") }

// Notes returns the address of a page that says what is new in a version.
func (u *Updater) Notes(version string) string { return u.Releases + "/tag/v" + version }

// Newest returns the version of the latest release.
func (u *Updater) Newest(ctx context.Context) (string, error) {
	client := *u.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, u.Releases+"/latest", nil)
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
	if err := u.fetch(ctx, address+name, func(content io.Reader) error {
		file, err := os.OpenFile(archive, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		sum := sha256.New()
		_, err = io.Copy(io.MultiWriter(file, sum), io.LimitReader(content, maxProgram))
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		return u.verify(ctx, address+"checksums.txt", name, hex.EncodeToString(sum.Sum(nil)))
	}); err != nil {
		return err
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

func (u *Updater) fetch(ctx context.Context, address string, read func(io.Reader) error) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "nodekeep")
	response, err := u.HTTP.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errNoAnswer
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fault.Newf("The release does not have the file %s.", address[strings.LastIndex(address, "/")+1:])
	}
	return read(response.Body)
}

// verify compares a checksum with the one in the list of the release.
func (u *Updater) verify(ctx context.Context, list, name, sum string) error {
	return u.fetch(ctx, list, func(content io.Reader) error {
		data, err := io.ReadAll(io.LimitReader(content, maxChecksums))
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(data)) {
			if fields := strings.Fields(line); len(fields) == 2 && fields[1] == name && fields[0] == sum {
				return nil
			}
		}
		return fault.New("The checksum of the release is wrong. Nothing was installed.")
	})
}

// extract takes the programs out of an archive. All of them have to be there.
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
	found := 0
	for reader := tar.NewReader(content); ; {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name, ok := programs[strings.TrimPrefix(header.Name, "./")]
		if !ok || header.Typeflag != tar.TypeReg {
			continue
		}
		if header.Size > maxProgram {
			return fmt.Errorf("%s is too large", name)
		}
		program, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
		if err != nil {
			return err
		}
		_, err = io.Copy(program, io.LimitReader(reader, maxProgram))
		if err := errors.Join(err, program.Sync(), program.Close()); err != nil {
			return err
		}
		found++
	}
	if found != len(programs) {
		return fault.New("The release is not complete.")
	}
	return nil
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

// CleanUp removes what an update has left behind.
func (u *Updater) CleanUp() error { return os.RemoveAll(u.dir()) }

func (u *Updater) start(ctx context.Context, direction, delay string) error {
	script := filepath.Join(u.dir(), "swap.sh")
	if err := os.WriteFile(script, []byte(swap), 0o700); err != nil {
		return err
	}
	// The script outlives the agent, because it does not belong to its service.
	_, err := u.Runner.Output(ctx, command.Command{Args: []string{
		"systemd-run", "--quiet", "--collect", "--unit", "nodekeep-update-" + direction, "--on-active", delay, "--timer-property", "AccuracySec=100ms",
		"/bin/sh", script, direction, u.StateDir,
	}})
	return err
}
