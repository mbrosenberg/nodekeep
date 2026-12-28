# 0001: Go and React stack

- Status: Accepted
- Milestone: M0

## Context

Nodekeep runs next to the applications it manages, often on an ARM64 board with 2 GB of RAM. Its two long-running processes together may use about 75 MB. The agent is privileged, so its dependencies need to be few and easy to audit. The interface needs live status, forms, and diffs.

## Decision

- Write the server, agent, and CLI in Go, in one module. Build them with `CGO_ENABLED=0` as static binaries for `linux/arm64` and `linux/amd64`.
- Prefer the standard library. A dependency needs a reason in the pull request that adds it.
- Write the interface in TypeScript with React 19, Vite 6, and Tailwind CSS 4. Build it to static files; Node.js is a development tool only.
- Set the `go` directive to the oldest supported language version, and pin a patched compiler with the `toolchain` directive.

## Consequences

- Installing means copying binaries, with no runtime on the host.
- The SQLite driver must work without cgo.
- Security fixes in the Go standard library require raising the `toolchain` line and making a release. `govulncheck` in CI signals when.
- Contributors need two toolchains.

## Alternatives considered

- **Rust:** lower memory use still, but slower iteration and fewer ready-made libraries for the engines we integrate.
- **Node.js or Python on the host:** the runtime alone would use much of the memory budget.
- **Server-rendered HTML:** a smaller front end, but live status and diff review would need substantial custom scripting.
