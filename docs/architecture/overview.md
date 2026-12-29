# Architecture overview

This document describes the architecture of Nodekeep. The [guides](../guides/) tell how to install and operate it.

## Executive summary

Nodekeep is a thin control plane for a single Linux server. Proven tools do the work: Docker runs applications, Git stores configuration, OpenBao stores secrets, restic makes backups, Trivy finds vulnerabilities, Ansible configures the host, and UFW filters its network. Nodekeep adds what they lack together: one interface, one sign-in, one set of permissions, and one history.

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
    registries["Container registries, GitHub"]

    subgraph zone1["Unprivileged zone"]
        server["nodekeep-server (non-root, read-only rootfs, no docker.sock)"]
        sqlite[("SQLite WAL (observed state, history)")]
    end

    subgraph zone2["Privileged zone"]
        agent["nodekeep-agent (systemd service)"]
        repo[("Git repository (desired state)")]
        bao[("OpenBao (secret values)")]
        engines["Docker, systemd, Trivy, restic, Ansible, UFW"]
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
    agent -.->|"optional, no credentials"| registries
```

| Boundary | Protection |
| --- | --- |
| Browser to server | TLS at the reverse proxy, OIDC session in a `__Host-` cookie, role checks on every request, cross-origin checks on writes, step-up before changes to secrets, host updates, applying the host baseline or the firewall, image updates, and upgrades of Nodekeep |
| Server to agent | Unix socket with mode `0660`, allowlist of peer user IDs, typed RPCs with validated input, deny-by-default policy |
| Agent to OpenBao | TLS, loopback, or Unix socket; credentials in a file for root only; a policy for the two paths that Nodekeep manages |
| Agent to engines | Fixed operations with arguments built by the agent; no shell and no pass-through of commands |
| Agent to registries and GitHub | Off unless the agent has network access; HTTPS, no credentials, answers of limited size, read only |

The agent identifies the calling process, not the person behind it. If the server is compromised, the attacker can call every RPC available to the server. The RPC list is therefore kept short, and each addition needs an ADR. Three RPCs change the host: they sync the configuration repository, apply a stack from it, and restart a container. None of them accepts configuration or commands. Two more store and delete secrets, and none returns the value of one. Six start a vulnerability scan, a backup, a restore test, the update of all packages, or a check or run of the host baseline. A scan can be limited to an image, a container, or a stack of the host; the others accept no parameter that selects what happens. Three more change the tag of an image with a commit, apply the firewall that Git describes, and upgrade Nodekeep to a newer release. They accept a tag, a version, and nothing else that selects what happens. The agent writes its own hash-chained audit trail to the systemd journal, which the server cannot alter.

`nodekeepctl` does not depend on the server, the OIDC provider, or the network. It remains available when they fail.

## Single-home data model

| Kind of data | Home | Examples | If it is lost |
| --- | --- | --- | --- |
| Desired state | Git | Application definitions, firewall rules, accepted findings, launcher tiles, role mapping, backup policy | Restore from a Git remote or backup |
| Secret values | OpenBao | Database passwords, API tokens, backup keys | Restore from an OpenBao snapshot |
| Observed state and history | SQLite in WAL mode | Application status, scan results, sessions, run records | Current state is observed again; history is restored from backup |
| Imperative operations | Runs | Apply configuration, back up, scan, update | Start a new run |

Rules that follow from this:

- Git refers to secrets by path and never contains their values. The server never holds them either.
- SQLite never holds configuration. Changes are made with Git. The interface creates one kind of commit: the change of an image tag that an administrator has reviewed. The launcher reads its applications from a file (`--launcher-config`), which can be kept in the same repository.
- Each change to the host is a **run**: an operation with an initiator, an input revision, a log, and a result. The agent performs it, and SQLite records it.
- Drift is the difference between Git and observed state. Nodekeep reports it and does not silently correct it.

## Configuration as Git

The agent works on a local clone of the configuration repository:

```text
nodekeep.yaml                 Optional: layout version, stacks to manage, their scope and role
waivers.yaml                  Optional: findings that the administrators accept
firewall.yaml                 Optional: firewall of the host
stacks/<name>/compose.yaml    One Compose project for each stack
stacks/<name>/secrets.yaml    Optional: secrets that the stack reads from OpenBao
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

A stack has a scope, `platform` or `app`, and a role, such as `ingress` or `dns`. Both come from `nodekeep.yaml`, or from the name of the stack. They decide where the stack reads its secrets, and which container settings its task excuses.

With network access, the agent asks the registries whether an image has a newer tag. An administrator can take one over: the agent changes that tag in the Compose file, commits and pushes the change, and applies the stack. The update is a commit like any other, so Git still describes the host.

## Secrets

Values are in OpenBao, at `secret/platform/<service>/<topic>` and `secret/apps/<app>/<topic>`. Nodekeep shows which secrets exist, the names of their keys, and which stacks mention them. It accepts new values and never displays any.

A stack gets its values through a `secrets.yaml` next to its Compose file, which names variables and paths. When the agent applies the stack, it reads the values and writes them to a file in memory that only root can open, and that the services name in `env_file`. A stack reads only the secrets below its own name. The values do not pass through the server.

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

[ADR 0009](adr/0009-secrets-in-openbao.md) explains the limits of this, and [ADR 0012](adr/0012-rendered-secrets-firewall-and-self-upgrade.md) how values reach containers.

## Security posture, backups, and updates

The agent starts established tools and passes on what they report. Each job is a run, like applying a stack.

| Area | Tool | Shown | Started from Nodekeep |
| --- | --- | --- | --- |
| Vulnerabilities | Trivy | Findings in the images of the containers, and which of them `waivers.yaml` accepts | Scan of everything, or of one image, container, or stack |
| Container settings | None | Nine settings of each container, such as a user other than root and a read-only file system | Nothing |
| Certificate | None | Expiry of a PEM file or the `acme.json` of Traefik | Nothing |
| Backups | restic | Snapshots, last backup, last restore test | Backup, restore test |
| Host updates | apt | Pending packages, required reboot | Update of all packages, after a step-up |

A restore test restores the latest snapshot to a private temporary directory, compares every file with its checksum, and deletes the copies. Nodekeep has no scheduler: timers of the host start recurring jobs, and Nodekeep shows their results. If a tool is missing, its area says so, and the others work.

Installing packages needs far more privileges than everything else, so the systemd unit does not permit it unless a drop-in is installed. [ADR 0010](adr/0010-posture-backups-and-updates.md) explains this and the limits of a restore test.

## Firewall and upgrades of Nodekeep

`firewall.yaml` in the configuration repository describes the firewall of the host. The agent compares it with UFW, shows the difference, and applies it after a step-up. It never removes a rule that permits SSH, never adds one that blocks SSH, and never switches the firewall off. UFW needs the same privileges as installing packages, so this also requires a drop-in without a sandbox, and is off without it.

The agent asks GitHub for the latest release of Nodekeep. An administrator can start the upgrade in the interface, after a step-up. The agent accepts a newer version and nothing else, and starts the upgrade script of the installation in a systemd unit of its own, because the script restarts the agent. [ADR 0012](adr/0012-rendered-secrets-firewall-and-self-upgrade.md) explains the limits of both.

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

`deploy/install.sh` sets up the agent and five Compose stacks: Traefik, CoreDNS, Pocket ID, OpenBao, and the server. Each can be replaced by an existing one. With `--adopt`, the installer leaves all existing containers alone. `deploy/upgrade.sh` verifies a release, copies the database, and returns to the previous version if the new one does not become healthy. It runs in a terminal, or from the interface.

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
| Scans, backups, host setup, firewall | Trivy, restic, Ansible, UFW | Established tools, started only when needed |
| Releases | GoReleaser | `linux/arm64` and `linux/amd64` archives, checksums, SBOMs |

The SQLite driver is a pure Go port, so all programs build with `CGO_ENABLED=0`. The web interface is embedded in `nodekeep-server`. Generated code is committed, so building needs neither `buf` nor network access beyond the Go modules.

## Contracts

- [`api/openapi.yaml`](../../api/openapi.yaml): browser to server
- [`proto/nodekeep/v1/agent.proto`](../../proto/nodekeep/v1/agent.proto): server to agent

Contracts change before, or together with, the code that implements them. Errors in the HTTP API follow RFC 9457.

## Quality gates

Every pull request must pass these gates:

- `gofmt`, `go vet`, race-enabled tests, and a build of all programs
- OpenAPI and Protobuf lint, Protobuf compatibility with `main`, and up-to-date generated code
- Type check, lint, tests, and production build of the web interface
- `bash -n`, ShellCheck, `ansible-lint`, and `docker compose config` for the files in `deploy/`
- `govulncheck`, and no fixable high or critical Trivy findings

The tests also protect the properties that the design depends on:

- Members receive no administration data.
- Drift is detected, and an apply succeeds only if the stack is in sync afterwards.
- Secret values and credentials that Nodekeep handles stay out of its logs and API responses.
- A restore test fails unless the files match their checksums.
- A stack reads no secret of another stack.
- No change of the firewall removes a rule that permits SSH.
- A failed upgrade returns to the previous version.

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
- [0012: Secrets for stacks, firewall, image updates, and upgrades from the interface](adr/0012-rendered-secrets-firewall-and-self-upgrade.md)
