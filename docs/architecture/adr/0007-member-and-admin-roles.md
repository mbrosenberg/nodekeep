# 0007: Member and admin roles

- Status: Accepted
- Supersedes: the role mapping in [ADR 0004](0004-oidc-and-passkey-step-up.md); the rest of that record still applies

## Context

ADR 0004 maps provider groups to `viewer`, `operator`, and `admin`, and gives users without a mapped group no access. The launcher changes this: it is meant for everyone who uses the applications on the server, and most of these people never administer anything. `viewer` and `operator` differ only in what they may do to the host, and the RPCs of [ADR 0006](0006-read-only-agent-rpcs.md) only read.

## Decision

- Use two roles. Members of one configurable provider group, `nodekeep-admins` by default, are `admin`. Everyone else who signs in is `member`.
- A member sees the launcher with its applications and their status. All host data, containers, logs, and audit events require `admin`.
- The server enforces this on every request. The interface also leaves out administration links and does not download their code for members.
- Read the groups from the ID token, or from the user info endpoint if they are missing there, at sign-in and keep them with the session. The role is derived from them on each request.
- Keep `viewer` and `operator` reserved in the API contract until an operation needs them.

## Consequences

- Who may sign in is decided at the OIDC provider. If the provider lets anyone register, anyone can see the launcher.
- Removing a user from the group takes effect at the next sign-in, at the latest when the session expires (12 hours by default).
- If the groups claim is missing or has another name, administrators become members. The error is on the safe side, but `--oidc-groups-claim` must match the provider.

## Alternatives considered

- **The three roles of ADR 0004:** two of them would be identical as long as no operation tells them apart.
- **No access without a mapped group:** requires a second group for household or team members who only open applications.
