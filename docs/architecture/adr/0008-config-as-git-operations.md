# 0008: Operations that change the host

- Status: Accepted

## Context

[ADR 0003](0003-config-as-git-and-sqlite-wal.md) puts the desired state into Git and makes every change to the host a run. [ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md) requires a decision for each addition to the agent's RPCs, because they are the real privilege of the server. This record covers the first RPCs that change something.

## Decision

### RPCs

- Add three operations that change the host: `SyncGitConfig`, `ApplyStack`, and `RestartContainer`. The policy now permits the class `mutate` and still denies `destructive`.
- Add six that read: `GetGitConfigStatus`, `ListStacks`, `DiffStack`, `ListRuns`, `GetRun`, and `GetRunLogs`.
- No RPC accepts configuration, a path, a branch, a remote, or a command. A caller can name a stack, a container, and a commit. The repository and its branch are settings of the agent.

### Repository

- The agent works on a local clone. `stacks/<name>/compose.yaml` defines a stack, and `<name>` matches `^[a-z0-9][a-z0-9_-]{0,63}$`. An optional `nodekeep.yaml` contains the version of the layout and may list the stacks to manage.
- Every file must lie within the repository after symbolic links are resolved.
- A sync fetches the configured branch and only moves forward. It never merges, rebases, or discards anything. A clone with uncommitted changes or a diverged branch can be neither synced nor applied until an administrator has resolved this on the host.
- Git and Docker Compose are started with a fixed argument list, without a shell, with a reduced environment, and with a time limit. Git hooks and the file system monitor are switched off, because a repository could use them to run programs.

### Drift and apply

- Nodekeep compares the image, published ports, memory limit, CPU limit, and names of environment variables of each service with the running containers. It reads the Compose file itself, so that reviewing a stack does not start a process.
- The values of environment variables never leave the agent. The interface says that they are not compared.
- The interface sends the commit that the administrator has reviewed with each apply, and the agent refuses if the repository has moved on. The field is optional for other API clients; without it, the current commit is applied.
- An apply runs `docker compose up`, then observes the containers for five seconds, and for up to two minutes while health checks are pending. It succeeds only if the stack is in sync and its containers still run. Repeating an interrupted apply is safe, because Compose changes only what differs.
- Only one sync or apply works with the repository at a time, so files do not change while Compose reads them. Others wait. A second sync, or a second apply of the same stack, is refused.

### Runs and audit trail

- The server records the run and an audit event with the user **before** it calls the agent, and a second event with the result. If the first cannot be stored, nothing happens.
- The agent performs runs in the background and keeps them in memory. The server copies their state and log to SQLite, and continues to follow them after it restarts.
- A log has at most 1,000 lines. SQLite keeps 1,000 runs for up to 180 days, and 50,000 log lines in total.
- Values of six or more characters from environment settings are removed from the logs, as are credentials in URLs.
- For each user, ten denied requests per minute are recorded one by one. The rest are counted and recorded as one event at the end of the minute. Otherwise, a member could fill the audit log, from which nothing is deleted.

## Consequences

- **Whoever can push to the configured branch controls the host** once an administrator applies the change. A Compose file can mount any directory and start privileged containers, and Nodekeep does not restrict that. Protect the branch accordingly.
- A compromised server can sync, restart containers, and apply what is already in Git. It cannot introduce configuration. It can also name any user as the initiator, so the agent's own trail remains the reliable record of what was requested.
- A changed value of an environment variable is not reported as drift. Applying the stack still makes it effective. The same holds for settings that are not compared, such as volumes, commands, and networks.
- `include`, `extends`, and several YAML documents in one file are rejected, because Nodekeep would compare something other than what Compose applies.
- Secrets in `.env` files work but are stored in Git. [ADR 0009](0009-secrets-in-openbao.md) describes the alternative. The administrator of the host can also permit directories outside the repository with `--env-file-dir`, for `env_file` only. Their files are in no commit.
- Runs in progress are lost if the agent restarts. The server then marks them as failed.
- A pending summary of denied requests is lost if the server stops within that minute.
- The interface does not create commits. Changes are made with Git.

## Alternatives considered

- **`docker compose config` for the desired state:** exact, but starts a process for each stack and refresh, and prints secret values. Reading the file is tested against the same rules and rejects what it does not support.
- **A diff of the complete container configuration:** reports many differences that the engine or the image adds, and contains secrets.
- **Resetting the clone to the remote on each sync:** simpler, but would silently discard an emergency fix.
- **Sending the Compose file from the server:** would let a compromised server run anything on the host.
- **Waiting for the result within the RPC:** pulling an image can take minutes, and a lost connection would leave the result unknown.
