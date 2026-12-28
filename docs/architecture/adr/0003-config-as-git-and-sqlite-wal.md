# 0003: Configuration as Git, observed state in SQLite

- Status: Accepted
- Milestone: M0 (decision), M2 (implementation)

## Context

Tools that keep configuration in their own database are hard to review, move, and restore. When the same setting also exists in a file, the two copies diverge. Status and history, in contrast, change often and do not belong in version control.

## Decision

Each kind of data has exactly one home:

- **Desired state is in Git.** Changes made in the interface become commits. Changes pushed from elsewhere are equally valid.
- **Secret values are in OpenBao.** Git contains only references to them.
- **Observed state and history are in SQLite**, in WAL mode, owned by `nodekeep-server`.
- **Imperative operations are runs.** A run records its initiator, input revision, log, and result.

Nodekeep compares desired and observed state, and reports drift. Correcting drift is an explicit run.

## Consequences

- Review, history, and rollback of configuration come from Git.
- The configuration stays usable without Nodekeep.
- The interface must handle concurrent commits and conflicts, and must never overwrite a change it has not seen.
- SQLite allows one writer at a time, which is enough for one host. Database backups must use SQLite's backup mechanism rather than copying the file.
- Logs must be checked for secret values before they are stored.

## Alternatives considered

- **All data in a database, with export to Git:** creates two copies of the configuration, and it becomes unclear which is right.
- **PostgreSQL:** another process to run, update, and back up, with no advantage at this scale.
- **Automatic drift correction:** could undo an emergency fix made by hand.
- **Encrypted secrets in Git:** keeps old secrets in history permanently and makes rotation harder.
