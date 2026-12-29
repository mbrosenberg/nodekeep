# Upgrade Nodekeep

`upgrade.sh` replaces the agent, `nodekeepctl`, the systemd units, and the server. It works on hosts that `install.sh` has set up. For a manual installation, see [Adopt an existing host](adopt-existing-host.md#replace-a-manual-installation).

## Before

- Read the [release notes](https://github.com/mbrosenberg/nodekeep/releases).
- Wait until no run is in progress. The upgrade restarts the agent, which ends them.

## Upgrade

Download the script from the `main` branch, and read it before you run it as root. Without `--version`, it downloads the [latest release](https://github.com/mbrosenberg/nodekeep/releases/latest) and verifies its SHA-256 checksum.

```sh
curl -fsSLO https://raw.githubusercontent.com/mbrosenberg/nodekeep/main/deploy/upgrade.sh
less upgrade.sh
bash upgrade.sh --dry-run
sudo bash upgrade.sh
```

If you [downloaded and verified a release archive](install.md#install-from-a-downloaded-archive), you can use the script inside it instead, in the same shell:

```sh
sudo bash nodekeep-release/deploy/upgrade.sh --archive "$archive" --checksums checksums.txt
```

`--version VERSION` selects a version, and `--archive FILE --checksums FILE` installs without a download. The script then:

1. downloads the release and compares its SHA-256 checksum,
2. stops the server, and copies the database, programs, units, and settings to `/var/backups/nodekeep/`,
3. installs the new version, builds its image, and restarts both parts,
4. waits until the agent and the server are healthy.

Nodekeep is away for about a minute. Applications, Traefik, Pocket ID, and OpenBao keep running.

**If anything fails after step 2, the script restores the copy** and starts the previous version again. The database of the failed attempt stays in the backup as `data-VERSION`.

## After

- Check the result with `sudo nodekeepctl doctor`.
- The script does not change your stacks. Compare them with the new reference, and take over what you need, such as newer images:

  ```sh
  diff -r /usr/local/share/nodekeep/platform /srv/nodekeep/platform
  ```

- It keeps systemd drop-ins that you have changed, and prints a warning.
- It replaces the playbook of the host baseline, but not `group_vars/all.yml`. Run `sudo nodekeepctl baseline check` to see what is new.
- The backup contains secrets, and is never deleted automatically. Remove it when you no longer need it.

## Separate the networks

Older installations have Traefik, Nodekeep, Pocket ID, and all applications in one Docker network, `platform`. An application that someone has taken over can then talk to Nodekeep and Pocket ID without the reverse proxy, and read their traffic, which has no TLS. New installations keep Nodekeep and Pocket ID in a network of their own, `nodekeep-control`. Upgrades leave the stacks as they are, so move them once. `upgrade.sh` tells you if this is still to do:

```sh
cd /srv/nodekeep/platform
sudo docker network create nodekeep-control
for stack in traefik pocket-id nodekeep; do
  diff /usr/local/share/nodekeep/platform/$stack/compose.yaml $stack/compose.yaml
done
```

Take over the differences, or copy the three files if you have not changed yours. Then start the stacks again, Traefik first. Nodekeep and Pocket ID are away for a moment:

```sh
for stack in traefik pocket-id nodekeep; do (cd $stack && sudo docker compose up -d); done
sudo nodekeepctl doctor
```

Points to note:

- Leave `POCKET_ID_UID` out of `platform.env`. Pocket ID then keeps the user that owns its data. New installations give it a user of its own.
- To let Pocket ID believe the forwarded headers of Traefik only, enter the subnet of the new network in `platform.env`: `docker network inspect nodekeep-control` shows it, and `platform.env.example` describes `POCKET_ID_TRUST_PROXY`.
- On a host that you have adopted, Nodekeep must share a network with your reverse proxy. Enter that network as `CONTROL_NETWORK` in `platform.env` before you copy `nodekeep/compose.yaml`; [Adopt an existing host](adopt-existing-host.md#4-add-a-route) tells how to give the two a network of their own.
- Every application in the network `platform` needs `cap_drop: [ALL]`; see [Install Nodekeep](install.md#4-connect-the-configuration-repository).

## Audit log and credentials of OpenBao

New installations let OpenBao record every request in `/srv/nodekeep/data/openbao-audit/audit.log`, and give the credentials of the agent an end. To get both on an older installation:

```sh
cd /srv/nodekeep/platform/openbao
diff -r /usr/local/share/nodekeep/platform/openbao .
sudo install -d -m 0700 -o 65532 -g 65532 /srv/nodekeep/data/openbao-audit
```

Take over the `audit` block of `openbao.hcl`, the volume in `compose.yaml`, and `setup.sh`. Then run `sudo docker compose up -d`, and `sudo bash setup.sh` with a root token; `docker exec -it openbao bao operator generate-root` creates one from the recovery key. The [deployment reference](../../deploy/README.md#3-openbao) describes what the script does.

Check your backups as well: `upgrade.sh` warns if `NODEKEEP_AGENT_BACKUP_PATHS` contains the key that unseals OpenBao. See [Where everything is](install.md#where-everything-is).

## Return to an older version

An older version cannot open a database that a newer one has changed, so it needs the backup from before the upgrade. Everything that happened since is lost from the history; applications and secrets are not affected.

```sh
backup=/var/backups/nodekeep/20260101T000000Z-1.0.0   # choose yours
cd /srv/nodekeep/platform/nodekeep
sudo docker compose stop
sudo mv /srv/nodekeep/data/nodekeep /srv/nodekeep/data/nodekeep-newer
sudo cp -a "$backup/data" /srv/nodekeep/data/nodekeep
sudo install -m 0755 "$backup"/programs/* /usr/local/bin/
sudo cp -a "$backup/units/." /etc/systemd/system/
sudo mv /usr/local/share/nodekeep /usr/local/share/nodekeep-newer
sudo cp -a "$backup/share" /usr/local/share/nodekeep
sudo cp -a "$backup/platform.env" /srv/nodekeep/platform/platform.env
sudo systemctl daemon-reload
sudo systemctl restart nodekeep-agent.socket nodekeep-agent.service
sudo docker compose up -d
```

The image of the older version must still exist: `docker image ls nodekeep-server`. If it was deleted, run `install.sh --version` with the older version at the end.
