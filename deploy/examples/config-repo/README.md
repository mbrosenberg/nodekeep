# Example configuration repository

Copy these files into a private Git repository. Nodekeep compares it with the containers on the host, and applies changes that an administrator has reviewed.

- `nodekeep.yaml` lists the stacks. It is optional.
- `stacks/<name>/compose.yaml` defines one Compose project with the name of its directory.

Nodekeep does not support `include`, `extends`, several YAML documents in one file, and building images. Do not commit secrets: store them in OpenBao, and mention their paths in the Compose file.

[Install Nodekeep](../../../docs/guides/install.md#4-connect-the-configuration-repository) explains how to connect the repository.
