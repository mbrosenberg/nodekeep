# Upgrade Nodekeep

`upgrade.sh` replaces the agent, `nodekeepctl`, the systemd units, and the server. It works on hosts that `install.sh` has set up. For a manual installation, see [Adopt an existing host](adopt-existing-host.md#replace-a-manual-installation).

## Before

- Read the [release notes](https://github.com/mbrosenberg/nodekeep/releases).
- Wait until no run is in progress. The upgrade restarts the agent, which ends them.

## Upgrade

```sh
base=https://github.com/mbrosenberg/nodekeep/releases/latest/download
curl -fsSLO "$base/upgrade.sh" -O "$base/checksums.txt"
sha256sum --check --ignore-missing checksums.txt
bash upgrade.sh --dry-run
sudo bash upgrade.sh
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
