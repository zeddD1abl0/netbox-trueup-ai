# Step 28 declined review items

Items raised or considered during step 28's review and declined, with the
reason. Keep this list in the PR too.

- **`web.shutdown_timeout` setting.** The drain timeout is fixed at 15 seconds
  in step 28. A setting can be added later if operators need to tune it; the
  decision recorded a fixed 15 seconds for now.
- **`golang.org/x/time/rate`.** The limiter is a small in-process token bucket
  of our own, with an injectable clock for tests, rather than a new
  dependency. M6 moves rate limits to shared state.
- **`style-src 'unsafe-inline'` for CodeMirror.** Declined: the CSP stays
  strict. Step 41 settles CodeMirror's injected styles with SHA-256 hashes or
  a nonce and records it in ADR 0051.
- **A fixed global theme.** `web.theme` is the deployment default, not a fixed
  theme; the selected theme is per-user (ADR 0045). The maintainer confirmed
  this on 2026-12-18.
- **A hidden CSRF token in the theme form.** `http.CrossOriginProtection`
  covers state-changing requests; a token would duplicate it. The form still
  works without JavaScript.
- **htmx for the theme switcher.** A plain form POST is simpler, works without
  JavaScript and needs no fragment endpoint.
- **Failing the theme request when saving the user preference fails.** The
  cookie is still set and the warning is logged; the preference is saved on
  the next change. Step 30 can revisit if the database is unavailable.
- **`serve` refusing to start with no authentication method.** There are no
  authentication settings in step 28; the refusal lands in step 30 with
  `auth.local.enabled` and the external methods.
- **`web.base_url` required for OIDC/SAML.** There are no OIDC or SAML
  settings in step 28; steps 32 and 33 enforce it.
- **Port 0 in `web.listen`.** Configuration rejects port 0; tests inject a
  listener through the `app.listenFn` hook instead.
- **A readiness probe that checks the store.** `/healthz` is a liveness probe
  and doesn't touch the database; a readiness probe can come with jobs or M6.
- **`web.base_url` path prefix.** Supported now (routes mount under the path,
  links and cookies include it) rather than deferring it, because reverse
  proxies commonly mount apps under a path.
