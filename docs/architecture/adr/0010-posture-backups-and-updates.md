# 0010: Scans, backups, restore tests, and updates

- Status: Proposed
- Milestone: M4

## Context

Administrators want to see in one place whether images have known vulnerabilities, whether the certificate is about to expire, whether a backup can be restored, and which updates are pending. Trivy, restic, and apt do this work already. [ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md) requires a decision for the new RPCs, because each is a privilege of the server.

## Decision

### RPCs

- Three RPCs read: `GetSecurityPosture`, `GetBackupStatus`, and `GetUpdatesStatus`. Four start a run: `RunSecurityScan`, `RunBackup`, `RunRestoreTest`, and `ApplyHostUpdates`.
- **None of them accepts a parameter that selects what happens.** Images come from the containers on the host. Repository, password file, and paths come from the configuration of the agent. A restore test takes the latest snapshot of this host. Updates include every package that `apt-get upgrade` would change.
- `ApplyHostUpdates` belongs to the class `destructive`, because a package cannot be downgraded reliably. It joins `DeleteSecret` on the list of permitted exceptions. The server requires a step-up for it. The others change nothing that is in use, so they do not.

### Running the tools

- The agent starts `trivy`, `restic`, and `apt-get` with fixed arguments, without a shell, with a time limit, and with an environment of selected variables. If a program is missing, the area is reported as unavailable, and the rest of the agent works.
- One heavy job runs at a time. The others wait for their turn.
- Reading the state of a repository or of apt can take long, so the agent keeps the answer for a few minutes and refreshes it after a run.

### Backups

- restic reads the password from the file in `RESTIC_PASSWORD_FILE`. The agent checks that the file belongs to root and is closed to everyone else, but never reads it.
- The address of the repository is in the environment of restic, not in its arguments, which every user can see. The agent removes credentials from the address, and their values from every line of output, before anything reaches a log, an error, or an answer.
- The agent can do that only where it recognizes the credentials: a user name and a password in a URL, percent-encoded, or the environment variables of restic. It does not start with an address that has a `?` or `#`, settings of an rclone connection, an `@` outside the user part (write `%40`), an unknown or upper-case kind of repository, or a password of fewer than four bytes. Shorter values of environment variables are not removed from output.
- A restore test takes the latest snapshot that names this host and exactly the configured paths. The identifier of a snapshot must be 64 hexadecimal digits.
- A restore test writes to a new directory with mode `0700`, compares every file with the checksums in the repository (`restic restore --verify`), counts the results, and deletes the directory. It starts only if there is enough free space. It never touches the original files. If the copies cannot be deleted, the test fails. What remains of a test because the agent was killed is deleted when the agent starts.

### Updates

- `apt-get -s upgrade` lists the updates from the package lists that the host has downloaded last. Nodekeep does not download them just to show the state.
- Applying updates runs `apt-get update` and `apt-get upgrade`, which neither removes packages nor installs additional ones. Packages held back for that reason are counted and shown. Configuration files that were changed on the host are kept.
- `apt-get update` succeeds even if it cannot download anything. Nodekeep installs the updates that are known then, but reports the run as failed, because others may be missing.
- `needrestart` runs in list mode, because it could otherwise restart the agent, and end the update.
- Nodekeep shows that a reboot is required, and does not reboot.

### Schedules

- Nodekeep starts nothing by itself. The schedules in the interface are descriptions from the configuration of the agent. Timers of systemd or `unattended-upgrades` do the work, and keep doing it if Nodekeep is stopped.

### Stored state

- The server stores the results of scans, backups, restore tests, and checks for updates in SQLite, because the agent forgets them when it restarts. The state of the repository, the certificate, and pending updates always come from the agent.

## Consequences

- **A compromised server can start each of these jobs without a step-up, including updates**, as the agent cannot check one. It can cause load and restart services at a bad time, but cannot choose packages, archives, paths, or images. It also learns which vulnerabilities and pending updates the host has.
- The systemd sandbox of the agent has to be opened for some of this. Backups need capabilities to read all files. **Installing packages is incompatible with a sandbox**, so the drop-in for updates removes it. Both are optional; Nodekeep shows pending updates without either.
- **A repository that several hosts share is shared trust.** Every host that can write to it can add a snapshot with the name and the paths of another. The restore test tells snapshots apart by both, which does not prove where one comes from. It compares the size that a snapshot reports with the free space, without relying on it otherwise.
- A restore test proves that the repository is readable, the password is correct, and the files are complete. It does not prove that an application starts from them, or that a database was copied in a consistent state. It runs on the same host, so it does not replace a rehearsal on another one.
- Trivy compares versions with a database that it downloads. A scan needs network access at least once, and finds only what is known.
- Updates of Docker restart its containers, including the one of the server. The run continues in the agent, and the server picks it up again.

## Alternatives considered

- **Starting jobs through `systemd-run`:** keeps the agent in its sandbox while packages are installed. But whoever may start any unit is root, so the sandbox would only look intact.
- **A scheduler in Nodekeep:** convenient, but backups would stop when Nodekeep does.
- **`apt-get dist-upgrade`:** installs updates that need other packages removed. That deserves a person at a terminal.
- **`restic check --read-data`:** verifies the repository, but not that files can be written back.
- **A server for Trivy or the restic library:** faster, but another process or many dependencies with root privileges.
