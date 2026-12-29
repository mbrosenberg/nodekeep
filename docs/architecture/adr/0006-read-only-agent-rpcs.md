# 0006: Read-only agent RPCs, peer check, and audit trail

- Status: Accepted

## Context

[ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md) makes the RPC list the real privilege of the server and requires a decision for each addition. The interface needs RPCs that return information about the host.

## Decision

- Add `GetHostStatus`, `ListContainers`, `StreamContainerLogs`, and `ListAuditEvents`. All of them only read. The agent talks to the Docker Engine with fixed `GET` requests and never forwards a path or query from the caller.
- Return selected container fields. Environment variables, mounts, and labels other than the Compose project and service are left out, because they often contain secrets.
- Return logs only for a hexadecimal container ID, and limit the number and length of lines.
- Identify each caller through `SO_PEERCRED`, which reports the effective user and the effective group of the process when it connected. Only listed user IDs, listed group IDs, listed pairs of both, and the agent's own user may call it. Requests from others fail even if the file mode of the socket would admit them, and before the agent reads their body.
- Serve `GET /healthz` to every process that can open the socket, without a record. Callers that are not listed learn only whether the agent is serving, not its version or start time.
- Accept at most 256 connections at a time from a listed user, and 8 from any other. A connection beyond that is closed when it is accepted.
- Give every RPC an action name and a class: `read`, `mutate`, or `destructive`. An RPC without an entry is denied, and so is every class except `read`. [ADR 0008](0008-config-as-git-operations.md) and [ADR 0009](0009-secrets-in-openbao.md) extend this.
- Record every decision, including denials, in a trail whose entries are linked by SHA-256 hashes. The agent writes it to the systemd journal and keeps the latest 1,024 entries in memory for `ListAuditEvents`, and the latest 1,024 changes and denials apart from them.
- Bound what a caller can add to the trail. Each change is recorded by itself, and a user gets 120 of them at once and two more each second; further ones are denied. Of the reads and denials of one user, one action, and one outcome, the first twelve in a minute are recorded one by one, and the others as a single entry with their number.

## Consequences

- A compromised server can read host status, the container list, and **the logs of every container**. Logs may contain secrets that applications print. This is the most sensitive part of the decision.
- The chain reveals changed, removed, or reordered entries. It does not reveal entries cut off at the end, and root can recompute all of it. Detecting that needs a copy outside the host.
- A chain starts again when the agent restarts. Earlier entries remain in the journal.
- The agent sees the process, not the user. The server's own trail records sign-ins, sign-outs, and denied requests by user, but not which administrator read which logs. Operations that change the host need such a record; [ADR 0008](0008-config-as-git-operations.md) defines it.
- While someone uses the interface, periodic refreshes fill the trail with reads. In-memory entries may then cover only a short time; the journal keeps the rest. Changes and denials are kept apart, so reads do not displace them, and `nodekeepctl audit --notable` shows them.
- A single read is no longer certain to have an entry of its own, only to be counted in one. A pending count is lost if the agent is killed within that minute.
- The journal deletes its oldest entries when it is full, those of all services alike. The limits make that take weeks instead of minutes for a caller that tries. A journal namespace for the agent, and forwarding the journal to another host, are left to the operator.
- A containerized server is identified by its user ID on the host. User namespace remapping changes that ID, and the allowlist must match. Every container that runs as that user and mounts the directory of the socket is the server as far as the agent can tell.
- A listed group admits every member, also those who have it as a supplementary group, because each of them can make it their effective group. A pair of user and group is the strictest entry.

## Alternatives considered

- **Socket permissions only:** simple, but a wrong mode or group membership would silently admit another process.
- **A shared token:** has to be stored and rotated, and the kernel already identifies the caller reliably.
- **Leaving out logs:** a smaller privilege, but administrators would need shell access for the most common diagnosis.
- **A read-only Docker proxy:** exposes the complete `inspect` output, including environment variables.
