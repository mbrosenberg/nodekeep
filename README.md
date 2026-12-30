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

Nodekeep turns a new Debian 13, such as a Raspberry Pi with 2 GB of memory, into a server for your own apps, and lets you manage all of it on one page.

- **Passkeys only.** Nobody has a password. Each change shows first what it will do, and happens after you confirm it with your passkey.
- **Everything included.** DNS at home, HTTPS, sign-in, a firewall, and a safe for secrets are installed and managed for you.
- **Every vulnerability, one by one.** Nodekeep scans the node and every container, says what matters, and patches a single package if that is all you want.
- **Hardened like a company server.** Nodekeep compares Debian with the CIS Benchmark, shows what is open, and fixes it. If a fix would lock you out, it goes back by itself.
- **Backups that work.** Nodekeep encrypts them, tests them, and brings back a single app or the whole node.
- **Automation.** Backups, scans, and checks run by themselves. Your own Ansible playbooks can update several apps in the right order.
- **It calls you.** A push message or an email says when something does not work, or when there is a patch.
- **Always a way back.** A change that fails is taken back, and the history shows who did what.

## Install

You need a domain and a new Debian 13. On the node:

```bash
curl -fsSLO https://github.com/mbrosenberg/nodekeep/releases/latest/download/install.sh
```

```bash
sudo bash install.sh
```

[The guide](docs/install.md) explains the choices.

## More

[Architecture](docs/architecture.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

Nodekeep is available under the [Apache License 2.0](LICENSE).
