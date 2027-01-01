<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-lockup-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/logo-lockup-light.svg">
    <img alt="Nodekeep" src="assets/logo-lockup-light.svg" width="520">
  </picture>
</p>

<p align="center">
  <em>Run your home server from the browser, without SSH and without passwords.</em>
</p>

<p align="center">
  <a href="https://github.com/mbrosenberg/nodekeep/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/mbrosenberg/nodekeep/ci.yml?branch=main&label=CI&logo=github"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/github/license/mbrosenberg/nodekeep?color=10b981"></a>
</p>

<p align="center">
  <img alt="The overview: how busy the node was in the last 24 hours and what happened, how each part of it is now, and what changed" src="assets/overview.png">
</p>

Nodekeep turns a new Debian 13, such as a Raspberry Pi with 2 GB of memory, into a server for your own apps, and lets you manage all of it on one page.

- **Passkeys only.** Nobody has a password. You sign in once with your passkey, and from then on a click does what it says.
- **Everything included.** DNS at home, HTTPS, sign-in, a firewall, and a safe for secrets are installed and managed for you.
- **Popular apps at once.** Immich, Nextcloud, Vaultwarden, and others start without a Compose file, with random secrets and a single sign-on if they support one.
- **Your apps, from anywhere.** Nodekeep sets up a VPN with Tailscale. Your phone and your laptop reach the node on the road, and your router needs no open port.
- **Every vulnerability, one by one.** Nodekeep scans the node and every container, says what matters, and patches a single package if that is all you want.
- **Hardened like a company server.** Nodekeep compares Debian with the CIS Benchmark, shows what is open and what a fix would change, and fixes the rules that you choose. If a fix would lock you out, it goes back by itself.
- **Backups that work.** Nodekeep encrypts them, tests them, and brings back a single file, an app, or the whole node.
- **Automation.** Backups, scans, and checks run by themselves. Your own Ansible playbooks can update several apps in the right order.
- **It calls you.** A push message or an email says when something does not work, when a disk is about to fail, when there is a patch, or when somebody signs in from a new device.
- **One mail server for all apps.** You enter it once. Each app that may send emails gets its settings by itself, and never sees the password.
- **Always a way back.** A change that fails is taken back, and the history shows who did what.

<p align="center">
  <img alt="Security: how high the risk is and why, what all patches change, and the vulnerabilities of the node, the platform, and each app" src="assets/security.png">
</p>

## Install

You need a domain and a new Debian 13 (arm64 or amd64). On the node:

```bash
curl -fsSLO https://github.com/mbrosenberg/nodekeep/releases/latest/download/install.sh
```

```bash
sudo bash install.sh
```

[The guide](docs/install.md) explains the choices. To look around first, `make dev` runs the web interface on your computer with [made-up data](CONTRIBUTING.md#development).

## Documentation

| | |
| --- | --- |
| [Install and use](docs/install.md) | Domain, certificate, people, backups, updates, and what to do if something does not work |
| [Apps](docs/apps.md) | What an app needs, how it gets its secrets, and who can open it |
| [Playbooks](docs/playbooks.md) | Changes with several steps, written for Ansible |
| [Architecture](docs/architecture.md) | How the parts work together, and why |
| [Security policy](SECURITY.md) | The security model, and how to report a vulnerability |
| [Releases](https://github.com/mbrosenberg/nodekeep/releases) | What is new in each version |

## Contributing

Bug reports, ideas, and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to start, and everyone follows the [code of conduct](CODE_OF_CONDUCT.md).

## License

Nodekeep is available under the [Apache License 2.0](LICENSE). Its web interface contains the fonts Archivo and IBM Plex Mono, which are under the [SIL Open Font License 1.1](web/public/fonts-license.txt).
