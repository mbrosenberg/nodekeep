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
| `nodekeepctl` | root, on the node | Sets up the node, and examines it when the web interface does not work. |

[`proto/nodekeep/v1`](../proto/nodekeep/v1) is the contract that all of them speak, from the browser to the agent. Only its generated code is committed next to it.

## The agent decides

The server is the part that faces the network, so nothing depends on trusting it:

- The agent accepts connections of root and of the user of the server only.
- The agent itself checks the tokens of Pocket ID, with keys that it fetches from the container of Pocket ID directly. It accepts only those that were made with a passkey.
- The agent keeps the sessions. The server knows the cookie of a browser only while it passes a call on.

## Every change is a plan

`PlanChange` takes one change and answers with a plan: the steps, what will be different, what is not reachable meanwhile, and what happens if a step fails. Nothing has changed yet. To apply a plan, the user confirms it with a passkey. The token of Pocket ID must contain the nonce of this plan, so that it is good for this plan alone, and the passkey must have been used after the plan was made.

`ApplyPlan` then starts a run. It performs the steps, and takes back what it has done if one fails. The run, its log, and who started it stay in the history, which is a chain of hashes: a changed entry breaks it. Changes that only look at something, such as a scan, need no passkey.

Root on the node needs no passkey, because root could change everything anyway.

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

A Compose file cannot take over the node: the agent refuses the socket of Docker, the networks and the names of the platform, files outside of the app, and everything else that would get past its checks. What is only unwise, such as a container that runs as root, is a warning in the plan.

The variables in a Compose file, such as `${DB_PASSWORD}`, come from OpenBao, where each app has a place of its own. An app that wants to talk to OpenBao itself gets a role that can open this place only, and the variables `OPENBAO_ADDR`, `OPENBAO_ROLE_ID` and `OPENBAO_SECRET_ID`. OpenBao records each of its requests.

A shell in a container is a run as well. It needs a passkey, ends after 15 minutes at the latest, and everything it shows stays in the history.

## Data

| Path | Content |
| --- | --- |
| `/var/lib/nodekeep/nodekeep.db` | Settings, sessions, runs, and history. Never a secret. |
| `/var/lib/nodekeep/keys` | The key that opens OpenBao, and the access of the agent to it |
| `/var/lib/nodekeep/stacks` | The files of each service and app, as Docker Compose uses them |
| `/var/lib/nodekeep/data` | The data of the services |
| `/var/lib/nodekeep/copies` | What a changed file of a volume was before, for 30 days |

Values of secrets reach Docker Compose through a file in memory, which exists only while a container is created.
