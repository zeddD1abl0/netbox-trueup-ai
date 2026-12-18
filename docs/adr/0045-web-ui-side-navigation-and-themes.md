---
status: accepted
date: 2026-12-18
decision-makers: "@zeddD1abl0"
---

# Serve a NetBox-native web UI with a side navigation and built-in themes

## Context and problem

Milestone 3 adds the web UI: browsing and searching sources and objects, comparing an object's definitions and NetBox's object side by side, editing YAML live, importing, choosing primaries, reviewing and applying plans, and reading the audit log. The maintainer reviewed mockups in `mockups/` and chose Style A, the NetBox-native look, with a left side menu instead of the top menu. The UI must stay server-rendered, render each page in under a second, and support light, dark and NetBox colour themes, with custom theming later.

## Decision drivers

- Familiar to NetBox users: plain tables, familiar badges, blue links and a dark chrome.
- Server-rendered HTML with a small JavaScript surface, so contributors stay in Go and the client-side attack surface stays small.
- Each page renders in under a second on a local deployment, reading the database and reading NetBox only for the objects shown.
- Strict Content Security Policy with no inline scripts, CSRF protection, and templ escaping.
- Built-in light, dark and NetBox themes, with a per-user preference; custom theming later.
- Every feature added from milestone 3 onward has a UI component.

## Considered options

1. Server-rendered HTML with templ and htmx, Style A with a left side navigation, and built-in light, dark and NetBox themes.
2. A single-page app, such as React or Vue, with a JSON API.
3. Server-rendered HTML with the top navigation shown in the mockup.

## Decision

Chosen option: "Server-rendered HTML with templ and htmx, Style A with a left side navigation, and built-in light, dark and NetBox themes."

- **Layout.** A fixed dark left sidebar holds the brand, navigation sections, the signed-in user, the theme switcher and sign-out. The main area holds the subhead with breadcrumbs, title and actions, then the container with panels. The sidebar collapses on narrow screens, tables scroll horizontally, and compare columns stack.
- **Navigation.** Browse: Find, Device Types, Manufacturers. Sync: Plans, Runs, History. Admin: Sources, Activity, Settings, Users and Roles. Overrides is present but disabled with the tooltip "For M5".
- **Stack.** `net/http`, templ, htmx and CodeMirror 6, bundled with esbuild and embedded in the binary. There is no single-page app.
- **Themes.** Light, dark and NetBox themes are built in, selected by a `data-theme` attribute on `<html>` and CSS variables. The default is NetBox. The preference is stored per user and in a cookie for unauthenticated pages. Custom theming is later.
- **Pages.** Sign-in, Sources, Find, Device Types, Manufacturers, the object page, Plans, Runs, History, Activity, Settings, and Users and Roles.
- **Security.** Strict Content Security Policy with no inline scripts, `net/http` cross-origin protection, database-backed sessions, role checks in every handler, templ escaping, YAML shown as text, and the same parsing limits and validation for live edits as for source files.
- **Future features.** Every feature added from milestone 3 onward has a UI component.

### Consequences

- Good, because the UI looks and behaves like NetBox, so users already know its tables, badges and links.
- Good, because the server renders every page from the database, with no separate API layer to secure and no second toolchain.
- Good, because the built-in themes cover light, dark and NetBox deployments without custom CSS.
- Bad, because htmx and templ require discipline to keep interactive fragments small and consistent.
- Bad, because CodeMirror 6 injects styles at runtime, so the strict Content Security Policy needs a nonce or hash for its styles; the editor spike settles this.
- Bad, because a side navigation takes horizontal space on narrow screens and needs a responsive collapse.

## Pros and cons of the options

### Server-rendered templ and htmx with a side navigation and themes

- Good, because it keeps one language, a small JavaScript bundle and a strict Content Security Policy.
- Good, because pages read the database directly and render in under a second.
- Good, because the side navigation scales as more admin pages are added.
- Bad, because interactive behaviour is spread across server handlers and small htmx fragments rather than one client-side state model.

### Single-page app

- Good, because rich client-side interactions are easier to build.
- Bad, because it adds a second toolchain and language, a larger client-side attack surface, and an API layer TrueUp does not otherwise need.

### Server-rendered with the top navigation

- Good, because it matches the mockup as drawn.
- Bad, because the top navigation has little room for the growing set of admin pages, and the maintainer prefers a side menu.

## More information

- [docs/roadmap.md](../roadmap.md): milestone 3 and its steps.
- [docs/architecture.md](../architecture.md#web-ui-m3): the web UI design.
- [docs/tooling.md](../tooling.md#35-web-ui): the web UI tools.
- [mockups/style-a/index.html](../../mockups/style-a/index.html): the chosen Style A mockup.
- [ADR 0046](0046-sign-in-methods-and-proxy-authentication.md): sign-in methods and proxy authentication.
