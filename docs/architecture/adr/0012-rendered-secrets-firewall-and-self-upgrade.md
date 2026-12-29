# 0012: Secrets for stacks, firewall, image updates, and upgrades from the interface

- Status: Proposed
- Changes: the statements that the interface creates no commits in [ADR 0008](0008-config-as-git-operations.md), that the agent reads no values and delivers none to containers in [ADR 0009](0009-secrets-in-openbao.md), and that no RPC accepts a parameter and no job runs through `systemd-run` in [ADR 0010](0010-posture-backups-and-updates.md); the rest of those records still applies

## Context

Administrators still left Nodekeep for routine work: to get a secret into a container, to accept a finding, to change the firewall, to move to a newer image, and to upgrade Nodekeep. The first of these often ended with a static `.env` file on the host or in Git. Version 0.3.0 brings this work into the interface. Each part gives the agent a new privilege, or the server a new request, so [ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md) requires a decision.

## Decision

### RPCs

- Five RPCs read: `GetContainerHardening`, `GetImageUpdates`, `ReviewImageUpdate`, `GetFirewallStatus`, and `GetSelfUpgradeStatus`. Three start a run: `ApplyImageUpdate`, `ApplyFirewall`, and `ApplySelfUpgrade`.
- `ApplyImageUpdate` belongs to the class `mutate`, like `ApplyStack`. `ApplyFirewall` and `ApplySelfUpgrade` belong to the class `destructive` and join the list of permitted exceptions. The server requires a step-up for all three.
- **No RPC accepts a command, a path, an address, or the content of a file.** A caller can name a stack, a service, a tag, a version, and the commit that the user has reviewed.
- `RunSecurityScan` now accepts an image, a container, or a stack. It selects among the containers of the host, and nothing else.
- Each stack has a scope, `platform` or `app`, and a role. Both come from `nodekeep.yaml`, or from the name of the stack. No RPC sets them.

### Secrets of a stack

- A stack can have a `secrets.yaml` next to its Compose file. It lists environment variables, and the path and key in OpenBao for each. It never contains a value.
- **A stack reads only below its own name:** `secret/apps/<stack>/` for an application, and `secret/platform/<stack>/` for a part of the platform. A file that names another path makes the stack invalid.
- When the agent applies the stack, it reads the values and writes them to `<directory>/<stack>/secrets.env`. The directory is in memory (`/run/nodekeep/secrets`), and only root can open it. The services name that file in `env_file`. A Compose file that uses the directory in any other setting, such as a volume, is rejected, because a mount would show the secrets of all stacks to one container.
- **The values take no other way.** They are in no commit, no log, no error, and nothing that the agent sends to the server. The agent reports the names of the variables, the versions that the containers run with, and whether the store has newer ones.
- The policy of the agent in OpenBao gains `read` on `secret/data/platform/*` and `secret/data/apps/*`. Without it, everything else works, and a stack with a `secrets.yaml` cannot be applied.
- A value that is empty, contains a single quote or a line break, or ends with a backslash is refused. An env file cannot hold it in a form that every version of Compose reads the same way.

### Waivers and hardening

- `waivers.yaml` in the configuration repository lists findings that the administrators accept, each with a reason and, if they wish, an end date. The agent marks these findings when it reports a scan. A waiver removes nothing and needs no new scan.
- `GetContainerHardening` compares each container with a fixed list of settings, such as a user other than root and a read-only file system. The role of a stack excuses what its task requires: the ingress may publish ports 80 and 443.

### Firewall

- `firewall.yaml` in the configuration repository describes the firewall of the host: two defaults and a set of rules. The agent compares it with UFW, and applies it on request. The request carries no rule.
- **Some things never happen, whatever the file says.** A rule that permits SSH is never removed. A rule that blocks SSH is never added, and a file with one is refused as a whole. The firewall is switched on, or made stricter, only if a rule permits SSH from every address. Nodekeep never disables or resets UFW.
- The ports of the SSH server are 22 and those that `sshd -T` prints. If the server cannot be asked, every rule that permits incoming TCP connections counts as one for SSH.
- UFW changes the packet filter, loads kernel modules, and writes to `/etc/ufw`. A drop-in for systemd therefore removes the sandbox of the agent, as for updates and the baseline. The firewall is **off by default**: without the drop-in, Nodekeep neither shows nor changes it.

### Image updates

- With network access, the agent asks the registry of each image for its tags or its digest. It sends no credentials, follows few redirects, bounds every answer, and keeps the result in memory for six hours. A registry that requires a login is reported as such. `--image-update-check=false` switches the requests off.
- **A change of an image is a commit, not a side channel.** `ApplyImageUpdate` replaces the tag of one service in `stacks/<name>/compose.yaml`, commits the file as `Nodekeep`, pushes the commit to the configured branch if the repository has a remote, and then applies the stack like `ApplyStack`. If the push fails, the agent takes the commit back, and nothing is applied.
- The agent changes the tag and nothing else. It refuses an image that is pinned to a digest, that contains a variable, or that the service does not name itself.
- The agent asks GitHub for the latest release of Nodekeep in the same way. `--release-check=false` switches that off.

### Upgrades of Nodekeep

- `ApplySelfUpgrade` accepts a version of the form `v1.2.3`, which must be newer than the running one. **Nothing else crosses the boundary.**
- The agent starts the `upgrade.sh` of the installation with that version as a single argument. No shell reads it. The script and its directory must belong to root, and nobody else may be able to change them. The script downloads the release, compares the checksum, copies the database, and returns to the previous version if the new one does not become healthy, as [ADR 0011](0011-host-baseline-and-installer.md) describes.
- The script runs in a transient unit of systemd with a fixed name (`systemd-run`), because it restarts the agent, and would end with it otherwise. systemd refuses a second unit of that name, so one upgrade runs at a time.
- The agent records the upgrade in its state directory. The next agent reads the record and reports the result.
- Without `--upgrade-script`, the host cannot upgrade itself, and the interface says so.

## Consequences

- **The agent can read the secrets of all stacks.** It runs as root on the host of OpenBao and already writes these secrets, so this adds little for someone who controls the agent. It does add code in the privileged process that handles values. The server still never sees one.
- A compromised server can apply a stack and so cause its secrets to be written for its containers. It learns names and versions, and no value.
- **The limit to the own name holds for a reviewed stack, not against its author.** A Compose file can mount any directory of the host, also one around the directory of the secrets, as [ADR 0008](0008-config-as-git-operations.md) says: whoever can push to the configured branch controls the host.
- The directory of the secrets lies in `/run/nodekeep`, which the container of the server mounts for the socket. The server runs as another user and without capabilities, so it cannot open the directory. These permissions are all that separates the two.
- Docker stores the environment of a container, as with every `env_file`. Whoever may inspect containers on the host can read the values. The files in memory are gone after a reboot. Containers start again without them, but `docker compose` cannot read the stack until Nodekeep has applied it again.
- Changing a secret still does not restart what uses it. Nodekeep shows that a stack runs with an older version, and an apply corrects that.
- **A compromised server can now cause a commit**, without a step-up, as the agent cannot check one. The commit gives the image of one service another tag, which can be an older one. The server cannot name another image or registry, or change anything else in a file. The commit is pushed, so it is visible on the remote, with the name of the user that the server claims.
- The credentials of the agent for the remote need write access for image updates. A stolen deploy key can then change the configuration repository. Whoever does not want that keeps the key read-only and changes tags with Git.
- A compromised server can apply `firewall.yaml` as it is in Git, at a bad time. It cannot choose a rule. The rules about SSH protect one way in: a file can still close the ports of the applications, or of Nodekeep itself.
- Ports that Docker publishes bypass UFW. The firewall of Nodekeep does not close them, and the check of the container settings reports them.
- With the drop-in for the firewall, a flaw in the agent has the full power of root, as [ADR 0011](0011-host-baseline-and-installer.md) says for the baseline.
- **The upgrade leaves the sandbox on purpose.** ADR 0010 rejected `systemd-run` for packages, because a process that may start units is not contained. That remains true: the sandbox limits what a flaw in the agent reaches directly, and never contained a root process that asks systemd or Docker for more. What is new is that the agent's own code starts a unit. It starts one program, which only root can change, with one checked argument.
- A compromised server can start an upgrade to a newer release, also without a step-up. It cannot go back to an older one, or choose where the release comes from. Whoever controls the releases controls the hosts that upgrade, as before.
- Registries and GitHub learn the address of the host, and registries learn which images it uses. Without the drop-in for network access, the agent asks nobody, and Nodekeep shows neither newer images nor newer releases.
- A registry can announce a tag that does not exist, or a harmful image under a new tag. Nodekeep shows what the registry says. The administrator decides, and the review shows the line that changes.

## Alternatives considered

- **Passing values to the server, or revealing them after a step-up:** ADR 0009 rejected this, and it still would give a compromised server every secret.
- **The OpenBao Agent, or a sidecar for each stack:** delivers secrets without Nodekeep, but needs a process and credentials for each stack, on a host with little memory.
- **Docker secrets or files for each value:** keeps values out of the environment, but most images expect variables, and Compose without Swarm mounts plain files from the host anyway.
- **One policy for each stack in OpenBao:** enforces the limit in the store. But the agent would hold all the tokens, so the limit would protect against nobody new.
- **Rules of the firewall in a request:** convenient, but a compromised server could open the host. The rules come from Git, where they are reviewed.
- **Writing nftables rules directly:** no dependency on UFW, but the baseline already manages UFW, and two owners of the packet filter would undo the rules of each other.
- **Removing the rules for SSH as well, after a confirmation:** complete, but a mistake costs the access that is needed to correct it. Such a rule is removed with `ufw` on the host.
- **Changing the running container without a commit:** fast, but the next apply would silently go back to the old image, and Git would no longer describe the host.
- **Waivers in SQLite:** editable in the interface, but configuration would have a second home, without review or history.
- **Sending the address of a release, or the script, with the request:** would let a compromised server run anything as root.
- **Upgrading inside the process of the agent:** needs no second unit, but the upgrade replaces and restarts the agent, and nothing would be left to restore the previous version.
- **Credentials for registries:** would show private images, but the agent would have to read the logins of Docker, and send them to hosts that a Compose file names.
