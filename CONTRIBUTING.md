# Contributing to Nodekeep

Bug reports, ideas, and pull requests are welcome. For a larger change, open an issue first.

## Development

You need Go (the version in [`go.mod`](go.mod)), Node.js 22 or later, and [pnpm](https://pnpm.io). The tests also need [restic](https://restic.net) 0.17 or later and [ansible-core](https://docs.ansible.com/ansible-core/devel/index.html) 2.19 or later. You need neither a server nor Docker:

```bash
make dev
```

This runs the real server and the real agent at <http://127.0.0.1:8080>, with stand-ins for Pocket ID, Docker, and everything else that would change your computer. Click on a name to sign in.

| Command | What it does |
| --- | --- |
| `make verify` | Runs all linters and tests that need no other machine. CI runs the same. |
| `make e2e` | Tests the web interface in a browser. Once before: `pnpm --dir web exec playwright install chromium` |
| `make generate` | Generates the code of the contract after a change in `proto/` |
| `make test-system` | Installs a release on a new Debian 13 in a container, and signs in with a passkey. Needs Docker and [GoReleaser](https://goreleaser.com). `SYSTEM=vm` uses a virtual machine. CI also does this every night, because a new version of Debian or Docker can break the installation. |

## Where things are

| Path | Content |
| --- | --- |
| `proto/` | The contract between browser, server, and agent |
| `cmd/` | The three programs |
| `internal/agent/` | The agent. `change` makes plans and runs, `platform` runs the services, and `store` keeps the data |
| `internal/server/` | The gateway with the sign-in |
| `web/` | The web interface |
| `test/` | Stand-ins, tests across the programs, and the test on a new Debian |

[docs/architecture.md](docs/architecture.md) explains how the parts fit together.

## Rules

- A change of the node goes through `PlanChange` and `ApplyPlan`. A step that can fail after it has changed something needs an undo.
- Neither the database nor a log nor an error contains a secret. A field with a secret in the contract has `debug_redact`.
- One action has one name everywhere in the interface. The names are in [`web/src/ui/action.tsx`](web/src/ui/action.tsx).
- Tests come with the change. They use `example.dev`, `example.com`, and invented names only.

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org), such as `feat: restart a single container`. The type decides the next version: `fix` raises the patch, `feat` the minor, and `!` the major version. Every push to `main` makes a release, at least a patch, unless the message contains `[skip release]`.
