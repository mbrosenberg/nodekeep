# Contributing to Nodekeep

Thank you for helping. This project follows a [Code of Conduct](CODE_OF_CONDUCT.md). Report vulnerabilities as described in [SECURITY.md](SECURITY.md), not in an issue.

## Development setup

You need:

- Go 1.26 or later (Go downloads the toolchain pinned in `go.mod`)
- Node.js 22.13 or later, and pnpm 10
- GNU Make, and a C compiler for the race detector

```sh
git clone https://github.com/mbrosenberg/nodekeep.git
cd nodekeep
make verify
```

| Command | Purpose |
| --- | --- |
| `make verify` | Everything below; run it before you push |
| `make lint` | Go formatting and vet, OpenAPI and Protobuf lint, Protobuf compatibility with `main`, deployment scripts |
| `make test` | Go tests with the race detector |
| `make test-deploy` | Tests of the deployment scripts, with fake programs |
| `make web-verify` | Web install, API type check, type check, lint, tests, and build |
| `make build` | Static binaries in `bin/`, with the web interface if it was built |

After changing a contract, run `make generate` and commit the result. CI fails if the generated code is out of date, and also runs `govulncheck` and Trivy.

`deploy/install.sh` and `deploy/upgrade.sh` share a block of functions. Change it in both, because `make lint-deploy` compares them. That target uses [ShellCheck](https://www.shellcheck.net/) if it is installed. After changing the playbook in `deploy/ansible`, run `make lint-ansible` and `make test-ansible`, which need `ansible-lint`. If you add a control, add it to `controls.yml` and to the demo; a test compares them.

### Run it locally

Demo mode serves synthetic data without sign-in, an agent, or Docker. To work on the web interface with hot reload, start the server in one terminal and Vite in another:

```sh
go run ./cmd/nodekeep-server --demo

pnpm --dir web install   # once
pnpm --dir web dev
```

Vite forwards API requests to `127.0.0.1:8080`. To serve the built interface from the binary instead, run `make build-all` and `./bin/nodekeep-server --demo`.

To try the agent on your own machine, run it in one terminal and query it from another:

```sh
go run ./cmd/nodekeep-agent --socket /tmp/nodekeep-agent.sock

go run ./cmd/nodekeepctl status --socket /tmp/nodekeep-agent.sock
go run ./cmd/nodekeepctl audit --socket /tmp/nodekeep-agent.sock
```

The [deployment reference](deploy/README.md) describes every setting, and how to install the parts by hand.

To test the installer and the whole platform, run `make test-system`. It installs Nodekeep on a new Debian 13 with 2 GB of RAM, restarts it, and checks it again. It builds a release archive first, so it needs [GoReleaser](https://goreleaser.com/), Docker, and about 5 GB of disk space. With QEMU, KVM, and `cloud-localds`, `make test-system SYSTEM=vm` does the same in a virtual machine with its own kernel.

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
├── test/deploy/             Tests of the deployment scripts and the playbook
├── test/system/             Installs Nodekeep on a new Debian 13 and tests it there
├── docs/architecture/       Overview
├── docs/guides/             Install, adopt, upgrade, break glass
└── assets/                  Logo, diagrams, and screenshot
```

## Pull requests

1. For anything larger than a small fix, open an issue first so we can agree on the approach.
2. Branch from `main`. Keep one topic per pull request.
3. Add tests for new behavior, and update the documentation it affects.
4. Run `make verify`. For changes to the installer, the units, or the platform stacks, also run `make test-system`.
5. Open the pull request and fill in the template.

Change a contract in `api/` or `proto/` before, or together with, the code that implements it. Contributions are licensed under [Apache-2.0](LICENSE).

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org/):

```text
feat(server): stream app status events
fix(agent): refuse to replace a live socket
docs(architecture): describe where sessions are stored
```

Common types are `feat`, `fix`, `docs`, `refactor`, `test`, `ci`, and `chore`. Mark breaking changes with `!`, as in `feat(api)!: rename launcher groups`.

## Releases

Every merge to `main` publishes a release. The version follows the commit messages since the last release: `feat` raises the minor version, any other type raises the patch version, and a breaking change raises the major version. To merge without a release, put `[skip release]` in the commit message.

## Architectural changes

Update the [architecture overview](docs/architecture/overview.md) in the same pull request when a change:

- adds or widens a privileged operation in `nodekeep-agent`
- changes the trust boundary, authentication, or where data is stored
- adds a long-running process, a host engine, or a major dependency

## Public repository hygiene

Everything here is public and in English. Never commit secrets, personal data, or details of a real installation. Use reserved placeholders:

| Kind | Examples |
| --- | --- |
| Host names | `node.example.net`, `home.example.dev`, `example.home.arpa` |
| IP addresses | `192.0.2.10`, `203.0.113.10` |
| Email addresses | `alex@example.com`, `sam@example.com` |
| Applications | `Photos`, `Budget`, `Recipes` |
