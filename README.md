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
  <a href="https://github.com/mbrosenberg/nodekeep/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/mbrosenberg/nodekeep?label=release&color=10b981"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/github/license/mbrosenberg/nodekeep?color=10b981"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/mbrosenberg/nodekeep?logo=go&logoColor=white"></a>
  <a href="https://github.com/mbrosenberg/nodekeep/actions/workflows/ci.yml"><img alt="Security: Trivy and govulncheck" src="https://img.shields.io/badge/security-Trivy%20%7C%20govulncheck-10b981"></a>
  <a href="CONTRIBUTING.md"><img alt="PRs welcome" src="https://img.shields.io/badge/PRs-welcome-10b981"></a>
</p>

> [!NOTE]
> Nodekeep is at milestone **M0**. The architecture, API contracts, build pipeline, and runnable skeletons exist. The features below describe the design and arrive in the milestones listed in the [roadmap](#roadmap). It is not ready to manage a server yet.

## Overview

Nodekeep manages one Linux server: its applications, configuration, secrets, backups, and security state. It does not replace Docker, Git, or systemd. It gives them one interface and one set of access rules.

It consists of three programs, separated by a trust boundary:

| Program | Runs as | Purpose |
| --- | --- | --- |
| `nodekeep-server` | Non-root, read-only root filesystem, no `docker.sock` | Web interface, OIDC sign-in, HTTP API |
| `nodekeep-agent` | Privileged systemd service | Performs host operations; reachable only through a local Unix socket |
| `nodekeepctl` | Administrator on the host | Break-glass CLI for when the web interface or OIDC provider is down |

The server faces the network but cannot touch the host. The agent can touch the host but does not face the network. Between them is a small, typed API with no "run this command" call.

## Key features

- **Passkey-first sign-in.** OIDC single sign-on, with a fresh passkey check (step-up) before sensitive operations.
- **Config as Git.** The desired state lives in a Git repository you own. Every change is a commit, and drift from that state is detected and shown.
- **Least privilege.** The web process has no root access and no container engine access. Privileged work goes through the agent's Unix socket.
- **Low memory use.** The server and agent share a budget of about 75 MB, sized for 2 GB ARM64 and AMD64 hosts.
- **Security posture and backups built in.** Vulnerability scans, pending updates, backups, and restore tests in one place.

## Architecture

```mermaid
flowchart LR
    browser["Browser<br/>passkey"] -->|HTTPS| proxy["Reverse proxy<br/>TLS"]
    proxy -->|HTTP| server

    subgraph unprivileged["Unprivileged"]
        server["nodekeep-server<br/>non-root, read-only rootfs<br/>no docker.sock"]
    end

    subgraph privileged["Privileged"]
        agent["nodekeep-agent<br/>systemd service"]
    end

    server ==>|"Unix socket<br/>ConnectRPC"| agent
    ctl["nodekeepctl<br/>break-glass CLI"] -->|Unix socket| agent

    subgraph engines["Host engines"]
        docker["Docker"]
        git["Git"]
        openbao["OpenBao"]
        systemd["systemd"]
        trivy["Trivy"]
        restic["restic"]
        ansible["Ansible"]
    end

    agent --> docker & git & openbao & systemd & trivy & restic & ansible
```

The [architecture overview](docs/architecture/overview.md) covers the data model, memory budget, and quality gates. The [decision records](docs/architecture/adr/) explain why it is built this way.

## Project layout

```text
.
├── api/openapi.yaml         HTTP API contract (OpenAPI 3.1)
├── proto/                   Server-to-agent contract (Protobuf)
├── cmd/
│   ├── nodekeep-server/     Unprivileged web gateway
│   ├── nodekeep-agent/      Privileged host daemon
│   └── nodekeepctl/         Break-glass CLI
├── internal/
│   ├── agent/               Agent health and Unix socket
│   ├── lifecycle/           Graceful startup and shutdown
│   ├── server/              HTTP handlers
│   └── version/             Build metadata
├── web/                     React 19, Vite, and Tailwind CSS interface
├── docs/architecture/       Overview and decision records
└── assets/                  Logo files
```

## Roadmap

| Milestone | Scope | Status |
| --- | --- | --- |
| **M0** | Architecture, contracts, CI/CD, workspace scaffold | In progress |
| **M1** | OIDC sign-in, roles, launcher, live status | Planned |
| **M2** | Config as Git: review, apply, drift detection, run history | Planned |
| **M3** | Secrets with OpenBao, passkey step-up for sensitive operations | Planned |
| **M4** | Security posture, backups, restore tests, updates | Planned |
| **M5** | Host baseline with Ansible, installer, upgrade path, 1.0 hardening | Planned |

## Local development

You need Go 1.24 or later, Node.js 22.13 or later, pnpm 10, and a C compiler for the race detector. Go downloads the pinned toolchain by itself.

```sh
make verify              # every quality gate: lint, test, build, web
go test -race ./...      # Go tests only
pnpm --dir web install   # once, before starting the web interface
pnpm --dir web dev       # web interface with hot reload
```

To try the programs, run each of the first two in its own terminal:

```sh
go run ./cmd/nodekeep-server --listen 127.0.0.1:8080
go run ./cmd/nodekeep-agent --socket /tmp/nodekeep-agent.sock

go run ./cmd/nodekeepctl health
go run ./cmd/nodekeepctl health --socket /tmp/nodekeep-agent.sock
```

## Contributing and security

Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request. Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

[Apache-2.0](LICENSE)
