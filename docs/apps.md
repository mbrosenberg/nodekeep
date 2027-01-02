# Apps

An app is one Compose file with one or more containers. Under **Apps → Add app**, choose where it comes from:

| Source | What Nodekeep does |
| --- | --- |
| A known app | Has all that popular software needs: its Compose file, random secrets, and a single sign-on if the software supports one. See [Known apps](#known-apps). |
| A repository on GitHub | Takes `compose.yaml` of the latest release, or the image that GitHub has built from the `Dockerfile`. Public repositories need no token. If Nodekeep cannot see a repository, the page asks for the one for private repositories. |
| An image | Writes the Compose file for you, with a volume for each folder that the image declares. A private image on ghcr.io needs a token too. |
| A Compose file | Uses it as it is |

A container that runs already can become an app too: **Apps → Not managed → Take over**. It keeps its volumes.

`Save` starts the app. If the app does not get healthy, Nodekeep removes it again, and the page says why. See [When an app does not start](#when-an-app-does-not-start).

## The page of an app

Everything about an app is on its page. The line at the top says whether it runs, where people open it, how safe it is, and where its data is. A tab with a mark has something to look at.

| Tab | What is there |
| --- | --- |
| **Overview** | Its containers, and its load with the updates, backups, and failures of that time |
| **Security** | What is open to attacks in its containers, and what a patch or an update closes |
| **Network** | Its addresses, the [single sign-on](#single-sign-on), [what it connects to](#what-it-may-connect-to), and its [emails](#emails) |
| **Data** | Its volumes and folders, its database, and its backups |
| **Settings** | Where its Compose file comes from, the values of its containers, its [secrets](#secrets), and how to [remove it](#remove-an-app) |
| **Logs** | What its containers write |
| **History** | What has changed, by whom, and each version of its Compose file |

A container has a page of its own too, with its logs, a terminal, and its settings.

## An example

```yaml
services:
  web:
    image: ghcr.io/example/photos:2.4.0
    mem_limit: 512m
    expose: ["8080"]
    environment:
      DATABASE_URL: postgres://photos:${DB_PASSWORD}@db/photos
    healthcheck:
      test: [CMD, /app, health]
      interval: 30s
    depends_on:
      db:
        condition: service_healthy
  db:
    image: postgres:18.1
    mem_limit: 512m
    environment:
      POSTGRES_USER: photos
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes: [data:/var/lib/postgresql]
    healthcheck:
      test: [CMD, pg_isready, -U, photos]
      interval: 30s

volumes:
  data:
```

- **An image with a version**, not `latest`. Nodekeep then knows what is new, and can go back.
- **A health check.** Nodekeep waits for it after each change, and goes back if it fails. Without one, a container only has to keep running.
- **A memory limit.** One app then cannot take the memory of all others.
- **No `ports`.** Visitors come through the address of the app. A published port gets past the sign-in.

## Known apps

Nodekeep knows how to run these apps. Choose one, look at the address and at who can open it, and press `Save`. It asks for no password: it makes the secrets itself.

| App | Sign-in |
| --- | --- |
| Actual Budget, Forgejo, Homebox, Mealie, Nextcloud, Paperless-ngx, Vaultwarden | Single sign-on, from the start |
| Audiobookshelf, Immich | Nodekeep asks for the sign-in in front of the app. For a single sign-on, and for the app on a phone, enter its values in the app. Its page under **Network** has them, and says where they belong |
| FreshRSS, Jellyfin, Uptime Kuma | Nodekeep asks for the sign-in in front of the app |

- **The version** is the newest one with the first number that the Compose file was made for. A database stays with the version that the app supports.
- **After that, it is an app like any other.** You can change its Compose file, and it gets the same checks, updates, and backups.
- **What is left to do**, such as the first account, stands in the panel of the run when the app has started. If an app gives the rights of an administrator to whoever comes first, open it at once.

## The address in the Compose file

Many apps need to know their own address. Write `${NODEKEEP_HOST}` for it, such as in `https://${NODEKEEP_HOST}/`. When you save the file, Nodekeep puts the address of the app there. If you change the address later, change it in the file too. Nodekeep reminds you.

## Secrets

Write `${NAME}` wherever the file needs a secret. Nodekeep asks for the value when you add the app, or makes a random one, and keeps it in OpenBao. Change it later under **Secrets**. The app then starts again with the new value, or keeps the old one until its next start if you turn off `Restart`. The password of a PostgreSQL database always changes at once. The page also says who uses each secret: containers, Nodekeep, and the playbooks that name it. The Compose file, the history, and the logs of Nodekeep never contain it.

An app can also read its secrets from OpenBao itself. Turn it on at **Apps → the app → Settings → Secrets**, for each container that needs it. That container then gets three variables, and signs in with [AppRole](https://openbao.org/docs/auth/approle/):

| Variable | Content |
| --- | --- |
| `OPENBAO_ADDR` | The address of OpenBao |
| `OPENBAO_ROLE_ID` | The role of the app |
| `OPENBAO_SECRET_ID` | The secret of the role |

The role opens `secret/data/apps/<app>` only, and OpenBao records each read.

Only the services that you allow get the role and its secret, and only in their environment. If the Compose file gives them to another one, such as with `${OPENBAO_SECRET_ID:-}`, the app does not start. They are not in `.env` either.

## Who can open it

Each address under **Network → Addresses** says who may open it: some groups, everyone with an account, or anybody without a sign-in. Nodekeep asks for the sign-in, so an app without one of its own needs nothing else. One that has its own can trust these headers:

| Header | Content |
| --- | --- |
| `Remote-User` | The user name |
| `Remote-Name` | The full name |
| `Remote-Email` | The email address |
| `Remote-Groups` | The groups, separated by commas |

Nobody else can set them, and an address without a sign-in never has them.

### At home, or from the internet

An address opens only from your home network and the VPN of Nodekeep, unless you turn on **Reachable from the internet** there. What runs on the node itself is not at home, in a container or next to them, because it can be a tunnel. This matters in three cases, and **Network → Addresses** shows when it has refused somebody:

- **An app calls the address of another app**, such as a dashboard that asks each app for its state. Let it use the name of the container instead of the address. Both apps need a shared network for that. Create one with `docker network create shared`, and add it to both Compose files:

  ```yaml
  services:
    web:
      networks: [default, shared]
  networks:
    shared:
      external: true
  ```

  The other app is then at `http://photos-web:8080`, without a certificate and without the sign-in of Nodekeep. If you do not want to change the app, turn on **Reachable from the internet** for the address that it calls. Without a name on the internet and a port in your router, nobody else gets there. The same goes for a program on the node itself, such as Docker if it gets its images from a registry that is one of your apps.
- **A tunnel leads to the address**, such as one of Cloudflare, Pangolin, or Tailscale Funnel. Turn on **Reachable from the internet** if everyone should get there. The sign-in and the groups still apply. If not, remove the address from the tunnel. A tunnel that leads directly to the container of an app, past Traefik, has neither: nobody asks for a sign-in there, and Nodekeep does not see it.
- **A VPN runs in a container**, such as WireGuard. Its devices then have the address of the container, and look like a tunnel. Use the [VPN of Nodekeep](install.md#reach-it-from-anywhere) instead. Otherwise, let the container use `network_mode: host`, and do not let the VPN hide the addresses of its devices behind that of the node.

### An app in the network of the node

Some apps look for devices at home by themselves, and need `network_mode: host` for that, such as Home Assistant. They get an address like every other app: choose the container and the port at which the app listens. The firewall then opens this port for Traefik alone.

Such an app often refuses a proxy that it does not know, with the error 400. **Test** at the address says what to add to its list of trusted proxies. For Home Assistant, that is in `configuration.yaml`:

```yaml
http:
  use_x_forwarded_for: true
  trusted_proxies:
    - 172.18.0.0/16 # what Test says
```

### A device at home

Under **Network → Addresses**, `Add address` also leads to a NAS, a printer, a camera, or another server at home, with a certificate that every browser accepts, and with the sign-in of Nodekeep.

- Give the device a fixed IP address in your router. Another device could get it otherwise.
- If the device speaks HTTPS, Nodekeep remembers its certificate. If the device shows another one, the address leads nowhere, and you get a message. Press `Accept` if you have renewed the certificate or installed the device anew.
- The device has to accept the name of the address. Some have a list of names that they answer to, and some have a list of trusted proxies. The address of the node belongs there, and **Test** says when one is missing.
- The device keeps its own sign-in, and does not hear from Nodekeep who comes.
- The address at home still works, without the sign-in of Nodekeep. A passkey protects only the way over Nodekeep.

## Single sign-on

Many apps have users of their own, and can let another service sign them in with OpenID Connect. Turn it on under **Apps → the app → Network → Single sign-on**. People then use the passkey that they have for Nodekeep, and only those who can open the app can sign in to it.

Pocket ID asks once in each browser whether you want to stay signed in. If you do not, each app asks for the passkey again.

Nodekeep needs the callbacks: where people come back to after the sign-in. The documentation of the app has them, often as "redirect URI". Enter the path only, such as `/auth/callback`. It holds for each address of the app, also after a move to another domain. An app on a phone may use a scheme of its own, such as `photos.example:///callback`.

The app gets three values. Write them into its Compose file, under the names that the app expects:

| Variable | Content |
| --- | --- |
| `OIDC_ISSUER` | The address of the sign-in |
| `OIDC_CLIENT_ID` | The name of the app there |
| `OIDC_CLIENT_SECRET` | Its secret, which OpenBao keeps |

```yaml
    environment:
      OAUTH_ISSUER_URL: ${OIDC_ISSUER}
      OAUTH_CLIENT_ID: ${OIDC_CLIENT_ID}
      OAUTH_CLIENT_SECRET: ${OIDC_CLIENT_SECRET}
```

Some apps only take them in their own settings. Copy the values from the page of the app then.

- **Several steps in one.** If the Compose file of a new app has these variables, **Add app** asks for the callbacks at once.
- **Groups.** An app that asks for the scope `groups` learns the groups of a person, and can give rights with them.
- **Programs that cannot open a page**, such as the app on a phone, do not get past the sign-in of Nodekeep. Choose **Only the app asks for the sign-in** at the address of the app. Nodekeep then lets everyone through to the app, so its own sign-in has to be right. The app also decides how long a sign-in lasts: somebody who leaves a group, or is blocked, can stay signed in there.
- **`Renew`** makes a new secret. The old one does not work any more.

## Emails

Enter your mail server once under **Settings → Email**. Nodekeep sends its messages with it, and each app that you turn on there. Any account that can send emails with a program works, such as the one of your email address. Many providers want a password for this that you make in your account there, and not the one with which you sign in.

- **Known apps** need nothing else. `Turn on` gives Forgejo, Mealie, Nextcloud, Paperless-ngx, and Vaultwarden what they need, and starts them again. In Audiobookshelf, Immich, and Uptime Kuma, you enter the values yourself, because they take them only there. The page of the app under **Network** shows them.
- **For another app**, Nodekeep looks for the usual variables in its Compose file, such as `SMTP_HOST` or `MAIL_SERVER`, and proposes values. Compare them with the documentation of the app before you turn it on. The Compose file itself stays as it is.
- **`Test`** sends an email to you in the name of the app. If the app gets its values as variables, it also finds out whether the app has started with those of today. Nodekeep does not see what you have entered in an app yourself, so send an email from there too.
- **`Turn off`** takes the variables out again. The app starts without them, and its password does not work any more. If you give a service another name in the Compose file, enter its variables again for the new one.

These stand for the values in a variable:

| In a variable | Stands for |
| --- | --- |
| `${EMAIL_HOST}`, `${EMAIL_PORT}` | Where the app reaches Nodekeep |
| `${EMAIL_USER}`, `${EMAIL_PASSWORD}` | The user and the password of this app |
| `${EMAIL_FROM}` | The address from which it sends |
| `${EMAIL_BOX}`, `${EMAIL_DOMAIN}` | The two parts of this address |

The app never sees the password of the mail server. It hands its emails to Nodekeep, which sends them on:

- **Turn off encryption for email in the app**, often called TLS, SSL, or STARTTLS. The way from the app to Nodekeep does not leave the node. From there on, everything is encrypted. An app that insists on encryption cannot send this way.
- **All apps send from the address of the mail server.** The name of the sender says which app it was, such as `Alex via Photos`, so no app can pretend to be Nodekeep. If your mail server may send from every address of a domain, turn on **Each app sends from its own address**. The app Photos then is `photos@home.example.dev`. An address to which people can answer stays if the app sets one as `Reply-To`.
- **An app sends to at most 100 recipients in 24 hours.** After that, Nodekeep refuses its emails and tells you. What the mail server has refused does not count. Change the number, or turn the limit off, under **Settings → Email**.
- **"Handed over" means that the mail server has the email.** Whether it arrives is up to that one. Look into the spam folder too. "Not confirmed" means that it has not said whether it has the email. If the mail server does not answer, Nodekeep keeps nothing: the app gets an error, and most apps try again.
- **It also works for an app that may connect to nothing outside.** Only an app whose networks all have `internal: true` does not reach Nodekeep.

## What it may connect to

**Apps → the app → Network** shows where the app has connected to outside of its own containers in the last 30 days, also to devices at home. Decide there what it may do:

| Choice | What the app reaches |
| --- | --- |
| Everything | Everything. This is so for a new app. |
| Only these | The names, addresses, and networks that you enter, one on each line |
| Nothing outside | Nothing |

A line can end with ports, and with TCP or UDP:

```text
api.example.com 443
*.example.net
192.168.1.0/24 80, 8000-8010 TCP
```

`*.example.net` stands for all names below `example.net`, but not for `example.net` itself. When you choose **Only these** for the first time, the list begins with what the app has used so far. Later, `Allow` adds one that is closed. Services can share an address, and then the list has all of their names that Nodekeep knows. Remove those that the app does not need.

These always work: the containers of the app among each other, visitors through the address of the app, DNS, the web addresses of this node with the sign-in, OpenBao if the app may read it, and Nodekeep if it may send [emails](#emails). With a name in the list, the app starts again once, because its DNS questions then go to Nodekeep.

It needs the firewall. While that is off, Nodekeep sees no connections, and no limit holds. The limits come back when you turn it on, and apps with names in their list restart then. A limit also needs Docker 28 or newer.

The limit makes it harder for an app that somebody has broken into to send data away, or to attack your other devices. It does not stop everything:

- **What you allow can carry data away**, such as a service where everyone can store files. DNS questions can carry a little too, because names always work.
- **Whoever owns an allowed name decides where it leads**, also to a device at home. Behind a large provider, many names share an address. With one of them, the app reaches the others there too.
- **The app still reaches the addresses of other apps that are reachable from the internet**, like any visitor. Those without a sign-in are open to it.
- **A container without a network of its own has no limit**, such as one with `network_mode: host`, or one that is directly in the home network with the driver `macvlan` or `ipvlan`. The page names it. A privileged container can get past every limit.
- **What the node does for an app has no limit.** It connects to the servers of volumes with NFS or CIFS, and Docker to that of a log driver such as `syslog`, `gelf`, or `fluentd`.
- **A network that several apps share is weaker.** They reach each other, and one that is broken into can pretend to be another one there.
- **For a moment, less works.** While Nodekeep itself restarts, an app with names in its list cannot look up any, and a network that is new stays closed.

## Update an app

Every hour, the job "New versions" under Automation asks the registries whether there is a newer image. The list of containers on the page of an app says what they answer, and `Update` installs what is new. `Check` looks at once. Under Nodes, Platform, the column **Version** says the same about the services.

- **An image with a version**, such as `ghcr.io/example/photos:2.4.1`, gets the newest one with the same first number. If there is none, Nodekeep offers the next first number too, and says that you should read its notes before. It never does that for a database, and never together with a smaller update of another container.
- **An image with a name that moves**, such as `latest`, gets what this name stands for now.

A version of a database with another first number is no such update, because its data may not fit. See [A newer major version of a database](#a-newer-major-version-of-a-database).

If the version is a variable with a default or a value, such as `photos:${VERSION:-2.4.1}`, `Update` changes it where it stands: in the Compose file, or in Secrets. If it is not clear which variable that is, or if something else uses it too, Nodekeep changes nothing and says so. Change it yourself then.

`Update all` does it for all apps, or all services, in one run. It leaves out versions with a new first number, versions in doubt, and apps that you have stopped. An app that Nodekeep cannot update stays as it is, and the log says why. If a new version does not work, all of them get their old version back.

Nodekeep links the release notes of a new version if the image says where its code is on GitHub, and there is a release for the version.

Many images carry a signature of [Sigstore](https://www.sigstore.dev), which says from which repository they come. Nodekeep checks it, and Security names who has signed the image that runs. If nobody of them has signed a new version, it may be from somebody who has broken into the registry. Nodekeep then warns you, and neither `Update`, `Update all`, nor a job installs it. `Show` says who has signed what, and you can still install the version there. The first signature that Nodekeep sees for an image counts as the right one, so it cannot notice what was wrong before.

If the new version does not work, the old one comes back. `Undo` and the versions under **History** of the app bring it back later, but not the data that the new version has changed. If the power fails during an update, the app starts with the old version again, together with the node.

### Old images

Each update leaves the image of the version before on the disk. **Storage → Images** shows what each one is for. `Clean up` keeps what is in use and one version back, so that `Undo` needs no download, and removes older versions and images that nothing uses. A version that is older than that still comes back with `Restore`, which then downloads its image again. An image that was built on the node stays until you remove it, because no registry has it.

### A newer major version of a database

PostgreSQL 18 cannot read the files of PostgreSQL 17. Nodekeep therefore moves the data. Where it says that a newer PostgreSQL is there, `Update` opens the page for it. If there is also a small update, such as from 17.6 to 17.7, `Update` means that one first. If PostgreSQL gives no more security fixes to the version that runs, the app says so, with the same button.

**`Test`** tries it with a copy, while the app goes on. The page then shows whether all tables, rows, sequences, and extensions are there with the new version, and how long each step takes. If something does not work, for example because the new image does not have an extension, it says what. Nothing of the copy stays.

**`Update`** does it for real:

1. It makes a backup of the app, if there is a place for backups.
2. It stops the app, and lets the old database write everything out: all databases, with the users and their passwords.
3. It starts the new version with an empty volume, and lets it read everything in. At the first error, it stops.
4. It compares tables, rows, sequences, and extensions, and gives the new version the settings of the old one.
5. It changes the image and the volume in the Compose file, and starts the app. Everything else in the file stays as you have written it. From PostgreSQL 18 on, the volume belongs to `/var/lib/postgresql`, no longer to `/var/lib/postgresql/data`, so that changes too.

If a step fails, or the power, the app runs with the old version and the old data again.

**The old data stays** in its volume, such as `shop_db` next to the new `shop_db_18`. `Undo` goes back to it. What the app has saved since the update is not in it, and stays for 7 days in case you need it. When you are sure that all works, press `Remove` under **Data** of the app. After 7 days, only a backup goes back.

What to know:

- It needs space for the data twice and 1 GB more. The page says so if there is not enough.
- It works with the official image `postgres`, and with those that are built on it, such as `postgis/postgis`, `pgvector/pgvector`, and `timescale/timescaledb`. For TimescaleDB, the new image needs the same version of the extension.
- For a known app, Nodekeep offers no version that the app does not support. For other apps, look into their documentation first.
- Only the app may use the database meanwhile. If something else is still connected to it, or writes into it, the update stops.
- A database without a volume or a folder of its own cannot move, and neither can one that shares it with another container, or whose version is a value in Secrets. The page says what to change.

**MariaDB and MySQL** read the files of an older version themselves, so there is nothing to move. But they do not go back, and MySQL does not skip a version: 8.0 goes to 8.4, and only then to 9. Make a backup, read the release notes, and change the version in the Compose file. MariaDB brings its own tables up to date at the start only with `MARIADB_AUTO_UPGRADE: 1` in its environment. To go back, restore the backup.

### Which versions Nodekeep can compare

These tags name a version:

| Tag | Example | The next one |
| --- | --- | --- |
| Numbers | `2.4.1`, `v3`, `5.21.2.9` | `2.5.0`, `v4`, `5.21.3.1` |
| Numbers with a variant | `17.4-alpine` | `17.5-alpine` |
| Numbers with a build | `4.0.10.2544-ls260` | `4.0.11.2620-ls262` |
| Dates | `2026.1.15`, `20260115`, `RELEASE.2025-09-07T16-13-09Z` | a later day |
| Something in front | `version-2.4.1`, `release-2.4.1` | `version-2.5.0`, `release-2.5.0` |

Nodekeep only offers a tag of the same form, with the same variant. So `17.4-alpine` never becomes `17.5`, and `17` becomes `18`, not `18.1`. It never offers a test version, such as a `beta`, an `rc`, or a `nightly`. If it is in doubt, it offers nothing.

If it does not know the newest version, it says that too, and leads to what helps:

- **Cannot compare** means that the tag names no version, such as `nightly` or `main`, that the newer versions have another form, or that the image names a digest for which its tag no longer stands. `Change` shows the tags of the registry, with the newest version at the top, and without those for another processor. The one that you choose is an update like any other.
- **Not checked since** means that the registry gives no answer about the image. If GitHub refuses the token for images, or does not show the image, `Change` leads to the tokens under Settings, GitHub. A registry that is silent, or that takes no more requests, shows up after a day. Until then, the last answer counts, and you see when that was.
- **Built on this node** means that no registry has the image. Build it again to update it.

### A new Compose file in the repository

An app from GitHub has a copy of the Compose file in its repository. Once a day, and with each `Check`, Nodekeep compares it with the one of the newest release, or of the main branch if there is no release. If it has changed, the app says so. `Show` opens your file with the changes in it:

- What you have changed yourself stays. Where the repository has changed the same lines, your lines stay too, and Nodekeep shows the others beside the file.
- If your app opens no ports of the node, it stays like that. Nodekeep shows new ports beside the file too.
- Nothing changes before you press `Save`. You can also save your file as it was, and then the app does not mention this change again.

### Another repository

If an app has moved to another repository, or if you have written its Compose file yourself, press `Change` at **Settings → Source** of the app, and enter the repository. Nodekeep looks there for new versions and for changes of the Compose file from then on. The app itself stays as it is, and does not start again.

## Use another disk

Files that are too large for the disk of the system can be on [a disk that Nodekeep has put into use](install.md#add-a-disk). An app that you have already gets there with [`Move data`](install.md#move-data-to-another-disk), without a change of `compose.yaml`. For a new app, name a folder of the disk:

```yaml
services:
  web:
    image: ghcr.io/example/photos:1.0.0
    volumes:
      - /srv/media/photos:/data
```

Docker makes the folder on the first start. Put your files into it under [Files](#files), also before that. Keep a database on the disk of the system, which is faster and does not go away. The app waits while the disk is missing. A folder with backups is not for apps, except with `:ro`.

## Files

**Storage → Files** shows every disk in use, and the folders and volumes of each app. **System** is the folder `/srv` on the disk of the system. A volume that no app has opens from **Storage → Volumes**.

- **`Add file`** takes several files of any size. You can also drop files and whole folders on the page, or take `Choose folder` in the menu next to it. If the connection breaks, they go on by themselves. After you have closed or loaded the page, press `Continue` beside the file within a day, choose the same file again, and it goes on where it was. The file gets its name only once all of it is there and checked, so no app sees half a file. If the name exists already, `Replace` puts the new file in its place, and `Keep both` gives it another name. Nodekeep keeps the replaced file for 7 days.
- **The menu of a row** has everything for one file, and `Rename`. Choose several files for the same buttons above the list.
- **`Download`** saves one file as it is, and a folder or several files as a ZIP file.
- **`Move`** takes what you have chosen along. Open the folder where it belongs, also on another disk or in another app, and press `Move` there.
- **`Remove`** takes files and folders away. For 7 days, `Undo` brings them back. Until then, they take as much space as before.
- **The name of a short text**, such as the settings of an app, opens it in an editor. When you change it, Nodekeep keeps a copy for 30 days, and `Undo` brings it back if its folder is still there, and the data of the app has not moved to another disk since. `Write text` in the menu makes a new one.

A new file or folder belongs to the user that has the folder around it. An app that does not run as root may need a folder of its own user: let the app make it, or choose the user in `compose.yaml`. If you move files from the folder of one app to that of another, those of the first app belong to the second one after that. Files of other users keep theirs, and so does everything if some of it belongs to the second app already.

Nodekeep changes nothing in the folder of a database while the database runs, because that could damage it. You can look at the files and download them. For everything else, press `Stop` on the page first. The folder of the backups never changes here, and a folder that an app uses stays as long as the app uses it. [`Move data`](install.md#move-data-to-another-disk) brings it to another disk. A link is shown, but Nodekeep does not follow it. A part of each disk stays free: 5 %, but at most 2 GB.

The history says who has added, changed, moved, removed, and downloaded what. If several files have moved or are gone, its run there names each of them.

## Remove an app

`Remove` under **Settings** of an app takes away its containers and its addresses. Its volumes and secrets stay, and an app with the same name uses them again. With **Also remove its data and secrets**, they go as well.

In both cases, `Undo` brings the app back, with all that has gone. You find it right after the removal, and later under **History**. That works for 7 days, and only as long as no other app or volume has the name. After that, only a backup helps. The same is true for a volume, a secret, a person, a group, and the place of the backups. If you need the space earlier, the page Storage lists all that waits, with its size and with `Remove now`.

## When an app does not start

If a container does not start, Nodekeep goes back to what worked, and the container is gone. The run still says why, in the panel at the right and later under **History**:

- **The reason in one sentence**, such as `photos-web did not start: PHOTOS_SECRET_KEY is missing`. Nodekeep finds out if a variable is missing, if the container needed too much memory, if its health check fails, if a port is in use, and if the image is made for another processor. Otherwise, it names the code with which the container ended. The page of an app that could not go back, and the message about a job that has failed, say the same.
- **The last lines of the container**, up to 200 lines or 64 KB. Those that look like the error are marked. `Download` saves them.
- **What runs now**, if the app had another version before. Going back does not change the data. If the new version has changed it, restore the backup. Nodekeep makes one at the beginning of such a run if backups are set up.

If a variable is missing, `Add secret` opens the form with its name, and you enter the value. Then press `Try again`, which is in the panel of the run again. Nodekeep makes the same change once more, and writes the variable into the Compose file if it is not there yet:

```yaml
environment:
  PHOTOS_SECRET_KEY: ${PHOTOS_SECRET_KEY}
```

Many programs only name the first variable that they miss. If the next try asks for another one, do the same again. Nodekeep keeps those of all tries.

If the app already has a secret with this name, only another service gets it, or the Compose file gives it another name. Nodekeep does not pass it on by itself, because an image could ask for a secret that it must not have. Write it into the Compose file if the service should have it.

Every other run that has failed has `Try again` too, for example after a registry has not answered. Of a job, only the last run has it. It is there for 24 hours, until the change has worked or Nodekeep starts again. After that, make the change anew. A playbook decides itself what it tries again.

The report stays as long as the run is in the history. All reports together have at most 8 MB, and the oldest ones go first. Only administrators can see them.

Nodekeep replaces the secrets of the app and its own with `***` before it stores a line, also in addresses and if they are encoded. It does the same with variables in the Compose file whose name says that they are secret, such as `MAIL_PASSWORD`. It cannot know other values that an app writes into its log. If OpenBao does not answer, Nodekeep does not know what is secret, and stores only the reason.

## What is not possible

An app must not be able to take over the node. Nodekeep therefore refuses a Compose file that

- mounts the socket of Docker, or the files of Nodekeep
- mounts a disk or a file system of the node itself, such as `proc`, with the `driver_opts` of a volume. [Use a folder of the disk](#use-another-disk) instead. Folders, network drives with NFS or CIFS, `tmpfs`, and `overlay` work.
- has a backslash in the `driver_opts` of a volume
- mounts a folder within another one that a container can change, if a link leads out of it
- uses the names, networks, or containers of the platform
- names the interface of a network, with the option `com.docker.network.bridge.name`. The firewall could take it for another one, so leave the name to Docker.
- gives a network addresses that are not private, or that the node uses itself, such as those of your home. The node would then send to the app what is for another device. Take some within `172.16.0.0/12`, or leave `subnet` out.
- reads other files, with `include`, `extends`, `env_file`, a secret from a file, or a profile for seccomp. If the app itself reads a file, such as its settings, add a folder of [a disk](#use-another-disk) to `volumes`, and put the file there under [Files](#files).
- starts more than its services: another container before a service with `pre_start`, `jobs`, a program of the node with `provider`, or a model of Docker with `models`
- has a key that this version of Nodekeep does not know, at the top of the file, in a service, or in one of its hooks. A newer Docker Compose may have one that gets past the checks. Keys that begin with `x-` are fine.
- builds an image. Let GitHub do that: for a repository without an image, Nodekeep shows the workflow that you need.

Nodekeep checks the file when you save it, and again each time it creates the containers of the app, such as for an update. It starts exactly what it has checked. If the file then means something else than what you have seen, for example because of a variable, the app does not start, and its containers stay as they are. `Restart` and `Start` use the containers as they are, without a new check. Only if a secret has changed does Nodekeep create them again.

Other risks are up to you. Nodekeep warns, for example, of

- a privileged container, or one that switches off or replaces a protection of Docker, such as AppArmor
- a container that can change folders of the system, or read folders with passwords and keys, such as `/etc`, `/root`, and `/home/alex`. `/home/alex/media` is fine.
- a folder within a folder that another container can change
- a volume that the app does not make itself, or whose driver Nodekeep does not know
- a network with a driver such as `macvlan`, which puts its containers directly into your home network
