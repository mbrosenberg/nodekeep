package platform

import (
	"context"
	_ "embed"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
)

// dockerKey signs the packages of Docker. Its fingerprint is
// 9DC8 5822 9FC7 DD38 854A E2D8 8D81 803C 0EBF CD88.
//
//go:embed docker.asc
var dockerKey []byte

var (
	// dockerSource has the packages of Docker, because those of Debian have no current version.
	dockerSource   = debian.Source{Name: "docker", URL: "https://download.docker.com/linux", Component: "stable", Key: dockerKey}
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
		if err := dockerSource.Add("/"); err != nil {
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
