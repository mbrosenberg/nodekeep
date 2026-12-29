# Install Nodekeep on a new host

This guide sets up a host without existing platform services. If it already runs Traefik, Pocket ID, or OpenBao, follow [Adopt an existing host](adopt-existing-host.md) instead.

The installer sets up Docker, the agent as a systemd service, and five Compose stacks:

| Stack | Purpose | Address |
| --- | --- | --- |
| Traefik | Reverse proxy with TLS certificates from Let's Encrypt | Ports 80 and 443 |
| CoreDNS | Answers for your domain in the local network; optional | Port 53 |
| Pocket ID | OIDC provider with passkeys | `https://id.home.example.dev` |
| OpenBao | Secret store without network access | Unix socket |
| Nodekeep | Web interface | `https://nodekeep.home.example.dev` |

## Requirements

- Debian 12 or 13, or Ubuntu 22.04 or later, on amd64 or arm64, with systemd and root access
- 2 GB of RAM, and 5 GB of free disk space
- The packages `curl`, `openssl`, and `iproute2`
- If Docker is installed already: Docker Engine 25 or later, with the Compose plugin
- A domain. Passkeys and secure cookies require HTTPS, so an IP address is not enough.
- One way for Let's Encrypt to verify the domain:
  - **Port 443 is reachable from the internet.** This is the default.
  - **The DNS provider has an API.** Use `--acme-dns-provider` with a [provider that Traefik supports](https://doc.traefik.io/traefik/https/acme/#providers). The host can stay private.

## 1. Run the installer

Download the script from the `main` branch, and read it before you run it as root. Without `--version`, it downloads the [latest release](https://github.com/mbrosenberg/nodekeep/releases/latest) for your architecture and verifies its SHA-256 checksum. You can also [use the script from a release archive](#install-from-a-downloaded-archive):

```sh
curl -fsSLO https://raw.githubusercontent.com/mbrosenberg/nodekeep/main/deploy/install.sh
less install.sh
```

Look at what it would do. This needs no root access and changes nothing:

```sh
bash install.sh --domain home.example.dev --acme-email alex@example.com --dry-run
```

Then install:

```sh
sudo bash install.sh --domain home.example.dev --acme-email alex@example.com
```

| Option | Use it to |
| --- | --- |
| `--acme-dns-provider NAME` | verify the domain through DNS |
| `--host-ip ADDRESS` | choose the address that CoreDNS answers with |
| `--skip-dns` | keep your own DNS server |
| `--enable-baseline` | check and configure the host with Ansible; see [step 5](#5-optional-host-baseline) |
| `--version VERSION` | install a certain version |
| `--archive FILE --checksums FILE` | install without downloading Nodekeep |

The script ends with a list of the remaining steps, and with the password for the setup of Pocket ID; see [step 3](#3-openbao-sign-in-and-nodekeep). It is safe to run it again, for example after an error: it never replaces settings, keys, or data. To change a setting later, edit `/srv/nodekeep/platform/platform.env`: the script stops if an option differs from that file.

To install from source instead, build the archive, which needs [GoReleaser](https://goreleaser.com/). Then pass `dist/nodekeep_*_linux_*.tar.gz` and `dist/checksums.txt` to `deploy/install.sh`:

```sh
make snapshot
```

## 2. Name resolution

`nodekeep.home.example.dev` and `id.home.example.dev` must lead to the host. Either create records at your DNS provider, or enter the address of the host as the DNS server in your router, so that CoreDNS answers.

CoreDNS answers private networks only. If the host has a public address, use `--skip-dns`.

## 3. OpenBao, sign-in, and Nodekeep

1. Open `https://id.home.example.dev/setup`, and create your account with a passkey. **Whoever opens this page first becomes the administrator of Pocket ID,** and the name of the host is public as soon as Let's Encrypt has issued its certificate. The installer therefore locks Pocket ID: the browser asks for the user `setup` and a password, which the installer prints, and which is in `/srv/nodekeep/platform/pocket-id/secrets/setup_password`. Remove the lock as soon as your account exists. Until then, nobody else can sign in, and Nodekeep cannot reach Pocket ID:

   ```sh
   sudo rm /srv/nodekeep/platform/traefik/dynamic/pocket-id-setup.yaml
   ```

   If the pages of Pocket ID do not work behind the lock, remove it, and create the account at once.

2. Initialize OpenBao. Store the recovery key offline:

   ```sh
   sudo docker exec -it openbao bao operator init -recovery-shares=1 -recovery-threshold=1
   sudo bash /srv/nodekeep/platform/openbao/setup.sh
   ```

   The second command asks for the root token without showing it. Do not put the token on the command line, where the history of the shell keeps it. The script creates the engine, the policy, and the credentials of the agent, and then revokes the root token, which Nodekeep does not need; `--keep-root-token` keeps it. `bao operator generate-root` creates a new one from the recovery key. The credentials of the agent expire after a year: run the script again before, which replaces them.

3. **Copy these keys to a safe place outside of the host, and keep them out of its backups.** Without them, the backups of both services are useless. A backup that contains them is no longer protected by them:

   ```text
   /srv/nodekeep/platform/openbao/secrets/unseal.key
   /srv/nodekeep/platform/pocket-id/secrets/encryption_key
   ```

4. Create the group `nodekeep-admins`, and add yourself. Everyone else who can sign in sees the launcher only.
5. Create an OIDC client: public, with PKCE, and with the callback URL `https://nodekeep.home.example.dev/auth/callback`.
6. Enter its ID as `NODEKEEP_OIDC_CLIENT_ID` in `/srv/nodekeep/platform/platform.env`, and start Nodekeep:

   ```sh
   cd /srv/nodekeep/platform/nodekeep && sudo docker compose up -d
   ```

`sudo nodekeepctl doctor` checks the parts that the agent needs, and tells how to fix what is wrong.

## 4. Connect the configuration repository

Applications live in a private Git repository of yours. Copy [`deploy/examples/config-repo`](../../deploy/examples/config-repo/) as a start, and push it to your Git server. Then clone it on the host, with a deploy key or token that can only read. To take over newer images in Nodekeep, it must also be able to write; see below:

```sh
sudo git clone --branch main https://git.example.net/alex/nodekeep-config.git /var/lib/nodekeep-agent/config
sudoedit /etc/nodekeep/agent.env   # NODEKEEP_AGENT_CONFIG_REPO=/var/lib/nodekeep-agent/config
```

The agent has no network access by default. To let it fetch from a remote, install the drop-in, and restart it:

```sh
sudo install -D -m 0644 /usr/local/share/nodekeep/systemd/nodekeep-agent-network.conf \
  /etc/systemd/system/nodekeep-agent.service.d/network.conf
sudo systemctl daemon-reload
sudo systemctl restart nodekeep-agent
```

With network access, the agent also asks the registries of your images for newer tags, and GitHub for newer releases of Nodekeep. It sends no credentials. `NODEKEEP_AGENT_IMAGE_UPDATE_CHECK=false` and `NODEKEEP_AGENT_RELEASE_CHECK=false` in `agent.env` switch that off.

The example repository shows what else Nodekeep reads from it:

| File | Purpose |
| --- | --- |
| `stacks/<name>/secrets.yaml` | Secrets that the stack reads from OpenBao. The agent writes them to a file in memory on each apply, so no `.env` file with passwords is needed; see [Secrets of a stack](../../deploy/README.md#secrets-of-a-stack). |
| `waivers.yaml` | Findings of a scan that you accept, each with a reason; see [Waivers](../../deploy/README.md#waivers). |
| `firewall.yaml` | Firewall of the host; see [step 6](#6-optional-firewall). |
| `nodekeep.yaml` | Stacks to manage, and what each is for; see [Scope and role of a stack](../../deploy/README.md#scope-and-role-of-a-stack). |

**Image updates need write access.** When you take over a newer tag in Nodekeep, the agent changes that tag in the Compose file, commits the file, and pushes the commit to the branch. With a key that can only read, or a branch that accepts changes through pull requests only, the push fails, and nothing changes. Change the tag with Git then, or give the key write access to this one repository; see [Image updates](../../deploy/README.md#image-updates).

Add a file to `/srv/nodekeep/platform/traefik/dynamic/` for each application that Traefik should serve, and an entry to `/srv/nodekeep/platform/nodekeep/launcher.json` for the launcher.

Traefik reaches applications in the Docker network `platform`. Two rules keep one application from attacking the others, or Nodekeep:

- **Every service in that network needs `cap_drop: [ALL]`.** Traefik talks to its backends without TLS, and a container with the capability `NET_RAW`, which Docker grants by default, can redirect and read the traffic of its neighbors.
- **Never add an application to `nodekeep-control`.** Only Traefik, Nodekeep, and Pocket ID are in that network. Applications reach Nodekeep and Pocket ID under their public names, through Traefik and with TLS.

For an application that you trust less than the others, create a network of its own, and add it to Traefik in `/srv/nodekeep/platform/traefik/compose.override.yaml`.

The [deployment reference](../../deploy/README.md) covers SSH remotes, scans, backups, updates, and every setting of the agent.

## 5. Optional: host baseline

The baseline is an Ansible playbook with ten controls: SSH, the service user, the firewall, compressed swap, Docker, and Nodekeep itself. Nodekeep shows where the host differs, and applies the playbook after a step-up.

**This removes the sandbox of the agent,** because the playbook manages users, packages, and the firewall. If you do not want that, run the playbook from another computer; see [`inventory.example.ini`](../../deploy/ansible/inventory.example.ini).

```sh
sudo bash install.sh --enable-baseline
sudo cp /etc/nodekeep/baseline/group_vars/all.example.yml /etc/nodekeep/baseline/group_vars/all.yml
sudoedit /etc/nodekeep/baseline/group_vars/all.yml
sudo nodekeepctl baseline check
```

Before you apply it for the first time:

- Enter your public SSH key in `all.yml`, and keep a session open. The playbook disables passwords and the sign-in of root. It skips that if no other user has a key.
- The list of keys in `all.yml` is complete: the playbook removes every other key of the user `ansible`, who may become root. To withdraw a key, delete it from the list, and apply the baseline.
- Expect a restart of Docker, and therefore of all containers.
- **Ports that Docker publishes bypass UFW.** Publish a port on `127.0.0.1` unless everyone may use it.

Your settings belong in `all.yml`. Upgrades replace the other files.

## 6. Optional: firewall

Nodekeep can show the firewall of the host, and apply the rules that `firewall.yaml` in the configuration repository describes, after a step-up. It uses UFW, which the baseline installs.

**This removes the sandbox of the agent too,** because UFW changes the packet filter of the host. If you do not want that, manage the firewall in a terminal, or with the baseline alone.

```sh
sudo install -D -m 0644 /usr/local/share/nodekeep/systemd/nodekeep-agent-firewall.conf \
  /etc/systemd/system/nodekeep-agent.service.d/zz-firewall.conf
sudo systemctl daemon-reload
sudo systemctl restart nodekeep-agent
```

Before you apply a `firewall.yaml` for the first time:

- Keep a session open. Nodekeep never removes a rule that permits SSH, never adds one that blocks it, and never switches the firewall off. It turns the firewall on only if a rule permits SSH from every address. A file can still close the ports of your applications.
- An apply removes the rules of the host that the file does not name, except those that permit SSH. Look at the difference that Nodekeep shows.
- If you use the baseline as well, name the same ports in `all.yml` and in `firewall.yaml`. Otherwise, the baseline adds rules that an apply of `firewall.yaml` removes again.

The [deployment reference](../../deploy/README.md#8-firewall) describes the file. To switch this off again, remove the drop-in, and restart the agent.

## Where everything is

| Path | Content |
| --- | --- |
| `/etc/nodekeep/agent.env` | Settings of the agent |
| `/etc/nodekeep/baseline/` | Playbook, with `--enable-baseline` |
| `/srv/nodekeep/platform/` | Compose files, `platform.env`, and keys |
| `/srv/nodekeep/data/` | Data of the stacks |
| `/var/lib/nodekeep-agent/` | Configuration repository, and the record of upgrades in `self-upgrade/` |
| `/run/nodekeep/secrets/` | Secrets of the stacks that have a `secrets.yaml`, in memory and for root only |
| `/usr/local/share/nodekeep/` | Files of the installed release, for reference |

Back up `/srv/nodekeep/data` and your settings with [restic](../../deploy/README.md#5-backups); `/etc/nodekeep/agent.env` suggests the paths. **Leave the keys in `/srv/nodekeep/platform/*/secrets` and the credentials in `/etc/nodekeep` out,** and keep copies of the keys offline: OpenBao encrypts its data with `unseal.key`, so a backup that contains both protects no secret. The installer and the upgrade warn if `NODEKEEP_AGENT_BACKUP_PATHS` contains that key.

## Install from a downloaded archive

Each release contains one archive for `linux_amd64`, one for `linux_arm64`, their SBOMs, and `checksums.txt`. Both the installer and the upgrade script are in the `deploy/` directory of each archive. To download and verify the latest release yourself, run this in an empty directory:

```sh
latest=$(curl -fsSI --output /dev/null --write-out '%{redirect_url}' https://github.com/mbrosenberg/nodekeep/releases/latest)
tag=${latest##*/}
archive=nodekeep_${tag#v}_linux_$(dpkg --print-architecture).tar.gz
base=https://github.com/mbrosenberg/nodekeep/releases/download/$tag
curl -fsSLO "$base/$archive" -O "$base/checksums.txt"
sha256sum --check --ignore-missing checksums.txt
mkdir nodekeep-release
tar -xzf "$archive" -C nodekeep-release
```

Read `nodekeep-release/deploy/install.sh`, then install from that archive:

```sh
sudo bash nodekeep-release/deploy/install.sh --domain home.example.dev --acme-email alex@example.com \
  --archive "$archive" --checksums checksums.txt
```

If you omit `--archive` and `--checksums`, the extracted script downloads the latest release itself. For later upgrades, use `nodekeep-release/deploy/upgrade.sh`; see [Upgrade Nodekeep](upgrade.md).

Next: [upgrade](upgrade.md), in a terminal or from the interface, and [what to do when the web interface is down](break-glass.md).
