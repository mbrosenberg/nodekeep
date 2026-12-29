# 0004: OIDC sign-in with passkey step-up

- Status: Accepted
- Milestone: M0 (decision), M1 (sign-in), M3 (step-up)

## Context

The interface controls a whole server, so a phished password or stolen session is serious. Self-hosters often already run an identity provider for their applications.

## Decision

- Delegate sign-in to an external OIDC provider, using the authorization code flow with PKCE. Nodekeep stores no passwords or passkeys.
- Recommend a provider that supports passkeys, and show in the interface whether the session used one.
- Keep the session on the server. The browser holds only an opaque `__Host-` cookie that is `Secure`, `HttpOnly`, and `SameSite=Lax`.
- Map provider groups to three roles: `viewer`, `operator`, and `admin`. A user without a mapped group has no access.
- Require **step-up** for sensitive operations, such as revealing a secret or restoring a backup. The server sends the user back to the provider to authenticate again, and validates `auth_time` and the authentication method in the new ID token. A step-up expires after a short time.
- Provide `nodekeepctl` for when the provider is unavailable. There is no local password login on the web.

## Consequences

- Nodekeep needs a working OIDC provider. If it fails, administrators need shell access to the host.
- Providers report authentication methods differently in `acr` and `amr`. Supported providers need tests, and an unrecognized value counts as "no passkey".
- A stolen session cookie alone does not permit sensitive operations, unless a step-up is still active. A completed step-up replaces the cookie, so a copy that was taken before does not gain it.
- A step-up is valid for all sensitive operations of its session until it expires. It is not bound to the operation that asked for it, and `/api/v1/me` tells when it expires. Both are accepted: the interface shows the remaining time, and a step-up starts only from Nodekeep's own pages.
- A user has at most ten sessions, and a sign-in beyond that ends the one that was used least recently. When all 1,000 sessions are in use, a sign-in ends a session of the user who has the most, and one of an administrator only if nobody else has any. A member who signs in again and again therefore replaces only sessions of their own.
- Step-up is enforced by the server. It does not protect against a compromised server; see [ADR 0002](0002-trust-boundary-unix-socket-connectrpc.md).

## Alternatives considered

- **Built-in accounts with WebAuthn:** no external dependency, but adds account recovery and credential storage to the most exposed component.
- **Authentication headers from the reverse proxy:** simple, but relies on correct proxy configuration and offers no reliable step-up.
- **Tokens stored in the browser:** readable by any injected script, and difficult to revoke.
