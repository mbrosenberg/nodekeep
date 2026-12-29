# 0009: Secrets in OpenBao and step-up

- Status: Proposed
- Milestone: M3
- Changes: the check of the authentication method in [ADR 0004](0004-oidc-and-passkey-step-up.md); the rest of that record still applies

## Context

[ADR 0003](0003-config-as-git-and-sqlite-wal.md) gives secret values one home, OpenBao. [ADR 0004](0004-oidc-and-passkey-step-up.md) requires a step-up before sensitive operations. M3 connects both: administrators manage secrets in Nodekeep, and confirm their identity before each change or shortly before it. [ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md) requires a decision for the new RPCs.

## Decision

### RPCs

- Add `GetSecretsStatus` and `ListSecrets`, which read, and `PutSecret` and `DeleteSecret`, which change something. Only the agent talks to OpenBao; the server has no address, credentials, or network path for it.
- **No RPC and no endpoint returns a value.** Nodekeep shows paths, names of keys, versions, and times. ADR 0004 mentions revealing a secret as an example; there is no such function. The key names come from the `subkeys` endpoint of OpenBao, so the policy of the agent does not have to permit reading values.
- `DeleteSecret` removes all versions and is the first operation of the class `destructive`. The policy still denies that class, except for actions on an explicit list with this one entry.

### Paths and keys

- Nodekeep manages `secret/platform/<service>/<topic>` and `secret/apps/<app>/<topic>` in a KV version 2 engine, and nothing else. The parts follow the same rule as names of stacks, `^[a-z0-9][a-z0-9_-]{0,63}$`.
- Keys look like environment variables, `^[A-Z][A-Z0-9_]{0,127}$`. A secret has up to 64 of them, with up to 16 KiB for each value and 48 KiB in total.
- The agent and the server share the code for these rules, and tests compare it with the contract and the web interface.
- An update replaces the complete secret, because the interface cannot show what is there. It contains the version that the user has seen, and fails if another one is current.

### Connection to OpenBao

- The client uses the standard library and only the requests it needs. It follows no redirects and uses no proxy, because either could pass the token on to another host.
- Addresses are `https://`, `http://` to the local host, or a Unix socket.
- The agent signs in with a token or an AppRole from a file, which must belong to root and be closed to everyone else.
- Error messages of OpenBao are not passed on, because they can quote the request. The agent uses its own texts.

### Step-up

- The server stores the time of the last step-up in the session. Changes to secrets require one within the last five minutes (`--step-up-window`, one minute to one hour). Otherwise they return 403 with the code `step_up_required`, and the address and method that start one.
- A step-up starts with a `POST` request, which the protection against requests from other sites covers. The answer contains the address at the provider. A `GET` request is answered with 405, so a link on another site cannot start a step-up that the user did not ask for.
- The browser goes to the provider with `prompt=login` and `max_age=0`. The step-up counts only if the browser still has the same session, the ID token names the same user, and `auth_time` is at most two minutes old. A failed attempt changes nothing in the session.
- A step-up belongs to one session and one user. It ends with either.
- A completed step-up gives the session a new cookie. The previous one keeps working for 30 seconds, for requests that are under way, without the step-up and without a way to obtain one.
- Nodekeep does not reject a step-up because the provider reports no passkey. Common providers leave out `amr` and `acr`, even if they accept nothing but passkeys. The audit log records whether one was reported.
- The interface opens the provider in a second window and repeats the request afterwards. A redirect in the same window would lose what the user has entered, or require storing it in the browser.

### Audit trail

- The server records `session.step_up`, `secret.write`, and `secret.delete` with user, path, version, and names of the keys. The agent records each call in its own trail, and the path and user in the journal.
- A step-up that cannot be recorded does not happen. A change is recorded after its result is known. If that fails, the user gets an error that says so.

## Consequences

- **A compromised server can overwrite and delete secrets**, and sees the values that administrators enter from then on. It cannot read the ones that exist. The agent cannot check a step-up, because only the server talks to the provider.
- Whoever controls a user's account at the provider can perform a step-up. Its strength is that of the provider: one that also accepts passwords accepts them here too. Restrict the client to passkeys if the provider can do that.
- Nodekeep does not deliver secrets to containers. It shows which Compose files contain the path of a secret, anywhere in the text. How the value gets into the container is up to the installation, for example with the OpenBao Agent.
- Changing a secret does not restart what uses it.
- OpenBao has to be unsealed on the host after a restart. Nodekeep reports the state and does not store unseal keys.
- Deleting a secret cannot be undone, except from a snapshot of OpenBao.

## Alternatives considered

- **The Vault or OpenBao SDK:** complete, but adds many dependencies to the privileged process for a handful of requests.
- **Revealing values after a step-up:** convenient, but would give a compromised server every secret. Administrators can read values with `bao` on the host.
- **Changing single keys with a patch request:** saves typing, but leaves it unclear what a version contains, and needs another permission.
- **Requiring `amr` or `acr`:** stricter on paper, but locks out users of providers that do not send them.
- **A step-up for each change:** safest, but trains users to confirm without reading. The window can be shortened to one minute.
