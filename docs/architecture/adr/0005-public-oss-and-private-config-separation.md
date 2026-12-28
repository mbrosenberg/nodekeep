# 0005: Public code, private configuration

- Status: Accepted
- Milestone: M0

## Context

Nodekeep is developed in public, while every installation contains private details: host names, addresses, application lists, and secrets. Projects that grow out of one person's server tend to leak such details into defaults, fixtures, and documentation.

## Decision

- This repository contains only generic code, contracts, and documentation. It has no defaults for a particular installation.
- Each installation keeps its configuration in a separate repository, private by default, that its owner controls. Nodekeep receives its location as a setting.
- Secret values belong in neither repository. They are stored in OpenBao.
- Examples and fixtures use reserved names and addresses: `example.home.arpa`, `node.example.net`, `192.0.2.10`, `203.0.113.10`, and `user@example.com`.
- All public content is in English.

## Consequences

- The repository can be cloned and tested without access to any real installation.
- The configuration format is a public interface. It needs a schema, a version, and migrations.
- Bugs that appear only in a real installation must be reduced to a generic example before they are reported.
- Reviewers check for private details. Trivy's secret scan catches some credentials, but not names or addresses.

## Alternatives considered

- **One repository with ignored local files:** a single mistake with `git add` publishes private data, and Git history makes that hard to undo.
- **A private fork for each installation:** mixes configuration with code and makes upgrades a merge.
