# Install Nodekeep

Nodekeep runs on Debian 13 with a 64-bit processor (arm64 or amd64), such as a Raspberry Pi 4 or 5 with 2 GB of memory. Use a new system: Nodekeep takes over Docker, DNS, the firewall, and the ports 80 and 443. There is no way to remove it other than to install Debian again.

Nodekeep cannot take over a node with a version before 1.1. Install it on a new system, and add your apps there.

## Before you start

1. **A domain.** Passkeys need a real domain with HTTPS. The one that you choose, such as `home.example.dev`, is the address of Nodekeep. Each app gets a name below it, such as `photos.home.example.dev`. At home, all of these names lead to the node, so do not choose a domain that already has a website or a mail server.
2. **A way to get a certificate.** Choose one:

   | Method | What you need | Good for |
   | --- | --- | --- |
   | `dns` | An API token of your DNS provider: Cloudflare, DigitalOcean, DuckDNS, Gandi, Hetzner, Infomaniak, or Njalla | Nodes that nobody reaches from the internet. Recommended. |
   | `https` | Port 443 of your router leads to the node | Domains at any other provider |
   | `own` | You install the authority of the node on each device | Tests |

3. **A fixed address.** Let your router always give the node the same address. You can also set a fixed one later, under Nodes, System.

## Install

Run this on the node:

```bash
curl -fsSLO https://github.com/mbrosenberg/nodekeep/releases/latest/download/install.sh
```

```bash
sudo bash install.sh
```

The script compares the checksum of the release, which detects a damaged download. To know who has built it, [check it by hand](#check-a-release-by-hand) before. The script installs three programs and one service, and starts the setup. The setup asks for the domain and the certificate. It then installs Docker and the platform, and ends with a link. If it stops, run `sudo nodekeepctl setup` again: it continues where it stopped.

To answer the questions in advance, for example in a script:

```bash
sudo bash install.sh -- --domain home.example.dev --name "Alex Example" --certificate dns --email alex@example.com --dns-provider cloudflare --dns-token-file /root/dns-token
```

## Use it at home

Set the address of the node as the DNS server in your router. All devices then find `home.example.dev`. Without that, add these records at your DNS provider, both with the address of the node at home: `home.example.dev` and `*.home.example.dev`.

Open the link from the end of the setup, and add a passkey. It works once, for 24 hours. From then on, you sign in at `https://home.example.dev`.

## Add your apps

Under Apps, `Add app` offers popular software that works at once. It also takes a repository on GitHub, an image, or a Compose file. [Apps](apps.md) says what a good one looks like, and how it gets its secrets.

## Let others in

Under People, add everyone who uses your apps, and choose their groups. Nodekeep shows a link and a QR code for the first passkey. The address of an app says which groups can open it, and Nodekeep asks for a sign-in in front of it. [Apps](apps.md) explains how an app learns who the visitor is.

Everyone finds their apps at `https://home.example.dev`. Only administrators see more there.

## Reach it from anywhere

Under **Network → VPN**, `Turn on` lets your own devices reach Nodekeep and your apps when you are not at home. Your router needs no open port. Nodekeep uses [Tailscale](https://tailscale.com) for it. You need an account there, and a free one is enough.

1. **Sign the node in.** Nodekeep installs Tailscale, and shows a link and a QR code. Open it, and sign in at Tailscale.
2. **Do two steps at Tailscale.** The page VPN names them, with links and the values to enter: allow the route to the node, and let your devices ask the node for the names of your apps. Each one goes away once it is done. Nobody needs the second one if your DNS provider has the records with the address at home.
3. **Add your devices.** [Install Tailscale](https://tailscale.com/download) on each one, and sign in there. A device with Linux also needs `sudo tailscale set --accept-routes` once.

The node has to sign in again from time to time, usually after 180 days. The page says when, Nodekeep sends a message before, and `Renew` does it. If you do not want that for the node, choose "Disable key expiry" for it at Tailscale.

If the node gets another address at home, do both steps at Tailscale again.

If you have installed Tailscale on the node yourself, `Take over` keeps its account and its routes. `Turn off` keeps the node signed in until its sign-in ends, and `Remove` signs it out and removes Tailscale.

## Reach it from the internet

Others can open an app without a VPN if you want that.


An app is reachable from the internet once three things are true:

1. **Its address allows it.** Turn on "Reachable from the internet" for the address under **Network → Addresses**.
2. **Your router forwards port 443** (TCP) to the node. Nodekeep cannot do this for you.
3. **The name leads to your router.** Under **Network**, at **Domain and certificate**, Nodekeep can keep this record current at Cloudflare. At any other provider, add an A record for `*.home.example.dev` with the public address of your router. If you also open Nodekeep itself from the internet, or if the certificate comes over `https`, `home.example.dev` needs one too.

Everything else stays at home, also when somebody knows its name, and also when a tunnel leads to it. If you use a tunnel instead of the port in your router, only the first step is for you. [Apps](apps.md#at-home-or-from-the-internet) says more.

Turn the firewall on as well. Whoever guesses passwords or looks for gaps from the internet is then blocked for a day. **Network → Firewall** shows them at the end of **Rules**, with `Unblock` in case it was one of you. Behind the proxy of Cloudflare, nobody is blocked, because all visitors have its address. If another proxy stands between the internet and your router, add a rule that allows its address, so that it is never blocked. All its visitors then share one limit of requests.

## Set up backups

Under **Backups**, press `Add place` and choose where they go. A folder of the node is the simplest place, and brings back what somebody deletes or breaks. If the disk of the node breaks, only backups on another disk help, and only a place outside of your home survives a fire or a thief.

Nodekeep encrypts the backups with a key that it has made itself, and then shows this **recovery key**. Keep it somewhere else than on this node, for example in a password manager or on paper. Nobody can open the backups without it, not even you. The page Backups shows it again, under How it is set up.

Press `Add place` again for a second one, to have both: for example, a folder of the node to go back quickly, and a bucket or a server somewhere else for the day on which the node is gone. Nodekeep copies every backup there, and catches up if the place was not there for a while. If the first place breaks, `Swap places` uses the second one in its place.

**Data** on the page of an app shows its last 30 nights, its backups, and whether a test could restore one. A switch at each volume leaves it out of the next backups, such as one with films that you have elsewhere. The page Backups shows the nights of all apps, and what has failed. To bring something back, press `Restore` next to an app there. It brings back the whole app, next to the running one or in its place. `Show files` shows what is in the backup, to restore or download a single file, a folder, or a volume.

If the power fails in the middle of that, Nodekeep brings back the data of before when the node runs again, and starts the app. If the disk with the backups is not there, the app stays stopped and says so. Connect the disk, and press `Try again`, or wait: Nodekeep tries it again by itself.

A backup does not depend on the disk on which an app has its data. If you have [moved the data](#move-data-to-another-disk) since then, `Restore` brings the files to where the app has them now. On a new node without that disk, they are where `compose.yaml` says.

Of PostgreSQL, MariaDB, and MySQL, a backup also has a file with everything as SQL. You need it only to take the data to another server: download it, and read it into a database there with the tools of that database. Nodekeep restores the files of the database, and does not read this one. For a newer major version of PostgreSQL, you do not need it either: [Nodekeep moves the data](apps.md#a-newer-major-version-of-a-database).

If you want nobody who breaks into the node to be able to delete the backups, use a [REST server of restic](https://github.com/restic/rest-server) with `--append-only`. It keeps all backups, so make space there from time to time.

## Get messages

Under Settings, choose whether Nodekeep reaches you on the phone, by email, or both. For the phone, install the app [ntfy](https://ntfy.sh), and subscribe to the address that Nodekeep shows. For emails, enter a mail server under Settings, Email. Your apps can [send emails](apps.md#emails) with the same one. `Test` sends a message. The page lists what Nodekeep tells you about, such as `Updates` for new versions of your apps, and you can turn off each kind. Leave `Hardware` on: a disk often says that it fails some days before it does.

If a message says that somebody has signed in from a new device, open it. The page of the person shows all devices that are signed in:

- **It was you:** press `That was me`. Nodekeep then knows the device. A browser that has deleted its cookies is new too.
- **It was not you:** press `Sign out`. Whoever it was has a passkey, so remove each one that you do not know from the same page. If you are not sure, remove all of them but the one that you have at hand, and press `Sign out everywhere`.

If a message says that somebody has turned on the terminal of the node, and it was not you, open it and press `Turn off`. Then sign out all devices of that person, and look at the recording to see what has happened.

A node that is down cannot say so. For that, let a service somewhere else wait for its **sign of life**: make a check at [Healthchecks.io](https://healthchecks.io), a push monitor in an [Uptime Kuma](https://uptime.kuma.pet) that runs on another machine, or anything else that takes a GET request. Enter its address under Settings, Sign of life. Nodekeep calls it every 5 minutes, and once when you save, so a wrong address fails at once. Tell the service to expect a call every 5 minutes, and to wait 10 more before it calls you, because a restart of the node takes a moment too. If you empty the field, the calls stop. Turn off the check at the service then as well.

## Update Nodekeep

Nodekeep looks for a new version every hour. The overview says when there is one, and `Update` installs it. To look at once, press `Check` under **Nodes → Platform**. If the new version does not work on your node, the old one comes back by itself. Your apps go on meanwhile.

Nodekeep installs a version only if this repository has built it, which its signature proves. If it cannot check that, it installs nothing, and says why. Look then whether the node reaches the internet, and whether its clock is right. If it still does not work, or if the release has no right signature, check it by hand.

### Check a release by hand

You need the [command line of GitHub](https://cli.github.com), on the node or on another computer. No account is necessary. Download the files of the version, here for a Raspberry Pi. For a PC, write `amd64`.

```bash
version=1.18.0 architecture=arm64
for file in install.sh checksums.txt nodekeep.sigstore.json "nodekeep_${version}_linux_$architecture.tar.gz"; do
  curl -fsSLO "https://github.com/mbrosenberg/nodekeep/releases/download/v$version/$file"
done
```

Then check who has built the installer and the archive, and whether they are from this version:

```bash
for file in install.sh "nodekeep_${version}_linux_$architecture.tar.gz"; do
  gh attestation verify "$file" --bundle nodekeep.sigstore.json --repo mbrosenberg/nodekeep \
    --signer-workflow mbrosenberg/nodekeep/.github/workflows/release.yml --format json --jq ".[].verificationResult
      | select(.signature.certificate.sourceRepositoryRef | IN(\"refs/heads/main\", \"refs/tags/v$version\"))
      | .statement.subject[].name | select(. == \"nodekeep_${version}_linux_$architecture.tar.gz\") | \"$file is right\""
done
```

Only if it says `is right` for both files, install them on the node:

```bash
sudo bash install.sh --archive "nodekeep_${version}_linux_$architecture.tar.gz" --checksums checksums.txt
```

This also works over the version that runs. Press Enter when the installer asks for the domain, so that the node keeps its settings.

If it does not say so, do not install anything, and [report it](../SECURITY.md#reporting-a-vulnerability).

## Move to another node, or replace a broken one

Install Debian 13 on the new one, and run:

```bash
curl -fsSLO https://github.com/mbrosenberg/nodekeep/releases/latest/download/install.sh
```

```bash
sudo bash install.sh --restore
```

It asks where the backups are, and for the recovery key. Then it brings back everything: settings, people with their passkeys, secrets, and all apps with their data. If it stops before the end, for example because the power fails, run `sudo nodekeepctl restore` with the same recovery key. It goes on where it stopped. Turn off the old node before. If the new one has another address at home, change it in your router too, where it is the DNS server and the target of port 443.

Only the VPN does not come back, because the old node has its sign-in. Turn it on again, do the two steps at Tailscale, and remove the old node there.

## Find something

Press Ctrl K, or `Search` on a phone, and type a part of a name. The search finds pages, apps, containers, addresses, secrets, people, vulnerabilities, and more. It also leads to logs, and does what the buttons do: `restart photos` offers `Restart Photos`.

A log begins with its last lines. `Find in the log` looks through everything that the node still has of it, also through what the page does not show. `Download` saves the lines that you see.

## Look after the node

Nodes shows how busy and how hot the node is, over a day, a week, or a month. `Scan`, `Restart`, and `Shut down` are in the menu beside its name. Only the power button brings the node back after `Shut down`. The rest has a tab:

- **Platform** has what your apps need: Nodekeep itself, and the services for secrets, names, people, and addresses. Each has its own `Update`, `Restart`, and log.
- **Services** has the programs of Debian, see [Remove a service that you do not need](#remove-a-service-that-you-do-not-need).
- **Security** has the patches and the vulnerabilities of the node, and how well Debian is protected.
- **System** changes the name, the time zone, and the address, and has the keys for SSH.
- **Log** is the log of the node, and **Terminal** is a [shell](#terminal) on it.

The Overview has a line for each part of Nodekeep, which says how that part is, with the button that helps if something is not right. The menu has the same signs: a red square is something that does not work or is dangerous now, and an orange triangle is something to look at soon. The line of Storage tells of a disk that is about to fail or nearly full. That of Nodes tells of heat, too little memory, a weak power supply, or a service that has failed. Above the lines is the last day: how busy the node was, and what happened at the same time.

Storage, Disks shows the health of the disks, and what uses the space. `Clean up` frees what nobody needs: old images, what builds have left, downloads of installed packages, and old parts of the log. The page says before how much that is. If a disk is about to fail, [move its data](#move-data-to-another-disk) to another one, or make a backup if it is the disk of the system. Then replace it. Its serial number is there too, and is printed on the disk.

### Remove a service that you do not need

Debian comes with programs that may have nothing to do on your node, such as one for printers. Each of them can have vulnerabilities, and some wait for other devices in your network. Nodekeep looks who needs each service: an app, a shared folder, a printer, a paired device, a task, or another service. Under **Nodes → Services**, open one to see what it is, who needs it, what it listens on, and what `Remove` would do.

- **Not needed here** means that Nodekeep has looked everywhere, and nobody uses it. `Remove` removes its package with those that only it needs.
- **Unknown** means that Nodekeep cannot find out. You can stop such a service, and see whether something is missing.
- **Not checked** means that a check did not work this time, for example because Docker does not answer. Leave the service as it is, and look again later.
- **In use** and **Needed** services stay.

Nodekeep keeps the packages and settings of a removed service for 30 days. Until then, `Undo` brings it back as it was, also without the internet. `Restore` below the list does the same. If a part of Debian that it needs has got a patch since and the node is offline, that part goes back to the older version too. The run then tells you to apply the patch again.

### Terminal

For what no page does, `Turn on` under **Nodes → Terminal** opens a shell of root in the browser. You can change and delete everything there, also Nodekeep itself, and there is no `Undo`.

- It is off until somebody turns it on, and turns itself off after 30 minutes. It also turns off with `Turn off`, when you sign out, and when Nodekeep or the node restarts. The shell ends with it, and also half a minute after you leave the page, together with what you have started there.
- Only administrators can open it, and only at home or in the VPN. Whoever comes from the internet, through a tunnel, or from a container sees why it does not open.
- If [messages](#get-messages) are on, one says who has turned it on, and from where. Another one comes if the same person then uses it on another device.
- Nodekeep records what you see, for one year. All recordings together take at most 200 MB, so the oldest ones can go earlier. `Show` opens a recording, to read or to play. A password that does not appear while you type it is not in there. What a command prints is, so do not show a secret.

A program that runs for longer than that belongs into a [playbook](playbooks.md) or into a service of Debian.

## Add a disk

Connect the disk, and open **Storage → Disks**. The new disk is in the list. Choose `Use disk`, give it a name such as `media`, and decide what happens to its files:

- **Erase it** makes one new partition with an empty file system. Nobody can bring back what was on the disk. The form names what is on it, and its serial number. Compare that with the one on the disk before you press `Use disk`.
- **Keep what is on it** uses a partition as it is. This works with ext4, btrfs, xfs, and exFAT. exFAT does not know who owns a file, so an app that needs its own user cannot write there. For NTFS, copy the files to another disk first.

ext4 is the right file system for most disks. The disk is then at `/srv/media`, also after each restart of the node. [Files](apps.md#files) shows what is on it. [An app uses a folder of it](apps.md#use-another-disk), and the backups can go to it too. Give them a folder of their own, which no app may change. If an app has files on the same disk, choose a second place for the backups: a broken disk takes both with it.

Nodekeep never offers the disk with the system, one that holds the backups or a volume, one with something mounted, or one that belongs to a RAID, LVM, ZFS, or an encrypted disk. The list says why. This also holds for a disk that was a part of such a group before. If you do not need what is on it, erase the marks of the group in the [terminal](#terminal) with `wipefs`.

If a disk is missing, Nodekeep sends a message, and stops the apps with files on it. They do not start with an empty folder, and nothing is written to the disk of the system instead. Connect the disk again. Nodekeep mounts it, and starts the apps. After a power failure, the node may check the files on a large disk first, which can take hours. The list says so.

If the node cannot mount a disk although it is connected, its file system is damaged. `Fix` repairs what it can, and mounts the disk. This can lose the damaged files. If the disk has the only copy of something, copy the whole disk first.

**To replace a disk** that is gone for good, connect a new one, choose `Use disk`, and give it the name of the missing one. The apps stay stopped, so that none of them takes its files for deleted. Restore their backups. If you have copied the files to the new disk yourself, start the apps instead. If Nodekeep still has [an old copy](#move-data-to-another-disk) of the data of an app, the list offers `Go back` as well.

`Remove` takes a disk out of use, once no app and no backup needs it. Until then, the list offers `Move data`. Its files stay on it, also what Nodekeep keeps there after you have removed it from an app. Remove a disk before you disconnect it.

If a USB disk does not appear at all, look under **Security → Hardening** for `No USB disks`. This rule keeps them out.

## Move data to another disk

Under **Storage → Disks**, `Move data` brings the data of apps from one disk to another. Choose the apps and a disk in use, or the disk of the system. The page says how much it is, how long it takes, and when the apps do not answer.

All volumes of an app move, and the folders below `/srv` that only this app uses. The page names what stays, and why. You do not have to change `compose.yaml`: Nodekeep remembers where the data is. The page Storage shows it.

1. Nodekeep checks the space. It leaves some of it free for everything else on the disk.
2. It backs up the apps, if there is a place for backups. If the last backup of an app has failed, it makes none, and the page says so.
3. It copies the data while the apps run. This can take hours for a large disk, and there is no limit. Other apps can be updated and backed up meanwhile. Nobody can change the files of these apps under Storage, Files until it is done.
4. It stops the apps, copies what has changed meanwhile, and compares every file with its original.
5. It starts the apps with the data in the new place. If one of them does not work there, all of them go back to the old place, with what they have written meanwhile.

The old copy stays for 7 days, and then goes away by itself. `Clean up` removes it earlier. Neither of them touches a copy that can be the only one, for example because the disk with the data is missing. Under **Old data of apps**, the page Storage lists what never goes by itself, each with the reason and with `Remove`. Below that are the things that you have removed in the last 7 days, with `Undo` and `Remove now`.

**`Undo`** brings the data back, together with everything that the apps have written since then. With the old copy, only what has changed has to be copied.

**If the new disk is gone**, there is nothing to copy from. The page Storage then says from when the old copy is, and `Go back` lets the apps go on with it. What they have written since then is lost if the disk does not come back. This also works if another disk has taken the place already.

**If the power fails** meanwhile, the apps start with the data in the old place or in the new one, and never with half of it.

**If the disk is about to fail**, it may not be able to read some files. Nodekeep names them, and moves nothing. Delete them, or restore them from a backup, and move the data again.

Volumes go into the folder `nodekeep-volumes` of the disk. The page Files shows them with their app, and not with the disk. An app that can change all of the disk could change them too, so Nodekeep refuses to have both on one disk. Give such an app only a folder of the disk.

A folder that moves gets another path. If another program on the node uses it, such as a file share, give the new path to that program. The run names it.

## If something does not work

Open the [terminal](#terminal) and run the following. If Nodekeep itself does not open, sign in to the node with SSH.

```bash
sudo nodekeepctl doctor
```

It names each part that does not work, and how to read its log.

If Pocket ID says "Please try again" after several sign-ins in a row, wait ten seconds. It limits how often somebody can use a passkey.

If you have lost all your passkeys, sign in to the node with SSH, and let it make a link for a new one:

```bash
sudo nodekeepctl passkey
```

It works for everyone who has an account: add their user name. A second passkey on another device keeps you from needing this. Add it at `https://id.home.example.dev`.
