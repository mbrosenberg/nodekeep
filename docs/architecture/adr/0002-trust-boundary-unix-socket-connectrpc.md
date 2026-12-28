# 0002: Trust boundary over a Unix socket with ConnectRPC

- Status: Accepted
- Milestone: M0 (contract), M1 (implementation)

## Context

A server management interface needs privileged access to the host. Many such tools mount `docker.sock` into a web application, which gives anyone who compromises that application root on the host.

## Decision

- Split the system into `nodekeep-server` (network-facing, unprivileged) and `nodekeep-agent` (privileged, local).
- The server runs as non-root with a read-only root filesystem and no access to `docker.sock`.
- The agent listens only on a Unix socket, `/run/nodekeep/agent.sock` by default, with mode `0660` and a group shared with the server. It also checks the peer's credentials.
- They communicate through ConnectRPC, using the Protobuf contract in `proto/`.
- RPCs describe specific operations, such as "list application statuses". There is no RPC that runs an arbitrary command, reads an arbitrary path, or forwards to an engine's API.
- `nodekeepctl` uses the same socket, so recovery does not depend on the server.

## Consequences

- Compromising the server gives an attacker the published RPCs, not root. This limits damage but does not remove it: the RPC list is the server's privilege, and every addition is a security decision.
- The agent validates all input itself and does not rely on checks made by the server.
- Each new privileged feature needs a contract change, an implementation, and a review.
- Two processes must be installed and upgraded together. Protobuf compatibility rules cover the moment when their versions differ.

## Alternatives considered

- **One privileged process:** simplest, but any web vulnerability becomes root access.
- **`docker.sock` behind a filtering proxy:** still exposes an API that was not designed for partial trust, and covers only Docker.
- **TCP with mutual TLS:** adds certificate management and a network listener without benefit on one host.
- **gRPC:** a comparable contract with a larger dependency. ConnectRPC works with `net/http` and can be called with ordinary HTTP tools.
