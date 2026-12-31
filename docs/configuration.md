# Configuration

This page lists every setting, and how TrueUp reads them. Why it works this way is recorded in [ADR 0012](adr/0012-layered-configuration.md).

To see the settings TrueUp would use, and where each came from, run:

```sh
netbox-trueup-ai config show
```

## Where settings come from

Each setting comes from the first of these layers that sets it:

1. command-line flags;
2. environment variables starting with `TRUEUP_`;
3. the config file;
4. defaults.

Once the web UI arrives, settings it stores in the database will sit between the config file and the defaults. A setting declared in one of the first three layers stays read-only in the UI.

An empty value counts as unset, so the next layer down is used. That covers an empty environment variable, an empty string in the file and a YAML `null`. A list, such as `sources`, comes whole from one layer: layers never merge lists.

Settings are checked whenever a command that reads them runs, which is every command but `version`, `help` and `completion`. Every problem is reported at once, with where its value came from. A configuration problem exits with code 3 ([ADR 0018](adr/0018-cli-conventions.md)). Settings that only some commands use, such as `netbox.url`, are checked for form on every run, but required only by the commands that use them.

## The config file

TrueUp reads one YAML file, the first of:

1. the file named by `--config`;
2. the file named by the `TRUEUP_CONFIG` environment variable;
3. `/etc/netbox-trueup-ai/config.yaml` on Linux and macOS, or `%ProgramData%\netbox-trueup-ai\config.yaml` on Windows, if it exists.

A file named by `--config` or `TRUEUP_CONFIG` must exist. TrueUp never looks for a config file in the working directory.

- Keys are snake_case, nested by section, as in the example below. A dotted key such as `netbox.url:` is an error: nest it under `netbox:` instead.
- Unknown keys and duplicate keys are errors, so a misspelt key never goes unnoticed.
- The file holds a single YAML document, without tags (such as `!!str`), anchors or aliases. Settings don't need them, and the YAML library's errors about them can quote a value, which could be a secret.
- Relative paths in the file are relative to the file's own directory.
- A setting that takes a number, such as `netbox.retries`, can be a YAML number or a string.
- A setting that is on or off, such as `netbox.branching`, takes `true` or `false`, in any case: a YAML boolean, or a string. Other spellings, such as `yes`, `on` or `1`, are errors. Its flag given alone, such as `--netbox-branching`, means true; turn one off with `=`, as in `--netbox-protect-main=false`. With a space instead, `false` isn't the flag's value but an argument, which commands refuse.
- The file can be at most 1 MiB.

```yaml
log:
  level: info
  format: json
data_dir: /var/lib/netbox-trueup-ai
netbox:
  url: https://netbox.example.com
  token_file: /run/secrets/netbox-token
web:
  listen: 127.0.0.1:8080
  base_url: https://trueup.example.com
  theme: netbox
sources:
  - name: devicetype-library
    kind: git
    url: https://github.com/netbox-community/devicetype-library.git
    ref: master
    format: devicetype-library
    include: ["device-types/Juniper/**"]
```

## Environment variables

A setting's environment variable is `TRUEUP_` followed by its key in upper case, with dots as underscores: `database.url` is `TRUEUP_DATABASE_URL`, and `netbox.token_file` is `TRUEUP_NETBOX_TOKEN_FILE`.

- Names are upper case. An unknown variable starting with `TRUEUP_`, in any case, is an error, which catches misspelt names. On Windows, which ignores the case of variable names, any case works.
- `TRUEUP_SOURCES` takes the sources list as JSON, such as `[{"name":"lib","kind":"git","url":"https://example.com/lib.git","format":"devicetype-library"}]`. The config file suits lists better.
- Relative paths are relative to the working directory.

## Secrets

`netbox.token` and `database.url` are secrets. Each has a companion setting ending in `_file` that names a file to read the secret from, which suits Docker and Kubernetes secrets: `netbox.token_file`, or `TRUEUP_NETBOX_TOKEN_FILE` in the environment.

- Setting both a secret and its `_file` companion in the same layer is an error. Across layers, the higher layer wins, whichever form it uses.
- A secret is never accepted as a flag's value, because other users of a host can see command lines. The flags `--netbox-token-file` and `--database-url-file` take a file instead.
- A trailing line break in a secret file is dropped. The file can be at most 64 KiB.
- TrueUp warns when a secret file, or a config file holding a secret's value, can be read by every user on the host. Restrict it with `chmod o-r`. For a Kubernetes secret volume, set `defaultMode: 0440` along with the pod's `fsGroup`; for a Docker secret, set its `mode`. Windows permissions aren't checked.
- Secrets are never logged, and `config show` displays them as `[redacted]`.

## Settings

| Key | Environment variable | Flag | Default | Description |
| --- | --- | --- | --- | --- |
| `log.level` | `TRUEUP_LOG_LEVEL` | `--log-level` | `info` | The lowest level to log: `debug`, `info`, `warn` or `error`. |
| `log.format` | `TRUEUP_LOG_FORMAT` | `--log-format` | `text` | `text` for terminals, or `json` for log pipelines. Logs go to stderr. |
| `data_dir` | `TRUEUP_DATA_DIR` | `--data-dir` | `/var/lib/netbox-trueup-ai`; `%ProgramData%\netbox-trueup-ai` on Windows | The directory for the database and source caches. |
| `database.url` | `TRUEUP_DATABASE_URL` | none | not set | Secret. A `sqlite`, `postgres` or `postgresql` URL. When it isn't set, TrueUp uses the SQLite database `netbox-trueup-ai.db` in the data directory. A PostgreSQL URL takes libpq's parameters, `sslmode` among them. See [The database](#the-database). Percent-encode special characters in a password. |
| `database.url_file` | `TRUEUP_DATABASE_URL_FILE` | `--database-url-file` | not set | A file to read `database.url` from. |
| `netbox.url` | `TRUEUP_NETBOX_URL` | `--netbox-url` | not set | NetBox's URL, such as `https://netbox.example.com`, with no user name, password, query or fragment. `http` is accepted, but TrueUp warns unless the host is this machine (`localhost`, `127.0.0.1` or `::1`), because the token would cross the network unencrypted. |
| `netbox.token` | `TRUEUP_NETBOX_TOKEN` | none | not set | Secret. The NetBox API token: printable ASCII, with no spaces. That catches what a token file can carry unseen, such as a byte-order mark. |
| `netbox.token_file` | `TRUEUP_NETBOX_TOKEN_FILE` | `--netbox-token-file` | not set | A file to read `netbox.token` from. |
| `netbox.ca_bundle` | `TRUEUP_NETBOX_CA_BUNDLE` | `--netbox-ca-bundle` | not set | A PEM file of CA certificates to trust for NetBox's certificate, as well as the system's, such as a private CA's. It holds only certificates, and is read whenever settings are. |
| `netbox.timeout` | `TRUEUP_NETBOX_TIMEOUT` | `--netbox-timeout` | `30s` | The limit on each request to NetBox, reading the answer included: a number and a unit, such as `30s` or `2m`, from `1s` to `10m`. |
| `netbox.max_requests` | `TRUEUP_NETBOX_MAX_REQUESTS` | `--netbox-max-requests` | `4` | How many requests to NetBox may be in flight at once, from 1 to 32. |
| `netbox.retries` | `TRUEUP_NETBOX_RETRIES` | `--netbox-retries` | `3` | How many more times a read from NetBox that failed is tried, from 0 to 10. See [Connecting to NetBox](#connecting-to-netbox). |
| `netbox.max_response_size` | `TRUEUP_NETBOX_MAX_RESPONSE_SIZE` | `--netbox-max-response-size` | `32MiB` | The most TrueUp reads of one answer from NetBox: a number of bytes, or one with `KiB`, `MiB` or `GiB`, from `1MiB` to `1GiB`. A larger answer is an error. |
| `netbox.branching` | `TRUEUP_NETBOX_BRANCHING` | `--netbox-branching` | `false` | Whether TrueUp works with NetBox's branches, from the netbox-branching plugin. Off, every run reads and writes main, and nothing asks about branches. See [Branches](#branches). |
| `netbox.protect_main` | `TRUEUP_NETBOX_PROTECT_MAIN` | `--netbox-protect-main` | `true` | With `netbox.branching` on, keeps runs out of main: they target branches only. Off, a run may target main or a branch. It has no effect while `netbox.branching` is off, and setting it then is a warning. |
| `netbox.manage_branches` | `TRUEUP_NETBOX_MANAGE_BRANCHES` | `--netbox-manage-branches` | `false` | With `netbox.branching` on, lets `netbox branches create` create branches in NetBox: branch management. Off, TrueUp uses the branches people create in NetBox, and creates none. It has no effect while `netbox.branching` is off, and setting it then is a warning. See [Branches](#branches). |
| `web.listen` | `TRUEUP_WEB_LISTEN` | `--web-listen` | `127.0.0.1:8080` | The address the web UI listens on: a host and port, such as `127.0.0.1:8080` or `0.0.0.0:8080`. A non-loopback address without `https` in `web.base_url` is a warning. |
| `web.base_url` | `TRUEUP_WEB_BASE_URL` | `--web-base-url` | not set | The URL the web UI is reached at, such as `https://trueup.example.com` or `https://example.com/trueup`. An absolute `http` or `https` URL with no user name, password, query or fragment; an optional path prefix is allowed. Used for redirects, cookies and, later, OIDC and SAML callbacks. Required when OIDC or SAML is configured. |
| `web.read_timeout` | `TRUEUP_WEB_READ_TIMEOUT` | `--web-read-timeout` | `15s` | The limit on reading a web request, headers and body included: a number and a unit, from `1s` to `5m`. |
| `web.write_timeout` | `TRUEUP_WEB_WRITE_TIMEOUT` | `--web-write-timeout` | `30s` | The limit on writing a web response, from `1s` to `5m`. |
| `web.idle_timeout` | `TRUEUP_WEB_IDLE_TIMEOUT` | `--web-idle-timeout` | `1m` | How long an idle keep-alive connection stays open, from `1s` to `10m`. |
| `web.max_request_size` | `TRUEUP_WEB_MAX_REQUEST_SIZE` | `--web-max-request-size` | `1MiB` | The most TrueUp reads of a web request body: a number of bytes, or one with `KiB`, `MiB` or `GiB`, from `1KiB` to `16MiB`. A larger body gets a 413. |
| `web.theme` | `TRUEUP_WEB_THEME` | `--web-theme` | `netbox` | The default web UI theme: `light`, `dark` or `netbox`. A signed-in user's preference (step 30) and the `trueup_theme` cookie override it. |
| `web.tls.enabled` | `TRUEUP_WEB_TLS_ENABLED` | `--web-tls-enabled` | `false` | Whether `serve` listens with HTTPS directly, instead of behind an upstream reverse proxy. Given alone, true. Requires `web.tls.cert_file` and `web.tls.key_file`. |
| `web.tls.cert_file` | `TRUEUP_WEB_TLS_CERT_FILE` | `--web-tls-cert-file` | not set | A PEM file of the HTTPS certificate chain, leaf first. Read when settings load; relative paths in the config file are relative to the file's directory. |
| `web.tls.key_file` | `TRUEUP_WEB_TLS_KEY_FILE` | `--web-tls-key-file` | not set | A PEM file of the unencrypted private key matching `web.tls.cert_file`. Read when settings load; a warning when every user on the host can read it. |
| `web.tls.client_ca_file` | `TRUEUP_WEB_TLS_CLIENT_CA_FILE` | `--web-tls-client-ca-file` | not set | A PEM file of CA certificates that client certificates must chain to, for mTLS. Requires `web.tls.enabled`. |
| `web.tls.min_version` | `TRUEUP_WEB_TLS_MIN_VERSION` | `--web-tls-min-version` | `1.2` | The lowest TLS version the HTTPS listener accepts: `1.2` or `1.3`. |
| `web.trusted_proxies` | `TRUEUP_WEB_TRUSTED_PROXIES` | `--web-trusted-proxies` | none | IPv4 or IPv6 CIDRs of reverse proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` headers are trusted. A YAML list in the config file; comma-separated in the environment and flag. A bare IP is an error; use `/32` or `/128`. Warns when `0.0.0.0/0` or `::/0` is included. |
| `auth.local.enabled` | `TRUEUP_AUTH_LOCAL_ENABLED` | `--auth-local-enabled` | `true` | Whether local accounts can sign in to the web UI. Turn it off only when another sign-in method is configured; `serve` refuses to start when no method is enabled, and `user create` and `user passwd` refuse while it is off. See [Authentication](#authentication). |
| `auth.session.idle_timeout` | `TRUEUP_AUTH_SESSION_IDLE_TIMEOUT` | `--auth-session-idle-timeout` | `12h` | How long a web session may go unused before it expires: a number and a unit, from `5m` to `7d`. Each request pushes it forward, up to the absolute limit. It must not exceed `auth.session.absolute_timeout`. |
| `auth.session.absolute_timeout` | `TRUEUP_AUTH_SESSION_ABSOLUTE_TIMEOUT` | `--auth-session-absolute-timeout` | `168h` | How long a web session lives however active it is, from `1h` to `30d`. Signing in again starts a new one. |
| `auth.session.cookie_name` | `TRUEUP_AUTH_SESSION_COOKIE_NAME` | `--auth-session-cookie-name` | `trueup_session` | The name of the session cookie: an HTTP token of at most 64 characters, and not `trueup_theme`, which the theme switcher uses. |
| `auth.password.min_length` | `TRUEUP_AUTH_PASSWORD_MIN_LENGTH` | `--auth-password-min-length` | `12` | The fewest characters a local account's password may have, from 8 to 128, counted in characters. |
| `auth.oidc.enabled` | `TRUEUP_AUTH_OIDC_ENABLED` | `--auth-oidc-enabled` | `false` | Whether people can sign in with an OpenID Connect provider. Given alone, true. Requires `auth.oidc.issuer`, `auth.oidc.client_id`, `auth.oidc.client_secret` and `web.base_url`. See [Authentication](#authentication). |
| `auth.oidc.issuer` | `TRUEUP_AUTH_OIDC_ISSUER` | `--auth-oidc-issuer` | not set | The provider's issuer URL, such as `https://idp.example.com`: an absolute `https` URL (or `http` on this machine, with a warning), with no user name, query or fragment. It must match the provider's `iss` claim exactly. |
| `auth.oidc.client_id` | `TRUEUP_AUTH_OIDC_CLIENT_ID` | `--auth-oidc-client-id` | not set | The client ID TrueUp is registered as with the provider. |
| `auth.oidc.client_secret` | `TRUEUP_AUTH_OIDC_CLIENT_SECRET` | `--auth-oidc-client-secret-file` | not set | The client secret, as a secret: never displayed, and given to the flag only through its `_file` companion. |
| `auth.oidc.scopes` | `TRUEUP_AUTH_OIDC_SCOPES` | `--auth-oidc-scopes` | `openid profile email` | The scopes to request: a YAML list in the config file, comma-separated in the environment and flag. Must include `openid`. |
| `auth.oidc.groups_claim` | `TRUEUP_AUTH_OIDC_GROUPS_CLAIM` | `--auth-oidc-groups-claim` | `groups` | The ID token claim that lists the user's groups, as a JSON array of strings or a single string. |
| `auth.oidc.redirect_url` | `TRUEUP_AUTH_OIDC_REDIRECT_URL` | `--auth-oidc-redirect-url` | not set | The callback URL registered with the provider. When unset, `web.base_url` plus `/auth/oidc/callback`. When set, it must be on the same scheme and host as `web.base_url` and have the path `<base path>/auth/oidc/callback`. |
| `sources` | `TRUEUP_SOURCES`, as JSON | none | none | The sources to read definitions from. See below. |

### Web UI

`netbox-trueup-ai serve` serves the web UI on `web.listen`. `web.listen`, the three timeouts, `web.max_request_size` and `web.tls.*` are process settings: they can only be declared, and changing them needs a restart. `web.base_url`, `web.theme` and `web.trusted_proxies` are runtime settings in step 36; until then they are declared settings too.

- **`web.base_url`** is the URL people reach the UI at. Redirects use it, never the `Host` header; HSTS, `Secure` cookies and the Content Security Policy's `upgrade-insecure-requests` follow it and the resolved request scheme; and OIDC callbacks are built from it, as SAML's will be. It is required when OIDC or SAML is configured. An optional path prefix, such as `https://example.com/trueup`, mounts every route under that path. When it isn't set, redirects are relative, and HSTS and `Secure` cookies follow the resolved scheme: `https` when the connection is TLS or a trusted proxy sends `X-Forwarded-Proto: https`.
- **`web.theme`** is the default theme for people without a preference. The three built-in themes are `netbox` (the default, Style A's light content with a dark sidebar), `light` and `dark`. A signed-in user's preference (step 30) and the `trueup_theme` cookie override it; the sidebar's theme switcher sets the cookie.
- **HTTPS and mTLS.** By default `serve` listens with plain HTTP on `web.listen` for an upstream reverse proxy. With `web.tls.enabled`, it listens with HTTPS directly, using `web.tls.cert_file` and `web.tls.key_file`; `web.tls.min_version` sets the lowest TLS version (`1.2` by default, or `1.3`). With `web.tls.client_ca_file`, clients must present a certificate signed by one of the CAs in that file (mTLS), which suits a proxy authenticating to TrueUp. Certificates, keys and the client CA are read and checked when settings load, so a bad file is a configuration error (exit 3); rotating them needs a restart. There is no way to turn off certificate verification.
- **Trusted proxies.** `web.trusted_proxies` lists the CIDRs of reverse proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` headers are trusted. Headers from any other address are ignored. `X-Forwarded-For` is walked from right to left, skipping trusted addresses; the first untrusted address is the client, or the leftmost if all are trusted. A malformed header is ignored and the connection's address is used. `X-Forwarded-Proto` is trusted only from a trusted proxy, and only `http` or `https` is accepted. `X-Forwarded-Host`, `Forwarded` and `X-Real-IP` are never trusted; redirects use `web.base_url` or relative paths. The resolved client address is used for logging, rate limiting and, from step 30, audit events.
- **Security.** The server sends a strict Content Security Policy with no inline scripts or styles, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`, `Permissions-Policy`, `Cross-Origin-Opener-Policy` and `Cross-Origin-Resource-Policy`. When `web.base_url` is `https` or the resolved scheme is `https`, responses also carry `Strict-Transport-Security: max-age=31536000`, cookies are `Secure`, and the Content Security Policy includes `upgrade-insecure-requests`. State-changing requests are protected by `net/http`'s cross-origin protection, bodies are capped at `web.max_request_size`, and `/theme` is rate limited.
- **`/healthz`** answers `GET` with `200` and `ok`, without authentication or touching the database. It is a liveness probe.
- **Shutdown.** On SIGINT or SIGTERM, `serve` stops accepting requests, drains active ones for up to 15 seconds, stops the job worker (step 37), closes the database, and logs each step. It exits 0 on a clean shutdown, 1 on a listen, serve or close error, and 3 for a configuration problem.

For example, behind a reverse proxy that terminates TLS and forwards to TrueUp over mTLS:

```yaml
web:
  listen: 127.0.0.1:8080
  base_url: https://trueup.example.com
  trusted_proxies:
    - 10.0.0.0/8
  tls:
    enabled: true
    cert_file: /etc/netbox-trueup-ai/tls/server.crt
    key_file: /etc/netbox-trueup-ai/tls/server.key
    client_ca_file: /etc/netbox-trueup-ai/tls/proxy-ca.crt
    min_version: "1.2"
```

With `web.tls.enabled` off, omit the `tls` section and let the proxy connect over plain HTTP on loopback.

### Sources

Each source in the `sources` list has these fields:

| Field | Required | Description |
| --- | --- | --- |
| `name` | Yes | A name unique among the sources: up to 63 lowercase letters, digits, dots, hyphens and underscores, starting and ending with a letter or digit. Names Windows reserves for devices, such as `con` and `nul`, aren't allowed. |
| `kind` | Yes | How the source is fetched. Only `git` for now. |
| `url` | Yes | For Git, an `https` or `ssh` URL, such as `https://github.com/netbox-community/devicetype-library.git` or `git@github.com:netbox-community/devicetype-library.git`. An `https` URL can't hold a user name or password, since a token can pass as a user name. An `ssh` URL can name a user, but not a password. Neither can have a query or fragment. |
| `ref` | No | The Git branch or tag to follow. When it isn't set, TrueUp follows the repository's default branch. |
| `format` | Yes | How the source's files are laid out. Only `devicetype-library` for now. |
| `include` | No | [Patterns](#patterns) of paths to read, relative to the top of the source, such as `device-types/Juniper/**`. When it isn't set, TrueUp reads everything. When it is, TrueUp adds the files the source's format needs: for `devicetype-library`, its JSON schemas, `schema/*.json`. |
| `exclude` | No | Patterns of paths to skip, even ones `include` chooses. |
| `max_file_size` | No | The largest file to read: a number of bytes, or one with `KiB`, `MiB` or `GiB`, from `1KiB` to `64MiB`. Default `1MiB`. Larger files are skipped and reported, and a Git fetch doesn't download them. |
| `max_files` | No | The most files the source may hold once its patterns apply, from 1 to 1000000. Default `50000`. A source with more fails to fetch. |
| `fetch_timeout` | No | The limit on one fetch of the source: a number and a unit, such as `15m`, from `10s` to `2h`. Default `15m`. |
| `max_fetch_size` | No | The most one fetch of the source may download, and write to disk, as a size from `16MiB` to `64GiB`. Default `2GiB`. |

A limit can be a YAML number or a string, like other settings that take numbers. `config show` shows each source's limits, with `default` as where a limit came from when the source doesn't set it.

### Patterns

`include` and `exclude` hold patterns, matched against each file's path from the top of the source, with `/` between directories:

- `*` matches any characters within one directory or file name, `?` any one character, and `[...]` one character of a class, such as `[A-C]`, or `[^...]` one character outside it. A backslash makes the character after it match itself.
- `**`, as a whole name between slashes, matches any number of directories, none included: `device-types/**/*.yaml` matches `device-types/x.yaml` and `device-types/Juniper/x.yaml`.
- A pattern that matches a directory matches everything in it, so `device-types/Juniper` chooses the same files as `device-types/Juniper/**`.
- Matching is case-sensitive.

A file is read when an `include` pattern matches it, or `include` isn't set, and no `exclude` pattern does. A pattern can't start or end with `/`, or contain `.` or `..` as a name.

## Authentication

TrueUp's web UI requires signing in. Local accounts and OpenID Connect are supported; SAML, proxy authentication and SCIM arrive in later steps ([ADR 0046](adr/0046-sign-in-methods-and-proxy-authentication.md), [ADR 0047](adr/0047-sessions-and-openid-connect-library.md)).

- **OpenID Connect.** `auth.oidc.enabled` turns on sign-in with an OpenID Connect provider, using the authorization code flow with PKCE (S256), `state` and `nonce`, and ID token checks for signature, issuer, audience, expiry and nonce. Discovery runs on the first sign-in attempt and is cached; `serve` doesn't contact the provider at startup, so a brief provider outage doesn't stop TrueUp. The state, nonce and PKCE verifier travel in a short-lived HMAC-signed cookie (`trueup_oidc_state`, ten minutes), so a restart or another replica invalidates a flow in flight. The first successful sign-in provisions an account with no roles, deriving its username from `preferred_username`, the email's local part or the subject, with a suffix on collision; a local account of the same name is never taken over. Group names from `auth.oidc.groups_claim` are recorded as groups with source `oidc`, and the roles mapped to those groups on the Groups page grant actions; nothing is granted by default, and a group removed from the claim stops granting on the next sign-in. A disabled account stays refused. Local sign-in remains available alongside it while `auth.local.enabled` is true; the first administrator must be created with `user create --admin` before local sign-in is turned off. The callback URL is `web.base_url` plus `/auth/oidc/callback` unless `auth.oidc.redirect_url` says otherwise. `/auth/oidc/start` and `/auth/oidc/callback` are rate limited per address, and failed sign-ins are audited with method `oidc` and a generic message to the person.
- **Local accounts.** `auth.local.enabled` defaults to true. While it is false, local sign-in is off and `serve` refuses to start (exit 3) until another method is configured — OpenID Connect now, and SAML and proxy authentication in later steps. `user create` and `user passwd` also refuse while it is off. The first account is made with `user create --admin`; see [usage](usage.md#managing-users).
- **Passwords.** Stored as argon2id hashes and never in the clear, and never accepted as a flag or environment variable — `user create` and `user passwd` prompt for them (or read them from a pipe). A password needs at least `auth.password.min_length` characters (counted in characters, not bytes), at most 1024 bytes, and no control characters. A hash made with weaker parameters than TrueUp uses now is quietly re-hashed when its user signs in.
- **Sessions.** Signing in sets a session cookie named `auth.session.cookie_name`. The cookie is `HttpOnly` and `SameSite=Lax`, `Secure` over HTTPS, and scoped to TrueUp's base path; it holds only a random token, and the database keeps just its hash, so a database read can't be replayed as a cookie ([ADR 0047](adr/0047-sessions-and-openid-connect-library.md)). A session expires after `auth.session.idle_timeout` without a request — each request pushes the deadline forward — and always by `auth.session.absolute_timeout`; the idle timeout must not exceed the absolute one. Signing in replaces any session the cookie carried, and sign-out, a password change, disabling or deleting the account revoke its sessions at once. `serve` deletes expired sessions hourly.
- **Failed sign-ins** are answered the same way whether the account doesn't exist, is disabled or the password is wrong, and are rate limited per address and per address-and-username; OpenID Connect failures get one generic message too, and are rate limited per address. Every sign-in, failure and sign-out is audited.
- **The last enabled administrator** can't be disabled, deleted, or stripped of the `admin` action — through a direct role grant, a group mapping, a role update or a group change — while local accounts are enabled, so a deployment can't lock itself out; while `auth.local.enabled` is false, the guard lifts, since sign-in doesn't depend on local accounts then.

For example, a deployment that keeps local sign-in but shortens sessions:

```yaml
auth:
  local:
    enabled: true
  session:
    idle_timeout: 8h
    absolute_timeout: 24h
  password:
    min_length: 16
```

And one that signs people in with an OpenID Connect provider, keeping local accounts for a break-glass administrator:

```yaml
web:
  base_url: https://trueup.example.com
auth:
  local:
    enabled: true
  oidc:
    enabled: true
    issuer: https://idp.example.com
    client_id: trueup
    client_secret_file: /etc/netbox-trueup-ai/oidc-client-secret
    scopes: [openid, profile, email]
    groups_claim: groups
```

Register `https://trueup.example.com/auth/oidc/callback` as the client's redirect URL with the provider. Map the provider's group names to roles on the Groups page; an unmapped group grants nothing.

## Connecting to NetBox

Commands that read NetBox need `netbox.url` and `netbox.token`. To check them, and what the token can read and write, run:

```sh
netbox-trueup-ai netbox check
```

It connects, refuses a NetBox release other than 4.7.x ([ADR 0003](adr/0003-initial-netbox-target.md)), and confirms the token. Then it reads at most one object of each type that TrueUp reads, and asks NetBox with `OPTIONS`, which changes nothing, whether the token may add and change each type TrueUp writes ([ADR 0039](adr/0039-write-to-netbox-once.md)). It writes nothing:

```text
NetBox:     https://netbox.example.com, release 4.7.2 (API 4.7)
Token:      v2, for user trueup

OBJECT TYPE                     ENDPOINT                                  READ  ADD  CHANGE
dcim.manufacturer               /api/dcim/manufacturers/                  yes   yes  yes
dcim.devicetype                 /api/dcim/device-types/                   yes   yes  yes
dcim.consoleporttemplate        /api/dcim/console-port-templates/         no    no   no
...
```

- **The token.** Use a v2 token, `nbt_<key>.<token>`, for a user with the view permission on each object type listed, and to write, the add and change permissions on each type with ADD and CHANGE, and a token whose `write_enabled` is on. NetBox lets a token with `write_enabled` off add and change nothing, whatever its user's permissions. Only `apply` writes: a token for comparing alone needn't be write-enabled. `permissions export` writes the permissions TrueUp needs, as a file NetBox imports ([Permissions](#permissions)). A permission with constraints counts as granted, but TrueUp then sees and writes only the objects it allows; the export grants none, since a constrained view hides objects and branches from TrueUp. A v1 token still works with NetBox 4.7, with a warning, until NetBox 5.0 removes them.
- **A proxy in front of NetBox** must pass `OPTIONS` on to it, and the `If-Match` header of TrueUp's updates, without which NetBox would apply an update whatever changed since TrueUp read the object; TrueUp can't check that without writing. A proxy that removes the `ETag` header of NetBox's answers only stops TrueUp checking the ETags it makes, and it warns once when it finds that. It must take a request body as large as NetBox takes, 2,621,440 bytes: nginx takes 1 MiB unless `client_max_body_size` says otherwise, and a refusal that isn't NetBox's leaves TrueUp unable to tell whether a write was made. One that answers `OPTIONS` itself, as some do for browsers, keeps `netbox check` from finding out what the token can write: it prints what the token can read as usual, with `?` for ADD and CHANGE, and exits with 5, naming the request.
- **Exit codes.** 0 when the token can read every type, and add and change every type TrueUp writes. 4 when it can't read some, and 5 when it can read every type but can't add or change some, or `--branch` names a branch that doesn't hold some ([Branches](#branches)), or what it can add and change couldn't be found out; either way the result is printed as usual, the error names everything there is to fix, what it can't read first, and a deployment that only compares can accept 5. 1 when the check couldn't be made, such as when NetBox can't be reached, runs another release or refuses the token, 2 for `--branch` given wrongly, and 3 for a configuration problem ([ADR 0018](adr/0018-cli-conventions.md)).
- **JSON.** With `--output json`, the result is one document whose fields scripts can rely on: `url`, `netbox_version`, `api_version`, `user`, `token_version`, `branching` (`netbox.branching`), `branching_version` (the netbox-branching NetBox has, or null), `branch` (the branch read through, with `id`, `name` and `schema_id`, or null for main), `readable` (whether the token can read every type), `writable` (whether it can add and change every type TrueUp writes, in the branch if there is one), `write_check_error` (why that couldn't be found out, or null; when it is set, `writable` is false and `can_add`, `can_change` and `branched` are null for every type), `ok` (both), `object_types` with `object_type`, `endpoint`, `readable`, `can_add` and `can_change` (null for a type TrueUp doesn't write, such as branches), `branched` (whether the branch holds the type and the models NetBox writes with it, or null in main) and, where it doesn't, `unbranched` (those it lacks) for each, and `warnings`, each with `message` and, where it is about one setting, `key`.
- **TLS.** TrueUp verifies NetBox's certificate against the system's trust store, and the certificates in `netbox.ca_bundle` if it is set. Nothing turns verification off. Plain `http` works, with a warning unless NetBox is on this machine.
- **Proxies and redirects.** For an `https` NetBox, TrueUp uses the proxy that `HTTPS_PROXY` names, except for hosts in `NO_PROXY` and this machine. It never sends plain `http` through a proxy, which would see the token, so an `http` NetBox is reached directly. It never follows a redirect, so that the token can't be led elsewhere: point `netbox.url` at the address NetBox's API answers on. A reverse proxy in front of NetBox must pass the `Authorization` header on; Apache, for one, needs `WSGIPassAuthorization On`. An answer that a proxy or firewall gives instead of NetBox, without NetBox's `API-Version` header, is reported as such, never as a missing permission.
- **Retries.** A read that fails because NetBox couldn't be reached, didn't answer within `netbox.timeout`, or answered 429, 500, 502, 503 or 504 is tried again, up to `netbox.retries` more times. The waits start at 1 second and double each time up to 30 seconds, with some randomness. When NetBox answers 429 or 503 with `Retry-After`, TrueUp waits as long as it asks, but gives up at once if that is more than a minute. Other failures, such as a certificate that doesn't verify or a TLS handshake the server refuses, aren't retried. Each retry is logged as a warning. A write is never retried: one NetBox may have made is read again instead ([ADR 0039](adr/0039-write-to-netbox-once.md)).

### Branches

NetBox's branches come from [netbox-branching](https://github.com/netboxlabs/netbox-branching), NetBox Labs' plugin, 1.2.x for NetBox 4.7. Three settings decide how TrueUp uses them ([ADR 0033](adr/0033-runs-against-main-or-a-chosen-branch.md), [ADR 0036](adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md), [ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)):

```yaml
netbox:
  branching: true        # off by default: every run reads and writes main
  protect_main: true     # on by default: with branching on, runs use branches only
  manage_branches: false # off by default: TrueUp uses branches, and creates none
```

Branching and branch management are two features. *Branching* uses branches: choosing one that is ready, comparing, planning and applying in it, and following what people do to it in NetBox. *Branch management* adds creating branches. So one person, a moderator, can create branches, in NetBox or with a TrueUp whose `manage_branches` is on and whose token may add branches, and others use them, with `manage_branches` off and tokens that may not. NetBox enforces the split, through the token's permissions: the setting only turns the command on.

- **Detection.** When TrueUp connects, it reads the plugins NetBox lists in `/api/status/`. With `netbox.branching` on, NetBox must have netbox-branching 1.2.x, or every command that reads NetBox fails. With it off, NetBox having netbox-branching is a warning: branches are there, but TrueUp reads and writes main only.
- **Main.** With `netbox.protect_main` on, runs target branches only, and `netbox branches` doesn't list main. Comparing still reads main: `compare` without `--branch` compares with main, which is how to see what a merged branch brought.
- **Choosing a branch.** `netbox check --branch NAME` and `compare --branch NAME` read NetBox through the branch with that name, exactly, case included, without white space at either end, as NetBox stores names. It must be ready: a branch being provisioned, synchronized, migrated or merged, or one merged or archived, can't be read, nor one that doesn't exist; either ends the command with exit code 1, and `netbox-trueup-ai netbox branches` lists those that are ready. A branch that stops being ready while a command reads it, as when someone starts merging it, ends the command too. `--branch` with `netbox.branching` off is a usage error, exit code 2.
- **Proxies.** The branch is named in the `X-NetBox-Branch` header, which a proxy in front of NetBox must pass on. Since NetBox's answers don't say which branch they come from, TrueUp first sends one request naming a branch that can't exist, which netbox-branching refuses; if NetBox answers it instead, the header didn't reach it, and the command fails rather than read main.
- **The token.** Finding a branch by its name, and listing branches, needs the view permission on `netbox_branching.branch`, which `netbox check` checks with branching on. A permission with constraints doesn't limit the branches the token sees: netbox-branching's list doesn't apply them. Reading and writing objects through a branch needs the same permissions as in main.
- **Types a branch holds.** netbox-branching writes a model its `exempt_models` setting names to main, even in a branch, against its own advice for a model related to branched ones. Before TrueUp writes in a branch, it reads the models netbox-branching branches, and refuses to write a type the branch doesn't hold, or whose nested models it doesn't hold: a front port template's mappings to rear ports are `dcim.porttemplatemapping`, which NetBox writes with it. `netbox check --branch` reports such a type, with `no` in its IN BRANCH column, or `branched: false` in JSON with the models the branch lacks in `unbranched`, and exits with 5.
  netbox-branching lists the models NetBox recorded as branchable when it last ran `manage.py migrate`, but sends each write where `exempt_models` says now. After changing `exempt_models`, run `manage.py migrate` before trusting `netbox check --branch`: it updates the list even when there are no migrations to apply. NetBox's `upgrade.sh` runs it, but netbox-docker's image runs it only when migrations are pending.
- **Following.** The commands that connect to NetBox and act on TrueUp's records (`compare`, `import`, `follow`, `plan`, `apply`, `netbox branches` and `netbox branches create`) first follow what became of the branches TrueUp records: those it ran in or created, and those it holds comparisons of. A branch merged or archived, or deleted, is read in main by the IDs of the objects only it held: each whose object main has serves every target from then on, and each main hasn't got is given back, as abandoning a run gives it back. Its open run is finished if it was merged, abandoned otherwise, and its comparisons removed. A merge reverted is recorded, and its links stay: main's comparisons report them missing until the branch is merged again. Each change is audited. Following reads NetBox's list of branches only when TrueUp records one, and main only for a branch that ended. What can't be followed, as when the list can't be read, a plan of the NetBox is being applied, or its apply was interrupted, is a warning, and the command goes on; `netbox branches` exits with 5 then.
- **Creating branches.** With `netbox.manage_branches` on, `netbox branches create NAME` creates a branch and waits until it is ready, then `plan --branch NAME` plans in it. It needs the add permission on `netbox_branching.branch` and a write-enabled token; `netbox check` checks both. A branch NetBox refuses, as for `max_branches`, creates nothing. Its description says TrueUp created it, and for whom.
- **Deleting branches.** TrueUp never deletes a branch, nor merges one: people do, in NetBox. Branches TrueUp creates stay until someone deletes them there; TrueUp follows the deletion.

### Permissions

`netbox-trueup-ai permissions export` writes the NetBox permissions TrueUp's token needs, from the specs and the settings, as a JSON array for NetBox's permissions API ([ADR 0043](adr/0043-export-the-permissions-trueups-token-needs.md)):

- view on every object type TrueUp reads: manufacturers, device types and their component templates;
- add and change on every object type TrueUp writes: the same types;
- view on `netbox_branching.branch` when `netbox.branching` is on, to find and follow branches;
- add on `netbox_branching.branch` when `netbox.branching` and `netbox.manage_branches` are on, to create branches.

It never grants delete, netbox-branching's change, merge, revert, archive, sync or migrate, NetBox Changes' bypass, or a superuser. The permissions have no constraints: a constrained view hides objects and branches from TrueUp, and following treats a hidden branch as deleted and gives back its links. They name no users or groups: assign them to the service account's user or group in NetBox after importing them.

`netbox.protect_main` doesn't change the export: it only changes whether runs target main or a branch. `netbox.manage_branches` on with `netbox.branching` off is a warning and adds no branch permissions. The export contains ObjectPermissions only; create the token with `write_enabled` on for a token that applies plans, since the export cannot set it.

NetBox 4.7.2 has no UI bulk import for ObjectPermissions, so the API is the import path:

```sh
netbox-trueup-ai permissions export -o json > trueup-permissions.json
curl -X POST -H "Authorization: Bearer $NETBOX_TOKEN" \
  -H "Content-Type: application/json" \
  --data @trueup-permissions.json \
  https://netbox.example.com/api/users/permissions/
```

NetBox doesn't enforce unique permission names, so importing twice creates duplicates: import once, or delete the old TrueUp permissions first. `netbox check` checks what TrueUp needs, not what else the token may do, and doesn't check constraints. The command needs neither the database nor NetBox: it reads the configuration for `netbox.branching` and `netbox.manage_branches` and prints the file. See [Export the permissions TrueUp's token needs](usage.md#export-the-permissions-trueups-token-needs).

## Fetching sources

To fetch the latest version of every configured source, or of those named, run:

```sh
netbox-trueup-ai source fetch [source...]
```

It reports each source's version, the files it holds once its patterns apply, what it skipped, and how many definitions and invalid files its format found in the version fetched:

```text
SOURCE              REF     VERSION                                   FILES  SKIPPED  DEFINITIONS  INVALID
devicetype-library  master  19470a551058fc9207f036371beefc41b197202e  17413  174      13589        0

Skipped files (--output json lists them all):
  devicetype-library: 174 larger than max_file_size, such as elevation-images/Arista/arista-awe-5510.front.png
```

- **What a fetch does.** TrueUp asks the repository which commit its branch or tag is at: `ref`, or the default branch when `ref` isn't set. A name that is both a branch and a tag means the branch, as with `git clone --branch`. If the cache already holds that commit, nothing is downloaded. Otherwise TrueUp clones that one commit, without its history and without files larger than `max_file_size`, and reads the commit's files from Git's own storage without checking them out, so Git hooks, filters and submodules never run. TrueUp needs no `git` executable ([ADR 0020](adr/0020-git-sources-with-go-git.md)).
- **The cache.** Each source has its own cache in `<data_dir>/cache/sources/<name>/`: a clone, in a directory named for its commit and a number, and `latest.json`, which names it. A new clone replaces the old one only once it is complete and its files have passed every check, so a fetch that fails leaves the previous version in place. The cache is disposable: delete it, and the next fetch downloads the source again. If a clone in the cache is damaged, the error says which directory to delete. `source fetch` removes the caches of sources that are no longer configured. Changing `url` or `ref`, or raising `max_file_size`, means a new clone at the next fetch; changing patterns or lowering a limit doesn't.
- **Files.** Only plain files are read. These are skipped and reported, if the patterns choose them, or could choose files inside them: files larger than `max_file_size`, symbolic links, which are never followed, Git submodules, and entries whose names are unsafe: empty, `.` or `..`, holding a slash, a backslash, a control character or invalid UTF-8, named `.git`, given twice in a directory, or more than 128 directories deep or 4096 bytes long. Nothing inside an unsafe directory is read.
- **Limits.** A fetch stops after `fetch_timeout`; when the server sends more than `max_fetch_size`, or the fetch would write more than that to disk; when the repository's list of branches and tags is larger than 32 MiB; or when the server sends more than 1,100,000 objects. A source whose patterns choose more than `max_files` files fails, as does one holding more than a million entries in all, or a directory whose Git tree is larger than 32 MiB. Each fails the source, and leaves its previous version in the cache.
- **Cost.** Each file is read once, after each fetch, to give its size and SHA-256 digest. Fetched whole at the defaults, devicetype-library downloads about 490 MB in about 35 seconds, and every fetch spends about 13 seconds reading its 17,000 files, mostly images. With `include: ["device-types", "schema"]`, the same reading takes about a second. Patterns don't shrink the download, since Git servers can't leave files out by path, but a smaller `max_file_size` does: at `128KiB`, the library downloads 64 MB in 6 seconds, with every YAML file still in.
- **Private repositories.** Not yet. TrueUp fetches over `https` only, without credentials. An `ssh` URL, which the configuration accepts, fails to fetch until credentials are supported.
- **TLS, proxies and redirects.** TrueUp verifies the server's certificate against the system's trust store, and nothing turns verification off. It uses the proxy that `HTTPS_PROXY` names, except for hosts in `NO_PROXY` and this machine. It never follows a redirect: use the repository's own URL. It reads nothing from Git's configuration, credential helpers, `~/.ssh` or `~/.netrc`.
- **Definitions.** Once a version is fetched and recorded, TrueUp reads it with the source's format, once, and loads its definitions and the problems with its files into the database, which `list`, `compare` and, later, the web UI read instead of the files ([ADR 0029](adr/0029-keep-a-lookup-table-of-definitions.md)). A version loaded already, by the same release of TrueUp, with the source's settings as they are, isn't loaded again, so upgrading TrueUp loads each source once more; changing its `url`, `ref`, `include` or `exclude` patterns, `max_file_size` or `max_files` loads it again at the next `source fetch`, `list` or `compare`. Loading the whole library takes about 5 seconds and 580 MB of memory, and adds about 32 MB to the database. A version whose files can't be read at all, such as one whose patterns leave out the library's schemas, is reported, as `load_error` in JSON, and the database keeps the definitions it held; `source fetch` still exits 0 if the fetch itself worked, since `list` and `compare` report the source as unreadable. They report what the load found without reading the files again: fetching again, or changing the source's settings, reads them again. A problem with this host's cache, such as one gone or of another version than the database records, isn't kept: the next `list` or `compare` tries again. Files that are invalid are only counted: `list` reports each.
- **Records.** Each fetch is recorded in [the database](#the-database), which `source fetch` creates and migrates first if needed: when the fetch started, and the version, files and skipped entries it found, or why it failed. A source that fails keeps the records of the version it had, as its cache does. Fetches of one source take turns, even in different TrueUp processes: a fetch waits up to the source's `fetch_timeout` for another to finish and be recorded, under a lock in `<data_dir>/cache/sources/.locks/`, and otherwise fails, recording nothing. `source fetch` leaves the records and cache of a source no longer configured while another process is fetching it. The records of sources no longer configured are removed with their caches.
- **Exit codes.** 0 when every source was fetched. 4 when some couldn't be, with the result printed as usual and each one's error. 2 when a name given isn't a configured source, 3 for a configuration problem, no sources at all, or a `database.url` this release can't use, and 1 when the command couldn't run, such as when the data directory can't be written to or the database can't be opened or written ([ADR 0018](adr/0018-cli-conventions.md)).
- **JSON.** With `--output json`, the result is one document whose fields scripts can rely on: `ok` (whether every source was fetched), and `sources`, with for each one `name`, `kind`, `url`, `ref` (the branch or tag followed, the default branch's name when `ref` isn't set), `ok`, `version` (the commit), `files` (how many it holds), `skipped`, each with `path` and `reason` (`too_large`, `symlink`, `submodule`, `unsafe_path` or `not_a_file`), `definitions` and `invalid_files` (how many definitions the source's format read from the version fetched, and how many files it found invalid), `error` (why the fetch failed) and `load_error` (why the version fetched couldn't be read). `ref`, `version`, `files`, `definitions`, `invalid_files`, `error` and `load_error` are `null` where they don't apply.

## Listing definitions

[usage.md](usage.md) walks through listing and comparing definitions. To list the definitions in every configured source, or in those named, run:

```sh
netbox-trueup-ai list [source...]
```

It reads the definitions of each source's version as it was last fetched from [the database](#the-database), without the network, and prints a summary, then each manufacturer followed by its device types, then any warnings and invalid files:

```text
SOURCE              REF     VERSION                                   FILES  INVALID  WARNINGS  MANUFACTURERS  DEVICE TYPES
devicetype-library  master  e160491884f3c56d2daef3431d52f56728971b85  13187  0        4         402            13187

SOURCE              TYPE          MANUFACTURER  MODEL     SLUG                FROM
devicetype-library  manufacturer  NETGEAR       -         netgear (derived)   1 file
devicetype-library  device type   NETGEAR       GS510TLP  netgear-gs510tlp    device-types/Netgear/GS510TLP.yml
devicetype-library  manufacturer  Netgear       -         netgear (derived)   48 files
devicetype-library  device type   Netgear       D6220     netgear-d6220       device-types/Netgear/D6220.yaml
...

Warnings:
  devicetype-library: manufacturers "NETGEAR" and "Netgear" would both get the slug "netgear", which NetBox gives to one manufacturer only: create one of them in NetBox with another slug, or spell them alike in the source
```

- **What it reads.** For a `devicetype-library` source, each file in `device-types/<manufacturer>/` named `.yaml` or `.yml`, as the library's own tests find them, in directories and files whose names don't start with a dot. Other files below `device-types/` get a warning, and module and rack types aren't read yet. A device type's `inventory-items` get a warning and are ignored: NetBox has deprecated inventory item templates in favour of modules, and TrueUp doesn't support them ([ADR 0028](adr/0028-no-inventory-item-templates.md)). TrueUp checks only that they are a list of mappings, as NetBox's import does, and not their fields, so NetBox's import may still refuse a file TrueUp reads as valid. A device type the fetch left out, such as one larger than `max_file_size` or a symbolic link, is invalid, and so is a manufacturer's directory it left out, and a device type named `.YAML` or `.Yml`, which the library's tests refuse. A source whose `device-types` or `schema` the fetch left out lists nothing, and one with no device types at all, such as one whose include patterns match none, gets a warning.
- **Manufacturers.** The library names manufacturers but has no files for them, so TrueUp derives one from each name its valid files give, with the slug NetBox's web UI would make from the name: ASCII letters, digits, `_` and `-` only, lower case, at most 50 characters. TrueUp uses a derived slug only to create a manufacturer, never to change one NetBox has. Names that differ only in case or punctuation are different manufacturers, as they are to NetBox's import, and a warning names any that would get the same slug.
- **Validation.** Each file is read as NetBox's own YAML import reads it, with PyYAML's rules, so `part_number: 02351930` is text and `is_full_depth: yes` is true. It must be at most 256 KiB, nest at most 16 levels and hold at most 50,000 values, in one YAML document, and may not use anchors, aliases, merge keys, tags or a key twice. It is then checked against the library's JSON schemas from the same version, and against NetBox's rules for each field, such as a height of at most 999.5 units. An invalid file is reported with its path, line, column, field and reason, and skipped; the rest are still listed ([ADR 0024](adr/0024-read-source-files-as-pyyaml-does.md)).
- **Schemas.** A source without `schema/devicetype.json`, or whose schemas aren't JSON or don't compile, lists nothing, and is reported. TrueUp never loads a schema from anywhere but the source, so a schema that refers to another file or a URL fails to compile.
- **The database.** `source fetch` loads each version it fetches into the database. `list` loads a version itself, from the cache, when the database holds nothing that this release's format read from it with the source's settings as they are: after an upgrade that changes how the format reads files, a change to the source's patterns or limits, or a fetch by another process into another cache. That takes a few seconds for the library. It loads a version again, with a warning, if the database holds definitions this release can't read back. Loads of a source take turns with its fetches, as fetches do.
- **`--search TEXT`** lists only the definitions whose manufacturer, model or part number holds the text, ignoring case, such as `--search r640` or `--search "catalyst 9300"`. The slug isn't searched. `%` and `_` are themselves, not wildcards. Spaces around the text are ignored, and a search with a line break or another control character is refused. The summary's counts of manufacturers and device types are of those found; warnings and invalid files are all reported, as without a search.
- **`--fetch`** fetches each source first, as `source fetch` does, records the fetch, and then lists it. A source whose fetch fails is reported, and not listed, even if an earlier version is in the cache: `list` without `--fetch` lists that.
- **`--output json`** gives every definition with its type, identity, path or the files it was derived from, fields, derived fields, metadata, such as `front_image`, and `unmapped`, the lists of children it holds that TrueUp is to read but doesn't yet, which for devicetype-library is always empty (inventory items, which TrueUp doesn't support, get a warning instead), with each problem's severity, path, line, column, field and reason, and `search`, the text `--search` looked for, or null. A front port's mappings, which the library lists apart as `port-mappings`, are among the front port's fields, as its `rear_ports`.
- **Exit codes.** 0 when every source was read and every file is valid, warnings or not. 4 when a source couldn't be read, such as one never fetched, or some files are invalid, with the result printed as usual. 2 when a name given isn't a configured source, or `--search` is empty or holds a control character, 3 for a configuration problem or no sources, and 1 when the command couldn't run, such as when the database can't be opened, read or written ([ADR 0018](adr/0018-cli-conventions.md)).

## Comparing with NetBox

`netbox-trueup-ai compare [source...]` compares each source's definitions, from the version last fetched, with what NetBox holds, as objects, with every source's definitions of each side by side, and records each definition's comparison in [the database](#the-database). It reads the definitions from the database, loading a version there first as `list` does. It needs the NetBox settings of [Connecting to NetBox](#connecting-to-netbox), and a token that can read manufacturers and device types. Its outcomes, output, JSON and exit codes are described in [usage.md](usage.md#compare-with-netbox).

## The database

TrueUp records what it learns, such as each source's latest fetch, the definitions its format read from it, and the latest comparison of each of them, in main and in each branch compared, in a database: SQLite on a single host, which needs no setup, or PostgreSQL, which processes on several hosts can share. `database.url` chooses: unset, or a `sqlite:` URL, for SQLite, and a `postgres:` or `postgresql:` URL for PostgreSQL ([ADR 0011](adr/0011-store-state-with-sqlc-and-goose.md)). Either way, TrueUp creates what it needs, migrates it as [Migrations](#migrations) says, and refuses a database that holds another application's tables in the place of TrueUp's, before it changes anything.

### SQLite

- **Where it is.** Unless `database.url` is set, the database is the file `netbox-trueup-ai.db` in the data directory. To put it elsewhere, set `database.url` to a `sqlite:` URL that gives the file's absolute path, such as `sqlite:///srv/trueup/netbox-trueup-ai.db`, or `sqlite:///C:/ProgramData/trueup/netbox-trueup-ai.db` on Windows, with special characters percent-encoded. It can't have a host, user name, query or fragment: TrueUp sets SQLite's options itself.
- **Files.** TrueUp creates the file, and its directory, readable only by the user it runs as, and warns when every user can read an existing one. It refuses a file that holds another application's SQLite database, and changes nothing in it. Windows doesn't use those permissions, so there the file takes its directory's: keep the data directory where only TrueUp's account can read it. While the database is open, SQLite keeps `-wal` and `-shm` files beside it, with the same permissions, and TrueUp keeps `-lock` and `-gate` files there, which put processes and migrations in order. Keep the database on a local disk: SQLite's WAL mode, which TrueUp uses, doesn't work on a network file system.
- **Several processes** on one host can use the database at once, such as a scheduled `source fetch` and a command someone runs. A write waits up to 30 seconds for another to finish. `apply` holds an exclusive lock on a file beside the database, `netbox-trueup-ai.db-apply-` and a hash of the NetBox's URL, with `.lock`, for as long as it applies, so that one plan of a NetBox is applied at a time; the file stays. Processes that share a database must share the data directory too, since the database records what each source's cache holds.
- **Backups.** Copy the database while no TrueUp command runs, or use SQLite's own backup, such as the `sqlite3` tool's `.backup` command, which is safe at any time. A copy of the main file alone, made while TrueUp runs, can miss what is still in the `-wal` file.

### PostgreSQL

TrueUp supports PostgreSQL 15 and later, as NetBox 4.7 does, and warns about older releases. Its tests run on PostgreSQL 16 ([ADR 0022](adr/0022-postgresql-schema-and-advisory-locks.md)).

- **The URL.** `database.url` is a libpq connection URL, such as `postgres://trueup@db.example.com/trueup?sslmode=verify-full`, with special characters percent-encoded. libpq's parameters work as [its documentation](https://www.postgresql.org/docs/current/libpq-connect.html#LIBPQ-PARAMKEYWORDS) says, and so do its environment variables, such as `PGPASSWORD` and `PGSSLMODE`, and its password file, `~/.pgpass`. Several hosts can be given, as `db1.example.com,db2.example.com`. Unless the URL, the environment or a service file sets them, TrueUp waits 10 seconds to connect (`connect_timeout`; a service file's `0` isn't kept), and names its sessions `netbox-trueup-ai` (`application_name`), which is how to find them in `pg_stat_activity`. TrueUp never prints the URL or its password, and where it says which database it uses, it names no user; PostgreSQL's own messages, such as a failed login's, can name the role. Percent-encode special characters in the password, such as `/` as `%2F`: TrueUp refuses a URL with an `@` where only a password with such characters would put one, since libpq would then read part of the password as the host, the database's name or a parameter. After a user name and password, an `@` in a parameter's value is fine; in a URL without them, percent-encode it too, as in `user=trueup%40EXAMPLE.COM`.
- **TLS** is as `sslmode` says. libpq's default, `prefer`, encrypts the connection if the server offers TLS, but verifies nothing, and falls back to an unencrypted one if the server doesn't: anyone on the network path could read or change what crosses it, the password included. To verify the server, set `sslmode=verify-full`, which checks its certificate against the system's trusted certificates, or against those in the file that `sslrootcert` names, such as a private CA's. `sslcert` and `sslkey` give a client certificate.
- **The database and its schema.** Give TrueUp a database of its own. The server can be shared, such as the one NetBox uses, since other databases on it can't reach TrueUp's. TrueUp keeps all its tables in the schema `netbox_trueup_ai`, and never reads or changes another. Every connection's `search_path` names that schema alone, whatever the URL, the role or a pooler sets. The database must hold text as UTF-8. TrueUp creates the schema if it doesn't exist, which needs the `CREATE` privilege on the database; without it, have a database administrator create the schema for TrueUp's role:

  ```sql
  CREATE SCHEMA netbox_trueup_ai AUTHORIZATION trueup;
  ```

  TrueUp marks the schema as its own with a comment, `netbox-trueup-ai`, and refuses a schema of that name that holds tables without the mark. The schema, and every object in it, must belong to the role TrueUp connects as, and no other role may create objects in it: TrueUp refuses it otherwise, since a role that could put a function there could have TrueUp run it. That leaves the roles that can act as TrueUp's anyway, its members and superusers. So in a database that other applications use too, create the schema for TrueUp's role as above, and grant nothing on it to other roles. A schema another role made can't be made safe by changing its owner, since what that role put in it would stay: drop it, and create it afresh.
- **Several hosts** can share the database, but each keeps its own source caches, and fetches of one source take turns on one host only, under the lock in its data directory. Across hosts, the database keeps the fetch recorded last, which needn't match what another host's cache holds. Until high availability arrives (milestone 6), fetch sources from one host.
- **Connections.** Each process keeps a connection of its own open while it uses the database, and a pool of others: by default up to 4, or as many as the host has CPUs if that is more. pgx's URL parameters change the pool, such as `pool_max_conns=10` ([pgxpool's documentation](https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool#ParseConfig)).
- **Poolers.** A pooler such as PgBouncer works in session mode only. TrueUp puts processes and migrations in order with advisory locks, which belong to a server connection, and transaction or statement pooling would pass its locks to other clients. TrueUp can't detect that, so don't configure it.
- **Locks.** TrueUp's advisory locks have the keys (1414681936, 1), (1414681936, 2) and (1414681936, 3), as `pg_locks` shows them, with `classid` 1414681936, and a fourth, `classid` 1414681936 and `objid` 4 with `objsubid` 1, which goose holds on the connection it migrates through, and a process holds shared for a moment as it reads the schema's version. `apply` holds one more for each NetBox, with `classid` 1414681921, an `objid` from a hash of the NetBox's URL and `objsubid` 2, on a connection of its own for as long as it applies, so that one plan of a NetBox is applied at a time. TrueUp turns `idle_session_timeout` off for its sessions, since the connection that holds a process's lock is idle for as long as the process has the database open, and a `statement_timeout` set for the role or the database, or from PostgreSQL 17 a `transaction_timeout`, doesn't cut its waits for locks, or its migrations, short. A process that ends releases its locks with its sessions. If the host running a TrueUp process vanishes without closing its connections, PostgreSQL keeps its locks until it notices the connection is gone, which with the usual TCP keepalive settings can take hours, so a migration meanwhile waits its 2 minutes and fails, and `apply` refuses to start: end the session with `pg_terminate_backend`.
- **Backups.** Use PostgreSQL's own tools, such as `pg_dump --schema=netbox_trueup_ai`, which are safe while TrueUp runs. A migration waits up to 2 minutes for a table that another session holds, such as one `pg_dump` is reading, and then fails, saying so.

### Migrations

A command that uses the database, such as `source fetch`, creates it if it doesn't exist and brings its schema up to date first, applying the migrations it lacks. Every TrueUp process holds a shared lock while it has the database open, and a migration needs the lock to itself, so it never changes the schema under a running process: it waits up to 2 minutes for other processes to close the database, and then fails, saying so. While it waits, processes that start wait for it, so that they can't keep it waiting. So install a new release while no long command, such as a large `source fetch`, is running. Processes that open the database at once take turns, so a migration is never applied twice. On SQLite the locks are on the `-lock` and `-gate` files; on PostgreSQL they are advisory locks. Migrations only go forward, and a release refuses a database whose schema is newer than it knows, so back up the database before installing a new release, to be able to go back ([ADR 0021](adr/0021-forward-only-migrations-when-opening.md)).

To create the database, or migrate it as a step of its own, such as after installing a new release, run:

```sh
netbox-trueup-ai migrate
```

```text
Database:  SQLite, /var/lib/netbox-trueup-ai/netbox-trueup-ai.db
Schema:    version 1, was 0
Applied:   00001_sources.sql
```

- **Exit codes.** 0 when the schema is up to date, whether migrations were applied or none were needed. 1 when the database can't be opened or migrated, or its schema is newer than this release knows, and 3 for a configuration problem, such as a `database.url` this release can't use ([ADR 0018](adr/0018-cli-conventions.md)).
- **JSON.** With `--output json`, the result is one document whose fields scripts can rely on: `engine` (`sqlite` or `postgres`), `location` (the SQLite database's file, or for PostgreSQL a URL with only the hosts, ports and database name, such as `postgres://db.example.com:5432/trueup`), `version_before` and `version` (the schema's version before and after, with 0 for a database that didn't exist), and `applied`, the migrations applied, each with `version` and `name`.

## `config show`

`config show` prints each setting, the layer it came from and its value:

```text
Config file: /etc/netbox-trueup-ai/config.yaml (default location)

SETTING                   FROM                        VALUE
log.level                 env TRUEUP_LOG_LEVEL        debug
log.format                default                     text
data_dir                  default                     /var/lib/netbox-trueup-ai
database.url              default                     (not set)
netbox.url                file                        https://netbox.example.com
netbox.token              file, as netbox.token_file  [redacted] (read from /run/secrets/netbox-token)
netbox.ca_bundle          default                     (not set)
netbox.timeout            default                     30s
...
```

With `--output json` it prints the same as one JSON document, whose fields scripts can rely on ([ADR 0018](adr/0018-cli-conventions.md)):

- `config_file`: the file read, as `path` and `origin`, or `null` if none was read;
- `settings`: one object per setting, with `key`, `value`, `origin` (`default`, `file`, `env` or `flag`), and, where they apply, `name` (the flag, variable or key that set it), `secret` and `file` (the file a secret was read from). In `sources`, a limit the source doesn't set is `""`, and its default applies;
- `warnings`: one object per warning, with `message` and, where it is about one setting, `key`.

Warnings, such as a secret file that every user can read, are also logged. `config show` prints them after the settings whatever the log level.
