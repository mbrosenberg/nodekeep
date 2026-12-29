# Example configuration repository

Copy these files into a private Git repository. Nodekeep compares it with the containers on the host, and applies changes that an administrator has reviewed.

- `nodekeep.yaml` lists the stacks, and can tell what each of them is for. It is optional.
- `stacks/<name>/compose.yaml` defines one Compose project with the name of its directory.
- `stacks/<name>/secrets.yaml` names the secrets that the stack reads from OpenBao. It is optional. The agent writes their values to a file in memory when it applies the stack, and the Compose file names that file in `env_file`. The stack `budget` shows both files.
- `waivers.yaml` lists the known vulnerabilities that you have decided to accept, each with a reason. It is optional.
- `firewall.yaml` describes the firewall of the host. It is optional, and takes effect only if the agent has the [drop-in for the firewall](../../README.md#8-firewall).

Nodekeep does not support `include`, `extends`, several YAML documents in one file, and building images. Do not commit secrets: store them in OpenBao, and name them in `secrets.yaml`. No file here contains a value.

[Install Nodekeep](../../../docs/guides/install.md#4-connect-the-configuration-repository) explains how to connect the repository, and the [deployment reference](../../README.md#2-configuration-repository) describes each file.
