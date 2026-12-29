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

> [!NOTE]
> Milestones **M0 to M5** are complete: sign-in, roles, the launcher, live views of the host, configuration from Git, secrets, vulnerability scans, backups, restore tests, host updates, the Ansible host baseline, the platform stacks, and an installer with an upgrade path. The first stable release has not been tagged yet.
>
> **Guides:** [Install](docs/guides/install.md) · [Adopt an existing host](docs/guides/adopt-existing-host.md) · [Upgrade](docs/guides/upgrade.md) · [Break glass](docs/guides/break-glass.md) · [Architecture](docs/architecture/overview.md)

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

- **Passkey-first sign-in.** OIDC single sign-on, with a fresh passkey check (step-up) before changes to secrets, host updates, and the host baseline.
- **Config as Git.** The desired state lives in a Git repository you own. Nodekeep shows where the running containers differ from it, and changes them only when you apply a commit you have reviewed.
- **Write-only secrets.** Values live in OpenBao. Nodekeep shows which secrets exist, their keys, and the stacks that mention them, and stores new versions. It never displays a value.
- **Complete history.** Every sync, apply, restart, scan, backup, and update is a run with its log. These, every step-up, and every change to a secret are events in a hash-chained audit log.
- **Least privilege.** The web process has no root access and no container engine access. Privileged work goes through the agent's Unix socket.
- **Low memory use.** The server and agent share a budget of about 75 MB, sized for 2 GB ARM64 and AMD64 hosts.
- **Security posture in one place.** Vulnerabilities in the images of your containers (Trivy), the expiry of the TLS certificate, and pending packages of the host.
- **Backups that are tested.** Start a restic backup, or restore the latest snapshot to a temporary directory and compare every file with its checksum. Schedules stay with systemd timers, so backups do not depend on Nodekeep.
- **A host baseline you can check.** An Ansible playbook describes SSH, the firewall, swap, Docker, and Nodekeep itself. See which of ten controls have drifted, and apply the playbook when you decide to.

## Try the demo

Demo mode serves synthetic data without sign-in, an agent, or Docker:

```sh
make build-all
./bin/nodekeep-server --demo
```

Open <http://localhost:8080>. The switch in the header changes between the administrator and the member view. The stack Docs has drifted: review and apply it under **Apps**, then look at the run under **Activity**. Under **Security**, add or delete a secret: the demo asks for a simulated passkey step-up first, and forgets the values you enter. **Security** also starts a scan, and **Automation** a backup, a restore test, and host updates. Under **Host**, the log rotation of Docker has drifted from the baseline, until you apply it. All of this is simulated. Nothing on your machine is changed, and restarting the demo resets it.

## Architecture

```mermaid
flowchart LR
    browser["Browser (passkey)"]
    proxy["Reverse proxy (TLS)"]
    ctl["nodekeepctl (break-glass CLI)"]

    subgraph unprivileged["Unprivileged"]
        server["nodekeep-server (non-root, read-only rootfs, no docker.sock)"]
    end

    subgraph privileged["Privileged"]
        agent["nodekeep-agent (systemd service)"]
    end

    subgraph engines["Host engines"]
        docker["Docker"]
        git["Git"]
        openbao["OpenBao"]
        systemd["systemd"]
        trivy["Trivy"]
        restic["restic"]
        ansible["Ansible"]
    end

    browser -->|HTTPS| proxy
    proxy -->|HTTP| server
    server ==>|"Unix socket (ConnectRPC)"| agent
    ctl -->|Unix socket| agent
    agent --> engines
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
│   ├── agent/               RPC service, peer check, policy, audit, Git and Compose, OpenBao, scans, backups, updates, baseline
│   ├── agentclient/         Client for the agent socket
│   ├── gen/                 Go code generated from proto/
│   ├── runs/                Runs, their logs, and their history
│   ├── secrets/             Rules for paths and keys of secrets
│   ├── server/              HTTP API, OIDC, sessions, roles, store, live events
│   └── ...                  Shared helpers
├── web/                     React 19, Vite, and Tailwind CSS interface
├── deploy/                  Installer, Ansible playbook, platform stacks, systemd units, examples
├── docs/architecture/       Overview and decision records
├── docs/guides/             Install, adopt, upgrade, break glass
└── assets/                  Logo files
```

## Roadmap

| Milestone | Scope | Status |
| --- | --- | --- |
| **M0** | Architecture, contracts, CI/CD, workspace scaffold | Done |
| **M1** | OIDC sign-in, roles, launcher, live status, read-only host and container views | Done |
| **M2** | Config as Git: review, apply, drift detection, run history | Done |
| **M3** | Secrets with OpenBao, passkey step-up for sensitive operations | Done |
| **M4** | Security posture, backups, restore tests, updates | Done |
| **M5** | Host baseline with Ansible, platform stacks, installer, upgrade path, 1.0 hardening | Done |

## Local development

You need Go 1.26 or later, Node.js 22.13 or later, pnpm 10, and a C compiler for the race detector. Go downloads the pinned toolchain by itself.

```sh
make verify              # every quality gate: lint, test, build, web
go test -race ./...      # Go tests only
pnpm --dir web install   # once, before starting the web interface
pnpm --dir web dev       # web interface with hot reload
```

`pnpm --dir web dev` forwards API requests to `127.0.0.1:8080`, so start `go run ./cmd/nodekeep-server --demo` next to it.

To try the agent on your own machine, run it in one terminal and query it from another:

```sh
go run ./cmd/nodekeep-agent --socket /tmp/nodekeep-agent.sock

go run ./cmd/nodekeepctl status --socket /tmp/nodekeep-agent.sock
go run ./cmd/nodekeepctl audit --socket /tmp/nodekeep-agent.sock
```

To install Nodekeep on a server, follow the [installation guide](docs/guides/install.md). The [deployment reference](deploy/README.md) describes every setting, and how to install the parts by hand.

## Contributing and security

Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request. Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

[Apache-2.0](LICENSE)
