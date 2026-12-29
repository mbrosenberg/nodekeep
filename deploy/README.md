# Deployment guide

The agent runs on the host as a systemd service, and the server runs in a container. There is no installer yet, so these are manual steps.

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

## 3. OpenBao

Without this step, Nodekeep cannot manage secrets. It needs an OpenBao server that is initialized and unsealed, and a KV version 2 engine at `secret/`:

```sh
bao secrets enable -path=secret -version=2 kv
```

Create a policy for the agent. It permits no access to `secret/data/` for reading, so the agent cannot read a value:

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
bao write auth/approle/role/nodekeep token_policies=nodekeep token_ttl=1h secret_id_num_uses=0

sudo install -d -m 0700 /etc/nodekeep
sudo install -m 0600 /dev/null /etc/nodekeep/openbao-approle.json
printf '{"role_id":"%s","secret_id":"%s"}\n' \
  "$(bao read -field=role_id auth/approle/role/nodekeep/role-id)" \
  "$(bao write -f -field=secret_id auth/approle/role/nodekeep/secret-id)" |
  sudo tee /etc/nodekeep/openbao-approle.json >/dev/null
```

`--openbao-token-file` accepts a file with a token instead. The agent does not renew it, but reads the file again for each request. The file may also appear after the agent has started.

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

To connect over TCP instead, install the network drop-in from step 2 and use an `https://` address, or `http://` for `localhost`. `NODEKEEP_AGENT_OPENBAO_CA_FILE` names the certificate of a private authority.

Points to note:

- Nodekeep manages `secret/platform/<service>/<topic>` and `secret/apps/<app>/<topic>`. It ignores everything else.
- It does not put secrets into containers. To see which stacks use a secret, mention its path in their Compose file, for example in a comment or an `x-secrets` field.
- Changes require a step-up at the OIDC provider. The provider must support `prompt=login` and report `auth_time`.

## 4. OIDC provider

Register a client with the redirect URI `https://nodekeep.home.example.dev/auth/callback`, and enable PKCE. Put administrators into the group `nodekeep-admins`. Every other user who can sign in sees the launcher only.

## 5. Launcher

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
  ]
}
```

## 6. Server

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

Put a reverse proxy with TLS in front of port 8080. It must not buffer `/api/v1/events`, and it can use `/healthz` as its health check.

## Settings

Settings of the agent, besides `--allowed-uid`:

| Flag | Environment variable | Default | Purpose |
| --- | --- | --- | --- |
| `--config-repo` | `NODEKEEP_AGENT_CONFIG_REPO` | none | Absolute path of the local clone |
| `--config-branch` | `NODEKEEP_AGENT_CONFIG_BRANCH` | `main` | Branch with the desired state |
| `--openbao-addr` | `NODEKEEP_AGENT_OPENBAO_ADDR` | none | Address of OpenBao: `https://`, `http://localhost`, or `unix://` |
| `--openbao-approle-file` | `NODEKEEP_AGENT_OPENBAO_APPROLE_FILE` | none | JSON file with `role_id` and `secret_id` |
| `--openbao-token-file` | `NODEKEEP_AGENT_OPENBAO_TOKEN_FILE` | none | File with a token, instead of an AppRole |
| `--openbao-ca-file` | `NODEKEEP_AGENT_OPENBAO_CA_FILE` | none | Certificates to trust instead of those of the system |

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
| `--step-up-window` | `5m` | How long administrators may change secrets after a step-up |
| `--drain-delay` | `0s` | How long `/healthz` reports 503 before a shutdown; set it to the health check interval of the proxy |
