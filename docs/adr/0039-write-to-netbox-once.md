---
status: accepted
date: 2026-12-03
decision-makers: "@zeddD1abl0"
---

# Write to NetBox once, and say whether NetBox refused the write or may have made it

## Context and problem

Step 23's executor applies plans, so the client needs to create and update objects. A write can go wrong in more ways than a read, and the ways differ in what they leave behind. NetBox may have refused the write before changing anything. It may have made the change but sent an answer that didn't arrive. Or the write may never have left TrueUp. Retrying a read is safe, but retrying a create that went through makes a duplicate. An update must not overwrite a change someone made after the plan was built. The questions are:

- What may the client send, and when?
- How does an update say which version of the object it changes?
- What does a failed write tell the executor?
- How does `netbox check` find out whether the token can write?

NetBox 4.7.2 and netbox-branching 1.2.4, read and tested against the disposable NetBox, settle the facts behind the answers:

- **ETags.** NetBox makes an object's ETag from its `last_updated` time, or from `created` when there is none (`ETagMixin._get_etag` in `netbox/netbox/api/viewsets/__init__.py`). It is written as Python's `isoformat` in UTC, as a weak ETag, and the fraction of a second is left out when it is zero. A single GET, a create and an update give one; listings never do.
- **`If-Match`.** NetBox checks it on a single PATCH. A bulk PATCH checks it too, but checks each object against every ETag in the list, and its 412 doesn't say which object changed.
- **Bulk creates.** A bulk create is atomic, and a refusal gives an error for each refused object, by its index.
- **Changelog messages.** NetBox passes `changelog_message` on as it was sent, and stores at most 200 characters. A longer message, or one holding a NUL, is a 500 from PostgreSQL inside the write's transaction.
- **Body size.** Django refuses a body over 2,621,440 bytes with a 500.
- **`?background=true`.** It queues the write without the branch header, so the write lands in main.
- **Checking rights.** `OPTIONS` on a list endpoint needs only an authenticated user, and lists `POST` and `PUT` as actions only if the token may add and change the objects. A token whose `write_enabled` is off gets neither.
- **netbox-branching.** Its middleware refuses a branch that has gone, or isn't ready, before any view runs. A model in its `exempt_models` is written to main even in a branch. Its router asks `supports_branching` of each model as it writes (`netbox_branching/database.py`), but its `branchable-models` endpoint lists the models whose `ObjectType.features` holds `branching`, which NetBox records only after `manage.py migrate` (`update_object_types` in `netbox/core/signals.py`). A model exempted since is still listed until then. A front port template's mappings to rear ports are a model of their own, `dcim.porttemplatemapping`, which NetBox writes with the template from its `rear_ports` (`PortSerializer.create` and `update` in `netbox/dcim/api/serializers_/base.py`), and which netbox-branching branches, or exempts, apart from it.

## Decision drivers

- No write is made twice, and none overwrites a change TrueUp didn't see.
- The executor can tell a write NetBox certainly didn't make from one it may have made, and acts on the difference.
- Only a command made to write can write.
- What NetBox and any proxy in front of it send back is untrusted.
- Checking the token writes nothing.

## Considered options

For where an update's ETag comes from:

1. Derive it from the object as the listing gave it
2. Read each object again with a GET before updating it

For how a failure is reported:

1. Three outcomes: not sent, refused, uncertain
2. The status code and error alone, for the executor to interpret

For checking write rights:

1. `OPTIONS` on each endpoint
2. The user's permissions, from `/api/users/`
3. A write meant to fail, such as `POST []`

## Decision

Chosen options: ETags derived from listings, three outcomes, and `OPTIONS`.

- **Methods.** `Create` sends one object, `CreateAll` sends a JSON array in one request, and `Update` sends a `PATCH` of one object, with the fields to change. They take raw JSON, as reads give it, and the object type, so that errors name it. NetBox's answer comes back as `Written{ID, ETag, Object}`. The client checks a body's shape only: it must be a JSON object, with no `id` or `changelog_message`, and an update must change something.
- **Writes are off unless asked for.** A client made without `Options.Writes` fails every write before sending it. A client bound to a branch inherits the setting. Only step 23's `apply` will turn it on.
- **One request, never retried.** A write isn't retried. It carries no query, so no `?background=true`, and no `fields`, which would narrow what NetBox reads of the body. A body over 2,621,440 bytes isn't sent. Go's transport re-sends a request only when it knows nothing was written.
- **ETags from listings.** `ETagOf` makes an object's ETag from `last_updated`, or `created` when that is null, as the listing the plan was built from gave it, and refuses an object read without them. This binds the ETag to the read the plan used, and costs no request. `Update` requires an ETag of NetBox's shape and sends it alone as `If-Match`. Each create and update checks NetBox's `ETag` header against `ETagOf` of its answer, so a wrong derivation is loud. An answer without the header, which a proxy may remove, as Apache's `Header unset ETag` does, can't be checked: the client warns once and goes on, since NetBox still refuses an update whose ETag is wrong. Nor can the client check that `If-Match` reaches NetBox without writing, so a proxy in front of NetBox must pass it on, or NetBox would apply every update unconditionally. Writes ask for an answer without compression (`Accept-Encoding: identity`), since a proxy that compresses an answer may change its ETag, as Apache's `mod_deflate` does by adding `-gzip`. Even then it is safe, since every update would get a 412. Updates go one object at a time, so that a 412 names the object.
- **Outcomes.** Every write error is a `*WriteError` with one of three outcomes:
  - **NotSent.** The write never left TrueUp, because of a bad body or message, an oversized body, writes off, a type the branch doesn't hold, a context that ended before a slot was free, or no connection to NetBox: a failure to dial, to connect through a proxy or to resolve the name, a certificate that doesn't verify, or a timeout or cancellation while connecting. Go's transport says when it has a connection (`httptrace`'s `GotConn`), which it gets before it writes anything; any failure after that may follow a request NetBox received.
  - **Refused.** NetBox answered with a 4xx that carries its `API-Version`, which it gives before writing or as it rolls back. This covers validation, permissions, not found, conflicts, a 412, and netbox-branching's refusal of the branch. A 412 matches `ErrPreconditionFailed` and carries the object's current ETag. A refusal of a bulk create gives each refused object's errors by its index in the request, read from NetBox's answer as untrusted input: an index must name exactly one object sent, once, or none are kept. Nested errors are flattened to paths such as `rear_ports[1].position`.
  - **Uncertain.** Everything else after sending: no whole answer, any 5xx, an answer without `API-Version`, a redirect, or a 2xx that isn't exactly what was asked for. The error says to re-read NetBox rather than write again. When NetBox answered, it gives NetBox's `X-Request-ID` too, which NetBox records with every change the request made (`ObjectChange.request_id`), so NetBox's changelog, filtered by it, says what the write made. NetBox may still be making the change when the client gives up, since it doesn't stop a request whose client has gone, so a re-read soon after may not show it yet. Sending it again can't make it twice: every type TrueUp writes has an identity NetBox holds unique, so a create sent again is refused, and an update sent again carries the same `If-Match`, so it fails with 412 once the first is made, or makes the same change.
- **Changelog messages.** Step 23 builds them ([ADR 0007](0007-provenance-and-changelog-messages.md)). The client checks each one before sending, with `CheckChangelogMessage`. A message must not be empty, must be valid UTF-8, must be at most `MaxChangelogMessage` (200) characters as NetBox counts them, and must hold no control characters, line or paragraph separators, or bidirectional controls, which would show a path reversed in NetBox's changelog. The client never trims or cuts a message.
- **Branches.** Writes through a client bound to a branch carry the branch header, as reads do. Before the first write, a bound client reads netbox-branching's branchable models, without the header, and refuses (NotSent) a type the branch doesn't hold, or whose nested models, such as a front port template's mappings, it doesn't hold: `ObjectType.Nested` names them, from the specs. A protected main isn't guessed at: the error says whether the write went to main, for step 23 to word its own.
- **`netbox check`** asks with `OPTIONS` what the token may add and change for each type TrueUp writes. Through `--branch`, it also checks that the branch holds each type. The result shows ADD and CHANGE beside READ, and IN BRANCH through a branch, as `can_add`, `can_change`, `branched`, `readable` and `writable` in JSON, where `ok` now means readable and writable. It exits 5 when every type can be read but some can't be added, changed or written in the branch. When nothing at all can be written, the error says a read-only token gets exactly that. When the `OPTIONS` requests fail, as when a proxy answers them itself, what the token can read still stands: the result is printed with the write rights unknown, as `write_check_error` in JSON, and the check exits 5, naming the request. Only a check that was stopped, or a branch that stopped being ready, ends with 1 and prints nothing.

### Consequences

- Good, because the executor can tell a refusal, after which nothing changed, from a write it must check by reading NetBox again, and never makes a write twice.
- Good, because an object changed after the plan was built fails its update, and the ETag comes from the very read the plan was built from.
- Good, because every command but `apply` is read-only by construction, not only by its tests.
- Good, because a token, and a branch, can be checked before a run, without writing.
- Bad, because the ETag derivation copies NetBox's formatting. If a NetBox release changed it, every update would fail with 412 until TrueUp followed. The checks against NetBox's header, and the integration tests for every type, would show it.
- Bad, because a token's permission constraints aren't checked: `OPTIONS` counts a constrained permission as granted, as reads do.
- Bad, because the list of branchable models is only as current as NetBox's last `manage.py migrate`. A model exempted after it would pass the check and be written to main. No API shows what netbox-branching's router decides, so the docs tell operators to migrate after changing `exempt_models`.

## Pros and cons of the options

### ETags derived from listings

- Good, because no request is spent per object, and the ETag matches the data the plan compared.
- Bad, because it depends on how NetBox formats times.

### A GET per object before updating

- Good, because NetBox's own header is used.
- Bad, because it costs a request for each object changed, and reads the ETag later than the data, so a change made in between slips past `If-Match`.

### Three outcomes

- Good, because what a failure leaves behind is decided once, in the client, which knows the request and the answer.
- Bad, because a 4xx from NetBox sent after a write is made would be misclassified. NetBox gives none: it refuses before writing, or as its transaction rolls back.

### Status codes alone

- Good, because it is simple.
- Bad, because every caller must know which answers come from proxies, which are NetBox's, and which arrive after a write.

### `OPTIONS`

- Good, because it sends no unsafe method, needs no permission of its own, and accounts for the token's `write_enabled`.
- Bad, because it can't see constraints.

### The user's permissions

- Bad, because it needs rights on `users.*`, and can't see a token's `write_enabled`.

### A write meant to fail

- Bad, because it is a `POST` all the same, which a different NetBox, or a bug, might apply.

## More information

- [docs/architecture.md](../architecture.md#netbox-client), the NetBox client's writes and permissions.
- [ADR 0019](0019-own-netbox-rest-client.md), the client; [ADR 0033](0033-runs-against-main-or-a-chosen-branch.md) and [ADR 0036](0036-read-netbox-through-a-branch-named-on-the-command-line.md), branches.
