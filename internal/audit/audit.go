// Package audit describes TrueUp's audit log: who acted, what they did, when,
// through what, about what, and with what result
// (docs/adr/0014-audit-every-action.md, docs/adr/0034-audit-what-changes-what-trueup-manages.md).
//
// It holds the log's vocabulary, finds the operating system user who runs
// a command, and reads the times the audit command takes. The store records
// events, each in the same transaction as the change it describes, and never
// changes or deletes one.
package audit

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// ActorKind says how an actor was identified. Its values are part of the
// CLI's JSON output.
type ActorKind string

const (
	// OSUser is a person at the command line, identified as the operating
	// system user running it. The system actors of schedules (M6) and
	// webhooks (M7) join these later.
	OSUser ActorKind = "os_user"
	// WebUser is a person signed in to the web UI, identified by their
	// TrueUp user (docs/adr/0015-sign-in-and-provisioning.md).
	WebUser ActorKind = "web_user"
)

// Actor is who acted.
type Actor struct {
	Kind ActorKind
	// Name is the user's name, such as carol or CORP\carol, or "" where
	// the system's user database has no entry for the user's ID, or the
	// host has none.
	Name string
	// ID is the user's ID: a Unix user ID, such as 1000, or a Windows
	// security identifier.
	ID string
	// Host is the name of the host the actor acted on. At the command line
	// it is always known: CommandLineActor fails where it isn't.
	Host string
	// SudoUser and SudoUserID are, for a command run through sudo, the user
	// who ran sudo, as sudo's environment reports them: a name, or "" where
	// sudo gives none, and a user ID. Both are "" otherwise.
	SudoUser   string
	SudoUserID string
}

// Through says how an action reached TrueUp. Its values are part of the
// CLI's JSON output.
type Through string

const (
	// CommandLine is a command run on the host.
	CommandLine Through = "cli"
	// Web is a request to the web UI. Schedules and webhooks join later.
	Web Through = "web"
)

// Action is what was done, as the object acted on and a verb, such as
// source.added. Its values are part of the CLI's JSON output.
type Action string

// The actions audited so far. Later milestones add their own.
const (
	// SourceAdded is a source TrueUp records for the first time, when it
	// is first fetched.
	SourceAdded Action = "source.added"
	// SourceReconfigured is a source fetched with another kind, URL or ref
	// than its last fetch.
	SourceReconfigured Action = "source.reconfigured"
	// SourceNewVersion is a source whose fetch found another version than
	// the snapshot TrueUp held, or a first one.
	SourceNewVersion Action = "source.new_version"
	// SourceRemoved is a source no longer configured, whose records TrueUp
	// removed.
	SourceRemoved Action = "source.removed"

	// LinkAdded is a NetBox object TrueUp now manages: a candidate
	// imported, or a request whose object NetBox has now
	// (docs/adr/0037-link-each-netbox-object-once-for-every-target.md).
	LinkAdded Action = "link.added"
	// RequestAdded is a definition imported that NetBox hasn't got, which a
	// plan is to create.
	RequestAdded Action = "request.added"
	// LinkPrimaryChanged is a linked object, or a request, that follows
	// another definition, or NetBox, from now on.
	LinkPrimaryChanged Action = "link.primary_changed"
	// LinkRemoved is a NetBox object TrueUp no longer manages, left in
	// NetBox as it is.
	LinkRemoved Action = "link.removed"
	// RequestWithdrawn is a request taken back before its object was
	// created.
	RequestWithdrawn Action = "request.withdrawn"
	// RunStarted, RunFinished and RunAbandoned are a run's: the first plan
	// of a target starts it, and a person finishes or abandons it
	// (docs/adr/0040-plan-in-runs-against-main-or-a-branch.md).
	RunStarted   Action = "run.started"
	RunFinished  Action = "run.finished"
	RunAbandoned Action = "run.abandoned"
	// PlanBuilt is a plan recorded, superseding the run's last.
	PlanBuilt Action = "plan.built"
	// PlanApplied is a plan applied, recorded as started when its apply
	// begins, by the person who approves it by applying it, and as
	// completed when it ends (docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md).
	PlanApplied Action = "plan.applied"
	// PlanRecovered is an apply that was interrupted, completed by reading
	// NetBox, never by writing to it.
	PlanRecovered Action = "plan.recovered"
	// ObjectCreated and ObjectUpdated are writes to NetBox, each recorded as
	// started before it is sent and as completed once its result is known.
	ObjectCreated Action = "object.created"
	ObjectUpdated Action = "object.updated"
	// LinkReverted is a link to an object only a branch held, turned back
	// into the request it was when the branch's run was abandoned, or when
	// the branch was merged or deleted without main holding the object.
	LinkReverted Action = "link.reverted"
	// LinkPromoted is a link to an object only a branch held that serves
	// every target from now on, since main holds the object: the branch was
	// merged (docs/adr/0042-follow-a-runs-branch-and-create-branches.md).
	LinkPromoted Action = "link.promoted"
	// BranchCreated is a branch TrueUp created in NetBox, a write recorded
	// as started before it is sent and as completed once its result is
	// known.
	BranchCreated Action = "branch.created"
	// BranchMerged, BranchReverted and BranchDeleted are what following
	// found a person did in NetBox to a branch TrueUp ran in: merged it,
	// reverted its merge, or deleted it.
	BranchMerged   Action = "branch.merged"
	BranchReverted Action = "branch.reverted"
	BranchDeleted  Action = "branch.deleted"
	// BranchRestored is a branch recorded deleted that a plan found in
	// NetBox again, ready, and recorded open: NetBox answers alike for a
	// branch deleted and one the token can't see.
	BranchRestored Action = "branch.restored"

	// AuthSignedIn is a person signing in to the web UI, AuthSignInFailed
	// a sign-in refused for an unknown user, a wrong password or a disabled
	// user, and AuthSignedOut a signed-in session ended (docs/adr/0047-sessions-and-openid-connect-library.md).
	AuthSignedIn     Action = "auth.signed_in"
	AuthSignInFailed Action = "auth.sign_in_failed"
	AuthSignedOut    Action = "auth.signed_out"
	// UserCreated, UserPasswordChanged, UserDisabled and UserDeleted are
	// local accounts the `user` commands change, UserProvisioned an account
	// an OpenID Connect sign-in created, and RoleGranted and RoleRevoked a
	// role a grant adds to or takes from a user
	// (docs/adr/0016-permissions-and-approval-policies.md).
	UserCreated         Action = "user.created"
	UserProvisioned     Action = "user.provisioned"
	UserPasswordChanged Action = "user.password_changed"
	UserDisabled        Action = "user.disabled"
	UserDeleted         Action = "user.deleted"
	RoleGranted         Action = "role.granted"
	RoleRevoked         Action = "role.revoked"
	// RoleCreated, RoleUpdated and RoleDeleted are the custom roles of
	// step 31 (docs/adr/0049-custom-roles-and-permissions.md); built-in
	// roles are seeded and immutable, so they make none.
	RoleCreated Action = "role.created"
	RoleUpdated Action = "role.updated"
	RoleDeleted Action = "role.deleted"
	// GroupAdded and GroupRemoved are local groups, and GroupRoleGranted
	// and GroupRoleRevoked a group-role mapping changed
	// (docs/adr/0049-custom-roles-and-permissions.md).
	GroupAdded       Action = "group.added"
	GroupRemoved     Action = "group.removed"
	GroupRoleGranted Action = "group.role_granted"
	GroupRoleRevoked Action = "group.role_revoked"
)

// Result is how an action ended. Its values are part of the CLI's JSON
// output.
type Result string

const (
	Succeeded Result = "succeeded"
	Failed    Result = "failed"
	// Started is an action, such as a write to NetBox, recorded before it
	// is done, since its result can't share a transaction with it. Another
	// event completes it.
	Started Result = "started"
)

// By is where an action came from: who acted, and how the action reached
// TrueUp.
type By struct {
	Actor   Actor
	Through Through
	// AuthMethod is, for a web user, how they signed in: "local" now, and
	// "oidc", "saml" or "proxy" later, or "". It is "" for other actors.
	AuthMethod string
	// ClientAddress is the address a request came from, for actions
	// through the web UI or a webhook, or "".
	ClientAddress string
}

// CommandLineBy returns where an action run at the command line comes from:
// the operating system user running this process (CommandLineActor).
func CommandLineBy(ctx context.Context, getenv func(string) string) (By, error) {
	actor, err := CommandLineActor(ctx, getenv)
	if err != nil {
		return By{}, err
	}
	return By{Actor: actor, Through: CommandLine}, nil
}

// Event is one action, as recorded.
type Event struct {
	By
	Action Action
	Result Result
	// Completes is, for the result of an action recorded as started, the
	// started event's ID, or 0.
	Completes int64
	// Error says why the action failed, or is "".
	Error string

	// What the event is about, for filtering: a source's name; an object's
	// type and identity, such as dcim.devicetype and Dell / PowerEdge R640;
	// and the NetBox it is in, its branch's schema ID or "" for main, and
	// its ID there, or 0. Each is "" or 0 where it doesn't apply.
	Source       string
	ObjectType   string
	Object       string
	NetBoxURL    string
	NetBoxBranch string
	NetBoxID     int64
	// The run and plan it is about, or that it is part of, by their IDs, or
	// 0; and the plan's change reference, or "".
	RunID     int64
	PlanID    int64
	ChangeRef string

	// Details holds the rest, as a JSON object: before and after values,
	// versions, counts. nil means none.
	Details json.RawMessage
}

// Recorded is an event as the store holds it.
type Recorded struct {
	// ID orders events as they were inserted: each is greater than those
	// inserted before it, and never reused. On PostgreSQL, a transaction
	// that inserted first can commit after one that inserted later, so an
	// event can appear with an ID below one already seen: a reader that
	// follows the log can't take the greatest ID it has read as where to
	// carry on from.
	ID int64
	// OccurredAt is when it was recorded, in UTC, to the microsecond, by
	// the clock of the process that recorded it. Times don't order events:
	// events that processes, or hosts, record at once can have times out of
	// their IDs' order.
	OccurredAt time.Time
	Event
}

// Filter chooses the events to list.
type Filter struct {
	// Since and Until bound when the events were recorded: at Since or
	// later, and before Until. A zero time bounds nothing.
	Since, Until time.Time
	// Actor is an actor's name or ID, or the name or ID of the user who ran
	// sudo to act as it; Actions the actions; and Source a source's name.
	// Each is matched exactly; empty matches any.
	Actor   string
	Actions []Action
	Source  string
	// RunID, PlanID and ChangeRef choose the events about a run, a plan, or
	// plans of a change reference, where they aren't 0 or "".
	RunID     int64
	PlanID    int64
	ChangeRef string
	// Limit is the most events to list, the latest that match; 0 lists
	// them all.
	Limit int
}

// Page is the events a filter chose, oldest first.
type Page struct {
	Events []Recorded
	// More says that more events match than Limit allowed: those before
	// the first listed.
	More bool
}

// Known reports whether k is a kind of actor this release records.
func (k ActorKind) Known() bool { return k == OSUser || k == WebUser }

// Known reports whether t is a channel this release records.
func (t Through) Known() bool { return t == CommandLine || t == Web }

// Known reports whether r is a result.
func (r Result) Known() bool { return r == Succeeded || r == Failed || r == Started }

// Actions returns the actions this release records, sorted.
func Actions() []Action {
	return []Action{
		AuthSignInFailed, AuthSignedIn, AuthSignedOut, BranchCreated, BranchDeleted, BranchMerged, BranchRestored, BranchReverted,
		GroupAdded, GroupRemoved, GroupRoleGranted, GroupRoleRevoked,
		LinkAdded, LinkPrimaryChanged, LinkPromoted, LinkRemoved, LinkReverted, ObjectCreated, ObjectUpdated, PlanApplied,
		PlanBuilt, PlanRecovered, RequestAdded, RequestWithdrawn, RoleCreated, RoleDeleted, RoleGranted, RoleRevoked, RoleUpdated,
		RunAbandoned, RunFinished, RunStarted,
		SourceAdded, SourceNewVersion, SourceReconfigured, SourceRemoved, UserCreated, UserDeleted, UserDisabled, UserPasswordChanged,
		UserProvisioned,
	}
}

// WellFormed reports whether a is an object and a verb, each of lowercase
// letters and underscores, joined by a dot, such as source.new_version.
func (a Action) WellFormed() bool {
	object, verb, ok := strings.Cut(string(a), ".")
	return ok && word(object) && word(verb)
}

func word(s string) bool {
	return s != "" && s[0] != '_' && !strings.ContainsFunc(s, func(r rune) bool { return (r < 'a' || r > 'z') && r != '_' })
}
