# Architecture

Nodekeep has three programs and one contract.

```text
browser ── HTTPS ── Traefik ── nodekeep-server ── Unix socket ── nodekeep-agent ── Docker, apt, nftables, OpenBao, …
                        └───── Pocket ID (passkeys)
```

| Program | Runs as | Task |
| --- | --- | --- |
| `nodekeep-server` | container without rights | Serves the web interface, sends browsers to Pocket ID, and passes calls on. It has no data. |
| `nodekeep-agent` | root, systemd service | Decides who may do what, keeps all data, and changes the node. |
| `nodekeepctl` | root, on the node | Sets up the node, lets people in again who have lost their passkeys, and examines the node when the web interface does not work. |

[`proto/nodekeep/v1`](../proto/nodekeep/v1) is the contract that all of them speak, from the browser to the agent. Only its generated code is committed next to it.

## The agent decides

The server is the part that faces the network, so nothing depends on trusting it:

- The agent accepts connections of root and of the user of the server only.
- The agent itself checks the tokens of Pocket ID, with keys that it fetches from the container of Pocket ID directly. It accepts only those that were made with a passkey.
- Pocket ID publishes its OpenID Connect addresses at the public issuer, so that an app can reach them. The server of Nodekeep sends its own requests for that issuer to the container of Pocket ID, and needs neither a name nor a certificate for them.
- The agent keeps the sessions. The server knows the cookie of a browser only while it passes a call on.

## The web interface

The menu has eleven entries, and each page belongs to one of them, see [`sections.ts`](../web/src/ui/sections.ts). Nine of them are an [area](#areas) of the product. The menu, the tabs, the search, and the way back on a phone all read this list. An address from before leads to where its page is now, so bookmarks and the links in old messages still work, see [`moved.ts`](../web/src/moved.ts).

The bar shows which runs are in progress, whoever has started them. Somebody who is no administrator only gets the page with the apps that they can open, whatever the address is. The server decides that on its own for every call, so the menu hides nothing that somebody could still reach.

### Areas

An area is a part of the product, such as Network or Backups. Each has one declaration in [`web/src/areas`](../web/src/areas/area.ts): its place with its tabs, a sentence about how it is, its states, and which runs belong to it. Everything else reads that: the line of the Overview, the signs in the menu and on the tabs, and the search.

A state is something that is not as it should be, or could be better. It has one sentence, a level, and the action that ends it:

| Level | Means | Shows at |
| --- | --- | --- |
| `wrong` | It does not work, or is dangerous now | The line, the tab, and the menu |
| `look` | It works, but hurts if it stays | The line, the tab, and the menu |
| `better` | There is something better, or advice | The line |

The line says only the worst state. While a run ends that one, the line says what the run does. What somebody has decided, such as to stop an app, is no state.

The facts come from one call, `GetOverview`, which every open page makes each minute, and when something changes. So it has to be cheap: the agent keeps what it knows about an area until one of its topics changes or its time is over, see [`overview.go`](../internal/agent/overview.go). An area that the agent cannot look at is absent, and the others are there. A fact that the agent cannot find out, or not in time, must not take the rest of its area with it: without Docker, the line of Nodes still says what is wrong with the node.

To add a state to an area:

1. Add the fact to the message of the area in [`overview.proto`](../proto/nodekeep/v1/overview.proto), and fill it in where the agent looks at the area. Only give what the sentence needs. What several areas need, such as the containers, comes from `pass`, which finds it out once for all of them. If it depends on something new, add its topic to the area.
2. Add the state to `look` of the area, with `tab` if it is not the first tab that shows it, and with `about` if a run can be about it.
3. Add its sentence to [`areas.test.ts`](../web/src/areas/areas.test.ts).

A change that takes a while also needs an area that `owns` it. A test finds those without one.

### A run in place

A click performs an action at once. No page asks first, and none goes away: the run shows where somebody has started it.

- **A quick change**, such as a restart or a removal, says at its button how it goes on. Afterwards, there is a receipt for 8 seconds, such as "Restarted", with `Undo`, and until when something removed can come back. If the button is gone, the receipt is at the row of what has changed, or else in the header of the page. If the plan has something that the user should know, and comes from a form or cannot be undone, the panel opens with that instead. See [`changes.ts`](../web/src/changes.ts) and [`receipts.ts`](../web/src/ui/receipts.ts).
- **A change that takes longer**, such as an update or a backup, opens the panel at the right. It has the steps, what the user should know, what is different, the log, and `Cancel` or `Undo`. On a phone it is a sheet. The page next to it can still be used, and the run goes on without the panel.
- **The page of what changes** shows the run too: in the header of an app, and in the row of a list. It finds the run by what that is about, whoever has started it.
- **The address names the run**, as `?run=` and its ID. So it can be loaded again, and sent to somebody. `/runs/` and an ID, as in the messages, leads to the history with the panel. See [`panel.tsx`](../web/src/ui/panel.tsx).
- **Two changes of the same thing** come one after the other. The agent refuses the second one and names the run that is in the way. The page then waits for the end of that run, and plans anew, because the plan from before may be wrong by then. It says for what it waits. This lasts only as long as the page is open.
- **Short forms**, such as the one for a rule of the firewall, are in the panel as well. They have an address of their own below their page.

A page that makes no sense after a change, such as the one of an app that was removed, leads back to where the user has opened it, with the same filter and at the same height. That is why filters are part of the address, see [`way-back.ts`](../web/src/ui/way-back.ts). Nobody is led away from a page that they have opened in the meantime.

If a run has failed, the form still has everything that the user has entered, to try again, and a form in the panel says why it failed. A page that nobody has saved has it too after the back button of the browser. The page keeps this in memory only, because forms hold passwords and tokens. It forgets it when a run has saved the form or the session has ended, and a form that is opened anew begins with what is saved. So does a field for which something else has been saved in the meantime, see [`draft.ts`](../web/src/ui/draft.ts).

After an update of Nodekeep, an open page loads itself again. It waits while somebody has entered something, uploads files, or looks at a run, while a change that they have started there goes on or waits for another one, and while a receipt is there. The panel offers `Reload`, see [`newer.ts`](../web/src/newer.ts).

### Lists

Each list is a `Table`, see [`table.tsx`](../web/src/ui/table.tsx). A page says what the columns are, and gives the rows, or groups with rows. The table does the rest.

```tsx
<Section title="Jobs" note="What happens by itself">
  <Table
    label="Jobs"
    rows={jobs}
    rowKey={(job) => job.name}
    empty="There is no job yet."
    columns={[
      { title: 'Job', width: 400, cell: (job) => <NameLink to="/automation/job" search={{ name: job.name }}>{job.title}</NameLink> },
      { title: 'State', stack: 'side', width: 180, cell: (job) => <Status mark="good">{job.state}</Status> },
      { title: 'Took', rank: 3, width: 120, align: 'right', cell: (job) => job.took },
      { title: '', width: 160, cell: (job) => <Actions of={job.title} more={<ChangeButton word="Remove" … />}><ChangeButton word="Run" … /></Actions> },
    ]}
  />
</Section>
```

| To get | Use |
| --- | --- |
| One line for each row, in a list that gets long | `compact` |
| Less columns where there is less space | `rank`: a column of rank 2 needs 960 px for the table, and one of rank 3 needs 800 |
| A good order on a phone, where a row becomes a few lines | `stack`: `name` and `side` are the first line, `line` has one of its own, all of `fact` share one, and `none` is not there |
| Details below a row, from where its name begins | `detail`. One row is open at a time, and the address has it as `open`. A link to it also unfolds its group, and shows the rows before it |
| An order that somebody can choose | `order` of a column. The address has it as `sort` |
| A choice of several rows | `choice`, and a `FilterRow` above the table, which shows what somebody can do with them |
| Groups that fold | `groups` in place of `rows` |
| A picture with a scale in a column | `head` of the column for the scale, and `line` for a line through all rows, such as the one for now |
| The rest of a long list | Nothing: the table shows 100 rows at first. `more` loads those that are still on the node |

- **The buttons** of a row are in `Actions`, in a column without a title: at most one, which the state of the row calls for, and a menu with everything else. For what runs, `Power` decides that, see [`offers.ts`](../web/src/pages/offers.ts). For a service of the node, its verdict does, see [`service-texts.ts`](../web/src/pages/service-texts.ts). What removes the row is the last one in it. With `about`, the row says what a run does with it.
- **Above a table** is a `FilterRow`, with the search, the choices, and a sentence. What they choose belongs in the address, see `useShow`.
- **What somebody has to know** is a `Note`: one line with its sign, and the button that helps. Nothing to show is one sentence, with the button for the first one. `Load` says what the page waits for, and what went wrong.
- **The keyboard** has one stop for a table. The arrows go from row to row, `Enter` opens one, a space chooses it, and `Tab` goes on to its buttons. `Esc` closes the open row, and goes back to it.
- **Names and values** of one thing are `Facts`, also inside an open row. Settings with a button each are an `Item`. How each part of an area is, with one action at most, is a `Ledger`.
- **How often something happened** in each hour of the last day is a `ColumnsChart`. When something happened to each of several things, such as the backups of 30 nights, is a line for each in `Lanes`. What belongs to a picture as numbers is a `Strip` below it.

### Phones, keyboards, and eyes

- **On a phone**, the menu is a bar at the bottom, and a run or a short form is a sheet. No page scrolls to the side: a table becomes lines, and only a log, a chart, or a file scrolls in its own frame. Everything that a finger presses is at least 40 px high. What is drawn smaller, such as a link of its own, gets a larger area with the class `target`. A link in the middle of a sentence stays as it is.
- **With a keyboard**, the first stop is a link to the content. Then come the menu, the bar, and the page. All tabs are one stop, and so are the choices of a filter: the arrows go through them, and open what they reach. `Ctrl K` or `/` opens the search, and `Esc` closes what is open and goes back to where somebody was. [`keyboard.spec.ts`](../web/e2e/keyboard.spec.ts) goes through all pages.
- **Colors** are tokens in [`index.css`](../web/src/index.css). [`colors.test.ts`](../web/src/colors.test.ts) calculates the contrast of each pair that stands on a page. A color never says something alone: a sign or a word says it too.
- **Motion** ends at once for somebody whose device asks for less of it. One rule in `index.css` does that for everything, so a new animation needs nothing.

## Every change is a plan

`PlanChange` takes one change, checks whether it is possible, and answers with a plan: the steps, what will be different, and what the user should know. Nothing has changed yet. The web interface applies the plan at once, and shows what the plan says together with the run. What somebody removes stays for a while, see [Removed things](#removed-things).

A change that could cut the user off, such as one of the firewall, the network, or the VPN, is on trial. The panel then asks whether everything still works, with `Keep` and `Undo`, on each page that the user opens and also after a new sign-in. The question stays at the bottom of the panel while it shows something else. Without an answer, it goes back by itself.

`ApplyPlan` starts a run. Its log begins with what the plan says. The run performs the steps, and takes back what it has done if one fails. If a new app does not work, the run also deletes its volumes, unless the app had data on the node before. Random secrets stay if data stays that may need them. Before a run takes back what it has done, it asks Docker for at most 10 seconds why containers did not start, and keeps their last lines without the secrets, see [`crash.go`](../internal/agent/crash.go). The run, its log, and who started it stay in the history, which is a chain of hashes: a changed entry breaks it.

A run that has failed can be tried again: the agent plans the same change once more, from how the node is now. It keeps the change for 24 hours in memory only, because it can hold a password. It keeps 20 at most, and only the last one of each job, so that a job that fails every hour does not push out the others. It does not keep one of more than 1 MB, one that a playbook has made, or a repair, which comes again by itself.

### Which runs go on

`WatchEvents` is one stream for each open page. It tells which data has changed, and has the runs themselves, whoever has started them and in whichever browser. The first answer has all runs in progress, and the last ones that have ended: 20 at most, from the last 12 hours. After that comes only what is different, such as the next step or the end of a run. That can also be an older run that the page has seen, if somebody undoes it. See [`activity.go`](../internal/agent/activity.go).

- **What a run is about** is a list, such as the app Photos and its containers, so that their pages find it. Most of it comes from the locks of the run, which keep two runs from changing the same thing. A run about everything, such as the scan of every night, names nothing.
- **What a run changes** is stored with it, such as Photos from 2.4.0 to 2.4.1. So also a page that has not seen the plan can say it, and the history later.
- **What somebody can do** is a part of it: cancel, undo, or try again. After a removal, it also says until when the undo works. A run that goes back already cannot be canceled.
- **It costs little.** The agent has the runs in memory, and does not ask the disk again and again. Without a page that watches, nothing happens. The lines of a log are not in it: a page that shows one run gets them from `StreamRun`.
- **Only administrators see it.** The agent looks at the session again before each answer, so the stream ends with the session.
- **The steps of a playbook** are its tasks. What a task changes in an app is a run of its own, whose steps are parts of that task. They are there while they go on, and in the history later.

### The history

The history has each run, each sign-in, each look at a secret, and each terminal. `ListHistory` finds entries by a text, a kind, a person, and a time. The Overview leaves out what a job has looked for without finding anything new. `GetHistoryOverview` counts what happened when, for the picture above the list.

- **A run that looked for something and found nothing new** says so itself, with `SetNothingNew`. The page puts those of a schedule into one row for each day, so that the changes are easy to find.
- **Who has read a secret** comes from three places. An app that asks OpenBao itself is in the log of OpenBao. Any other app gets its secrets when its containers are created. And whoever looks at a value does that with a run.

### After an interruption

The power can fail in the middle of a run, and the agent can end. Before each step that stops an app or changes its data, the run stores what brings the app back to how it was. When the agent starts again, it makes this repair as a run of its own, and the history shows both.

- **What it does** depends on how far the run was. If only containers were stopped, they start again. If the data has changed, it comes back from the backup that the run has made at its beginning, together with the version, the secrets, and the other settings of before. An app that was stopped is stopped again, and one that did not work before counts as repaired as soon as it is as it was, even if Docker Compose cannot start it. Of a new app that was not complete, nothing is left, and the container whose place it should have taken runs again. If an app that was removed should have come back from a backup, OpenBao has the secrets of before again.
- **A database that was moving** to another major version leaves nothing behind. The app starts with the old version and its old volume again, and the new volume goes away. If the app has run with the new one for more than 15 minutes, that volume stays on the node, because it has data that is nowhere else.
- **What was finished stays.** In a run for several apps, such as `Update all`, only the one that was not finished goes back. A run that was complete except for its last look around counts as succeeded. If an app has run with the data of a restoration for more than 15 minutes, it stays as it is, because its data is newer than the backup.
- **The repair waits** for what it needs, such as Docker, OpenBao, or the disk with the backups, and tries again after a pause that grows up to an hour. Nothing else waits for it: the agent starts, and other apps can change. `Update all` leaves out what waits, and says so.
- **The app says** that it waits, and why, and offers `Try again`. A message tells it too. If there are data, secrets, or other settings to bring back, no other change of the app comes before that, also not another backup. An app with half of its data stays stopped until then.
- **If a repair can never work**, for example because the backup is lost, `Start` starts the app with the data as it is, and `Restart` keeps other settings as they are. Nodekeep forgets the repair then.
- **A repair that is interrupted** goes on at the next start. It does not bring back the data a second time after it has started the app. If two runs about the same service were interrupted, the repair of the older one comes first.

A run that fails takes back its steps itself. If that is not possible for an app, for example because the disk with the backups is gone, the same repair does it later.

Changes need the session of an administrator, who has signed in with a passkey. Root on the node needs none, because root could change everything anyway.

### Removed things

An app, a volume, files, a secret, a person, a group, a place for backups, and an old copy of moved data stay for 7 days after somebody has removed them, see [`kept.go`](../internal/agent/kept.go). Until then, `Undo` brings them back.

- **Files move on their own file system**, into `nodekeep-volumes/.removed`, where only root gets. So this takes no time and no space, also on a full disk. A volume keeps its labels and options, and Docker makes it again with them.
- **The name is free at once.** If something else has it when the old thing should come back, the agent refuses that and says what is in the way. It never replaces or mixes anything, and the old thing stays aside.
- **Secrets stay in OpenBao**, under a path of their own that no app can read and that no page shows. The database has only where everything belongs. At the end, the older versions that OpenBao has of the value go away too. Until then, an app that asks OpenBao itself can read them.
- **A person** loses the sign-in, all sessions, and all groups at once. Pocket ID keeps the account under another user name, because apps know the person by its ID, and a new account would be somebody else to them.
- **An interruption** of a removal brings everything back. An interruption of the return goes on until all of it is back.
- **The space** counts until the 7 days are over. `RemoveKept` frees it at once. The agent looks once an hour for what is due. If a disk is missing, its files wait for it. The page Storage lists all that is aside, and its `Remove now` is for a disk that is full.
- **A disk that does not work** does not hold up the removal of an app. The files of its volumes stay on the disk then, and the run says where.
- **No other app gets the files.** An app cannot have a folder that it can write to and that has volumes of a removed app in it, such as a whole disk.
- **Backups** do not have the files that are aside. OpenBao and Pocket ID are in a backup as a whole.
- **A service of the node** is not in this list. It stays for 30 days, see [Services that nobody needs](#services-that-nobody-needs).
- **Uploads** also keep the file that they replace. For the text of a file, there is a copy for 30 days.

A few things cannot stay: a disk that gets erased, a container that Nodekeep does not manage, a passkey, the VPN, a volume whose files another driver has, and files on a file system of their own on which Nodekeep has no folder, such as a subvolume of Btrfs. Their runs have no `Undo`, and a playbook cannot make them. An image comes from its registry again.

## Platform

The agent renders the files of five services from the settings, and starts them with Docker Compose:

| Service | Task |
| --- | --- |
| OpenBao | All secrets, of the platform and of the apps |
| CoreDNS | Names at home, and a resolver for the rest |
| Pocket ID | People and passkeys |
| Traefik | Addresses, certificates, and the sign-in in front of the apps |
| Nodekeep | `nodekeep-server` |

No container has the socket of Docker. Traefik reads its routes from files. The services share a network that no app is in. Each app has networks of its own, and OpenBao is in none of them unless an app reads its secret itself.

## Apps

An app is a Compose file with a name. The agent keeps every version of it, writes it as it is, and puts what it adds into a second file next to it: the names of the containers, their networks, and the secrets.

A Compose file cannot take over the node: the agent refuses the socket of Docker, the networks and the names of the platform, files outside of the app, addresses that belong to other devices, keys that it does not know, and everything else that would get past its checks. Traefik finds each container under a name that no Compose file can use, so an app cannot take the place of another one either. What is only unwise, such as a container that runs as root, is a warning.

Each time the agent creates the containers of an app, it lets Docker Compose put both files and all values together once. It checks the result, and gives Docker Compose this result to start, not the files. So the values cannot turn a harmless file into another one after the check.

The variables in a Compose file, such as `${DB_PASSWORD}`, come from OpenBao, where each app has a place of its own. An app that wants to talk to OpenBao itself gets a role that can open this place only, and the variables `OPENBAO_ADDR`, `OPENBAO_ROLE_ID` and `OPENBAO_SECRET_ID`. OpenBao records each of its requests.

Only the services with access get the last two. The agent gives them to Docker Compose as variables of its process, not in `.env`, and checks that they end up nowhere but in the environment of these services. The agent never gives its own proxy to Docker Compose, because a file could pass it on.

The credentials of such an app, and those of Nodekeep itself, can be renewed: under Settings of the app, and on the page of OpenBao. The old ones end at once, and tokens that somebody has made with them lose their rights at the same moment. Whoever has used the credentials of Nodekeep had all rights in OpenBao, though, and can have made another way in. If you suspect that, install the node again with new secrets.

A shell in a container is a run as well. It ends after 15 minutes at the latest, and everything it shows stays in the history.

## Vulnerabilities and patches

The agent installs [Trivy](https://trivy.dev) in a fixed version, and scans the packages of the node and the image of every container with it. Nothing about the node leaves it: the agent downloads whole lists, of vulnerabilities, of known attacks (CISA KEV), and of the likelihood of others (EPSS), and compares them itself.

Most vulnerabilities never matter to a home server, so each one gets a risk from 0 to 100 in each place where it is. It is the product of three parts:

| Part | How much it counts |
| --- | --- |
| The score (CVSS), from 0 to 10, or the severity if there is no score yet | From 0 to 100 % |
| Attacks | 100 % if they are known already, 85 % or 70 % if one within 30 days has a likelihood of 10 % or 1 %, and 50 % otherwise |
| From where somebody can reach the place | 100 % from the internet, 80 % from home, 50 % from other containers only |

A place, such as the node or an image, is as risky as its worst vulnerability, and the whole node as its worst place. The web interface also says what the risk is after all patches, and how much of it each patch takes away. A vulnerability that somebody has accepted does not count.

For each day, the agent keeps how high the risk was at the end, and what has changed it: a vulnerability that is new, or patches. The line over time shows that for up to a year. It names nothing if something else was the reason, such as an older vulnerability that is attacked now, or a risk that somebody has accepted.

A patch changes one thing:

| Patch | What happens |
| --- | --- |
| Packages of the node | `apt` installs the packages of one source, such as openssl, and what they need. The files of the old ones are packed before, because Debian does not offer them any more. |
| A new version of an image | The Compose file gets the new tag. |
| The same version, built again | The new digest is pinned next to the Compose file. |
| Packages in an image | The agent builds an image on top of the old one, with only these packages upgraded. Libraries of an app come with a new version only. |

To find a new version, the agent reads the tags of an image, and compares only those of the same form. A look at the registries is gentle: it asks each question once, sends the name of an answer that it still has, so that a registry with such names only confirms it, and reads only the tags behind the one that runs where the registry sorts them. After a refused sign-in, no answer, or a limit, it leaves the registry alone, for as long as that one says. For each image, the database has when the registry has answered last, since when it does not, and why.

The agent also asks the registry for the signatures of the image that runs and of the newer one, and checks them with the keys of the public Sigstore. It remembers who has signed an image by its digest, so it notices a version from somebody else also if the older signatures are gone. If a newer image has one more signature, only those that the older one has too count for the next versions. A repository counts by its number, so another one that takes over its name is somebody else. An image without a signature stays without a check, and so does one that runs already if nobody can say who has signed it. The log says so then. The check does not notice if a registry gives an older image of the same repository the name of a newer version.

Each one is a plan with an undo. A container that does not get healthy with the new image goes back to the old one. An accepted risk leaves the list until a day, and comes back earlier if it turns out to be worse. Somebody can accept several in one run, with one reason, and its undo brings all of them back. Where a risk was accepted before, the undo brings that back too, but only if it still holds: its day is not over, and the vulnerability is not worse than it was then.

## Addresses, names, and the domain

One list of addresses is the source for everything that makes them work: the routes of Traefik, the names in CoreDNS, the certificates, and the sign-in in front of each app. An address is for the home network only, unless its app may be reached from the internet. Nodekeep itself has the same choice.

Traefik decides who is at home by the address that a request comes from: the private networks and the VPN, but not the networks of Docker on this node, and not the addresses of the node itself. A tunnel can end in a container or in a program next to them, and everyone on the internet would otherwise be at home. Traefik also refuses what comes through a tunnel of Cloudflare or through Tailscale Funnel, which both say so in a header, wherever the tunnel ends. Nothing marks other tunnels that end on another device at home, so Nodekeep cannot tell their visitors from that device. The agent hears of new networks from Docker, and tells Traefik.

An address of an app for home therefore does not open from the node either. The sign-in is the exception: apps with a single sign-on have to ask Pocket ID, so containers reach the few paths that OpenID Connect needs, and nothing else there.

- **Names at home.** CoreDNS leads the domain, which is the address of Nodekeep, and all names below it to the node, and further names to other devices. It asks an encrypted resolver for the rest.
- **The records on the internet.** With Cloudflare, Nodekeep can lead `*.<domain>` to the router, and changes the record when the provider gives the router another address. The same goes for `<domain>`, but only while Nodekeep itself may be opened from the internet. It changes no other record, and does not replace one that you have made.
- **Another domain.** Passkeys belong to a domain. Nodekeep therefore serves the old one and the new one next to each other, gives a link for a new passkey, and waits until the user has signed in at the new address and pressed `Keep`. If nobody does so in time, the old domain stays.

### Devices and apps outside of the networks of Docker

An address can also lead to a device at home, such as a NAS, or to an app with `network_mode: host`. Both get the same sign-in, limits, and checks as any other app.

- **Which devices.** Only a private IPv4 address in the home network, and no name, because nobody can check beforehand where a name leads. The agent refuses the node itself, the networks of Docker, the devices of the VPN, and link-local addresses, which include those where a cloud keeps its passwords. It looks again each time it writes the routes: if an address belongs to a container of the node by then, it leads nowhere.
- **What a device gets to know.** Nodekeep tells it nothing about the visitor, and takes its own cookies out of each request. So each one passes the server, also at an address without a sign-in. The device gets the name of the address in the `Host` header, and the address of the visitor in `X-Forwarded-For`. WebSockets work, and so do large uploads, as long as one takes less than an hour.
- **The certificate of a device** is mostly one that it has made itself. The agent remembers it when the address is saved. Traefik then compares it at each connection. It cannot if the certificate has no name or has ended, so the agent looks at each device once a minute too. In between, something else at home could answer in its place, and the plan says so. If a device shows another certificate, its address leads nowhere until somebody accepts the new one. A certificate from an authority that everybody trusts is renewed all the time, so there any valid one for the same name is right. If the device has not renewed it in time, the address says that. An authority of your own counts as none that everybody trusts, also if this node knows it: Traefik does not. Nothing else goes unchecked because of a device: each one has its own settings in Traefik.
- **Without HTTPS**, whoever is in the home network can read what goes between the node and the device. From the browser to the node, it is encrypted in any case.
- **An app in the network of the node** is where the node is, so Traefik goes to the address of the node. The firewall opens the port for Traefik alone, and closes it again with the last address that leads there. The agent refuses ports 80 and 443, which belong to Traefik itself.
- **Test** in the form asks the device or the app what Traefik would ask, and says what is wrong: nothing answers, it speaks HTTPS, it refuses proxies that it does not know, or it sends visitors to its own address at home.

## People and visits

Pocket ID keeps the accounts, but nobody is an administrator there. People, groups, and passkeys change through plans of Nodekeep, as everything else. At least one administrator with a passkey always remains. The page People shows which person opens what, and through which group. Which group opens an address is a setting of the address.

Traefik asks `nodekeep-server` about each request to an app that needs a sign-in, and the server asks the agent. The agent looks at the session and at the address:

- A session for an app works at its address only, because the app sees the cookie. It says nothing at Nodekeep itself, which is another client at Pocket ID.
- Whoever has no session goes to Pocket ID and comes back. A request that is not from the address bar gets the status 401 instead.
- The groups are compared for each request. Someone who leaves a group, or is blocked, is out at once.
- The app learns who the visitor is from the headers `Remote-User`, `Remote-Name`, `Remote-Email`, and `Remote-Groups`. Traefik removes them if anybody else sets them.

A session for an app lasts for 30 days, and one for Nodekeep for 12 hours, or until nobody has used it for 2 hours.

### Devices

Nodekeep recognizes a browser by a cookie with a random token, and not by what it says about itself. The cookie is at the address of Pocket ID, where everyone comes past on the way to any app, so a browser is the same device everywhere. It lives for 400 days, and begins anew with each sign-in. The server passes the token to the agent, which stores only a hash of it, and a device belongs to one person: another one who signs in there for the first time has a new device.

- **The first device of a person is known**, and so is each browser that was signed in before Nodekeep recognized devices. Each other one stays unknown until an administrator says that it is fine. A move to another domain is a new beginning, because the cookies and the passkeys of the old one do not work there: the first device of each person at the new domain is known.
- **An unknown device is only a warning.** It can do what the person can. Signing it out also forgets it, so that it is unknown again the next time.
- **Signing out a device** ends each session at Pocket ID with which it has signed in, and all of its sessions here, also at the apps. Pages that are open there end at once, together with terminals that nobody else looks at. The terminal of the node ends too, if one of these sessions has turned it on. Only the own sign-in of an app can go on. Nodekeep does not know of it, so `Sign out everywhere` is there also if the list is empty.
- **From where somebody comes** is the address that Traefik has seen. Nodekeep does not believe a header that a visitor has sent.
- **Nobody knows which passkey somebody has used**, because Pocket ID does not tell it.

A browser that deletes its cookies is a new device. Nodekeep forgets a known one after 400 days without a sign-in, and an unknown one after 30 days.

## Firewall

Docker publishes the ports of containers past most firewalls. Nodekeep therefore has a table of its own in nftables, which sees each connection to the node and to a container before the rules of Docker do. Nothing gets in unless a rule allows it. What the node starts itself is not restricted, and neither is what the node only passes on, such as between a VPN and the home network.

Private addresses count as home, and so does the public IPv6 network that the node is in, and the devices of the VPN.

- Three rules come from Nodekeep and follow the settings: the web (for containers too, and for the internet as soon as an address is), DNS at home, and SSH at home, with a limit for each address.
- For each app in the network of the node that has an address, one more lets Traefik in, and nobody else.
- Your own rules allow or block ports for devices at home, for everyone, for one address or network, or for containers that open a port of the node. One that blocks something comes before all that allow it. They can end by themselves.
- Turning the firewall on, and each rule that blocks something, is on trial for a minute. It goes back unless you press `Keep`.
- The rules are in `/var/lib/nodekeep/firewall.nft`. A small service loads them before the network starts, and the agent compares them every minute.
- nftables itself remembers who was refused, for a day. The web interface shows it, and turns an entry into a rule.
- nftables counts the connections that each rule lets in or keeps out, and the attempts that no rule allows. The agent reads the numbers once a minute, and keeps them for each hour of the last day. It writes them once an hour and when it stops, so a power failure can cost the last hour. Today begins at midnight on the clock of the node. What came in before the agent first looked is not in the numbers.

### What apps connect to

An app may connect to everything unless it has a limit. The same table holds the limits.

- **Who sends is known by the interface** of its network, which no container can choose. In a network that several apps share, the addresses of the containers decide. Docker tells the agent about each new network and container. A network or a container there that the agent does not know yet is closed for as long as any app has a limit. It gets no answer, so that its programs try again until the agent knows it, a moment later.
- **No container can send in the name of others.** nftables drops what a container sends with an address from outside of the networks of Docker, before the kernel takes it for a connection. This is so for every app while the firewall is on.
- **The limits are in the file that the node loads at its start**, before Docker starts any container. Until the agent runs, no allowed name has an address, and shared networks are closed.
- **A limit also ends connections that are open already.** The answers to visitors pass.
- **The relay for [emails](#emails-of-apps) is open to every app**, because it decides itself who may send.
- **nftables counts the connections itself.** The agent reads the numbers once a minute, and keeps up to 200 entries for each app for 30 days. If the containers in a network connect to more than 200 new places in a minute, not all of them are in the list. No packet waits for the agent. It gets a copy of DNS answers only, up to 100 a second, to know which name an address has.
- **The agent answers the DNS questions of apps with names in their limit.** It asks the DNS servers of the node, opens the addresses for the names that the app may use, and only then answers. The app never hears of an address that is still closed, also if a service has other addresses in each answer. An address closes again two days after the last answer with it, or seven days after its last packet.
- **Only the DNS servers of the node decide where a name leads.** What a container hears from another server can name an address on the page of its own app, but opens nothing.
- **An app cannot ask another DNS server.** nftables leads each question that a container with a limit sends to the agent, whichever server it was for. DNS over HTTPS or TLS is a connection like any other.

### Attackers

Two things protect the addresses that the internet reaches, next to the sign-in:

- **A limit.** Traefik answers up to 100 requests per second from one address, after a first burst of 500. Devices at home have no limit.
- **A block.** The agent follows the log of Traefik, which has the requests that failed. It gives an address to nftables that, within ten minutes, has tried 20 passwords at an app that asks for them itself, has looked three times for programs with known gaps or for secret files, or was refused 10,000 times because of the limit. The address then reaches nothing on the node for a day. nftables remembers it, so a restart of the node lets everyone in again.

Devices at home and in the VPN are never blocked, and neither is an address that a rule of yours allows. A rule also lets in who is blocked already. Requests that the page of another site causes, such as for a picture, do not count as a look for gaps.

The block does not see everything:

- An app that answers a wrong password with a page instead of an error leaves nothing in the log to count.
- Passwords that a program sends along with every request, as for WebDAV or Git, do not count. A phone with an old password would look the same.
- Behind the proxy of Cloudflare, all visitors have its address, so nobody there is limited or blocked. Cloudflare has protections of its own.

## VPN

Tailscale connects the devices of the user with the node, wherever they are. The agent installs it from the packages of its makers, with their key, and talks to its service over a socket on the node.

- **The names stay the same.** Nodekeep lets the node offer a route to its own address at home, and to nothing else. Routes that the user has added stay. A device asks CoreDNS there for `*.<domain>`, and so opens an app in the same way as at home. If the address of the node changes, the route follows, but the user has to do both settings below again.
- **Two settings are at Tailscale.** Only the user can allow the route, and tell the devices to ask the node for names. Nodekeep has no access to the account. It sees on the node whether both are done, and shows what is missing.
- **The firewall and Traefik count these devices as home.** The same rules apply to them, and so do the sign-in and the groups of each app. Tailscale hides their addresses from containers, so the agent keeps them for the ports of Traefik with a small table in nftables. The history and the list of devices then show which one it was.
- **Tailscale does nothing else.** It does not change the DNS of the node, because CoreDNS would otherwise ask itself. It does not update itself either: its patches are among those of the node.
- **Turning it off is on trial**, and so is removing it while it is on, because the user may have come over the VPN. It goes back unless they press `Keep`. Nothing takes back the removal of one that is off.

## Hardening

About 100 rules follow the CIS Benchmark for Debian 13, Level 1 Server, and add some for Docker. They are part of the agent, in [`internal/agent/hardening`](../internal/agent/hardening). A rule finds how the node differs from it. This difference is what the web interface shows, what a fix changes, and what an undo takes back.

- Nodekeep adds files of its own, such as `/etc/ssh/sshd_config.d/00-nodekeep-….conf`, wherever Debian reads a directory. It changes a file of Debian only where there is no other way.
- Rules that do not fit a home server, such as "No IP forwarding" on a node with Docker, are accepted from the start, with the reason. The user can decide otherwise.
- A rule that this node cannot fulfill as it is, such as the audit log on a kernel without one, is "Not possible here". It does not count as open, and nobody has to fix or accept it. The page says why. If the user can do something about it, such as add an SSH key first or take `audit=0` out of the options of the kernel, the rule stays open and says what to do.
- After a restart that Nodekeep has started, it compares the node with the rules again. Another kernel can make a rule possible, and then it is open. What somebody has accepted stays accepted.
- The check also keeps what a fix changes and what it does besides, such as a restart of Docker. The web interface shows both in the details of a rule, and what a run does besides also next to the button that starts it. The user chooses rules one by one, by group, or all together, and fixes or accepts them in one run. An acceptance can end on a day, and then the rule is open again, also if Nodekeep has accepted it itself at first. The fix compares the node with these rules once more.
- What could lock out the user changes last, and on trial: the run waits until the user has signed in again and presses `Keep`. If nobody does so in 3 minutes, it goes back.
- If the agent ends during a fix, for example because the power fails, it brings back the old state when it starts again.

The system test fixes all rules on a new Debian, and lets OpenSCAP look for what is left. [`cis-exceptions.txt`](../test/system/cis-exceptions.txt) says what it may still find, and why.

## Databases

A PostgreSQL with another first number cannot read the files of the one before. The agent moves the data with the tools of the images themselves:

- **The old server writes** everything as SQL with `pg_dumpall`, users and the hashes of their passwords included. The file is in a folder that only root can open, and goes away at the end.
- **The new server** runs as a container of its own, `nodekeep-upgrade`, with the image, the command, and the memory limit of the app. It has no network, and none of the secrets of the app. It reads the file, and stops at the first error. Its password is random until the very end, when the hash of the old one takes its place.
- **The comparison** counts the rows of every table on both sides, and compares the sequences, extensions, large objects, and other things that a database can have. For an update, nobody else may be connected to the old server. At the end, the agent looks once more whether somebody has written into it, and then stops the old server, so that nothing gets lost in between.
- **A test** does the same with a volume that goes away afterwards, while the app runs. What the app writes meanwhile is no error: if it has written something, another number of rows says only that.
- **The switch** is a new version of the app, with the new image and the new volume. The old volume is not in the Compose file any more, but stays on the node.

There is no password on a command line, and none in a log: the scripts inside of the containers read them from their environment. They call only functions of PostgreSQL itself, because a user of the old database can have made others with the same names. When each version gets its last fix is a [table in the code](../internal/agent/postgres/versions.go), from the [page of PostgreSQL](https://www.postgresql.org/support/versioning/). The agent finds the newer versions in the same list of tags as [all others](apps.md#which-versions-nodekeep-can-compare).

## Backups

[restic](https://restic.net) makes the backups, and encrypts them before they leave the node. They go to a disk, a folder, a server with SFTP, a bucket, or a REST server of restic. The recovery key of the node opens them, and nothing else does.

- **An app** is backed up with its Compose file, its secrets, its volumes, and its folders. Most of it is copied while the app runs. Then its containers stand still for a moment, and the agent copies what has changed meanwhile, so that a database is complete.
- **A database** of PostgreSQL, MariaDB, or MySQL also writes everything it has as SQL into the backup. Another major version can read that, which cannot read its files. If a database cannot do so, the backup has its files alone, and the log of the run says it. A database whose data the user leaves out of the backups writes nothing.
- **Nodekeep** is backed up with its database, all secrets of OpenBao, and the accounts of Pocket ID.
- **Before a change** that brings another version of an app, OpenBao, or Pocket ID, the agent makes a backup, if there is a place for them. A backup that fails stops the change, unless the last one failed as well.
- **A second place** gets the copies whenever everything is backed up, and with them what it has missed because nobody could reach it. One run copies for up to 12 hours, and the next one copies the rest. Meanwhile, backups of single apps still go to the first place. The agent never deletes a copy because the backup in the first place is gone. If that place breaks, the user swaps the two, and restores from the copies.
- **A test** restores a backup into a folder on the node, and compares each file with its checksum. If there is no space for that, the test reads and checks all of it instead.
- **A restored app** starts next to the running one, with an address of its own that only administrators can open, or takes its place. In that case, the agent makes a backup of the running one first, and an undo brings it back. So does the agent itself [after an interruption](#after-an-interruption).
- **A volume, a folder, or a file** comes back on its own, while everything else of the app stays as it is. The app stands still meanwhile, and there is a backup and an undo here too. If another container uses the same files, the user has to stop it first. A folder that has backups of Nodekeep in it does not come back as a whole, because they would be deleted. The agent does not follow a link on the way to a file, because a container can put one there that leads out of its volume. The user can also download a file, or a folder as a ZIP file of up to 2 GB. The history shows who has done so.
- **A whole node** comes back with `nodekeepctl restore`: the settings, the people with their passkeys, the secrets, and then each app from its newest backup. If that stops too early, the same command goes on. A file next to the database says until the end what is back already: the settings, the secrets, and the data of an app never come back a second time over newer ones. Backups that the node itself makes meanwhile do not count, because it does not have everything yet. If somebody has started an app before all of its data was back, it stays as it is, and the run names it: `Restore` under `Backups` brings back the rest.
- **The last 31 days** of attempts are a fact of their own: when, whether it worked, and whether a test could restore it. So the page shows a night also after its backup has gone away, or after the backups have got another place. See [`attempts.go`](../internal/agent/backup/attempts.go).
- **Old backups** go away by themselves. What remains is all of the last 3 days, one for each of 14 days, 8 weeks, and 12 months.

The agent mounts a disk for backups only while it uses it. For SFTP, the node has a key of its own, which comes from the recovery key: a new node can therefore open the old backups without another change on the server.

## Automation

A job starts a change by itself: at a time, every few hours, or after there is a new version of an app. Four jobs come with Nodekeep. They back up everything and test a restore, scan for vulnerabilities, look for new versions, and check the hardening. None of them installs anything. The search for new versions leaves a run only if there is a new version of an app or a service. Otherwise the agent remembers only when it has looked and what it has found, such as patches for the node, a newer playbook, or that nothing has answered. The list of jobs shows that.

Your own jobs run [playbooks](playbooks.md) for Ansible. The agent installs `ansible-core` from Debian with the first one, and runs a playbook as root on this node:

- **A check comes first.** It says what a playbook would change, and Nodekeep runs a playbook only after a check of the same version. Whoever saves a job agrees to its later runs. If they have seen that version in the form, its first run makes the check itself. The form sends which version that was, and it counts only if it is still the newest. An undo brings back only what somebody had seen before.
- **One change saves a playbook and its job**, and one undo takes both back. A template is a playbook that comes with the agent, see [`template.go`](../internal/agent/playbook/template.go). The form asks for its variables, and the agent works out from the name and the value of each which field fits, such as the list of apps.
- **Apps change through Nodekeep.** The modules of the collection `nodekeep.core` ask the agent for the same plans that the web interface does. Each one is a run of its own in the history, below the run of the playbook.
- **If a task fails**, Nodekeep takes back what the playbook has changed in apps. What other modules have changed on the node stays.
- **The text is checked before it is saved.** A playbook is one file for this node, and nothing in it may change something during a check.
- **One from GitHub is a copy.** The agent stores the commit with it, and fetches the file itself instead of taking it from the browser. The hourly search for new versions looks for newer files, see [`playbookfiles.go`](../internal/agent/playbookfiles.go). As long as a branch has not changed, that takes one request for all playbooks from it. The user gets a newer file only by a change that names the commit they have seen.
- **Repositories are untrusted.** The agent bounds how many files it reads, their size, and the time, and counts what aliases stand for before it writes them out. The token for GitHub goes only to `api.github.com`. If GitHub refuses it, the agent asks once more without it, so that public repositories still work. While a playbook from GitHub runs, its lookup gets only the secrets that the file names.

One job runs at a time. If the node was off at its time, a job of Nodekeep starts as soon as it is back. One of yours does so up to an hour later, and otherwise waits for its next time.

## Messages

Every minute, the agent looks for what the user does not know yet:

- an app or a service that has not worked for some minutes. A container keeps restarting, fails its health check, or has ended with an error, or nothing answers at the address of the app. The agent asks for the page at the container itself, because Traefik would answer with the sign-in.
- a job that has failed, or something that has had no new backup for long. That is after the job for the backups has missed its time three times, but not before two days, or after a week without the job.
- a certificate that ends in less than two weeks, although Traefik should have renewed it, or a sign-in of the VPN that ends soon
- a new vulnerability with a patch, or one that is attacked before there is a patch
- a new version of an app, once for each version, and all of a look in one message. The services of the platform are left out, because Nodekeep brings their versions.
- a registry that has not told the versions of an image for a day, and once more when it does again. A shorter failure of the internet is no message.
- a file system on a disk that is 90 % full, until less than 85 % are used. Servers on the network do not count, because the agent would wait for one that does not answer.
- a disk in use that is missing or that the node cannot mount, and that it is back
- a disk that is about to fail, has new damaged sectors, or has used 90 % of its life
- heat above 80 °C, or hardly any free memory, for 10 minutes. The memory is short if less than a tenth of it is free, and less than 1 GB. What ZFS uses as a cache counts as free, because ZFS gives it back.
- a program that the kernel has stopped because no memory was left. Several within an hour are one message, also if the node restarts in between.
- a Raspberry Pi whose power supply gives too little voltage again within an hour. Each time takes only a moment, so the agent reads in the log of the kernel when it was. This is over after a day without it.
- a service of Debian that has failed, unless it only waits or tidies up. The one that loads the firewall when the node starts counts too.
- a new version of Nodekeep
- somebody who signs in from a device that nobody has seen before. This message does not wait for the next minute, and it comes also if the device is accepted or signed out at once.
- somebody who turns on the terminal of the node, or uses it on another device or from another address. Each time is a message of its own, also if it can go out only later.
- somebody who becomes an administrator, and a new passkey. It does not matter whether that happens in Nodekeep or in Pocket ID. The message does not give the name of the passkey, because its owner chooses it.
- attackers that were blocked. One message names all of them, and there is at most one in 6 hours.
- an app that has sent as many emails as it may. There is at most one message in a day for each app.
- a tunnel that leads to an address for home. Traefik refuses its visitors, but somebody should know that it is there. A browser that comes from a container counts as one too. It is news again after 30 days without a visitor, or if the address was open from the internet in between.
- a device at home that shows another certificate than before. Its address leads nowhere until somebody accepts the new one.

The last five are for security. Nothing says later that they are over, and the person who has caused them hears of them too. About the sign-ins of one person, there is at most one message in 15 minutes, and also about their passkeys. The next one counts what has happened since. Otherwise, somebody could hide one message among hundreds.

The agent asks each disk with `smartctl` once a day how it is, and also when somebody opens the page Storage. It does not wake a disk that sleeps. It keeps the last answer in its database, so it knows how many damaged sectors there were before. Some enclosures for USB do not pass the question on. Nothing is known about their disks then, and that is no problem. A disk that is about to fail can refuse an answer, so it stays that way until it says that it is well again. A message calls a disk by the name of its file system, or by its model if that is not mounted, because anybody can choose the name of a stick. If two disks have the same name, such as those of a RAID, it adds the serial number.

The Overview shows what is wrong with the disks at Storage, and the rest at Nodes, for as long as it lasts. It does so also if nobody has turned on messages, and after a restart of the agent. Both have the same limits and the same words.

The agent sends each of these once, as a push message through [ntfy](https://ntfy.sh) or by email, with [the mail server](#emails-of-apps) that the apps use too. A message that nobody takes comes again later. The tokens and passwords for this are in OpenBao.

If the whole node is down, nobody sends anything. So every 5 minutes, the agent can call an address at a service that tells the user when these calls stop. The request says nothing about the node, and the agent does not follow the service to another address. It needs neither Docker nor OpenBao for this. If the DNS server that the host knows does not answer, which can be CoreDNS on this node, the agent finds the name of a service in its own settings, or asks a DNS server on the internet. This holds for messages too. A call that fails is no entry in the history. The page says since when it has not worked, and that ends with the next call that works. Whoever knows the address of a topic or of this service can use it, so neither is in the history, in the log, or in the file with all settings.

## Emails of apps

There is one mail server, for the messages of Nodekeep and for each app that may send emails. The connection to it is always encrypted, and its certificate has to be valid. No app gets its password. Instead, the agent has a small SMTP server, the relay, which takes the emails of apps and hands them on.

- **Only containers reach it.** The relay listens at the address of the node in the network `bridge` of Docker, usually `172.17.0.1`, on port 5587. It runs only while an app may send emails.
- **An app needs two things to send**: a container whose address Docker has given to this app, and the user and the password of the app. The password is a random one in OpenBao, and works for nothing else. Whoever connects from another address hears nothing.
- **The relay says who the sender is.** It replaces the address in `From` by one such as `photos@home.example.dev`, or by that of the mail server if all apps send from there. The name stays, but the title of the app follows it, so that no app can write in the name of Nodekeep or of another app. `Reply-To` stays too.
- **Nobody can hide a second email in the first one.** The relay refuses an email with a line that does not end with CR and LF, because another server could see the end of the email there. The names of the recipients never get into a command unless they are valid addresses.
- **There are bounds**: 50 recipients and 25 MB for an email, 5 connections for each app, and 20 for all. Whoever is not an app that may send takes none of these. A connection ends after three wrong passwords, after a minute without a password, and after 5 minutes without an email. After 30 emails that have failed within 10 minutes, an app has to wait, so that the mail server does not block the node.
- **The app waits until the mail server has the email**, and hears what that one says. So the agent keeps no email, and has no queue. If the mail server does not answer within 30 seconds, or OpenBao is locked, the app gets an error that says to try again later.
- **The history of the emails** has the app, the time, the number of recipients, and whether the mail server has taken it, for 30 days. It has neither the text nor an address, also if the answer of the mail server names one.
- **The limit** counts the recipients of the last 24 hours in this history, so a restart changes nothing. An email counts too if the mail server has got all of it but has not said that it takes it. Otherwise, an app that chooses the moment could send as many as it wants.

Between an app and the relay, there is no encryption. An email goes from the network of the app directly to the agent, and leaves the node only encrypted. A certificate for the relay would have to come from Nodekeep itself, and each app would have to be told to trust it. An app can sign in with CRAM-MD5, which does not send the password.

The variables for email are in the second file next to the Compose file, like all that the agent adds. The agent writes them each time it starts the app.

## A new version of Nodekeep

Nodekeep asks GitHub for the newest release every hour. The Overview and the page Nodes, Platform offer it. An update is a plan like any other, and has three steps:

1. The agent downloads the archive, checks its signature, and starts the new program once, to ask it for its version.
2. `deploy/update.sh` of the new release, which systemd runs on its own, stops the agent, keeps its programs and its database, and starts the new agent. If that one does not run, the script brings back both.
3. The new agent goes on with the same run, and brings the platform to its version. If this fails, the script brings back everything as well.

Whoever replaces only the agent, for example with the installer, gets the third step by itself.

There is no key for the signature that somebody could steal. GitHub vouches for each run of a workflow, and [Sigstore](https://www.sigstore.dev) gives the run a certificate for some minutes and writes the signature into a public log. The agent takes a release only if

- the certificate is for `release.yml` of this repository, by its name and its number, on the branch `main` or on the tag of the version,
- the signature is for an archive with exactly this content and this name, so that an old release cannot pass for a new one, and
- the program inside says that it has the version.

The keys of Sigstore change over time. The agent gets them once a day, when it needs them, and goes on for some days with those that it has. Without them, it installs nothing.

The release workflow has a job for each step. The jobs that run code of the repository can neither sign nor publish. Before a release appears, one of them installs it with the code of the agent, and with the one of the release before. So no node ever finds one that it has to refuse.

## The node itself

The agent changes the settings of Debian through the programs that keep them, and never beside them:

- **Name and time zone** change with `hostnamectl` and `timedatectl`, and in `/etc/hosts`.
- **The address at home** belongs to NetworkManager, systemd-networkd, or ifupdown, whichever keeps the network. The agent adds a new fixed address next to the old one at once, and moves the names, the firewall, and the platform to it. The old one goes with the next restart. If the node then does not reach the router, the agent brings back the old settings and restarts once more.
- **A restart** is a run like any other. Before it, the agent writes down which boot it was. After it, the run continues, and ends once the platform is healthy again.
- **Keys for SSH** are lines in the file of a user. Nodekeep says so if a user cannot sign in any more without a key.
- **Services** can be restarted and stopped, except those that Nodekeep or the network needs. Those that nobody needs can be removed, see below.
- **A shell of root** runs for the page Terminal, see below.
- **A clean-up** removes old images, what builds have left, downloads of `apt`, and old parts of the log, see below. Volumes are data, and stay.

### Images and the clean-up

[`images.go`](../internal/agent/images.go) decides what each image is for:

| Role | What it means | Clean-up |
| --- | --- | --- |
| In use | A container uses it, also one that is stopped or that Nodekeep does not manage, or an app or a service starts with it. | stays |
| One back | `Undo` of the last change needs it, or a removed app that can still come back. Of the services, it is the image that Nodekeep came with before, for an update that fails. | stays |
| Old version | An app or a service has used it before that. | goes |
| Not used | It belongs to nothing. | goes |
| Built here | It was built on the node, and no registry has it. | stays, until somebody removes it |

The versions of the apps and services say which images they need. If the name of an image has variables, the secrets of the app and the defaults in its file tell what they stand for. While nobody knows that, such as when OpenBao does not answer, each image that could be meant stays. Where no version says which image came before, because Nodekeep or a secret has changed it, the one that was used last stays. An image of the same repository that nothing names is an old version.

Right before the agent removes an image, it looks once more whether something needs it by now. While an app or a service changes, no old image goes at all, because the app may have just downloaded it. Once an hour, the agent writes down which images are in use, so that it knows later when that was the last time.

Images share layers, so their sizes add up to more than they take. The agent therefore counts layers: a clean-up frees those that only the images have that go. This is the number that the page shows before, and after it the run says what was freed.

### Services that nobody needs

[`daemons`](../internal/agent/daemons) finds out who needs each service of the node, and removes those that nobody does.

- **The verdict** is Needed, In use, Not needed here, Unknown, or Not checked. Needed are the services of the node itself: network, SSH, disks, Docker, and Nodekeep. For some programs of Debian, such as Samba, NFS, and CUPS, the agent knows where to look: shares, mounts, printers, paired devices, volumes, the folders that apps see, who is connected right now, and other units of systemd. For what is only there now and then, it also reads the tasks of the node, the scripts that they start, and the playbooks. Any other program is Unknown, and so is one that somebody has added by hand. Not checked means that a check has failed, for example because Docker does not answer. Then the page does not offer to stop the service. Programs that protect the node, such as `fail2ban` and `auditd`, are in use in any case. The agent never guesses that something is not needed. If it cannot find out which ports are open, it says that too. The Overview only advises to remove such a service. It never has a sign in the menu, because the node is fine with it. One that has failed has one.
- **What goes along** comes from `apt`, which only simulates it: the packages that need the service, and those that have only come along with it. A package that the node, Nodekeep, or another service in use needs stays. If the service cannot go without it, if a package is on hold, or if it is installed for two architectures, Remove is not possible. The answers of `apt` take a small computer some seconds. So the agent asks ahead, with the lowest priority, after its start and whenever the packages have changed, and remembers the answers until the next change.
- **Before anything goes**, the agent makes a file of each package with `dpkg-repack`, and an archive of the settings, with a SHA-256 for each. It also keeps the packages that stay but are built from the same source, because some of them only work together in the same version. Together with the state of the units, all this is in `/var/lib/nodekeep/copies` for 30 days. Then `dpkg` removes exactly the packages of the plan, and refuses if another one needs them. Last, the agent looks whether everything else still runs.
- **Undo** installs the packages from the files, also without the internet. What another removal has taken since comes from the files of that one. If a file is damaged, or a library that stayed has got a patch since, the packages come from Debian. Without the internet, the library goes back to the version of then too, and the run says so. Settings that are still on the node stay as they are, and missing ones come from the archive. Then the units start as before. If the power fails during the removal or the undo, the agent brings the service back, or completes the undo, after the next start.
- **Settings stay** in `/etc` after the 30 days, as Debian itself does it. The agent runs no scripts that delete data.

### The terminal

[`nodeterminal.go`](../internal/agent/nodeterminal.go) decides who gets a shell of root, and [`shell`](../internal/agent/shell) runs it.

- **Turning it on** gives one administrator the right to it for 30 minutes. The agent keeps this right in its memory only, so a restart ends it. A playbook and `nodekeepctl` cannot turn it on. There is one shell at a time, and one run in the history for each.
- **The place** counts as for the sign-ins from a new device: a private network of the node or the VPN, but neither a container nor a tunnel, see [At home, or from the internet](apps.md#at-home-or-from-the-internet). `nodekeep-server` passes on the address and whether a tunnel was in between. The agent looks at both before somebody turns on, opens or sees the shell, and then every 30 seconds, together with the session and the rights of the person. Somebody who tries it from elsewhere is in the history, and so is another device or address of the person that uses the open shell. While Docker does not answer, the networks count that it had last. So the terminal can repair Docker, unless the agent has started only after Docker has failed.
- **systemd runs the shell** as a service of its own in `nodekeep-terminal.slice`, with a limit for memory and processes. It ends with everything in it: when the shell ends, when the right does, when no page has shown it for 30 seconds, and with the agent, also if that one crashes. Only what root hands over to somebody else, such as another service of systemd or cron, goes on.
- **The recording** is what the shell writes, with the times and the size of the window, in the format of [asciinema](https://docs.asciinema.org/manual/asciicast/v2/), compressed. What somebody types is in it only if the shell shows it. The shell also writes an invisible mark before each command, and the agent counts these. A shell that the agent cannot record ends, and so does one that has written 32 MB. An entry in the history has the SHA-256 of what the agent has written, not of what is on the disk at the end. So the page says so if the shell itself or somebody later has changed or removed the file. If the agent ends before the shell, the next one completes the recording with the checksum of the file as it finds it, and the history says that. An open recording can be seen only where the terminal can be used. Recordings go after a year, and earlier if all of them take more than 200 MB. Files without a recording go after a day. They are not in the backups. [`recordings.go`](../internal/agent/recordings.go) does all that.

## Disks

The greatest danger is to erase the wrong disk. So a plan stands for one disk with exactly what is on it:

- **Its identity** comes from the WWN or the serial number, the size, and the partitions with their file systems. A disk without a number is known by its connection instead. Two disks that look the same cannot be used.
- **Nothing that is in use** can be chosen: the agent looks at what is mounted, at swap, at `/etc/fstab`, `/etc/crypttab`, and the units of systemd, at the volumes of Docker, at the places of the backups, and for marks of a RAID, LVM, ZFS, or encryption. Those can also be left from another life of the disk, so the agent erases none of them.
- **Right before the first write**, the agent looks at everything again. It opens the disk alone, which the kernel refuses while anything uses it, and compares the number that the kernel has for this very device. As long as it is open, no other disk can take its name.

An interrupted erase leaves a disk that nobody uses, and that can be erased again. There is no undo for it. All other changes can be taken back.

A disk in use has three units of systemd: one that mounts it at `/srv/NAME` by its UUID, with `nofail`, `nosuid`, and `nodev`; one that limits how long a start of the node waits for it; and one for the time when it is missing. All of them come before Docker. The agent does not change `/etc/fstab`.

**A missing disk** must not look like an empty one. An app could take its files for deleted, or fill the disk of the system. The empty folder below the mount is immutable, but Docker would still start a container with it. So the third unit mounts something there that answers each access with an error. Docker then refuses to start a container that needs the folder.

The agent looks every 10 seconds. It notes the containers that ran with the disk, and stops them. It mounts the disk again only when none of them runs any more, because whoever still runs keeps the old mount. If a program on the node has something open on a disk that is gone, the agent takes the dead mount away from the folder. Then it starts what it has noted, without a test: whether an app works is not a question of the disk. What Docker refuses to start, it tries again after a pause.

The node checks a file system before it mounts it. This can take longer than a start of the node may wait, so the check goes on by itself, and the agent mounts the disk afterwards. If a disk cannot be mounted, the agent tries it again every 10 minutes. `Fix` runs `e2fsck`, `xfs_repair`, or `fsck.exfat`. For btrfs, it only mounts the disk again, because the kernel repairs there what is safe.

**Another computer** can have changed a disk while it was away. If a folder that a container needs is now a link that leads off the disk, the agent does not start the container, and says where the link leads. It also does not follow links on a disk to the backups. This is no protection at a start of the node, when Docker starts the containers itself.

**Another disk** can take the name of a missing one. The agent then forgets what it has noted, because an app without its files would start from nothing.

**Backups on a disk in use** must not be in a folder that an app can write to. Whoever takes over the app could delete them. The agent refuses such a place, and such an app. For a folder that is on no disk in use, it only warns.

### Moved data

An app keeps its `compose.yaml` when its data goes to another disk. A document of its own says where each volume and each folder is, and the agent adds that to what it gives to Docker Compose, see [`placement.go`](../internal/agent/apps/placement.go). Everything that asks for the files of an app takes this into account: backups, restorations, sizes, and the check whether a disk is missing.

Docker cannot move a volume or change its options. So the agent removes it, after its files are safe, and makes a volume with the same name that leads to a folder, such as `/srv/media/nodekeep-volumes/photos_data`. It makes it through the API of Docker, because Docker Compose would want to make a volume anew whose options have changed. If the folder does not exist, for example because the disk is missing, Docker does not start the container.

- **The copy** is made by the agent itself, see the package [`mirror`](../internal/agent/mirror/mirror.go). It keeps owners, rights, times, links, hard links, ACLs, extended attributes, and the holes of sparse files. It reads with the lowest priority while the app runs, and once more when the app stands still. A file that has kept its size and its time, but was changed in the meantime, is compared byte by byte.
  The disk to which the data goes can have come from another computer, and other apps can change it. So the agent follows no link there: it opens each folder from the one around it. If an older copy is left in the new place, the agent takes from it what has not changed, and leaves it as it is.
- **The comparison** looks at everything about each file while the app stands still, and reads all files that have changed since the copy began. The copy is on the disk before the apps switch to it.
- **The switch** is one entry in the database. Before it, an interrupted run leads back to the old place, and the copy is deleted. The containers are made again before the old folders go, because Docker makes an empty folder for a container that misses one. After the switch, the next start of the agent goes on to the new place. Docker may have started the old containers by then, so the agent copies what they have written first. If the apps do not work in the new place, the agent makes a second copy for the way back, from the original and what is new since. Only once that is complete does it take the place of the original. If the new disk is gone, the repair waits, and `Start` goes on with the old data after a question.
- **The old copy** is moved aside on its file system, into `nodekeep-volumes/.old`. The agent deletes it after 7 days, if the data with which the app works is there. Three kinds of copies only the user deletes: one whose newer data is missing, what an undo leaves behind on a disk that was missing, and one that a failing disk did not let the agent move aside.
- **`nodekeep-volumes`** belongs to root alone. Whoever can change the folder around it could lead a volume to any place of the node, so no app may have all of a disk on which another one has volumes. For an app that only reads, or that has all of the node, the agent only warns.
- **The new data of a database** after [an update of PostgreSQL](apps.md#a-newer-major-version-of-a-database) goes beside the old one.
- **What stays**: volumes that others use too, or that are older than the app; folders that are not below `/srv`, that others use too, or that have backups or another disk in them; single files; and what a link leads to.
- **No fixed limit** ends a copy or a backup. A copy ends if the disk is nearly full, and a backup if nothing has moved for 12 hours.

How much space an app takes is what is in its volumes and folders. A folder that several apps see counts for the one that writes to it. The agent measures this at most every 10 minutes, with the lowest priority.

## Files

[`internal/agent/files`](../internal/agent/files) is the only code that works on the files of disks and apps. The agent is root, and an app can change its own files at any moment, also put a link in the place of a folder. So the agent opens a place once, and everything else happens below this open folder. The kernel refuses each step that leads out of it or over a link (`openat2` with `RESOLVE_BENEATH` and `RESOLVE_NO_SYMLINKS`), and the last part of a path is no exception. The agent opens a file without its content first, looks at what it is, and reads or writes only usual files: no device, no socket, and no pipe.

**A place** is a disk in use, `/srv` without the disks in it, a volume, or a folder that an app has and that is not a part of the system. Each call looks again whether the place is allowed, and whether its disk is there. Only while files arrive, the agent asks Docker at most every three seconds. Folders of a database that runs, of the backups, and of an app whose data is on its way to another disk cannot be changed. The last ones stay as they are until an interrupted move is repaired, also between two attempts. In the other direction, no data moves while a run or an unfinished upload brings files to its folder. An unfinished upload to a volume goes on in the new place. An undo that would bring a file back to a folder from which an app has moved with its data is refused, and names the new place. The agent compares where the data of each app was at the time of the change with where it is now. The folder `nodekeep-volumes` of a disk is not a part of it: each volume in it is a place of its own, with the same address as before the move.

**The size of a folder** needs a look at all files in it. The agent answers after 5 seconds at the latest with the folders that it has counted, and the page asks again for the others. It completes the folder that it has begun also if nobody waits any more. It remembers each size for a minute, and for longer if it took long to count.

**Adding a file** needs many requests, because one has at most 4 MB. `StartUpload` returns how much is there already, from the same file at the same folder, with the same size and time. `WriteUpload` appends one piece, which has to begin where the file ends. `FinishUpload` reads the file from the disk again, and compares its SHA-256 with that of the browser. Browsers cannot hash a large file as a whole, so it is the hash of the hashes of all pieces. Until then, the file has a hidden name in the folder where it belongs, and only its last step gives it its own. The agent notes this name before, so it knows after a power failure whether the file is there. A page that asks again, because an answer has not arrived, gets the same one, and never makes a second file. The agent removes what is not complete a day after the last piece, or later if the disk is away.

**Downloads** are requests of the browser itself, so that it saves them to its disk and goes on after a break. `PrepareDownload` checks the files, writes an entry into the history, and returns an address. It works for a day, and only for the same person. The answer is always an attachment of an unknown type, so that no file runs as a page of Nodekeep. An archive is made while it is sent.

**Moving** within a file system is one step of the kernel. To another one, the agent copies everything under hidden names, looks whether the old files have changed meanwhile, gives the copies their names, and only then removes the old ones. If the power fails before the copies have their names, they go away. After that, the agent removes the old files when it starts again, except those that somebody has changed since the copy. It never undoes the move while old files are still there. Nothing ever takes the place of an existing file, unless the user has chosen `Replace`.

## Logs and search

The agent searches a log itself, because Docker and the journal have much more of it than a page can show. A text is only compared, and never a pattern or a part of a command. A search ends after 20 seconds or a million lines of each source, and an answer has at most 5000 lines. The page says if there are older ones, or how far back the agent has read. The same call then goes on with new lines that fit.

The search of the web interface runs in the browser, on the same lists that the pages show, and sorts what it finds into places, actions, and logs. It loads them only once somebody opens it, and only administrators have it. It knows the names of secrets, and never their values. An action in it makes the same change as the button, and appears only where the button would, see [`offers.ts`](../web/src/pages/offers.ts).

## Data

| Path | Content |
| --- | --- |
| `/var/lib/nodekeep/nodekeep.db` | Settings, sessions, devices, runs, and history. Never a secret. |
| `/var/lib/nodekeep/keys` | The key that opens OpenBao, and the access of the agent to it |
| `/var/lib/nodekeep/stacks` | The files of each service and app, as Docker Compose uses them |
| `/var/lib/nodekeep/data` | The data of the services |
| `/var/lib/nodekeep/copies` | What a changed file of a disk or an app was before, and the packages and settings from before a patch or a fix, or of a removed service, for 30 days |
| `nodekeep-volumes` at the top of a file system | Volumes that have moved there. `.old` has the copies from before a move, and `.removed` what somebody has removed, for 7 days. |
| `/var/lib/nodekeep/update` | The programs and the database from before, during an update of Nodekeep |
| `/var/lib/nodekeep/terminal` | The recordings of the terminal of the node |
| `/var/lib/nodekeep/load.jsonl` | How busy the node and its containers were in the last 30 days, and how hot the node was. The agent writes averages over ten minutes, once an hour. |
| `/var/lib/nodekeep/sigstore` | The keys of Sigstore, which the agent downloads once a day. It may be deleted. |
| `/var/lib/nodekeep/firewall.nft` | The rules of the firewall, if it is on |
| `/var/lib/nodekeep/outgoing.json` | Where apps have connected to in the last 30 days, written once an hour |
| `/var/cache/nodekeep` | What makes backups faster. It may be deleted. |
| `/var/lib/nodekeep/scanner` | The scanner and its lists, about 2 GB. It downloads them again about once a day, so a disk or a durable card is better than a cheap one |

Values of secrets reach Docker Compose through files in memory, which exist only while a container is created, or as variables of its process.
