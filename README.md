<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-lockup-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/logo-lockup-light.svg">
    <img alt="Nodekeep" src="assets/logo-lockup-light.svg" width="520">
  </picture>
</p>

<p align="center">
  <em>Modern, passkey-first single-host control plane for self-hosted Linux servers — Git-backed config, least-privilege daemon, OIDC SSO, and security posture.</em>
</p>

<p align="center">
  <a href="https://github.com/mbrosenberg/nodekeep/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/mbrosenberg/nodekeep/ci.yml?branch=main&label=CI&logo=github"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/github/license/mbrosenberg/nodekeep?color=10b981"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/mbrosenberg/nodekeep?logo=go&logoColor=white"></a>
</p>

<p align="center">
  <a href="docs/guides/install.md">Install</a> ·
  <a href="docs/guides/adopt-existing-host.md">Adopt an existing host</a> ·
  <a href="docs/guides/upgrade.md">Upgrade</a> ·
  <a href="docs/guides/break-glass.md">Break glass</a> ·
  <a href="docs/architecture/overview.md">Architecture</a> ·
  <a href="CONTRIBUTING.md">Contributing</a>
</p>

<p align="center">
  <img alt="The Host page of Nodekeep in demo mode: CPU, memory, disk, and swap usage above the host baseline, where nine of ten controls pass and Docker log rotation has drifted" src="assets/preview-host.png" width="880">
</p>

## Overview

Nodekeep manages one Linux server: its applications, configuration, secrets, backups, and security state. It does not replace Docker, Git, or systemd. It gives them one interface, one sign-in, and one history.

The web server faces the network but cannot touch the host. A separate agent can touch the host but does not face the network. Together they are designed for a memory budget of about 75 MB, so they fit on a 2 GB ARM64 or AMD64 machine.

## Key features

- **Passkey-first sign-in.** OIDC single sign-on, and a second identity check (step-up) before changes to secrets, images, the firewall, and the host.
- **Config as Git.** The desired state lives in a Git repository you own. Nodekeep shows where running containers have drifted, and applies a commit once you have reviewed it. It tells you when an image has a newer tag, and the change is a commit too.
- **Write-only secrets.** Values live in OpenBao. Nodekeep stores new versions and shows which stacks mention them, but never displays a value. A stack lists the secrets it needs in a `secrets.yaml`, and the agent hands them to its containers through a file in memory, so no `.env` file with passwords remains on the host or in Git.
- **Security posture in one place.** Image vulnerabilities from Trivy with waivers in Git, hardening checks for each container, certificate expiry, pending host updates, and an Ansible host baseline that shows which controls have drifted.
- **A firewall that keeps you in.** Optional: UFW rules live in Git, and Nodekeep shows the difference and applies it. It never removes a rule that permits SSH, and never switches the firewall off.
- **Backups that are tested.** Run a restic backup, or restore the latest snapshot to a temporary directory and verify every file. Schedules stay with systemd timers.
- **Upgrades from the interface.** Nodekeep shows when a newer release exists and upgrades itself on request, with a copy of the database and a return to the previous version if the new one does not become healthy.
- **A history you can check.** Every run, step-up, and change to a secret is recorded in a hash-chained audit log, and each run keeps its log.

## Try the demo

With Go, Node.js, and pnpm [installed](CONTRIBUTING.md#development-setup):

```sh
make build-all
./bin/nodekeep-server --demo
```

Open <http://localhost:8080>. The demo needs no sign-in, agent, or Docker, and its data is synthetic.

- **Apps:** review and apply the stack Docs, which has drifted.
- **Security:** scan everything, open the vulnerabilities of an image, or apply the pending host updates after a simulated step-up.
- **Platform:** apply the baseline under Host to fix the drifted control, apply the firewall rules from Git, or change a secret.
- **Settings:** upgrade Nodekeep to the newer release.

Nothing on your machine is changed, and a restart resets the demo.

## Architecture

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/architecture-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/architecture-light.svg">
    <img alt="Architecture of Nodekeep. A browser reaches the unprivileged nodekeep-server through a reverse proxy with TLS. The server is non-root, has a read-only root filesystem, and no docker.sock. Across the trust boundary, it calls the privileged nodekeep-agent over a Unix socket with ConnectRPC. The break-glass CLI nodekeepctl uses a Unix socket too. The agent works with Docker, Git, OpenBao, systemd, Trivy, restic, and Ansible." src="assets/architecture-light.svg" width="880">
  </picture>
</p>

| Program | Runs as | Purpose |
| --- | --- | --- |
| `nodekeep-server` | Non-root, read-only root filesystem, no `docker.sock` | Web interface, OIDC sign-in, HTTP API |
| `nodekeep-agent` | Privileged systemd service | Host operations, through a local Unix socket only |
| `nodekeepctl` | Administrator on the host | Break-glass CLI for when the web interface or OIDC provider is down |

Between the server and the agent is a small, typed API with no "run this command" call. The [architecture overview](docs/architecture/overview.md) covers the data model, memory budget, and quality gates, and the [decision records](docs/architecture/adr/) explain the reasons.

## Contributing and security

[CONTRIBUTING.md](CONTRIBUTING.md) covers local development, the project layout, and pull requests. Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

[Apache-2.0](LICENSE)
