# Deployment guide

The agent runs on the host as a systemd service, and the server runs in a container. M1 has no installer yet, so these are manual steps.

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

## 2. OIDC provider

Register a client with the redirect URI `https://nodekeep.home.example.dev/auth/callback`, and enable PKCE. Put administrators into the group `nodekeep-admins`. Every other user who can sign in sees the launcher only.

## 3. Launcher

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

## 4. Server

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

Each flag has an environment variable with the prefix `NODEKEEP_`, for example `NODEKEEP_PUBLIC_URL` for `--public-url`. A flag takes precedence. `nodekeep-server --help` lists all of them.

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
| `--drain-delay` | `0s` | How long `/healthz` reports 503 before a shutdown; set it to the health check interval of the proxy |
