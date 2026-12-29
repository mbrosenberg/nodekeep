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

## Upgrade from the interface

From version 0.3.0 on, an administrator can start the upgrade in Nodekeep instead. The upgrade to that version itself runs in a terminal, as above.

Nodekeep shows the installed version next to the latest release. The agent asks GitHub for the latest release, which needs [network access](install.md#4-connect-the-configuration-repository). After a step-up, the agent starts the upgrade script with the version that you have chosen:

- The agent runs the script of the installed release, `/usr/local/share/nodekeep/upgrade.sh`, as root, in a systemd unit of its own, `nodekeep-self-upgrade`. The script works as above: it compares the checksum, makes the copy, and restores it if the new version does not become healthy.
- The agent accepts only a version that is newer than the installed one. To install another one, use a terminal.
- Nodekeep is away for about a minute, and the run that started the upgrade ends with the agent. Afterwards, Nodekeep shows whether the new version runs.
- The output of the script is in `/var/lib/nodekeep-agent/self-upgrade/upgrade.log`, until the next upgrade replaces it.
- Read the release notes first here too, and continue with [After](#after).

If Nodekeep says that the host cannot upgrade itself, it tells the reason, for example that the agent was installed without `install.sh`, or that someone other than root can change the script or its directory. To switch this off on purpose, enter `NODEKEEP_AGENT_UPGRADE_SCRIPT=` in `/etc/nodekeep/agent.env`, with nothing after the equals sign, and restart the agent.

## After

- Check the result with `sudo nodekeepctl doctor`.
- The script does not change your stacks. Compare them with the new reference, and take over what you need, such as newer images:

  ```sh
  diff -r /usr/local/share/nodekeep/platform /srv/nodekeep/platform
  ```

- It keeps systemd drop-ins that you have changed, and prints a warning.
- It replaces the systemd unit of the agent, but never `/etc/nodekeep/agent.env`, which takes precedence. The [settings](../../deploy/README.md#settings) list what is new.
- It replaces the playbook of the host baseline, but not `group_vars/all.yml`. Run `sudo nodekeepctl baseline check` to see what is new.
- The backup contains secrets, and is never deleted automatically. Remove it when you no longer need it.

## Secrets for stacks

From version 0.3.0 on, a stack can name the secrets that it needs in a `secrets.yaml`, and the agent writes them to a file in memory on each apply. The agent has to read the values for that, which its policy in OpenBao did not permit so far. Upgrades do not change the policy, so permit it once:

```sh
cd /srv/nodekeep/platform/openbao
diff /usr/local/share/nodekeep/platform/openbao/policies/nodekeep.hcl policies/nodekeep.hcl
sudo cp /usr/local/share/nodekeep/platform/openbao/policies/nodekeep.hcl policies/nodekeep.hcl
sudo bash setup.sh
```

The script asks for a root token; `docker exec -it openbao bao operator generate-root` creates one from the recovery key. It writes the policy again, replaces the credentials of the agent, and revokes the root token. If your OpenBao runs elsewhere, add `read` to the two `secret/data/` paths of the policy there, as the [deployment reference](../../deploy/README.md#3-openbao) shows.

**What this changes:** the agent can now read the values under `secret/platform/` and `secret/apps/`. It runs as root on the host of OpenBao and already writes these secrets, so the step adds little for someone who controls the agent. `nodekeep-server` still never receives a value. If you skip the step, everything works as before, and a stack with a `secrets.yaml` cannot be applied.

Copy the policy before you run `setup.sh` for any other reason too, such as new credentials after a year. The script writes the policy that lies next to it, and an old copy would take the permission away again.

## Move secrets from files to `secrets.yaml`

Many stacks get their secrets from an `.env` file: in a directory of the host that `NODEKEEP_ENV_FILE_DIR` permits, where somebody maintains it by hand, or in the configuration repository, where every clone contains the values. With a `secrets.yaml`, OpenBao is the only place that holds them. Move one stack at a time. The example is the stack `budget` with the file `/etc/nodekeep-env/budget.env`, and needs the step [above](#secrets-for-stacks).

1. **Store the secret.** In Nodekeep, create the secret `secret/apps/budget/database`, and enter each value under a key, for example `DB_PASSWORD`. A part of the platform uses `secret/platform/<stack>/<topic>` instead. A stack reads only the secrets below its own name. Enter a value without the quotation marks that the file may have around it. A value cannot be empty, contain a single quote or a line break, or end with a backslash.

2. **Add `secrets.yaml`.** Create `stacks/budget/secrets.yaml` in the configuration repository. It names each variable and where its value is, and never a value:

   ```yaml
   version: 1
   secrets:
     - env: DB_PASSWORD
       path: secret/apps/budget/database
   ```

   If the key in OpenBao has another name than the variable, add `key`.

3. **Add the `env_file` line.** In `stacks/budget/compose.yaml`, let each service that needs the variables name the file that the agent writes, in place of the old one:

   ```yaml
   services:
     web:
       env_file:
         - /run/nodekeep/secrets/budget/secrets.env
   ```

   Settings of the old file that are no secrets can move to `environment`. If you keep both files for now, put the new one last: a later file wins.

4. **Apply.** Commit and push both files, then sync and apply the stack in Nodekeep. The review shows the names of the variables. The agent reads the values and writes the file, and Compose starts the containers with it. Check that the application works.

5. **Delete the old file.** On the host, remove `/etc/nodekeep-env/budget.env`. When no stack uses the directory any more, remove `NODEKEEP_ENV_FILE_DIR` from `/etc/nodekeep/agent.env`, and restart the agent. If the file was in the repository, delete it with a commit, and **change the secrets that it contained**: they stay in the history of every clone.

Points to note:

- The variables reach the containers only. They do not replace `${NAME}` in the Compose file. If a setting is put together from a secret, such as the address of a database with its password, store the complete setting as the secret.
- Every service that names the file receives all variables of the stack.
- The file is in memory and gone after a reboot. The containers keep their variables, but `docker compose` cannot start the stack by hand until Nodekeep has applied it again; see [break glass](break-glass.md#change-an-application-without-nodekeep).
- A version before 0.3.0 ignores `secrets.yaml`, and does not write the file. Keep the old files until you are sure that you stay with the new version.
- The [deployment reference](../../deploy/README.md#secrets-of-a-stack) describes `secrets.yaml` completely, and the [example repository](../../deploy/examples/config-repo/) contains a stack that uses one.

## Network access, firewall, and control network

Version 0.3.0 adds settings to the agent. All have defaults, so an existing `agent.env` keeps working:

- **Lookups.** If the agent has network access, it now asks the registries of your images for newer tags, and GitHub for newer releases of Nodekeep. It sends no credentials, but these services see the address of the host, and a registry sees which images you ask about. `NODEKEEP_AGENT_IMAGE_UPDATE_CHECK=false` and `NODEKEEP_AGENT_RELEASE_CHECK=false` in `agent.env` switch that off.
- **Network drop-in.** The agent finds out that it has network access by asking the kernel for the network interfaces, which the new `network.conf` permits (`AF_NETLINK`). The upgrade replaces the drop-in unless you have changed it. If you have, add `AF_NETLINK` to its `RestrictAddressFamilies` line. Otherwise, the lookups stay off.
- **Image updates.** Taking over a newer tag in Nodekeep creates a commit, which the agent pushes. The deploy key or token of the clone needs write access for that. With one that can only read, the push fails, and nothing changes. See [Image updates](../../deploy/README.md#image-updates).
- **Control network.** Nodekeep reports the container of an application as not isolated if it is in the network of Nodekeep and Pocket ID. The agent expects that network to be `nodekeep-control`. If yours has another name, because you [adopted the host](adopt-existing-host.md#4-add-a-route), enter it as `NODEKEEP_AGENT_CONTROL_NETWORK` in `agent.env`. On an installation that has not [separated the networks](#separate-the-networks) yet, the check passes wrongly, because the applications share the network `platform` with Nodekeep. Separate them, or enter `platform` until then.
- **Firewall.** Nodekeep shows and manages the firewall only after you have installed a drop-in, which removes the sandbox of the agent; see [Install Nodekeep](install.md#6-optional-firewall).
- **Stacks.** `nodekeep.yaml` can tell what a stack is for. Without that, the name decides, so the file needs no change unless your reverse proxy, name server, or identity provider has another name than `traefik`, `coredns`, or `pocket-id`; see [Scope and role of a stack](../../deploy/README.md#scope-and-role-of-a-stack).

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
