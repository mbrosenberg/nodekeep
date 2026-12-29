package platform

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// dockerKey signs the packages of Docker. Its fingerprint is
// 9DC8 5822 9FC7 DD38 854A E2D8 8D81 803C 0EBF CD88.
//
//go:embed docker.asc
var dockerKey []byte

const (
	dockerKeyFile = "/etc/apt/keyrings/docker.asc"
	dockerSource  = "/etc/apt/sources.list.d/docker.list"
	aptTimeout    = 20 * time.Minute
	// aptLockTimeout is how long another run of apt may take.
	aptLockTimeout  = 5 * time.Minute
	aptLockInterval = 5 * time.Second
)

var (
	dockerPackages = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"}
	// toolPackages are the programs of the distribution that the agent uses.
	toolPackages = []string{"ansible-core", "ca-certificates", "git", "nftables", "restic"}
)

// InstallTools installs Docker and the programs that the agent uses, unless they are
// there already.
func (p *Platform) InstallTools(ctx context.Context, log func(string)) error {
	missing, err := p.missing(ctx, toolPackages)
	if err != nil {
		return err
	}
	if _, err := p.Runner.Output(ctx, command.Command{Args: []string{"docker", "compose", "version"}}); err != nil {
		if err := addDockerSource(); err != nil {
			return err
		}
		missing = append(missing, dockerPackages...)
	}
	if len(missing) > 0 {
		if err := p.apt(ctx, log, "update"); err != nil {
			return err
		}
		if err := p.apt(ctx, log, append([]string{"install", "--yes", "--no-install-recommends"}, missing...)...); err != nil {
			return err
		}
	}
	if _, err := p.Runner.Output(ctx, command.Command{Args: []string{"docker", "info"}}); err == nil {
		return nil
	}
	_, err = p.Runner.Output(ctx, command.Command{Args: []string{"systemctl", "enable", "--now", "docker.service"}, Timeout: 2 * time.Minute})
	return err
}

// apt runs apt-get. Another run of apt, such as that of the system itself, has to end
// first. The option for that covers the lock of dpkg only, and not those of the package
// lists and the downloads.
func (p *Platform) apt(ctx context.Context, log func(string), args ...string) error {
	for end := time.Now().Add(aptLockTimeout); ; {
		err := p.aptOnce(ctx, log, args...)
		if err == nil || !strings.Contains(err.Error(), "Unable to lock") || time.Now().After(end) {
			return err
		}
		select {
		case <-time.After(aptLockInterval):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (p *Platform) aptOnce(ctx context.Context, log func(string), args ...string) error {
	return p.Runner.Stream(ctx, command.Command{
		Args:    append([]string{"apt-get", "--quiet", "--option", "DPkg::Lock::Timeout=300", "--option", "Dpkg::Use-Pty=0"}, args...),
		Env:     []string{"DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=l"},
		Timeout: aptTimeout,
	}, log)
}

// missing returns the packages that are not installed.
func (p *Platform) missing(ctx context.Context, packages []string) ([]string, error) {
	// dpkg-query fails if it does not know one of them, and still lists the others.
	output, err := p.Runner.Output(ctx, command.Command{Args: append([]string{"dpkg-query", "--show", "--showformat", "${Package} ${db:Status-Status}\n"}, packages...)})
	var exit *command.ExitError
	if err != nil {
		if !errors.As(err, &exit) {
			return nil, err
		}
		output = exit.Output
	}
	installed := strings.Split(string(output), "\n")
	return slices.DeleteFunc(slices.Clone(packages), func(name string) bool { return slices.Contains(installed, name+" installed") }), nil
}

// addDockerSource lets apt install packages from Docker, because those of Debian have no
// current version.
func addDockerSource() error {
	release := host.Release(os.DirFS("/"))
	distribution := release["ID"]
	if distribution != "debian" && distribution != "ubuntu" {
		return errors.New("Nodekeep supports Debian and Ubuntu only")
	}
	line := "deb [arch=" + runtime.GOARCH + " signed-by=" + dockerKeyFile + "] https://download.docker.com/linux/" + distribution + " " + release["VERSION_CODENAME"] + " stable\n"
	return errors.Join(
		os.MkdirAll(filepath.Dir(dockerKeyFile), 0o755),
		os.WriteFile(dockerKeyFile, dockerKey, 0o644),
		os.WriteFile(dockerSource, []byte(line), 0o644),
	)
}
