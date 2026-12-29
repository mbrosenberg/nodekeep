# Adopt an existing host

Use `--adopt` if the host already runs Traefik, Pocket ID, OpenBao, or other containers. The installer then sets up only the agent and the Nodekeep server.

It **does not** stop, change, or delete any existing container, volume, network, or configuration file. It also leaves the Docker daemon alone. Its own files are in the [paths listed here](install.md#where-everything-is).

## 1. Look first

Download the installer from the `main` branch, read it, and run a dry run. You can also use `deploy/install.sh` from a [verified release archive](install.md#install-from-a-downloaded-archive). Without `--version`, the installer downloads and verifies the [latest release](https://github.com/mbrosenberg/nodekeep/releases/latest).

```sh
curl -fsSLO https://raw.githubusercontent.com/mbrosenberg/nodekeep/main/deploy/install.sh
less install.sh
bash install.sh --adopt --domain home.example.dev --dry-run
```

`--dry-run` works without root, but listing containers needs access to Docker, so you may have to use `sudo`. The output names the containers that it found, and the network that Nodekeep will join. That is the network of the running Traefik. If there are several, choose one with `--network`.

Every container in that network reaches Nodekeep without the reverse proxy, and can read the traffic between the two if it has the capability `NET_RAW`. A network for the reverse proxy and Nodekeep alone is safer. Name one that does not exist yet, and the installer creates it; [step 4](#4-add-a-route) connects Traefik:

```sh
bash install.sh --adopt --domain home.example.dev --network nodekeep-control --dry-run
```

## 2. Create the OIDC client

Create a public client with PKCE and the callback URL `https://nodekeep.home.example.dev/auth/callback` at your provider, and put administrators into the group `nodekeep-admins`. The provider must support `prompt=login` and report `auth_time`, which Nodekeep needs for the step-up.

## 3. Install

```sh
sudo bash install.sh --adopt --domain home.example.dev \
  --oidc-issuer https://id.home.example.dev --oidc-client-id CLIENT_ID
```

## 4. Add a route

Route `nodekeep.home.example.dev` to `http://nodekeep-server:8080`. For the file provider of Traefik, [`platform.yaml`](../../deploy/platform/traefik/dynamic/platform.yaml) is an example. For labels, or a reverse proxy that is not a container, add a file `/srv/nodekeep/platform/nodekeep/compose.override.yaml`, which upgrades keep:

```yaml
services:
  nodekeep:
    ports:
      - "127.0.0.1:8080:8080"
```

If Nodekeep has a network of its own, connect the reverse proxy to it, and add the network to the Compose file of the proxy, so that it stays connected:

```sh
sudo docker network connect nodekeep-control traefik
```

The reverse proxy must not buffer `/api/v1/events`.

## 5. Connect what exists

Each of these is optional. Unless the table says otherwise, edit `/etc/nodekeep/agent.env`, and restart the agent with `sudo systemctl restart nodekeep-agent`.

| To show | Do this |
| --- | --- |
| Secrets | Give the agent [a socket, a policy, and an AppRole](../../deploy/README.md#3-openbao) in your OpenBao |
| Expiry of the certificate | Name the `acme.json` of your Traefik as `NODEKEEP_AGENT_CERTIFICATE_FILE` |
| Backups | Name your [restic repository](../../deploy/README.md#5-backups) |
| Links to OpenBao, Pocket ID, and Traefik | Add [`adminLinks`](../../deploy/README.md#11-launcher) to `launcher.json`, and restart the server |
| Drift of your stacks | [Connect the configuration repository](install.md#4-connect-the-configuration-repository) |

Take over stacks one at a time: copy the Compose file to `stacks/NAME/`, where NAME is the existing project name (`docker compose ls`), and look at the differences under **Apps**. Nothing changes before you apply it. Relative paths of volumes are the usual trap: they now start at the clone, so use absolute paths. Named volumes stay the same as long as the project name does.

If a stack reads an `.env` file outside the clone, Nodekeep reports that `env_file` leads out of the configuration repository. Leave such files where they are if they contain secrets, and permit their directory in `/etc/nodekeep/agent.env`:

```sh
NODEKEEP_ENV_FILE_DIR=/etc/nodekeep-env
```

Name the files by their absolute path, as in `env_file: /etc/nodekeep-env/photos.env`. No other setting of a stack may use the directory or one above it, so choose one that contains nothing else, and that no stack mounts from above, for example with `/:/host`. The files must be readable for root as their owner or for everyone, and cannot be in `/home`. The [deployment reference](../../deploy/README.md#environment-files-of-the-host) has the details.

## 6. The host baseline

`--enable-baseline` installs the playbook, but does not run it. Always check before you apply it on a host that is in use:

```sh
sudo nodekeepctl baseline check
```

- The firewall denies incoming connections except SSH, 80, and 443. Add other ports to `firewall_allowed_ports` first. Existing rules stay, and a port of SSH that has a rule already, for example with a limit or for certain networks, gets no other one. If SSH depends on a rule without a port, such as `ufw allow in on wg0`, set `firewall_allow_ssh: false`.
- Docker gets log limits. Your other settings in `/etc/docker/daemon.json` stay, except the ones named in [the defaults](../../deploy/ansible/roles/docker_host/defaults/main.yml). Applying them restarts Docker. If `docker.service` passes one of these settings to `dockerd` as an argument, the playbook reports that and changes nothing, because Docker would not start.
- Enter the names of your containers as `nodekeep_agent_openbao_container` and `nodekeep_agent_server_container`, or an empty name to skip those controls. `nodekeep_agent_backup_timer` names your own backup timer.

## Replace a manual installation

If you started `nodekeep-server` yourself with `docker run`, the installer stops, because it cannot know where the data is. Move it as follows. The database keeps its history and sessions:

```sh
docker stop nodekeep-server
docker rename nodekeep-server nodekeep-server-old
sudo install -d -m 0700 -o 65532 -g 65532 /srv/nodekeep/data/nodekeep
sudo docker cp nodekeep-server-old:/var/lib/nodekeep/. /srv/nodekeep/data/nodekeep/
sudo chown -R 65532:65532 /srv/nodekeep/data/nodekeep
```

Then install with `--adopt`, and copy your `launcher.json` to `/srv/nodekeep/platform/nodekeep/`. The installer keeps `/etc/nodekeep/agent.env`, but replaces the systemd units, so move changes of yours to a drop-in first. When everything works, delete the old container with `docker rm nodekeep-server-old`.

## Undo it

```sh
cd /srv/nodekeep/platform/nodekeep && sudo docker compose down
sudo systemctl disable --now nodekeep-agent.socket nodekeep-agent.service
```

Everything else keeps running. The files of Nodekeep remain in the paths above until you delete them.
