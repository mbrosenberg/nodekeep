# Security policy

## Reporting a vulnerability

Report vulnerabilities through [GitHub private vulnerability reporting](https://github.com/mbrosenberg/nodekeep/security/advisories/new). Do not open a public issue, discussion, or pull request.

Please include:

- the affected component and version (`nodekeepctl version`)
- steps to reproduce, or a proof of concept
- the impact you expect, and what an attacker needs beforehand

Replace real host names, addresses, and credentials with placeholders.

This is a volunteer project. We aim to acknowledge a report within 7 days, and to agree on a disclosure date with you once we have confirmed it. We publish fixes with a GitHub Security Advisory and credit you unless you prefer otherwise.

## Supported versions

| Version | Supported |
| --- | --- |
| Latest release | Yes |
| Older releases | No |
| `main` | Fixes land here first; not meant for production |

## Security model

Nodekeep separates the process that faces the network from the process that has rights. [The architecture](docs/architecture.md) explains the design. It has not had an independent review.

| Component | Trust | What limits it |
| --- | --- | --- |
| Browser | None | The agent checks the session of every call |
| `nodekeep-server` | Exposed, without rights | No data, no secrets, no Docker, read-only container |
| `nodekeep-agent` | Root | Unix socket only, fixed set of typed calls, a session of an administrator for everything but the sign-in |
| `nodekeepctl` | Root on the node | Needs root |

What this means in practice:

- **The session of an administrator is the key to the node.** Only the sign-in asks for a passkey. Whoever sits at an open browser of an administrator can change the node, so lock the screen of your computer. A session of Nodekeep ends after 12 hours, or after 2 hours without use. A page that is only open does not count as use.
- **A compromised server cannot sign in by itself.** The agent checks the tokens of Pocket ID, and only it can make a session. But such a server sees the sessions of those who use it meanwhile, and can do with them whatever these people can do. The history shows it. It also tells the agent from which device and address somebody signs in, so do not rely on that then.
- **The terminal of the node gives nobody new rights, but makes them easier to use.** An administrator can already run a playbook as root. So a stolen session is worth no more with it, except that everything goes faster. That is why the terminal is off until somebody turns it on, for 30 minutes and for that person alone. The agent opens it only for an address at home or in the VPN, looks at that and at the session again while it is open, sends a message to all who get those for security, also when another device or address uses the open terminal, and records what it shows. A compromised server chooses which address it tells the agent, so the place does not stop such a server. The recording is for you, and no protection from the person at the keyboard: root can delete it, or start something that the terminal does not end. The history has the checksum of what the agent has written, so a changed or removed recording is seen as long as the history is right. Root can also stop the agent and change the file before the next one makes the checksum. The history then says that there was an interruption.
- **Apps cannot act for you.** They have addresses below the one of Nodekeep, but no app gets the cookie of your session, and the server refuses requests that come from the page of an app or of another site.
- **An app can send data away unless you limit it.** [A limit](docs/apps.md#what-it-may-connect-to) closes everything else, but data can still leave through a service that you allow, and slowly through DNS questions. It holds only while the firewall is on.
- **The agent is root without a sandbox.** It installs packages, sets up the firewall, and controls Docker. A sandbox with so many holes would only look like protection.
- **Only passkeys count.** Each sign-in to Nodekeep needs one, also if Pocket ID still knows the user. Pocket ID can also open an account with a code from an administrator, so that a person can add their first passkey. The agent does not accept such a sign-in.
- **An app with a single sign-on trusts Pocket ID itself.** It also lets somebody in who has only opened the link for their first passkey, so send such a link to that person alone. The app keeps its own sessions: whoever leaves a group, or is blocked, stays signed in there until the app asks again, if the app alone asks for the sign-in at its address.
- **Tailscale decides who is in your VPN.** Its servers cannot read what your devices send, because only the devices have the keys. But they know your devices, their addresses, and when they are online, and they hand out the public keys. Whoever controls your account there, or Tailscale itself, can add a device. It then counts as one at home: the firewall lets it in, but Nodekeep, SSH, and each app that needs a sign-in still ask for one. Protect the account with a passkey or a second factor. The service of Tailscale runs as root on the node, and sends its own log to Tailscale. It is there only if you turn the VPN on.
- **OpenBao opens itself with a key on the node.** That protects copies of its data, but not against root on the node.
- **The recovery key opens all backups,** and they contain all secrets. A node that somebody else controls can also delete its backups, unless they are on a server that does not allow it.
- **Docker stores the environment of a container,** and so the secrets in it. Root on the node can read them.
- **Nodekeep installs a new version only if this repository has built it.** Each release has a signature of its release workflow, and the agent checks it before it runs anything of the release. Somebody who only replaces the files of a release does not get onto your node, for example with a stolen token that may write releases, but neither tags nor `main`. Whoever can push to `main` or push a tag, or controls the account at GitHub, can build a release that every node accepts. The same holds for GitHub itself.
- **The installer does not check this signature.** It compares only the checksum, which comes from the same place as the release. That detects a damaged download, but no attacker. You can [check a release by hand](docs/install.md#check-a-release-by-hand) before.
- **Root on the node is outside the model.** Root can control the agent and everything it manages, and can rewrite the history.

### In scope

- Using Nodekeep without a sign-in, or signing in without a passkey
- Acting for somebody who is signed in, from an app or from another site
- Reaching the node from the server other than through the calls of the contract
- Secrets in a log, an error, or the database
- Compromising the build or release pipeline

### Out of scope

- Attacks that already require root on the host
- Vulnerabilities in third-party engines such as Docker, unless Nodekeep's use of them causes the problem
