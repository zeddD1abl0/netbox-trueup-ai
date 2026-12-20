---
status: accepted
date: 2026-12-18
decision-makers: "@zeddD1abl0"
---

# Sign in with local accounts, OpenID Connect, SAML, trusted proxy headers or SCIM

## Context and problem

[ADR 0015](0015-sign-in-and-provisioning.md) chose OpenID Connect, SAML, SCIM and local accounts, and rejected proxy authentication because headers set by a reverse proxy are easy to forge when the proxy is bypassed or misconfigured. Milestone 3 now needs all of these sign-in methods, including SAML and SCIM, and the maintainer wants opt-in proxy authentication for deployments behind a reverse proxy, including Kubernetes clusters where the proxy and TrueUp communicate over mTLS. Local accounts must be disableable and deletable when external authentication is used.

## Decision drivers

- Work with the identity providers organizations run: OpenID Connect, SAML, SCIM, and proxies that authenticate users.
- No way to sign in that is easy to misconfigure into a hole.
- Proxy headers must never be trusted by default or from untrusted sources.
- Local accounts remain available for small installations and break-glass access, but can be turned off.
- Roles come from explicit group mappings; nothing is granted by default.
- Every sign-in and provisioning change is audited.

## Considered options

1. Keep ADR 0015's no-proxy-authentication rule and add SAML and SCIM only.
2. Allow opt-in proxy authentication only from configured trusted proxies, authenticated by mTLS client certificate or trusted CIDR, alongside local accounts, OpenID Connect, SAML and SCIM.
3. Trust proxy headers from any source when proxy authentication is enabled.

## Decision

Chosen option: "Allow opt-in proxy authentication only from configured trusted proxies, alongside local accounts, OpenID Connect, SAML and SCIM."

- **Local accounts.** Argon2id password hashes. `auth.local.enabled` defaults to true. When it is false, local sign-in is disabled and local users can be deleted. `serve` refuses to start if no authentication method is enabled. Deleting the last enabled administrator is refused unless another authentication method is enabled.
- **OpenID Connect.** Authorization code flow with PKCE, state and nonce, and ID token signature, issuer, audience, expiry and nonce checks. The library is `go-oidc` plus `golang.org/x/oauth2`, recorded in the sessions and OpenID Connect ADR (0047, to be written).
- **SAML.** SP-initiated sign-in. Assertions must be signed; audience, recipient, validity window and issuer are checked; assertion IDs are remembered against replay. The library is chosen by a spike and its own ADR (0052, to be written).
- **Proxy authentication.** Off by default. Enabled only when configured. Identity headers are trusted only from configured trusted proxies, authenticated by an mTLS client certificate (`web.tls.client_ca_file`) or a trusted CIDR (`web.trusted_proxies`). Header names are configurable. If neither mTLS nor a trusted CIDR is configured, `serve` refuses to enable proxy authentication. Users are provisioned just in time, groups map to roles, and sign-ins are audited.
- **SCIM.** SCIM 2.0 Users and Groups endpoints, with a bearer token per provider that only reaches the SCIM endpoints. Deprovisioning a user ends their sessions immediately. The implementation is chosen by a spike and its own ADR (0053, to be written).
- **Sessions.** Our own session table by default, with hashed tokens, rotation on sign-in, idle and absolute expiry, and revocation on sign-out, disable and delete. The sessions ADR (0047, to be written) evaluates libraries.
- **Groups and roles.** Groups from OpenID Connect claims, SAML attributes, SCIM groups or proxy headers map explicitly to built-in or custom roles. Nothing is granted by default.
- **Audit.** Sign-ins, failed sign-ins, sign-outs, user changes, role changes and provisioning changes are audited with the authentication method and the client address.

This amends ADR 0015's "No proxy authentication" bullet and its decision. ADR 0015 remains accepted for the rest.

### Consequences

- Good, because deployments can use whichever identity provider or proxy they already run, including Kubernetes proxies that authenticate users and pass identity over mTLS.
- Good, because proxy authentication is off by default and fails closed when no trusted proxy is configured.
- Good, because local accounts can be turned off and deleted once external authentication is in place.
- Bad, because there are more sign-in paths to test and keep secure.
- Bad, because proxy authentication depends on the proxy stripping client-supplied identity headers and on the mTLS or network boundary being configured correctly.
- Bad, because SAML and SCIM add libraries or code that must be maintained and reviewed.

## Pros and cons of the options

### Keep no proxy authentication

- Good, because there is one fewer sign-in path and no header trust to misconfigure.
- Bad, because deployments whose proxy already authenticates users must configure a second identity provider in TrueUp.

### Opt-in proxy authentication from trusted proxies

- Good, because it fits deployments behind a reverse proxy and Kubernetes with mTLS, while keeping the default safe.
- Good, because mTLS or a trusted CIDR gives a clear trust boundary, and untrusted headers are ignored.
- Bad, because the proxy must strip client-supplied identity headers, and the trust boundary must be configured correctly.

### Trust proxy headers from any source

- Good, because it is simple to configure.
- Bad, because anyone who reaches TrueUp without going through the proxy, or through a misconfigured one, can claim to be anyone by setting a header.

## More information

- [ADR 0015](0015-sign-in-and-provisioning.md): sign-in and provisioning, amended here for proxy authentication.
- [docs/architecture.md](../architecture.md#identity-access-and-audit): identity, access and audit.
- [docs/roadmap.md](../roadmap.md): milestone 3 and its steps.
- [docs/tooling.md](../tooling.md#35-web-ui): the web UI tools.
