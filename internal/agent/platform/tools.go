package platform

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"runtime"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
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
)

var (
	dockerPackages = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"}
	// toolPackages are the programs of the distribution that the agent uses.
	toolPackages = []string{"ansible-core", "ca-certificates", "dpkg-repack", "git", "needrestart", "nftables", "openssh-client", "restic", "smartmontools"}
)

// InstallTools installs Docker and the programs that the agent uses, unless they are
// there already.
func (p *Platform) InstallTools(ctx context.Context, log func(string)) error {
	packages := debian.Packages{Runner: p.Runner}
	missing, err := packages.Missing(ctx, toolPackages)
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
		if err := packages.Install(ctx, log, missing...); err != nil {
			return err
		}
	}
	if slices.Contains(missing, "smartmontools") {
		// The agent asks the disks itself. The service that comes along fails on a node without
		// a disk that it knows, such as one with an SD card.
		if _, err := p.Runner.Output(ctx, command.Command{Args: []string{"systemctl", "disable", "--now", "smartmontools.service"}}); err != nil {
			return err
		}
		// systemd does not know it any more unless it has failed, and then says so.
		_, _ = p.Runner.Output(ctx, command.Command{Args: []string{"systemctl", "reset-failed", "smartmontools.service"}})
	}
	if _, err := p.Runner.Output(ctx, command.Command{Args: []string{"docker", "info"}}); err == nil {
		return nil
	}
	_, err = p.Runner.Output(ctx, command.Command{Args: []string{"systemctl", "enable", "--now", "docker.service"}, Timeout: 2 * time.Minute})
	return err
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
		atomicfile.Write(dockerKeyFile, string(dockerKey), 0o644),
		atomicfile.Write(dockerSource, line, 0o644),
	)
}
