# 0006: Read-only agent RPCs, peer check, and audit trail

- Status: Proposed
- Milestone: M1

## Context

[ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md) makes the RPC list the real privilege of the server and requires a decision for each addition. M1 needs the first RPCs that return information about the host.

## Decision

- Add `GetHostStatus`, `ListContainers`, `StreamContainerLogs`, and `ListAuditEvents`. All of them only read. The agent talks to the Docker Engine with fixed `GET` requests and never forwards a path or query from the caller.
- Return selected container fields. Environment variables, mounts, and labels other than the Compose project and service are left out, because they often contain secrets.
- Return logs only for a hexadecimal container ID, and limit the number and length of lines.
- Identify each caller through `SO_PEERCRED`. Only listed user IDs and primary group IDs, and the agent's own user, may call it. Connections from others fail even if the file mode of the socket would admit them.
- Give every RPC an action name and a class: `read`, `mutate`, or `destructive`. An RPC without an entry is denied, and M1 denies every class except `read`.
- Record every decision, including denials, in a trail whose entries are linked by SHA-256 hashes. The agent writes it to the systemd journal and keeps the latest 1,024 entries in memory for `ListAuditEvents`.

## Consequences

- A compromised server can read host status, the container list, and **the logs of every container**. Logs may contain secrets that applications print. This is the most sensitive part of the decision.
- The chain reveals changed, removed, or reordered entries. It does not reveal entries cut off at the end, and root can recompute all of it. Detecting that needs a copy outside the host.
- A chain starts again when the agent restarts. Earlier entries remain in the journal.
- The agent sees the process, not the user. The server's own trail records sign-ins, sign-outs, and denied requests by user, but not which administrator read which logs. Operations that change the host need such a record before M2.
- While someone uses the interface, periodic refreshes fill the trail with reads. In-memory entries may then cover only a short time; the journal keeps the rest.
- A containerized server is identified by its user ID on the host. User namespace remapping changes that ID, and the allowlist must match.

## Alternatives considered

- **Socket permissions only:** simple, but a wrong mode or group membership would silently admit another process.
- **A shared token:** has to be stored and rotated, and the kernel already identifies the caller reliably.
- **Leaving out logs:** a smaller privilege, but administrators would need shell access for the most common diagnosis.
- **A read-only Docker proxy:** exposes the complete `inspect` output, including environment variables.
