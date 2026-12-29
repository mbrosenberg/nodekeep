# 0011: Host baseline, installer, and upgrades

- Status: Proposed
- Milestone: M5

## Context

The host below Nodekeep decides how much its trust boundary is worth: an open SSH password login or a missing firewall undoes it. Administrators should see whether the host still has the settings that they chose. Installing Nodekeep also took many manual steps, and a mistake in them was easy to miss. [ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md) requires a decision for the new RPCs.

## Decision

### Baseline

- The baseline is an ordinary Ansible playbook in `deploy/ansible`. It works without Nodekeep, also from another computer.
- `controls.yml` lists what Nodekeep shows. The name of a task begins with the ID of its control. The agent derives the state of a control from the results of its tasks: `pass`, `drifted` (a task would change something), `failed` (an expectation is not met, or a task failed), or `unknown` (nothing was examined).
- Three RPCs are added: `GetBaselineStatus`, `RunBaselineCheck` (`ansible-playbook --check --diff`), and `ApplyBaseline`. **None of them accepts a parameter.** The path of the playbook comes from the configuration of the agent.
- The agent accepts a playbook only inside the configured directory. It refuses symbolic links that leave it, and files or parent directories that anyone but root can change, because Ansible executes them as root.
- It follows every symbolic link one step at a time. A link inside the directory must never leave it, even if a later link leads back, because Ansible opens the files by name and the outside step could change meanwhile. Every directory on the configured path, including those that only hold a link, must belong to root and not be writable by others, and every link on that path must belong to root.
- `ansible-playbook` gets fixed arguments, a selected environment, a private temporary directory, and a time limit, and no shell is involved. If it is not installed, all controls are `unknown`, and the interface says why.
- `ApplyBaseline` belongs to the class `destructive`, like `ApplyHostUpdates`, and the server requires a step-up. A check does not need one.

### Sandbox

- The playbook manages users, packages, and the firewall, so a drop-in for systemd removes the sandbox of the agent, as for updates. The baseline is therefore **off by default** (`install.sh --enable-baseline`).

### Platform stacks

- `deploy/platform` contains Compose files for Traefik, CoreDNS, Pocket ID, OpenBao, and Nodekeep. None of the containers sees `docker.sock`. Traefik reads its routes from files for that reason.
- OpenBao has no network. The agent uses a Unix socket. It unseals itself with a key on the host.

### Installer and upgrades

- `install.sh` and `upgrade.sh` are Bash scripts without dependencies beyond a standard Debian or Ubuntu. Each works alone, so they contain the same functions for downloading and verifying. A lint target compares them.
- A release is unpacked only after its SHA-256 checksum has been compared.
- The installer never replaces settings, keys, or data. It refuses to create a new key next to existing data. Without `--adopt`, it stops if it finds containers of the platform.
- With `--adopt`, it installs the agent and the server only. Regarding existing containers, it only runs `docker ps` and `docker inspect`.
- Releases contain programs, not images. The scripts build the image of the server on the host from the verified program.
- An upgrade stops the server, copies its database, and restores everything if the new version does not become healthy. Migrations of the database go forward only.

## Consequences

- **A compromised server can apply the baseline without a step-up,** because the agent cannot check one. It cannot choose the playbook or its variables, so it can only set the host to the state that an administrator has defined, and restart Docker, at a bad time.
- With the drop-in, a flaw in the agent has the full power of root. The same is true for updates. Whoever wants the sandbox runs the playbook from another computer.
- A check is as good as the playbook. A task that supports no check mode reports nothing. Some controls depend on earlier tasks, and are `unknown` if these fail.
- The differences that Ansible prints are in the log of the run, so secrets do not belong in the playbook.
- The checksum comes from the same place as the release. It detects damaged downloads, but not an attacker who controls the releases.
- The unseal key protects the backups of OpenBao, but not against someone who controls the host. Losing the key means losing the secrets, and the recovery key does not replace it.
- Building the image needs the base image from a registry once.

## Alternatives considered

- **`ansible-pull` or a timer that corrects drift:** changes the host without review, which contradicts the rule for stacks.
- **A structured Ansible callback:** easier to parse than the default output, but code of ours would run inside Ansible, or need a collection that `ansible-core` does not contain.
- **Own checks in Go:** no dependency on Ansible, but a second description of the same settings that could disagree with the playbook.
- **Traefik with the Docker provider:** more convenient, but it needs `docker.sock`, or another container that has it.
- **Publishing a container image:** saves a build on the host, but needs a registry and a second artifact to verify. It can be added later.
- **Installing everything with Ansible:** one tool less, but an adopted host would then have to accept the complete baseline.
