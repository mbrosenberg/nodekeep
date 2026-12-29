# Architecture overview

This document describes the architecture of Nodekeep. The [guides](../guides/) tell how to install and operate it.

## Executive summary

Nodekeep is a thin control plane for a single Linux server. Proven tools do the work: Docker runs applications, Git stores configuration, OpenBao stores secrets, restic makes backups, Trivy finds vulnerabilities, and Ansible configures the host. Nodekeep adds what they lack together: one interface, one sign-in, one set of permissions, and one history.

Four principles guide the design:

1. **Separate exposure from privilege.** The process that faces the network has no host privileges, and the process with privileges does not face the network.
2. **Give each kind of data one home.** No value is authoritative in two places.
3. **Stay replaceable.** Applications keep running if Nodekeep stops, and the configuration remains usable without it.
4. **Fit on a small board.** A host with 2 GB of RAM must have room left for applications.

Managing several hosts, scheduling across machines, and replacing an identity provider are not goals.

## Trust boundary

```mermaid
flowchart TB
    browser["Browser with passkey"]
    idp["OIDC provider"]
    proxy["Reverse proxy, TLS"]
    ctl["nodekeepctl (local administrator)"]

    subgraph zone1["Unprivileged zone"]
        server["nodekeep-server (non-root, read-only rootfs, no docker.sock)"]
        sqlite[("SQLite WAL (observed state, history)")]
    end

    subgraph zone2["Privileged zone"]
        agent["nodekeep-agent (systemd service)"]
        repo[("Git repository (desired state)")]
        bao[("OpenBao (secret values)")]
        engines["Docker, systemd, Trivy, restic, Ansible"]
    end

    browser -->|HTTPS| proxy
    proxy --> server
    browser -.->|sign-in| idp
    server -.->|code exchange| idp
    server --> sqlite
    server ==>|"Unix socket, ConnectRPC"| agent
    ctl -->|Unix socket| agent
    agent --> repo
    agent --> bao
    agent --> engines
```

| Boundary | Protection |
| --- | --- |
| Browser to server | TLS at the reverse proxy, OIDC session in a `__Host-` cookie, role checks on every request, cross-origin checks on writes, step-up before changes to secrets, host updates, and applying the host baseline |
| Server to agent | Unix socket with mode `0660`, allowlist of peer user IDs, typed RPCs with validated input, deny-by-default policy |
| Agent to OpenBao | TLS, loopback, or Unix socket; credentials in a file for root only; a policy without permission to read values |
| Agent to engines | Fixed operations with arguments built by the agent; no shell and no pass-through of commands |

The agent identifies the calling process, not the person behind it. If the server is compromised, the attacker can call every RPC available to the server. The RPC list is therefore kept short, and each addition needs an ADR. Three RPCs change the host: they sync the configuration repository, apply a stack from it, and restart a container. None of them accepts configuration or commands. Two more store and delete secrets, and none returns the value of one. Six start a vulnerability scan, a backup, a restore test, the update of all packages, or a check or run of the host baseline, and accept no parameter that selects what happens. The agent writes its own hash-chained audit trail to the systemd journal, which the server cannot alter.

`nodekeepctl` does not depend on the server, the OIDC provider, or the network. It remains available when they fail.

## Single-home data model

| Kind of data | Home | Examples | If it is lost |
| --- | --- | --- | --- |
| Desired state | Git | Application definitions, launcher tiles, role mapping, backup policy | Restore from a Git remote or backup |
| Secret values | OpenBao | Database passwords, API tokens, backup keys | Restore from an OpenBao snapshot |
| Observed state and history | SQLite in WAL mode | Application status, scan results, sessions, run records | Current state is observed again; history is restored from backup |
| Imperative operations | Runs | Apply configuration, back up, scan, update | Start a new run |

Rules that follow from this:

- Git refers to secrets by path and never contains their values.
- SQLite never holds configuration. Changes are made with Git; the interface does not create commits yet. The launcher reads its applications from a file (`--launcher-config`), which can be kept in the same repository.
- Each change to the host is a **run**: an operation with an initiator, an input revision, a log, and a result. The agent performs it, and SQLite records it.
- Drift is the difference between Git and observed state. Nodekeep reports it and does not silently correct it.

## Configuration as Git

The agent works on a local clone of the configuration repository:

```text
nodekeep.yaml                 Optional: layout version, stacks to manage
stacks/<name>/compose.yaml    One Compose project for each stack
```

```mermaid
sequenceDiagram
    actor admin as Administrator
    participant server as nodekeep-server
    participant agent as nodekeep-agent
    participant docker as Docker

    admin->>server: Review a stack
    server->>agent: DiffStack
    agent->>docker: Inspect containers
    agent-->>admin: Desired and live values, commit
    admin->>server: Apply this commit
    server->>server: Store run and audit event
    server->>agent: ApplyStack (stack, commit)
    agent->>docker: docker compose up
    server->>agent: GetRun, GetRunLogs
    server-->>admin: Progress (SSE)
    agent->>docker: Compare again
    server->>server: Store result and audit event
```

A stack is **in sync**, **drifted** (a compared setting differs), **missing** (it has no containers), or **failed** (its definition is invalid, or a container does not run properly). [ADR 0008](adr/0008-config-as-git-operations.md) lists what is compared and what is not.

## Secrets

Values are in OpenBao, at `secret/platform/<service>/<topic>` and `secret/apps/<app>/<topic>`. Nodekeep shows which secrets exist, the names of their keys, and which stacks mention them. It accepts new values and never displays any.

```mermaid
sequenceDiagram
    actor admin as Administrator
    participant server as nodekeep-server
    participant idp as OIDC provider
    participant agent as nodekeep-agent
    participant bao as OpenBao

    admin->>server: Store a secret
    server-->>admin: 403 step_up_required
    admin->>idp: Sign in again (prompt=login, max_age=0)
    idp-->>server: ID token through /auth/callback
    server->>server: Check user and auth_time, store audit event
    admin->>server: Store a secret (repeated by the interface)
    server->>agent: PutSecret
    agent->>bao: Write a new version
    server->>server: Store audit event without values
```

[ADR 0009](adr/0009-secrets-in-openbao.md) explains the limits of this.

## Security posture, backups, and updates

The agent starts established tools and passes on what they report. Each job is a run, like applying a stack.

| Area | Tool | Shown | Started from Nodekeep |
| --- | --- | --- | --- |
| Vulnerabilities | Trivy | Findings in the images of all containers | Scan |
| Certificate | None | Expiry of a PEM file or the `acme.json` of Traefik | Nothing |
| Backups | restic | Snapshots, last backup, last restore test | Backup, restore test |
| Host updates | apt | Pending packages, required reboot | Update of all packages, after a step-up |

A restore test restores the latest snapshot to a private temporary directory, compares every file with its checksum, and deletes the copies. Nodekeep has no scheduler: timers of the host start recurring jobs, and Nodekeep shows their results. If a tool is missing, its area says so, and the others work.

Installing packages needs far more privileges than everything else, so the systemd unit does not permit it unless a drop-in is installed. [ADR 0010](adr/0010-posture-backups-and-updates.md) explains this and the limits of a restore test.

## Host baseline

An Ansible playbook describes the host: SSH, the service user, the firewall, compressed swap, Docker, and Nodekeep itself. It works without Nodekeep. Nodekeep runs it on its own host and shows the state of ten controls.

```mermaid
sequenceDiagram
    actor admin as Administrator
    participant server as nodekeep-server
    participant agent as nodekeep-agent
    participant ansible as ansible-playbook

    admin->>server: Check baseline
    server->>agent: RunBaselineCheck
    agent->>ansible: --check --diff site.yml
    ansible-->>agent: Result of each task
    agent-->>server: State of each control
    admin->>server: Apply baseline (after a step-up)
    server->>agent: ApplyBaseline
    agent->>ansible: site.yml
    server->>server: Store run, controls, and audit event
```

A control **passes**, has **drifted** (the playbook would change something), has **failed** (an expectation is not met), or is **unknown**. The name of each task begins with the ID of its control, and `controls.yml` lists the controls. As with updates, the agent needs a drop-in without a sandbox. [ADR 0011](adr/0011-host-baseline-and-installer.md) explains why.

## Platform and installation

`deploy/install.sh` sets up the agent and five Compose stacks: Traefik, CoreDNS, Pocket ID, OpenBao, and the server. Each can be replaced by an existing one. With `--adopt`, the installer leaves all existing containers alone. `deploy/upgrade.sh` verifies a release, copies the database, and returns to the previous version if the new one does not become healthy.

No container sees `docker.sock`. OpenBao has no network at all; the agent reaches it through a Unix socket.

## Memory budget

The reference host is a single-board computer with 2 GB of RAM, of which about 1,900 MiB is usable after firmware and kernel reservations.

| Consumer | Budget (MiB) |
| --- | ---: |
| Kernel, systemd, and base services | 260 |
| Docker Engine and containerd | 170 |
| OpenBao | 150 |
| OIDC provider | 150 |
| Reverse proxy | 45 |
| `nodekeep-server` | 35 |
| `nodekeep-agent` | 40 |
| Headroom for one job at a time (Trivy, restic, or Ansible) | 300 |
| Safety margin | 130 |
| **Left for managed applications** | **620** |
| **Total** | **1,900** |

These are planning limits, not measurements. The two Nodekeep processes together must stay at about 75 MB. The agent runs heavy jobs one at a time and shares a systemd memory limit of 512 MiB with them, so that a scan cannot push applications out of memory. Hosting the OIDC provider elsewhere frees its share.

## Technology stack

| Area | Choice | Reason |
| --- | --- | --- |
| Server, agent, CLI | Go | Static binaries, low memory use, simple cross-compilation |
| Web interface | React 19, TypeScript, Vite 6, Tailwind CSS 4 | Static build output; no Node.js on the host |
| Browser API | HTTP and JSON, OpenAPI 3.1 | Contract that can be linted and used to generate clients |
| Live updates | Server-Sent Events | One-way updates over plain HTTP, with automatic reconnect |
| Server-to-agent API | ConnectRPC and Protobuf over a Unix socket | Typed contract with compatibility checks |
| Observed state | SQLite in WAL mode | No separate database process |
| Desired state | Git | History, review, and portability |
| Secrets | OpenBao | Audited access, open-source license |
| Authentication | OIDC with passkeys | Phishing-resistant, no password storage in Nodekeep |
| Applications | Docker Compose | Common format that works without Nodekeep |
| Scans, backups, host setup | Trivy, restic, Ansible | Established tools, started only when needed |
| Releases | GoReleaser | `linux/arm64` and `linux/amd64` archives, checksums, SBOMs |

The SQLite driver is a pure Go port, so all programs build with `CGO_ENABLED=0`. The web interface is embedded in `nodekeep-server`. Generated code is committed, so building needs neither `buf` nor network access beyond the Go modules.

## Contracts

- [`api/openapi.yaml`](../../api/openapi.yaml): browser to server
- [`proto/nodekeep/v1/agent.proto`](../../proto/nodekeep/v1/agent.proto): server to agent

Contracts change before, or together with, the code that implements them. Errors in the HTTP API follow RFC 9457.

## Roadmap and quality gates

| Milestone | Scope | Exit criteria |
| --- | --- | --- |
| **M0** | Architecture, contracts, CI/CD, scaffold | CI passes; contracts lint without warnings |
| **M1** | OIDC sign-in, roles, launcher, live status, read-only agent RPCs | Tests cover role filtering; both processes fit the memory budget on a 2 GB ARM64 host |
| **M2** | Config as Git: review, apply, drift detection, runs | An interrupted apply can be repeated safely; drift is reported in tests |
| **M3** | OpenBao integration, step-up for sensitive operations | Tests show that no secret value reaches Git, SQLite, or logs |
| **M4** | Security posture, backups, restore tests, updates | A restore test restores the latest backup and verifies every file; no credential reaches logs or the API in tests |
| **M5** | Ansible host baseline, installer, upgrades, 1.0 hardening | Upgrade from the previous release is tested; external review of the trust boundary |

Every pull request must pass these gates:

- `gofmt`, `go vet`, race-enabled tests, and a build of all programs
- OpenAPI and Protobuf lint, Protobuf compatibility with `main`, and up-to-date generated code
- Type check, lint, tests, and production build of the web interface
- `bash -n`, ShellCheck, `ansible-lint`, and `docker compose config` for the files in `deploy/`
- `govulncheck`, and no fixable high or critical Trivy findings

## Decision records

- [0001: Go and React stack](adr/0001-go-and-react-stack.md)
- [0002: Trust boundary over a Unix socket with ConnectRPC](adr/0002-trust-boundary-unix-socket-connectrpc.md)
- [0003: Configuration as Git, observed state in SQLite](adr/0003-config-as-git-and-sqlite-wal.md)
- [0004: OIDC sign-in with passkey step-up](adr/0004-oidc-and-passkey-step-up.md)
- [0005: Public code, private configuration](adr/0005-public-oss-and-private-config-separation.md)
- [0006: Read-only agent RPCs, peer check, and audit trail](adr/0006-read-only-agent-rpcs.md)
- [0007: Member and admin roles](adr/0007-member-and-admin-roles.md)
- [0008: Operations that change the host](adr/0008-config-as-git-operations.md)
- [0009: Secrets in OpenBao and step-up](adr/0009-secrets-in-openbao.md)
- [0010: Scans, backups, restore tests, and updates](adr/0010-posture-backups-and-updates.md)
- [0011: Host baseline, installer, and upgrades](adr/0011-host-baseline-and-installer.md)
