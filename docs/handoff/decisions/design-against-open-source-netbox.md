# design-against-open-source-netbox

> TrueUp is designed and tested against open-source NetBox and integrates only with what it offers, but must work on NetBox Cloud and Enterprise too (maintainer, 2026-11-23)

Maintainer, 2026-11-23, while planning milestone 2 (correcting my first reading, "open-source NetBox
only", which was wrong):

- TrueUp will be used against NetBox Cloud, NetBox Enterprise and other deployments, not only open
  source. Its utility must not be limited to open-source NetBox.
- It is designed against open-source NetBox, and operates in line with NetBox's standards (its REST API
  and documented behaviour), so it works on those deployments too.
- Features hidden from an open-source deployment aren't targets to integrate with: netbox-changes (NetBox
  Labs' change management plugin: change requests, review policies, `protect_main`; not on PyPI or
  GitHub), NetBox Designs, and other commercial-only features, at least until TrueUp works end to end and
  the maintainer can show it to NetBox Labs.
- netbox-branching (public, `netboxlabs-netbox-branching`, "NetBox Limited Use License 1.0") is in. The
  maintainer accepts the licence risk and will work with NetBox Labs if they object later.

- The maintainer's work uses NetBox Changes; TrueUp works with it by writing only into branches and
  leaving change requests and merges to people in NetBox. Don't warn about things TrueUp can't detect
  reliably (whether main is protected): explain them in a well-worded error when NetBox refuses.

**Why:** an open-source project that organizations run against whichever NetBox they have; the maintainer
wants to work with NetBox Labs, not around them.

**How to apply:** build and test against open-source NetBox only, through its standard API. Where a
commercial feature may sit in front of TrueUp's writes, report NetBox's refusal as NetBox's, never bypass
it, and don't integrate with the feature itself. Don't refuse a deployment for its edition. Don't raise branching's licence again
unless something new comes up. Related: [[m2-plan-decisions]], [[project-ground-rules]].
