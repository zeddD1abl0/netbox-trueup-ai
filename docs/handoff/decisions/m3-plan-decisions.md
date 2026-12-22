# m3-plan-decisions

> Milestone 3 plan accepted 2026-12-18: steps 27-45, Style A with a dark left side menu, built-in light/dark/NetBox themes, local accounts, OIDC, SAML, opt-in proxy authentication from trusted proxies, SCIM, custom roles, settings from the database or the environment with the environment overriding the database, encrypted secrets in the database, HTTPS/mTLS/trusted proxies, the disabled Overrides placeholder, and Playwright tests.

Milestone 3 ("web UI") planned and accepted 2026-12-18, after milestone 2 closed with step 26 in #59. The working plan is [`plans/m3-web-ui.md`](../../plans/m3-web-ui.md); the durable record is this note. Rules on NetBox editions: [[design-against-open-source-netbox]].

**Steps (accepted):** 27 plan M3 (roadmap, architecture, tooling, ADR 0045, ADR 0046); 28 web shell with side navigation and built-in themes; 29 HTTPS, mTLS and trusted proxies; 30 local accounts, sessions and built-in roles; 31 custom roles and user and role management; 32 OpenID Connect sign-in; 33 SAML sign-in; 34 proxy authentication; 35 SCIM provisioning; 36 runtime settings and secrets in the database; 37 jobs; 38 sources page; 39 search and object lists; 40 object page with the Overrides placeholder; 41 live edit; 42 import, primary and unlink; 43 runs, plans, apply and history; 44 audit log page; 45 end-to-end and performance tests and docs. Steps 28 and 30 can start after 27; 29 and 30 can run in parallel; 32, 33, 34, 35 and 36 can run in parallel after 30 and 31.

**Maintainer's additions (2026-12-18):**

- Add SAML and proxy authentication support, and SCIM.
- Settings are available from the database or the environment; the environment overrides the database.
- Support custom roles.
- Theming: light, dark and NetBox colour themes built in; custom theming later.
- Features added from this point onward have a UI component.

**Answers (2026-12-18):**

1. **Sidebar look:** yes, dark sidebar matching Style A's top bar, brand at the top, user at the bottom, no top bar.
2. **M3 scope:** yes; every feature added from M3 onward has a UI component. Overrides is added now as a disabled placeholder with the tooltip "For M5".
3. **First administrator:** yes. The CLI-created administrator can access the web UI and can be deleted when the configuration requires it (SAML or OIDC without local users). Local sign-in can be disabled; `serve` refuses to start if no authentication method is enabled; deleting the last enabled administrator is refused unless another authentication method is enabled.
4. **Sessions:** our own table by default; evaluate session libraries in ADR 0047 and use one only if it is clearly better.
5. **OIDC:** yes, `go-oidc` plus `golang.org/x/oauth2`, authorization code + PKCE, state and nonce, ID token checks.
6. **Settings:** yes. Settings come from the database or the environment, with the environment overriding the database. Keep ADR 0012's order (flags, environment, file, database, defaults). Sources, NetBox connection and authentication settings are editable in the UI; declared settings show read-only with their origin.
7. **Jobs:** yes, a minimal database-backed `jobs` table and in-process worker in `serve`; M6 replaces it with River and leases. CLI commands stay synchronous.
8. **HTTPS and mTLS:** support direct HTTPS, default to an upstream reverse proxy, and support mTLS between the proxy and TrueUp. `web.base_url` is used for redirects, Secure cookies and HSTS.
9. **Overrides:** add the Overrides navigation item and panel now, grayed out with the tooltip "For M5"; the desired object column is the primary definition in M3.
10. **Playwright:** yes, as much end-to-end coverage as is reasonable.
11. **Client address:** `RemoteAddr` by default, with trusted-proxy handling now; `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only from configured trusted proxies.
12. **Roles:** yes to the role matrix, plus custom roles with any subset of actions; role grants to users and groups; group mappings to any role; scope "everything" in M3. With approval policies off in M3, applying is approving.
13. **SAML:** in M3. SP-initiated, signed assertions required, audience, recipient, validity window and issuer checked, assertion IDs remembered against replay, metadata endpoint, attribute and group mapping, just-in-time provisioning, audit. Library chosen by a spike and ADR 0052.
14. **Proxy authentication:** in M3. Off by default; enabled only when configured; identity headers trusted only from configured trusted proxies, authenticated by mTLS client certificate or trusted CIDR; configurable header names; just-in-time provisioning; group mapping; audit. Amends ADR 0015.
15. **SCIM:** in M3. SCIM 2.0 Users and Groups endpoints, a bearer token per provider that only reaches the SCIM endpoints, create/update/patch/delete/list/filter, deprovisioning ends sessions immediately, group mapping, audit. Library or own code chosen by a spike and ADR 0053.
16. **Theming:** light, dark and NetBox themes built in; user preference; custom theming later.
17. **Local sign-in and user deletion:** `auth.local.enabled` defaults to true; when false, local sign-in is disabled and local users can be deleted; user deletion revokes sessions and is audited; last-administrator guard.
18. **Secrets in the database:** confirmed. Secrets are encrypted at rest with AES-GCM using a master key from `TRUEUP_SECRET_KEY` or `secret_key_file`; without a master key, secrets can only come from the environment or a file; the environment overrides the database; secrets are never displayed and are write-only in the UI.

**ADRs:**

- 0045: web UI side navigation and built-in themes (written in step 27).
- 0046: sign-in methods and proxy authentication, amending ADR 0015 (written in step 27).
- 0047: sessions and the OpenID Connect library (step 30/32).
- 0048: runtime settings and secrets in the database (step 36).
- 0049: custom roles and permissions (step 31).
- 0050: HTTPS, mTLS and trusted proxies (step 29).
- 0051: YAML editor and diff view (step 41).
- 0052: SAML library (step 33).
- 0053: SCIM implementation (step 35).

**State (2026-12-18):** step 27 on branch `docs/m3-plan` from `main` (`9be1a88`), PR #64. Step 27 updates the roadmap, architecture, tooling, ADR index, ADRs 0045 and 0046, and the handoff.

**How to apply:** follow these in each step; flag deviations in the PR and `docs/handoff/state/stepNN/`. Related: [[m2-plan-decisions]], [[design-against-open-source-netbox]], [[commits-are-standard]].
