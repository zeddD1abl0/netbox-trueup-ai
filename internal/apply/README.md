# Applying plans

`apply` applies a recorded plan to NetBox, once, and recovers an apply that was interrupted, by reading NetBox, never by writing to it ([ADR 0041](../../docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md), [architecture.md](../../docs/architecture.md#linking-planning-and-applying)). `cmd/netbox-trueup-ai`'s `apply` checks what needs NetBox before it starts, takes the NetBox's apply lock, recovers what an earlier apply left, and drives it:

```go
started, err := db.BeginApply(ctx, store.ApplyStart{
    PlanID: id, NetBoxURL: url, Event: event,
    Verify: func(st store.ApplyState) error { return apply.Verify(st, configured) },
})
a := &apply.Applier{Store: db, NetBox: target, Main: main, Specs: specs, Types: apply.TypesOf(specs), By: by, Lock: lock, Stop: stop}
result, err := a.Execute(ctx, started)
```

- `Verify` checks, in the transaction that starts the apply, that what the plan read from TrueUp's records still holds: its sources' loads, its files' digests, and the links and requests it acts for, as its target sees them (`store.LinksIn`). It returns a `*StaleError` with every reason. NetBox's version, the release and the branch are the caller's to check, since they need NetBox, as is reading what the branch holds (`netbox.Client.CheckBranched`) before the apply starts, so that each write recorded as started is the next request the client sends, which recovery's wait counts from.
- `Execute` writes each operation in order through the `NetBox` interface, which `*netbox.Client` satisfies: templates in batches of consecutive creates of one type in one device type, at most 100 objects and 256 KiB, whose placeholders name only operations done; manufacturers, device types and updates one at a time. Before each write it checks `Stop` and the lock, and records the write as started, with its audit event; after it, its result, the event's completion, and the links it makes, in one transaction. A front port's clear or set, and a link, read the object first, since a front port's ETag can't show a change made from its rear port's side.
- Every write carries `Message(planID, by)`, `TrueUp plan 42 by alice`, which `netbox.CheckChangelogMessage` always accepts.
- The first operation that doesn't succeed stops the apply: a 412 or a read that differs as `stale`, a refusal as `refused`, a write not sent as `not_sent`, and a write whose outcome is uncertain settled at once (`settle.go`). `Execute` returns an error, leaving the plan `applying` and the write `started`, when it can't record, when its context ends, or when the lock may have gone, which it checks before each write and after waiting to settle one: the next apply, or `apply --recover`, recovers it.
- `Recover` completes an interrupted apply: it settles each operation left `started` by reading the NetBox it is given, the plan's target, or main once the plan's branch is merged, archived or deleted (a write main holds is `uncertain` if the branch was deleted, which can't say whether it was merged), records them with `"recovered": true`, makes the links what was made makes, marks the plan `failed`, reason `interrupted`, or with no write left started, as the writes recorded say, and records `plan.recovered`.
- Settling waits `Settle`, 10 seconds by default, after the write failed, or in recovery from its start and the client's `Timeout`, then reads NetBox: a create by each of its spec's uniqueness rules, an update by ID. A create found with the body's fields, or an update whose object holds them, `succeeded`; a create no rule finds, or an update whose object still has the ETag sent, `not_made`; anything else `uncertain`, as is an answer from NetBox that reading again won't change, such as 400 for a filter naming a parent it hasn't got. Only a failure to read that may pass (no answer, or 401, 403, 408, 429 or 5xx) stops recovery. A batch is atomic, so a mix is `uncertain` for each, keeping what was found of each. The changelog isn't read: NetBox 4.7.2 can fail to list it.
- Each create made in a branch run, and each link in a branch run of an object main hasn't got, is linked for that branch alone (`store.Link.BranchSchemaID`), which `Main` tells.

Everything NetBox answers is untrusted: an error from NetBox is kept as text, with NUL bytes and invalid UTF-8 replaced, and an object read back is compared by its spec, never trusted for its type.

## Tests

- `fake_test.go` is a fake NetBox built from the specs, which answers as NetBox does and can inject every outcome at any write: refused, not sent, uncertain and made, uncertain and not made, a 412, and someone changing an object. `harness_test.go` seeds a store with a library, links and a plan (`storetest.SeedPlan`), and checks, after every apply, that each operation reached has a result, that no body was sent twice, that each object recorded as made is NetBox's, and that the audit events pair up.
- `apply_test.go`, `outcome_test.go`, `batch_test.go` and `recover_test.go` hold a case for each outcome at each kind of write, in main and in a branch, batch boundaries, placeholders and `etag_from`, staleness, a stop between writes, a store that fails after a write, and recovery of each.
- `FuzzApply` applies a plan while injecting random outcomes, then recovers what is left, and holds the records to what the fake NetBox holds. That a new plan after any stop brings NetBox in step is `FuzzPlan`'s and the integration tests' to show.
- `FuzzChangelogMessage` checks that every message NetBox accepts, whatever the user's name.

`make test` runs the fuzz tests' seeds. To fuzz:

```sh
go test ./internal/apply -run '^$' -fuzz FuzzApply -fuzztime 5m
go test ./internal/apply -run '^$' -fuzz FuzzChangelogMessage -fuzztime 1m
```
