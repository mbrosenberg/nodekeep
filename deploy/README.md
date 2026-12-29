# Deployment reference

**To install Nodekeep, use the [installer](../docs/guides/install.md).** This document describes the same steps by hand, for hosts where the installer does not fit, and all settings. The agent runs on the host as a systemd service, and the server runs in a container.

`install.sh` and `upgrade.sh` are in this directory and in the `deploy/` directory of every release archive. Download them from `main`:

```sh
curl -fsSLO https://raw.githubusercontent.com/mbrosenberg/nodekeep/main/deploy/install.sh   # for a new installation
curl -fsSLO https://raw.githubusercontent.com/mbrosenberg/nodekeep/main/deploy/upgrade.sh   # for an existing installation
```

Both scripts download and verify the [latest release](https://github.com/mbrosenberg/nodekeep/releases/latest) unless you pass `--version` or a local archive. See [Install Nodekeep](../docs/guides/install.md) and [Upgrade Nodekeep](../docs/guides/upgrade.md).

| Path | Content |
| --- | --- |
| `install.sh`, `upgrade.sh` | Installer and upgrade; see the [guides](../docs/guides/) |
| `ansible/` | Playbook of the host baseline |
| `platform/` | Compose stacks: Traefik, CoreDNS, Pocket ID, OpenBao, Nodekeep; see [Networks and users of the platform stacks](#networks-and-users-of-the-platform-stacks) |
| `examples/config-repo/` | Example of a configuration repository |
| `systemd/` | Units of the agent and the nightly backup, and drop-ins |

## 1. Agent

```sh
make build
sudo install -m 0755 bin/nodekeep-agent bin/nodekeepctl /usr/local/bin/
sudo install -m 0644 deploy/systemd/nodekeep-agent.service deploy/systemd/nodekeep-agent.socket /etc/systemd/system/
sudo groupadd --system nodekeep
sudo systemctl daemon-reload
sudo systemctl enable --now nodekeep-agent.socket
sudo nodekeepctl status
```

The socket admits root and the group `nodekeep`. The agent also checks the user ID of each caller and allows its own user (root) and 65532, the user of the container image. To allow others, create `/etc/nodekeep/agent.env`:

```sh
NODEKEEP_AGENT_ALLOWED_UID=65532,1001
```

The audit trail is in the journal: `journalctl -u nodekeep-agent`. `nodekeepctl audit` shows the latest entries.

## 2. Configuration repository

Without this step, Nodekeep shows containers but cannot compare or apply stacks.

Create a private Git repository with one directory for each Compose project:

```text
nodekeep.yaml
stacks/
├── photos/compose.yaml
└── recipes/compose.yaml
```

The directory name is the project name. `nodekeep.yaml` is optional. Without a list of stacks, Nodekeep manages every directory in `stacks/`:

```yaml
version: 1
stacks: [photos, recipes]
```

Clone it on the host as root, and tell the agent where it is in `/etc/nodekeep/agent.env`. The agent needs `git` and the Docker CLI with the Compose plugin:

```sh
sudo install -d -m 0700 /var/lib/nodekeep-agent
sudo git clone --branch main https://git.example.net/alex/nodekeep-config.git /var/lib/nodekeep-agent/config
echo 'NODEKEEP_AGENT_CONFIG_REPO=/var/lib/nodekeep-agent/config' | sudo tee -a /etc/nodekeep/agent.env
```

The agent has no network access by default, so it can only sync from a remote on the same host, such as a bare repository in `/srv/git`. For a remote on the network, install the drop-in, which allows outgoing connections:

```sh
sudo install -D -m 0644 deploy/systemd/nodekeep-agent-network.conf /etc/systemd/system/nodekeep-agent.service.d/network.conf
sudo systemctl daemon-reload
sudo systemctl restart nodekeep-agent
```

Use a deploy key or token that can only read. The home directory of the agent is `/var/lib/nodekeep-agent`, so Git settings and credentials belong there, as does the `.docker/config.json` for private image registries. SSH ignores this setting and looks in `/root`, which the agent cannot read. For a remote with SSH, name the files in the clone:

```sh
sudo git -C /var/lib/nodekeep-agent/config config core.sshCommand \
  'ssh -i /var/lib/nodekeep-agent/.ssh/id_ed25519 -o UserKnownHostsFile=/var/lib/nodekeep-agent/.ssh/known_hosts'
```

Without the drop-in, the Docker CLI cannot reach a registry to sign in, but the Docker Engine still pulls public images.

Points to note:

- Whoever can push to the branch controls the host once a change is applied. Protect it like root access.
- Do not edit the clone. The agent refuses to sync or apply while it contains uncommitted changes or has diverged from the remote.
- `include`, `extends`, several YAML documents in one file, and building images are not supported.
- If containers of a project were started from another directory, the first apply may recreate them.

### Environment files of the host

By default, a stack can use files of the repository only. If stacks read secrets from `.env` files elsewhere on the host, for example because a tool writes them from OpenBao, permit the directory of these files in `/etc/nodekeep/agent.env`:

```sh
NODEKEEP_ENV_FILE_DIR=/etc/nodekeep-env
```

The flag is `--env-file-dir`. It can be repeated, and both forms accept several directories separated by commas. Unlike the other variables of the agent, this one has no `AGENT` in its name. A stack then names a file by its absolute path:

```yaml
services:
  photos:
    env_file:
      - /etc/nodekeep-env/photos.env
```

- The agent does not start unless each directory is an absolute path, exists, and does not overlap with the clone.
- Only `env_file` may name these files, and only by an absolute path without `..`. Symbolic links must not lead out of the directory. Nodekeep rejects a stack in which any other setting leads into the directory, such as a volume, `configs`, `secrets`, or `label_file`.
- **A stack cannot mount a directory above it either**, such as `/` or `/etc`, because the container would see the files. Monitoring tools often do. Choose a directory that no stack needs to mount from above, or manage such a stack outside of Nodekeep.
- These checks prevent mistakes and hidden access, but they do not contain a hostile stack: one that is privileged, or that uses the Docker socket or a disk of the host, can read every file. Review what you apply.
- Nodekeep shows the names of the variables in a review, never the values. If a file mentions the path of a secret in OpenBao, such as `# secret/apps/photos/db`, the stack appears under **Used by**.
- **These files are in no commit.** Whoever can write to the directory changes what a container receives without a review. A new value takes effect with the next apply, and is no drift.
- Use a directory for this purpose only, not `/etc/nodekeep`, which contains the credentials of the agent. It and its files should belong to root, with the modes `0700` and `0600`. The agent runs without the capability to ignore permissions, so it cannot read files that only another user may read, and its sandbox hides `/home` and `/root`.

## 3. OpenBao

Without this step, Nodekeep cannot manage secrets. It needs an OpenBao server that is initialized and unsealed, and a KV version 2 engine at `secret/`:

```sh
bao secrets enable -path=secret -version=2 kv
```

The rest of this step is what [`platform/openbao/setup.sh`](platform/openbao/setup.sh) does. Create a policy for the agent. It permits no access to `secret/data/` for reading, so the agent cannot read a value:

```sh
bao policy write nodekeep - <<'EOF'
path "secret/metadata/platform/*" { capabilities = ["list", "delete"] }
path "secret/metadata/apps/*"     { capabilities = ["list", "delete"] }
path "secret/subkeys/platform/*"  { capabilities = ["read"] }
path "secret/subkeys/apps/*"      { capabilities = ["read"] }
path "secret/data/platform/*"     { capabilities = ["create", "update"] }
path "secret/data/apps/*"         { capabilities = ["create", "update"] }
EOF
```

Create an AppRole, and store its credentials in a file that only root can read. The agent refuses any other file:

```sh
bao auth enable approle
bao write auth/approle/role/nodekeep token_policies=nodekeep token_no_default_policy=true token_ttl=1h \
  secret_id_num_uses=0 secret_id_ttl=8760h

sudo install -d -m 0700 /etc/nodekeep
sudo install -m 0600 /dev/null /etc/nodekeep/openbao-approle.json
printf '{"role_id":"%s","secret_id":"%s"}\n' \
  "$(bao read -field=role_id auth/approle/role/nodekeep/role-id)" \
  "$(bao write -f -field=secret_id auth/approle/role/nodekeep/secret-id)" |
  sudo tee /etc/nodekeep/openbao-approle.json >/dev/null
```

The secret ID expires after a year, so that a copy of the file does not work forever. Create a new one before, as `setup.sh` does when you run it again; `NODEKEEP_SECRET_ID_TTL` selects another time, and `0` none. Without valid credentials, Nodekeep cannot manage secrets, and says so. Applications are not affected.

`setup.sh` asks for the root token without showing it, and revokes it at its end, unless you pass `--keep-root-token`. The root token has unlimited access to all secrets, and Nodekeep does not need it. Never write it on a command line, where the history of the shell keeps it. `bao operator generate-root` creates a new one from the recovery key.

`--openbao-token-file` accepts a file with a token instead. The agent does not renew it, but reads the file again for each request. Both files may also appear after the agent has started.

The agent has no network access by default, not even to `localhost`. The simplest connection is therefore a Unix socket. Add a listener to the configuration of OpenBao. It ignores `socket_mode` unless user and group are set too:

```hcl
listener "unix" {
  address      = "/run/openbao/openbao.sock"
  socket_mode  = "0666"
  socket_user  = "openbao"
  socket_group = "openbao"
}
```

The directory decides who can reach the socket. Create it with a file in `/etc/tmpfiles.d/`, so that it exists after a restart. The agent runs as root, but without the capabilities that would let it ignore permissions:

```text
d /run/openbao 0750 openbao root
```

Then tell the agent about it in `/etc/nodekeep/agent.env`, and restart it:

```sh
NODEKEEP_AGENT_OPENBAO_ADDR=unix:///run/openbao/openbao.sock
NODEKEEP_AGENT_OPENBAO_APPROLE_FILE=/etc/nodekeep/openbao-approle.json
```

Let OpenBao keep an audit log. It records which token has read or written what, also for the root token and for `docker exec`, which the audit log of Nodekeep does not see, and replaces values with hashes. OpenBao does not let anyone add an audit device through its API, so it is part of the configuration:

```hcl
audit "file" "file" {
  options {
    file_path = "/openbao/audit/audit.log"
    mode      = "0600"
  }
}
```

The platform stack writes it to `DATA_DIR/openbao-audit`. **OpenBao answers no request that it cannot record,** so keep space free there, and rotate the file. OpenBao opens it again after `SIGHUP`, for example with logrotate. OpenBao has to create the new file itself, hence `nocreate`: it could not write to one that belongs to root:

```text
/srv/nodekeep/data/openbao-audit/audit.log {
  monthly
  rotate 12
  compress
  delaycompress
  missingok
  notifempty
  nocreate
  postrotate
    docker kill --signal=HUP openbao >/dev/null
  endscript
}
```

To connect over TCP instead, install the network drop-in from step 2 and use an `https://` address, or `http://` for `localhost`. `NODEKEEP_AGENT_OPENBAO_CA_FILE` names the certificate of a private authority.

Points to note:

- Nodekeep manages `secret/platform/<service>/<topic>` and `secret/apps/<app>/<topic>`. It ignores everything else.
- It does not put secrets into containers. To see which stacks use a secret, mention its path in their Compose file, for example in a comment or an `x-secrets` field.
- Changes require a step-up at the OIDC provider. The provider must support `prompt=login` and report `auth_time`.

## 4. Vulnerability scans and certificate

Without this step, Nodekeep does not look for vulnerabilities. Install [Trivy](https://trivy.dev/) on the host, so that the agent finds `trivy` in its `PATH`, and the network drop-in from step 2: Trivy downloads its database, which takes several hundred megabytes in `/var/cache/nodekeep-agent`. During a scan, it also needs space for the largest image in `/var/tmp`; the variable `TMPDIR` in `agent.env` selects another directory, which the sandbox must permit. A scan covers the images of all containers on the host.

To see when the certificate of your reverse proxy expires, name its file in `/etc/nodekeep/agent.env`. That is a PEM file, or the `acme.json` of Traefik. Nodekeep reads only the certificate:

```sh
NODEKEEP_AGENT_CERTIFICATE_FILE=/srv/traefik/acme.json
```

The file must be readable for root without special capabilities, because the agent has none by default.

## 5. Backups

Without this step, Nodekeep shows no backups. It needs [restic](https://restic.net/) on the host and an initialized repository. Store the password in a file that only root can read. The agent refuses any other file:

```sh
sudo install -d -m 0700 /etc/nodekeep
sudo install -m 0600 /dev/null /etc/nodekeep/restic-password
sudoedit /etc/nodekeep/restic-password
sudo restic --repo rest:https://backup.example.net/node --password-file /etc/nodekeep/restic-password init
```

Describe the backups in `/etc/nodekeep/agent.env`, and close that file to other users, because the credentials of a remote repository belong there too, such as `RESTIC_REST_USERNAME` and `RESTIC_REST_PASSWORD`, or `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`:

```sh
NODEKEEP_AGENT_RESTIC_REPOSITORY=rest:https://backup.example.net/node
NODEKEEP_AGENT_RESTIC_PASSWORD_FILE=/etc/nodekeep/restic-password
NODEKEEP_AGENT_BACKUP_PATHS=/srv/stacks,/srv/nodekeep/data,/srv/nodekeep/platform/platform.env
NODEKEEP_AGENT_BACKUP_SCHEDULE=Daily at 03:00
```

**Do not back up a key together with the data that it protects.** Name the directories one by one, and leave out `/srv/nodekeep/platform/openbao/secrets`, `/srv/nodekeep/platform/pocket-id/secrets`, and `/etc/nodekeep`. OpenBao encrypts its data with `unseal.key`: whoever gets a backup with both, and the password of the repository, reads every secret. `/etc/nodekeep` contains the credentials of the agent for OpenBao, which `openbao/setup.sh` creates again, and the password of the repository, which a backup cannot help you with anyway. Keep copies of the keys and of that password offline. `install.sh` and `upgrade.sh` warn if the paths contain the key of OpenBao.

The agent has no capabilities by default and could not read the files of other users. Install the drop-in that permits it, and the one for the network from step 2 if the repository is remote. For a repository in a local directory, add `ReadWritePaths=` with its path instead:

```sh
sudo chmod 0600 /etc/nodekeep/agent.env
sudo install -D -m 0644 deploy/systemd/nodekeep-agent-backups.conf /etc/systemd/system/nodekeep-agent.service.d/backups.conf
sudo systemctl daemon-reload
sudo systemctl restart nodekeep-agent
```

**Nodekeep does not start backups by itself.** `NODEKEEP_AGENT_BACKUP_SCHEDULE` is a text for administrators. Let a systemd timer do the work. `nodekeep-backup.timer` runs at 03:00, and uses the repository and the paths from `agent.env`, so there is nothing to configure twice. It fails if one of the paths does not exist:

```sh
sudo install -m 0644 deploy/systemd/nodekeep-backup.service deploy/systemd/nodekeep-backup.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now nodekeep-backup.timer
```

Points to note:

- Snapshots of the timer appear in Nodekeep like its own.
- A restore test deletes the restored files at its end. If the agent was killed before that, it deletes them when it starts again.
- A restore test needs free space for a complete snapshot in `/var/tmp`. `--restore-test-dir` selects another directory, which the sandbox must permit with `ReadWritePaths=`.
- A backup of running databases may be inconsistent. Write a dump to one of the paths first.
- Nodekeep does not delete old snapshots. Use `restic forget` for that.
- Keep the password of the repository somewhere else too. Without it, the backups are worthless.
- Hosts that share a repository trust each other: each of them can read and delete the backups of the others.

## 6. Host updates

On Debian and its derivatives, Nodekeep shows pending updates without further setup. It uses the package lists that the host has downloaded last, so keep `apt-daily.timer` active.

To install updates from Nodekeep as well, the agent needs the drop-in that removes its sandbox, since packages can change anything on the host. Decide whether you want that, or prefer to update in a terminal or with `unattended-upgrades`:

```sh
sudo install -D -m 0644 deploy/systemd/nodekeep-agent-updates.conf /etc/systemd/system/nodekeep-agent.service.d/updates.conf
sudo systemctl daemon-reload
sudo systemctl restart nodekeep-agent
```

Points to note:

- Each start requires a step-up. Updates that need additional packages, or remove some, are left out and counted.
- Services can restart. If Docker does, so do its containers, and Nodekeep is away for a moment. The update continues in the agent.
- If `needrestart` is installed, it only lists the services that still use old libraries, and restarts none of them. Otherwise, it could restart the agent during the update. The list is in the log of the run.
- If an archive cannot be reached, the other updates are installed, and the run is reported as failed.
- Do not restart the agent while an update is in progress. If it was interrupted, run `sudo dpkg --configure -a`.
- Nodekeep never reboots the host. `NODEKEEP_AGENT_UPDATE_SCHEDULE` and `NODEKEEP_AGENT_REBOOT_SCHEDULE` are texts for administrators, like the schedule of backups.

## 7. Host baseline

Without this step, Nodekeep does not compare the host with a baseline. It needs `ansible-playbook` (the package `ansible-core`), a playbook that only root can change, and the drop-in that removes the sandbox of the agent. Read [what the drop-in means](../docs/guides/install.md#5-optional-host-baseline) first. `install.sh --enable-baseline` does the same:

```sh
sudo apt-get install --no-install-recommends ansible-core python3-apt
sudo cp -R deploy/ansible /etc/nodekeep/baseline
sudo chown -R root:root /etc/nodekeep/baseline
sudo chmod -R u=rwX,go=rX /etc/nodekeep/baseline
sudo install -D -m 0644 deploy/systemd/nodekeep-agent-baseline.conf /etc/systemd/system/nodekeep-agent.service.d/zz-baseline.conf
echo 'NODEKEEP_AGENT_BASELINE_DIR=/etc/nodekeep/baseline' | sudo tee -a /etc/nodekeep/agent.env
sudo systemctl daemon-reload
sudo systemctl restart nodekeep-agent
```

The name of the drop-in matters: systemd reads them in alphabetical order, and `network.conf` would limit the agent again if it came later.

Points to note:

- `nodekeepctl baseline check` compares the host and changes nothing. Applying the playbook from Nodekeep requires a step-up.
- Several controls look at files in `/usr/local/share/nodekeep/systemd`, where the installer puts the units. Without them, these controls are unknown.
- The log of a run contains the differences that Ansible prints. Do not put secrets into the playbook.
- You can use a playbook of your own. Name each task `CONTROL-ID | description`, and list the controls in `controls.yml`.
- Applying the playbook can restart Docker, and so the server. The run continues in the agent. If Docker does not start with the new settings, the playbook restores the previous ones.
- The agent cannot restart itself while it runs the playbook. If its units have changed, the control `agent-socket` fails until you run `sudo systemctl restart nodekeep-agent.socket nodekeep-agent.service`.

## 8. OIDC provider

Register a client with the redirect URI `https://nodekeep.home.example.dev/auth/callback`, and enable PKCE. Put administrators into the group `nodekeep-admins`. Every other user who can sign in sees the launcher only.

## 9. Launcher

List your applications in `launcher.json`. The status of an application comes from the containers of the Compose project named like its `id`. Applications elsewhere have an unknown status.

```json
{
  "baseDomain": "home.example.dev",
  "applications": [
    {
      "id": "photos",
      "name": "Photos",
      "description": "Albums and backups",
      "url": "https://photos.home.example.dev",
      "icon": "photos"
    }
  ],
  "adminLinks": {
    "openbao": "https://openbao.home.example.dev",
    "pocket-id": "https://id.home.example.dev"
  }
}
```

`adminLinks` is optional. It turns the services on the **Platform** page into links to their web interfaces, and only administrators receive it. The services are `traefik`, `coredns`, `pocket-id`, `openbao`, and `nodekeep`, and the addresses must start with `https://` or `http://`.

## 10. Server

```sh
docker build -f deploy/Dockerfile.server -t nodekeep-server .

docker run --detach --name nodekeep-server --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --group-add "$(getent group nodekeep | cut -d: -f3)" \
  --volume /run/nodekeep:/run/nodekeep:ro \
  --volume nodekeep-data:/var/lib/nodekeep \
  --volume "$PWD/launcher.json:/etc/nodekeep/launcher.json:ro" \
  --publish 127.0.0.1:8080:8080 \
  --env NODEKEEP_PUBLIC_URL=https://nodekeep.home.example.dev \
  --env NODEKEEP_OIDC_ISSUER=https://id.home.example.dev \
  --env NODEKEEP_OIDC_CLIENT_ID=nodekeep \
  --env NODEKEEP_LAUNCHER_CONFIG=/etc/nodekeep/launcher.json \
  nodekeep-server
```

Mount the directory `/run/nodekeep`, not the socket file, so that the container finds the new socket after the agent restarts. Never mount `docker.sock`.

Put a reverse proxy with TLS in front of port 8080. It must not buffer `/api/v1/events`, and it can use `/healthz` as its health check. Everything that reaches port 8080 without the proxy talks to the server without TLS, so publish the port on `127.0.0.1` only, or give the proxy and the server a Docker network of their own.

## Networks and users of the platform stacks

| Network | Setting | Members |
| --- | --- | --- |
| `nodekeep-control` | `CONTROL_NETWORK` | Traefik, Nodekeep, Pocket ID |
| `platform` | `PLATFORM_NETWORK` | Traefik and the applications that it serves |
| none | | OpenBao, which has a Unix socket only |

Traefik talks to its backends without TLS. The session cookies of administrators, the values of secrets on their way to OpenBao, and the pages of Pocket ID pass between Traefik, Nodekeep, and Pocket ID, so no other container may be in their network: it could talk to both without the proxy, and listen. Applications reach Nodekeep and Pocket ID under their public names, which lead to Traefik and its TLS in both networks.

Applications share the network `platform` with each other. Docker grants containers the capability `NET_RAW` by default, with which one of them can redirect and read the traffic of its neighbors. **Every service in that network needs `cap_drop: [ALL]`,** as all platform stacks and the [example stacks](examples/config-repo/) have. The review of a stack in Nodekeep does not show capabilities or networks, so look at them in the Compose file. For an application that you trust less, create a network of its own, and add it to Traefik in `traefik/compose.override.yaml`.

Pocket ID believes forwarded headers, such as the address of the client, only from the subnets in `POCKET_ID_TRUST_PROXY`. The installer enters those of `nodekeep-control`.

Nodekeep runs as user 65532, which is the only one besides root that the agent accepts on its socket. Pocket ID runs as `POCKET_ID_UID` (65531), so that a mistake in a mount does not make it an accepted caller. OpenBao still shares 65532 with Nodekeep; it is not in the group that may open the socket of the agent, and has no network.

The installer locks the setup of Pocket ID with a password, because whoever opens `https://id.DOMAIN/setup` first becomes its administrator. The lock is the file `traefik/dynamic/pocket-id-setup.yaml`. Delete it as soon as your account exists.

## Settings

Settings of the agent, besides `--allowed-uid`:

| Flag | Environment variable | Default | Purpose |
| --- | --- | --- | --- |
| `--config-repo` | `NODEKEEP_AGENT_CONFIG_REPO` | none | Absolute path of the local clone |
| `--config-branch` | `NODEKEEP_AGENT_CONFIG_BRANCH` | `main` | Branch with the desired state |
| `--env-file-dir` | `NODEKEEP_ENV_FILE_DIR` | none | Directories outside the clone, separated by commas, whose files `env_file` may name; see [Environment files of the host](#environment-files-of-the-host) |
| `--openbao-addr` | `NODEKEEP_AGENT_OPENBAO_ADDR` | none | Address of OpenBao: `https://`, `http://localhost`, or `unix://` |
| `--openbao-approle-file` | `NODEKEEP_AGENT_OPENBAO_APPROLE_FILE` | none | JSON file with `role_id` and `secret_id` |
| `--openbao-token-file` | `NODEKEEP_AGENT_OPENBAO_TOKEN_FILE` | none | File with a token, instead of an AppRole |
| `--openbao-ca-file` | `NODEKEEP_AGENT_OPENBAO_CA_FILE` | none | Certificates to trust instead of those of the system |
| `--certificate-file` | `NODEKEEP_AGENT_CERTIFICATE_FILE` | none | PEM file or `acme.json` whose expiry is shown |
| `--restic-repository` | `NODEKEEP_AGENT_RESTIC_REPOSITORY` | none | Repository for backups |
| `--restic-password-file` | `NODEKEEP_AGENT_RESTIC_PASSWORD_FILE` | none | File with the password of the repository |
| `--backup-paths` | `NODEKEEP_AGENT_BACKUP_PATHS` | none | Absolute paths to back up, separated by commas |
| `--restore-test-dir` | `NODEKEEP_AGENT_RESTORE_TEST_DIR` | `/var/tmp` | Directory for the temporary files of restore tests |
| `--backup-schedule`, `--restore-test-schedule` | `NODEKEEP_AGENT_BACKUP_SCHEDULE`, `NODEKEEP_AGENT_RESTORE_TEST_SCHEDULE` | none | Texts that are shown, not executed |
| `--update-schedule`, `--reboot-schedule` | `NODEKEEP_AGENT_UPDATE_SCHEDULE`, `NODEKEEP_AGENT_REBOOT_SCHEDULE` | none | Texts that are shown, not executed |
| `--baseline-dir` | `NODEKEEP_AGENT_BASELINE_DIR` | none | Directory with the playbook of the host baseline |
| `--baseline-playbook` | `NODEKEEP_AGENT_BASELINE_PLAYBOOK` | `site.yml` | Playbook in that directory |
| `--cache-dir` | `NODEKEEP_AGENT_CACHE_DIR` | none | Directory for the caches of Trivy and restic; the systemd unit sets it |

The rest of this section is about the server. Each flag has an environment variable with the prefix `NODEKEEP_`, for example `NODEKEEP_PUBLIC_URL` for `--public-url`. A flag takes precedence. `nodekeep-server --help` lists all of them.

| Flag | Default | Purpose |
| --- | --- | --- |
| `--public-url` | required | Address that browsers use; must be HTTPS |
| `--oidc-issuer`, `--oidc-client-id` | required | OIDC provider and client |
| `--oidc-client-secret-file` | none | File with the client secret; not needed for public clients |
| `--oidc-admin-group` | `nodekeep-admins` | Group whose members are administrators |
| `--oidc-groups-claim` | `groups` | Claim with the user's groups |
| `--oidc-scopes` | `openid profile email groups` | Requested scopes; remove `groups` if the provider rejects it |
| `--launcher-config` | none | Applications on the launcher |
| `--agent-socket` | `/run/nodekeep/agent.sock` | Socket of the agent |
| `--database` | `/var/lib/nodekeep/nodekeep.db` | SQLite database |
| `--session-lifetime` | `12h` | Time after which users must sign in again |
| `--step-up-window` | `5m` | How long administrators may change secrets, and apply updates and the host baseline, after a step-up |
| `--drain-delay` | `0s` | How long `/healthz` reports 503 before a shutdown; set it to the health check interval of the proxy |
| `--verify-audit` | off | Verify the hash chain of the audit log in the database, and exit; has no environment variable |
