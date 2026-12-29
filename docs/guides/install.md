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
- A domain. Passkeys and secure cookies require HTTPS, so an IP address is not enough.
- One way for Let's Encrypt to verify the domain:
  - **Port 443 is reachable from the internet.** This is the default.
  - **The DNS provider has an API.** Use `--acme-dns-provider` with a [provider that Traefik supports](https://doc.traefik.io/traefik/https/acme/#providers). The host can stay private.

## 1. Run the installer

Download the script and its checksum from the [latest release](https://github.com/mbrosenberg/nodekeep/releases/latest), and read it before you run it as root:

```sh
base=https://github.com/mbrosenberg/nodekeep/releases/latest/download
curl -fsSLO "$base/install.sh" -O "$base/checksums.txt"
sha256sum --check --ignore-missing checksums.txt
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

The script ends with a list of the remaining steps. It is safe to run it again, for example after an error: it never replaces settings, keys, or data. To change a setting later, edit `/srv/nodekeep/platform/platform.env`: the script stops if an option differs from that file.

If there is no release yet, build the archive yourself with [GoReleaser](https://goreleaser.com/), and pass `dist/nodekeep_*_linux_*.tar.gz` and `dist/checksums.txt` to `deploy/install.sh`:

```sh
goreleaser release --snapshot --clean --skip=sbom
```

## 2. Name resolution

`nodekeep.home.example.dev` and `id.home.example.dev` must lead to the host. Either create records at your DNS provider, or enter the address of the host as the DNS server in your router, so that CoreDNS answers.

CoreDNS answers private networks only. If the host has a public address, use `--skip-dns`.

## 3. OpenBao, sign-in, and Nodekeep

1. Initialize OpenBao. Store the recovery key and the root token offline:

   ```sh
   sudo docker exec -it openbao bao operator init -recovery-shares=1 -recovery-threshold=1
   sudo /srv/nodekeep/platform/openbao/setup.sh
   ```

   The second command asks for the root token, and creates the engine, the policy, and the credentials of the agent. It then offers to revoke the root token, which Nodekeep does not need.

2. **Copy these keys to a safe place outside of the host.** Without them, the backups of both services are useless:

   ```text
   /srv/nodekeep/platform/openbao/secrets/unseal.key
   /srv/nodekeep/platform/pocket-id/secrets/encryption_key
   ```

3. Open `https://id.home.example.dev/setup`, and create your account with a passkey. Do this at once: whoever comes first becomes the administrator of Pocket ID.
4. Create the group `nodekeep-admins`, and add yourself. Everyone else who can sign in sees the launcher only.
5. Create an OIDC client: public, with PKCE, and with the callback URL `https://nodekeep.home.example.dev/auth/callback`.
6. Enter its ID as `NODEKEEP_OIDC_CLIENT_ID` in `/srv/nodekeep/platform/platform.env`, and start Nodekeep:

   ```sh
   cd /srv/nodekeep/platform/nodekeep && sudo docker compose up -d
   ```

`sudo nodekeepctl doctor` checks the parts that the agent needs, and tells how to fix what is wrong.

## 4. Connect the configuration repository

Applications live in a private Git repository of yours. Copy [`deploy/examples/config-repo`](../../deploy/examples/config-repo/) as a start, and push it to your Git server. Then clone it on the host, with a deploy key or token that can only read:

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

Add a file to `/srv/nodekeep/platform/traefik/dynamic/` for each application that Traefik should serve, and an entry to `/srv/nodekeep/platform/nodekeep/launcher.json` for the launcher. The [deployment reference](../../deploy/README.md) covers SSH remotes, scans, backups, and updates.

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
- Expect a restart of Docker, and therefore of all containers.
- **Ports that Docker publishes bypass UFW.** Publish a port on `127.0.0.1` unless everyone may use it.

Your settings belong in `all.yml`. Upgrades replace the other files.

## Where everything is

| Path | Content |
| --- | --- |
| `/etc/nodekeep/agent.env` | Settings of the agent |
| `/etc/nodekeep/baseline/` | Playbook, with `--enable-baseline` |
| `/srv/nodekeep/platform/` | Compose files, `platform.env`, and keys |
| `/srv/nodekeep/data/` | Data of the stacks |
| `/var/lib/nodekeep-agent/` | Configuration repository |
| `/usr/local/share/nodekeep/` | Files of the installed release, for reference |

Back up `/etc/nodekeep` and `/srv/nodekeep` with [restic](../../deploy/README.md#5-backups).

Next: [upgrade](upgrade.md), and [what to do when the web interface is down](break-glass.md).
