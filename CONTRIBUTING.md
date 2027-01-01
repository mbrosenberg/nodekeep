# Contributing to Nodekeep

Bug reports, ideas, and pull requests are welcome. For a larger change, open an issue first.

## Development

You need Go (the version in [`go.mod`](go.mod)), Node.js 22 or later, and [pnpm](https://pnpm.io). The tests also need [restic](https://restic.net) 0.17 or later and [ansible-core](https://docs.ansible.com/ansible-core/devel/index.html) 2.19 or later. You need neither a server nor Docker:

```bash
make dev
```

This runs the real server and the real agent at <http://127.0.0.1:8080>, with stand-ins for Pocket ID, Docker, and everything else that would change your computer. Click on a name to sign in. A run ends there within a moment. To look at one in progress, `go run ./test/dev -slow 5s` lets each change of a container take five seconds. It needs `make web-build` once before.

| Command | What it does |
| --- | --- |
| `make verify` | Runs all linters and tests that need no other machine. CI runs the same. |
| `make e2e` | Tests the web interface in a browser. Once before: `pnpm --dir web exec playwright install chromium` |
| `make generate` | Generates the code of the contract after a change in `proto/` |
| `make test-templates` | Checks that the images of the known apps exist for arm64 and amd64. Needs the internet. |
| `make test-databases` | Moves data between the real images of PostgreSQL, from 14 and 16 to 18 and 19, also with pgvector and TimescaleDB. Needs Docker and the internet, and downloads about 1 GB. |
| `make test-system` | Installs a release on a new Debian 13 in a container, and signs in with a passkey. Needs Docker and [GoReleaser](https://goreleaser.com). `SYSTEM=vm` uses a virtual machine. CI also does this every night, because a new version of Debian or Docker can break the installation. |

## Add a known app

The software that **Add app → A known app** offers is in [`internal/agent/templates`](internal/agent/templates), one folder for each app. The name of the folder becomes the name of the app.

- `compose.yaml` is the Compose file. The service that answers in the browser has the name of the folder. Each image has a full version, and each container a memory limit of 2 GB at most and `no-new-privileges`. Take away more rights only if the software really works without them.
- Nodekeep makes a random value for each `${NAME}` that ends with `_PASSWORD`, `_SECRET`, `_KEY`, or `_TOKEN`. It fills in `${NODEKEEP_HOST}` with the address, and `${OIDC_ISSUER}`, `${OIDC_CLIENT_ID}`, and `${OIDC_CLIENT_SECRET}` for the single sign-on. Other variables are not possible, because nobody answers for them.
- `app.yaml` says the rest:

| Field | Content |
| --- | --- |
| `title`, `text` | The name of the software, and what it is for in one sentence |
| `port` | Where it answers in its container |
| `everyone` | `true` if it is for everyone with an account, and not only for administrators |
| `callbacks` | Where people come back to after a single sign-on. Without them, Nodekeep asks for the sign-in in front of the app |
| `app_signs_in` | `true` if it has clients that cannot open a page to sign in, such as an app on a phone. Not possible together with `where`: until somebody has set up such an app, everyone who reaches it could |
| `where` | Where to enter the values of the single sign-on, if the Compose file cannot have them |
| `limits` | What does not work, in one sentence. The page shows it before the start |
| `first` | What to do in the app first. The page shows it after the start |
| `postgres` | The highest major version of PostgreSQL that the app supports, such as `18`. Nodekeep offers no newer one |

Only software that stays inside its containers fits: no access to Docker, no network of the node, and no special rights. The images have to exist for arm64 and amd64. `make test` checks the files, and `make test-templates` asks the registries. CI does the latter every night. Start the app once for real before you open a pull request.

When somebody adds the app, Nodekeep takes the newest versions with the same first number. So a template only needs a change when the software gets a new first number.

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
- One action has one name everywhere in the interface. The names are in [`web/src/ui/words.ts`](web/src/ui/words.ts).
- Each list of the web interface is a `Table`. [Lists](docs/architecture.md#lists) says how to add one.
- Tests come with the change. They use `example.dev`, `example.com`, and invented names only.

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org), such as `feat: restart a single container`. The type decides the next version: `fix` raises the patch, `feat` the minor, and `!` the major version. Every push to `main` makes a release, at least a patch, unless the message contains `[skip release]`.
