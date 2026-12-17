# deployment-model

> TrueUp is a self-hosted platform: an organization runs its own deployment on its own infrastructure (maintainer, 2026-10-28)

Maintainer confirmed on 2026-10-28: NetBox TrueUp AI is a self-hosted platform. An organization installs and runs its own deployment on its own infrastructure: a binary under systemd or as a Windows service, Docker, or Helm. Each deployment serves that one organization, talks to its NetBox, signs in its people through its identity provider, and keeps its state in the organization's own SQLite file or PostgreSQL database (inside trust boundary B6). The design isn't meant to be run as a hosted service for many customers.

**Why:** Raised during step 7's security review, which found that another role in the same PostgreSQL database could squat TrueUp's schema. The maintainer wanted the threat model stated in self-hosted terms.

**How to apply:** Describe threats as a self-hosted operator meets them:

- Adjacent databases and other applications on the same PostgreSQL server or in the same database, such as NetBox's.
- Other roles a DBA has granted rights to.
- The host's own accounts.

Defend against those, as the schema-ownership check does. Avoid SaaS terms such as "co-tenant" or "tenant isolation". NetBox's own tenancy is data that TrueUp may sync, not a property of TrueUp. I offered to record the model as an architecture principle or ADR; only do it if the maintainer asks.

Related: [[project-ground-rules]], [[step7-postgres-decisions]].
