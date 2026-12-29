# Break glass: when Nodekeep is not available

Applications do not depend on Nodekeep. If it stops, they keep running, and Docker, Git, and restic work as usual. You need SSH or the console of the host, and root access.

Start here. It checks the socket, the agent, Docker, OpenBao, the configuration repository, and the baseline, and tells how to fix what is wrong:

```sh
sudo nodekeepctl doctor
```

`nodekeepctl` uses the socket of the agent. It needs neither the web interface, the OIDC provider, nor the network.

| Command | Shows |
| --- | --- |
| `sudo nodekeepctl status` | Resources of the host, and all containers |
| `sudo nodekeepctl audit` | What the agent has permitted and refused |
| `sudo nodekeepctl baseline check` | Where the host differs from its baseline |
| `journalctl -u nodekeep-agent` | Log and complete audit trail of the agent |

## The web interface does not open

```sh
cd /srv/nodekeep/platform/nodekeep
sudo docker compose ps
sudo docker compose logs --tail 50
sudo docker compose up -d
```

If the server is healthy, look at the proxy in the same way in `/srv/nodekeep/platform/traefik`. An expired certificate and a missing DNS record look like an outage too.

## Nobody can sign in

- **Pocket ID is down:** `cd /srv/nodekeep/platform/pocket-id && sudo docker compose up -d`.
- **The passkey is lost:** create a link that works once, and register a new passkey:

  ```sh
  sudo docker exec pocket-id /app/pocket-id one-time-access-token alex
  ```

- **The browser asks for a user and a password at `id.home.example.dev`:** the lock for the setup of Pocket ID is still there. [Install Nodekeep](install.md#3-openbao-sign-in-and-nodekeep) tells how to remove it.
- **Sign-in works, but administration is missing:** the user must be in the group `nodekeep-admins`, and sign in again.

## The agent does not answer

```sh
systemctl status nodekeep-agent.socket nodekeep-agent.service
sudo systemctl restart nodekeep-agent.socket nodekeep-agent.service
```

If it ends at once, the journal names the setting in `/etc/nodekeep/agent.env` that is wrong.

## Change an application without Nodekeep

The stacks are ordinary Compose projects:

```sh
cd /var/lib/nodekeep-agent/config/stacks/photos
sudo docker compose -p photos up -d
```

To return to an earlier state, revert the commit in your repository, and update the clone with `git pull`. Do not edit the clone: Nodekeep refuses to sync while it contains changes.

A stack with a [`secrets.yaml`](../../deploy/README.md#secrets-of-a-stack) needs one more step. Its services read a file below `/run/nodekeep/secrets`, which the agent writes on each apply, and which is gone after a reboot. Compose then stops with an error that names the file. The existing containers keep their variables, and `docker restart` works. To start the stack with Compose all the same, write the file yourself, as root and with the mode `0600`: one line `NAME='value'` for each entry of `secrets.yaml`.

## OpenBao is sealed

It unseals itself with `/srv/nodekeep/platform/openbao/secrets/unseal.key`.

```sh
sudo docker exec openbao bao status
cd /srv/nodekeep/platform/openbao && sudo docker compose restart
sudo docker compose logs --tail 50
```

If the key is missing, restore it from your offline copy, owned by 65532 and with mode `0400`. A new key cannot open the existing data, and neither can the recovery key.

If OpenBao runs but answers every request with an error, look at its audit log: it refuses requests that it cannot record. `/srv/nodekeep/data/openbao-audit` must belong to 65532, and have free space.

`setup.sh` revokes the root token. To get a new one, for example to replace the credentials of the agent after they have expired, use the recovery key:

```sh
sudo docker exec -it openbao bao operator generate-root -init
sudo docker exec -it openbao bao operator generate-root
sudo bash /srv/nodekeep/platform/openbao/setup.sh
```

## SSH or the firewall locks you out

Use the console of the host or its provider:

```sh
ufw disable
rm /etc/ssh/sshd_config.d/00-nodekeep.conf
systemctl try-reload-or-restart ssh
```

Correct `/etc/nodekeep/baseline/group_vars/all.yml` before you apply the baseline again, and `firewall.yaml` in the configuration repository before you apply the firewall again. Nodekeep does not turn the firewall on unless a rule permits SSH from every address.

## Do you suspect an intrusion?

1. Cut the connection between the server and the host. Applications keep running:

   ```sh
   sudo systemctl stop nodekeep-agent.socket nodekeep-agent.service
   ```

2. Compare both audit logs. The one of the agent is in the journal, which the server cannot change:

   ```sh
   sudo docker exec nodekeep-server /usr/local/bin/nodekeep-server --verify-audit
   sudo journalctl -u nodekeep-agent --grep '"msg":"audit"'
   ```

   The hash chain shows entries that were changed or removed in between. It does not show that the latest entries were cut off, or that someone has written the whole chain again, so compare it with the journal.
3. Replace the credentials that the server and the agent used: the secret ID (`openbao/setup.sh` creates a new one, and destroys all others), the deploy key, and the credentials of the backup repository. Tokens that OpenBao has issued before stay valid, so revoke them too. This affects everything that signs in with an AppRole, not only the agent:

   ```sh
   # As root, with a token that may revoke others:
   read -rsp 'Root token of OpenBao: ' BAO_TOKEN && export BAO_TOKEN
   docker exec -e BAO_TOKEN openbao bao token revoke -mode=path auth/approle/login
   ```

## Restore after a disaster

Install the same version on a new host with [`install.sh`](install.md), and stop the platform stacks. Restore `/srv/nodekeep/data` and your settings from the backup, and delete the lock `platform/traefik/dynamic/pocket-id-setup.yaml`, because Pocket ID has its accounts again. Copy `platform/openbao/secrets/unseal.key` and `platform/pocket-id/secrets/encryption_key` from your offline copies, because the backup does not contain them. They need the mode `0400` and the user of their container: 65532 for OpenBao, and `POCKET_ID_UID` in `platform.env` for Pocket ID, or 65532 without that setting. Start the stacks again, create new credentials for the agent with `openbao/setup.sh` as [described above](#openbao-is-sealed), and run `sudo nodekeepctl doctor`. Then clone the configuration repository, and apply its stacks.

Try this once before you need it.
