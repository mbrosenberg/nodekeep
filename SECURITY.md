# Security policy

## Reporting a vulnerability

Report vulnerabilities through [GitHub private vulnerability reporting](https://github.com/mbrosenberg/nodekeep/security/advisories/new). Do not open a public issue, discussion, or pull request.

Please include:

- the affected component and version (`nodekeepctl version`)
- steps to reproduce, or a proof of concept
- the impact you expect, and what an attacker needs beforehand

Replace real host names, addresses, and credentials with placeholders.

This is a volunteer project. We aim to acknowledge a report within 7 days, and to agree on a disclosure date with you once we have confirmed it. We publish fixes with a GitHub Security Advisory and credit you unless you prefer otherwise.

## Supported versions

| Version | Supported |
| --- | --- |
| Latest release | Yes |
| Older releases | No |
| `main` | Fixes land here first; not meant for production |

## Security model

Nodekeep separates the process that faces the network from the process that has privileges. The [architecture overview](docs/architecture/overview.md) explains the design. It has not had an independent external review.

| Component | Trust | Restrictions |
| --- | --- | --- |
| Browser | Untrusted | Every request is authenticated and authorized by the server |
| `nodekeep-server` | Exposed, unprivileged | Non-root, read-only root filesystem, no `docker.sock`, no secret values at rest |
| `nodekeep-agent` | Privileged | Unix socket only, fixed set of typed RPCs, no generic command execution |
| `nodekeepctl` | Host administrator | Needs local access to the socket |

Consequences worth knowing:

- **A compromised server can call every RPC the agent offers it.** The agent cannot tell a legitimate request from a forged one by a compromised server. The set of RPCs is therefore the real privilege of the server, and each addition is reviewed as such. It can restart containers and apply what is already in the configuration repository. It cannot introduce configuration, with one exception: it can give the image of a service another tag, with a commit that the agent pushes to the remote. It can also overwrite and delete secrets, and see the values that administrators enter, but not read the ones that are stored. It can start scans, backups, restore tests, the update of all packages, the host baseline, the firewall that the repository describes, and an upgrade to a newer release of Nodekeep. It cannot choose paths, packages, playbooks, firewall rules, or where a release comes from.
- **Installing updates from Nodekeep removes the sandbox of the agent.** Packages can change anything on the host, so the systemd drop-in for updates permits that to the agent as well. Leave it out if you update the host in another way.
- **The host baseline removes the sandbox too,** also if you only check it, and is therefore off by default. The agent runs a playbook only if nobody but root can change it. Whoever can write to its directory is root.
- **Managing the firewall from Nodekeep removes the sandbox as well,** and is off by default. The agent never removes a rule that permits SSH and never switches the firewall off, but a `firewall.yaml` can close the ports of your applications.
- **The agent can read secret values, the server cannot.** For stacks with a `secrets.yaml`, the policy in OpenBao lets the agent read the secrets that Nodekeep manages. It writes them to a file in memory for root, and to no log or response. Docker stores the environment of a container, so whoever may inspect containers on the host can read them.
- **An upgrade from the interface runs outside of the sandbox,** in a systemd unit of its own, like `upgrade.sh` in a terminal. The agent passes a newer version to the script of the installation, and nothing else.
- **OpenBao unseals itself with a key on the host,** if you use the platform stacks. That protects copies of its data, but not against root on the host.
- **The checksum of a release comes from the same place as the release.** `install.sh` and `upgrade.sh` detect a damaged download with it, but not an attacker who controls the releases.
- **Ports that Docker publishes bypass UFW,** and so the firewall of the baseline. Publish them on `127.0.0.1`, or use the reverse proxy.
- **The credentials of the backup repository can delete backups,** unless the repository prevents it, for example with the append-only mode of the restic REST server. The agent never shows them, but root on the host can read them.
- **Root on the host is outside the model.** Anyone with root can control the agent and everything it manages.
- **Access to the agent socket is equivalent to agent access.** The socket has mode `0660`, and the agent accepts only allowed user IDs; treat both as administrative privileges.
- **Whoever can push to the configuration repository controls the host** once a change is applied. A Compose file can mount any directory and start privileged containers. Protect the branch, and review changes before you apply them. The review in Nodekeep covers images, ports, limits, and variable names, not the complete file.
- **The server enforces step-up, not the agent.** It protects against a stolen session or an unlocked screen, not against a compromised server. It is as strong as the sign-in at the OIDC provider: if that accepts passwords, so does a step-up.
- **Container logs can contain secrets.** Applications decide what they log. Administrators, and therefore a compromised server, can read the logs of every container.
- **Every signed-in user is at least a member.** Members see the launcher and nothing else. Restrict who may sign in at the OIDC provider.

See [ADR 0002](docs/architecture/adr/0002-trust-boundary-unix-socket-connectrpc.md), [ADR 0006](docs/architecture/adr/0006-read-only-agent-rpcs.md), [ADR 0007](docs/architecture/adr/0007-member-and-admin-roles.md), [ADR 0008](docs/architecture/adr/0008-config-as-git-operations.md), [ADR 0009](docs/architecture/adr/0009-secrets-in-openbao.md), [ADR 0010](docs/architecture/adr/0010-posture-backups-and-updates.md), [ADR 0011](docs/architecture/adr/0011-host-baseline-and-installer.md), and [ADR 0012](docs/architecture/adr/0012-rendered-secrets-firewall-and-self-upgrade.md) for the reasoning.

### In scope

- Bypassing authentication, roles, or step-up
- Crossing from the server to the host other than through the documented RPCs
- Leaking secrets through logs, the API, Git, or the database
- Compromising the build or release pipeline

### Out of scope

- Attacks that already require root on the host
- Vulnerabilities in third-party engines such as Docker, unless Nodekeep's use of them causes the problem
