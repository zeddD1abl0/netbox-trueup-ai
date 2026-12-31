// Package store keeps TrueUp's state in a database: SQLite on a single node,
// or PostgreSQL for high availability
// (docs/adr/0011-store-state-with-sqlc-and-goose.md).
//
// Store is what the rest of TrueUp uses. Each engine implements it in a
// package below this one, with its own goose migrations and sqlc queries,
// and package engine opens the one that database.url names, so that nothing
// outside the store depends on which engine is in use. Package storetest
// holds the tests that every engine must pass.
//
// The database is inside TrueUp's trust boundary (B6 in
// docs/architecture.md), but some of what it holds comes from outside it,
// such as the paths and errors of a fetch. Escape them before showing them.
package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
)

// Store is TrueUp's database. It is safe for concurrent use, and several
// processes can use one database at once.
type Store interface {
	// RecordFetch records a fetch of a source as its latest, all of it or
	// nothing. A fetch that succeeded replaces the source's snapshot and
	// its file list. One that failed records only the attempt and its
	// error, and leaves the snapshot as it was, as the source's cache does.
	// Fetches of a source must be recorded in the order they happened, as
	// they are when each holds the source's fetch lock (source.LockCache)
	// until it is recorded.
	//
	// In the same transaction it records, as by's actions, what the fetch
	// changed of the source (FetchEvents): the source added, its kind, URL
	// or ref changed, or a new version.
	RecordFetch(ctx context.Context, by audit.By, f Fetch) error
	// Sources returns every recorded source, sorted by name, each with its
	// latest fetch and its snapshot without the file list.
	Sources(ctx context.Context) ([]Source, error)
	// Snapshot returns a source's snapshot with its file list. It returns
	// an error wrapping ErrNotFound if the source has none.
	Snapshot(ctx context.Context, source string) (Snapshot, error)
	// RemoveSources removes what is recorded about every source not named
	// in keep, snapshots, definitions and comparisons included, and returns
	// the names it removed, sorted. In the same transaction it records each
	// removal as by's action (RemovedEvent). Audit events stay.
	RemoveSources(ctx context.Context, by audit.By, keep []string) ([]string, error)
	// RecordLoad records a load of a source's snapshot as its latest, all
	// of it or nothing. A load that succeeded replaces the definitions and
	// problems recorded before; a definition the source still defines, of
	// the same object in the same file, keeps its ID. One that failed
	// records only the attempt and its error. It returns an error wrapping
	// ErrSnapshotChanged, recording nothing, if the source's recorded
	// snapshot isn't the version loaded. Loads of a source must be recorded
	// in the order they read the snapshot, as they are when each holds the
	// source's fetch lock (source.LockCache) until it is recorded.
	RecordLoad(ctx context.Context, load Load) error
	// LoadStatus returns what is recorded of the loads of a source's
	// snapshot. It returns an error wrapping ErrNotFound if the source has
	// no snapshot.
	LoadStatus(ctx context.Context, source string) (LoadStatus, error)
	// Definitions returns a source's recorded definitions, in their
	// format's order, with its problems and the status of its loads, all
	// as they were at one moment. With a search, it returns only the
	// definitions whose manufacturer, model or part number holds it,
	// ignoring case (Definition.SearchText), and every problem. It returns
	// an error wrapping ErrNotFound if the source has no snapshot.
	Definitions(ctx context.Context, source, search string) (SourceDefinitions, error)
	// UniqueValues returns a source's recorded definitions as Definitions
	// does, without a search, but each with its unique values and not the
	// whole of it: their JSON is nil.
	UniqueValues(ctx context.Context, source string) (SourceDefinitions, error)
	// DefinitionsByID returns the status of a source's loads and those of
	// its recorded definitions with the IDs given, whole, in their format's
	// order, as they were at one moment, and no problems. An ID that isn't
	// one of the source's definitions is left out. It returns an error
	// wrapping ErrNotFound if the source has no snapshot.
	DefinitionsByID(ctx context.Context, source string, ids []int64) (SourceDefinitions, error)
	// RecordComparisons records a run's comparisons of one source's
	// definitions as their latest in the run's target, main or a branch, all
	// of them or nothing: it replaces the comparisons of the definitions
	// compared in that target, and for a whole run removes the source's
	// others in that target, or keeps them. Other targets' are kept. It returns an error wrapping
	// ErrSnapshotChanged, recording nothing, if the source's recorded
	// snapshot or latest load isn't the one compared
	// (ComparisonRun.CheckLoad). Recordings, loads and fetches of one source
	// take turns. A load removes the comparisons of the definitions it
	// removes.
	RecordComparisons(ctx context.Context, run ComparisonRun) error
	// Comparisons returns the comparisons recorded of a source's
	// definitions, in every target: main's first, then each branch's by its
	// schema ID, each sorted by object type, path and identity.
	Comparisons(ctx context.Context, source string) ([]RecordedComparison, error)
	// Links returns every recorded link and request, of every NetBox, sorted
	// by NetBox URL and then ID.
	Links(ctx context.Context) ([]Link, error)
	// ChangeLinks changes a NetBox's links, all of the changes or none, and
	// records each change's audit event (LinkEvent), where it has one
	// (LinkChange.Audited), as by's action, in the same transaction. It first checks, in the transaction, that each of
	// the run's loads is still its source's latest (SourceLoad.Check),
	// returning an error wrapping ErrSnapshotChanged otherwise. Then it
	// calls change with the NetBox's links as they are, sorted by ID, and
	// makes the changes it returns (PrepareLinkChanges), so that what change
	// decides from the links stays true until they are made: two commands
	// changing one NetBox's links take turns. change runs while the database
	// is locked for writing, so it must be quick and do no I/O; it isn't
	// called when a load changed, and an error it returns is returned,
	// wrapped, recording nothing. It returns the changes made, in change's order,
	// as PrepareLinkChanges returns them, each link added with its ID. It
	// fails with ErrApplying, changing nothing, while a plan of the NetBox is
	// being applied or its apply was interrupted.
	ChangeLinks(ctx context.Context, by audit.By, run LinkRun, change func(links []Link) ([]LinkChange, error)) ([]LinkChange, error)
	// RecordPlan records a plan in its target's open run, or if the target
	// has none, starts a run where run.Start says to and records nothing
	// otherwise, superseding the run's ready plan, whose operations and
	// files it deletes, with the events of the run started and the plan
	// built, in one transaction. It holds the lock ChangeLinks takes, and
	// fails, recording nothing, with ErrSnapshotChanged if a source's
	// latest load isn't the one read, or with ErrLinksChanged if the
	// NetBox's links and requests aren't those read
	// (docs/adr/0040-plan-in-runs-against-main-or-a-branch.md), or with
	// ErrApplying while a plan of the run is being applied or its apply was
	// interrupted. A plan in a branch records the branch open, with the name
	// and NetBox ID read, fails with ErrBranchEnded if it was recorded
	// merged or archived, and records one recorded deleted open again, with
	// branch.restored (PlanRecorded.Restored).
	RecordPlan(ctx context.Context, by audit.By, run PlanRun) (PlanRecorded, error)
	// Runs returns every run, open ones first, then the latest, each with
	// its plans, and its branch as TrueUp records it.
	Runs(ctx context.Context) ([]Run, error)
	// Plan returns a plan, with what it holds, or ErrNotFound.
	Plan(ctx context.Context, id int64) (Plan, error)
	// EndRun finishes or abandons an open run, closing or abandoning its
	// ready plan, whose operations and files it deletes, with the event, in
	// one transaction; or fails with ErrNoOpenRun if none matches, with
	// ErrSeveralOpenRuns if a branch name matches several, or with
	// ErrApplying while a plan of the run is being applied or its apply was
	// interrupted. Abandoning a branch's run gives back, in the same
	// transaction, the links to objects only the branch holds that its
	// applies made (Reverting), each with its event (RevertEvent), naming
	// the plan that made it. Plans applied keep their states.
	EndRun(ctx context.Context, by audit.By, end RunEnd) (RunEnded, error)
	// Branches returns what TrueUp records of a NetBox's branches, sorted by
	// schema ID: each it ran in or created, and each comparisons were made
	// in or that alone holds objects links name
	// (docs/adr/0042-follow-a-runs-branch-and-create-branches.md).
	Branches(ctx context.Context, netboxURL string) ([]BranchRecord, error)
	// FollowBranch records what became of a branch in NetBox, in one
	// transaction holding the lock ChangeLinks takes: it reads what TrueUp
	// records of the branch, calls f.Decide with it, checks the change
	// (CheckFollow) and makes it, promoting links (PromoteChange), giving
	// them back (RevertChange), ending the branch's open run with its ready
	// plan, removing the comparisons in it, and recording the branch, each
	// with its event as by's action. It fails with ErrApplying, changing
	// nothing, while a plan of the NetBox is being applied or its apply was
	// interrupted, and with ErrFollowRefused when f.Decide fails or its
	// change is refused.
	FollowBranch(ctx context.Context, by audit.By, f BranchFollow) (BranchFollowed, error)
	// StartBranchCreate records a branch's create as started, before it is
	// sent, and returns its event's ID.
	StartBranchCreate(ctx context.Context, c BranchCreate) (int64, error)
	// CompleteBranchCreate records a branch's create done, completing its
	// event, and the branch made, if any, as TrueUp's, in one transaction.
	CompleteBranchCreate(ctx context.Context, c BranchCreated) error
	// LockApply takes a NetBox's apply lock, without waiting, or fails with
	// ErrApplyLocked if another process holds it. It lasts until it is
	// unlocked or the process ends. A process applies or recovers a NetBox's
	// plans only while it holds it
	// (docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md).
	LockApply(ctx context.Context, netboxURL string) (ApplyLock, error)
	// BeginApply starts applying a plan in one transaction, holding the lock
	// ChangeLinks takes: it checks that the plan can be applied
	// (CheckReady) and that no other plan of the NetBox is applying
	// (ErrApplying), calls start.Verify with what is recorded, and marks the
	// plan applying, with its event recorded as started. An error, Verify's
	// included, records nothing.
	BeginApply(ctx context.Context, start ApplyStart) (ApplyStarted, error)
	// StartWrites records operations of a plan being applied as started, each
	// with its event, in one transaction, before their writes are sent, and
	// returns the events' IDs. It fails with ErrNotApplying, recording
	// nothing, if the plan isn't applying or an operation was reached.
	StartWrites(ctx context.Context, w WritesStart) ([]int64, error)
	// CompleteWrites records operations' results, each completing its
	// write's event, and the links the writes make, each with its event as
	// by's action, in one transaction (CheckDone). It fails with
	// ErrNotApplying, recording nothing, if the plan isn't applying or an
	// operation's record isn't as the apply left it. It returns the link
	// changes made, as PrepareLinkChanges returns them, each link added with
	// its ID.
	CompleteWrites(ctx context.Context, by audit.By, w WritesDone) ([]LinkChange, error)
	// EndApply ends a plan's apply, applied, stale or failed, completing its
	// plan.applied event, in one transaction. It fails with ErrNotApplying if
	// the plan isn't applying, and refuses an end while a write it started
	// has no result.
	EndApply(ctx context.Context, end ApplyEnd) error
	// Writes returns the operations reached of plans applied that a filter
	// chooses, each with its plan and run, the latest first: by when each was
	// started, or for one never started, when its result was recorded.
	Writes(ctx context.Context, f WriteFilter) ([]Write, error)
	// Users returns every account, sorted by username, each with its roles
	// and groups, and no password hash.
	Users(ctx context.Context) ([]User, error)
	// UserByName returns an account with its roles, groups and password
	// hash, for verifying a sign-in. No other method returns the hash. It
	// returns an error wrapping ErrNotFound if there is no such account.
	UserByName(ctx context.Context, username string) (User, error)
	// UserByOIDC returns the account an OpenID Connect identity belongs
	// to, with its roles and groups, or an error wrapping ErrNotFound.
	UserByOIDC(ctx context.Context, issuer, subject string) (User, error)
	// CountUsers returns how many accounts TrueUp holds, which decides
	// whether the web UI shows its setup page.
	CountUsers(ctx context.Context) (int, error)
	// CreateUser records a local account with its password hash, its
	// administrator role when asked, and the events of both
	// (CreatedEvents), in one transaction. It fails with an error
	// wrapping ErrInvalidUsername if the name isn't one, or an error
	// saying so if an account of that name is recorded.
	CreateUser(ctx context.Context, by audit.By, c UserCreate) (User, error)
	// SetPassword gives a user a new password hash, revokes all of their
	// sessions, and records what it revoked (PasswordChangedEvent), in one
	// transaction. It returns how many sessions went and fails with an
	// error wrapping ErrNotFound if there is no such account.
	SetPassword(ctx context.Context, by audit.By, username, passwordHash string) (int, error)
	// DisableUser disables an account, revokes all of its sessions, and
	// records what it revoked (DisabledEvent), in one transaction; an
	// account already disabled succeeds with nothing recorded and none
	// revoked. It returns how many sessions went, fails with an error
	// wrapping ErrNotFound if there is no such account, and fails with an
	// error wrapping ErrLastAdmin, changing nothing, if it is TrueUp's
	// only enabled administrator and allowLastAdmin is false.
	DisableUser(ctx context.Context, by audit.By, username string, allowLastAdmin bool) (int, error)
	// DeleteUser deletes an account, its sessions and its role grants,
	// and records what went with them (DeletedEvent), in one transaction.
	// It fails with an error wrapping ErrNotFound if there is no such
	// account, and with an error wrapping ErrLastAdmin, changing nothing,
	// if it is TrueUp's only enabled administrator and allowLastAdmin is
	// false.
	DeleteUser(ctx context.Context, by audit.By, username string, allowLastAdmin bool) error
	// SignIn records a successful sign-in in one transaction: it reads the
	// user, who must exist and not be disabled, replaces their hash when
	// the sign-in rehashed the password, revokes the session named to
	// rotate (RotateTokenHash), records the new session within its idle
	// and absolute timeouts, updates when the user last signed in, and
	// records the sign-in (an auth.signed_in event for the user, through
	// the web, by in.AuthMethod, from in.ClientAddress). It returns the
	// new session with its user's name, theme, roles and effective
	// actions, and fails with an error wrapping ErrNotFound if the user
	// is gone or disabled.
	SignIn(ctx context.Context, in SignIn) (Session, error)
	// SignInOIDC records an OpenID Connect sign-in in one transaction: it
	// finds the account by (issuer, subject) or provisions one with a
	// suffixed username, updates its email and display name, creates
	// unknown OIDC groups and replaces the user's OIDC group memberships,
	// revokes the session named to rotate, records the new session within
	// its idle and absolute timeouts, updates when the user last signed
	// in, and records the events: user.provisioned for a new account,
	// group.added for each new group, and auth.signed_in with the groups
	// applied. It returns the new session with its user's name, theme,
	// roles and effective actions, and fails with an error wrapping
	// ErrNotFound if the account is disabled.
	SignInOIDC(ctx context.Context, in OIDCSignIn) (Session, error)
	// UseSession returns the session a cookie's token hash names, with
	// its user's name, theme, roles and effective actions, or an error
	// wrapping ErrNotFound if there is none, it is revoked or past
	// either expiry, or its user is disabled. When the session is live
	// and was last seen a minute ago or longer, it records the use: its
	// last-seen time and its idle expiry, as far as the absolute expiry
	// allows.
	UseSession(ctx context.Context, tokenHash string, now time.Time, idleTimeout time.Duration) (Session, error)
	// SignOut revokes the session a cookie's token hash names, if it is
	// live, and records it (an auth.signed_out event for its user,
	// through the web, from clientAddress), in one transaction. A hash
	// that names no live session revokes and records nothing.
	SignOut(ctx context.Context, tokenHash, clientAddress string) error
	// DeleteExpiredSessions deletes every session that is revoked or past
	// either expiry and returns how many went; serve runs it at startup
	// and hourly.
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error)
	// SetUserTheme sets an account's theme preference, or clears it with
	// "", so that the web UI can keep it per user. It returns an error
	// wrapping ErrNotFound if there is no such account.
	SetUserTheme(ctx context.Context, userID int64, theme string) error
	// ListRoles returns every role, built-in and custom, sorted by name,
	// each with its actions and grant counts.
	ListRoles(ctx context.Context) ([]Role, error)
	// CreateRole records a custom role with its action set and its event
	// (RoleCreatedEvent), in one transaction. It fails with an error
	// wrapping ErrInvalidRoleName if the name isn't one, with an error
	// wrapping ErrInvalidAction if an action isn't, and with an error
	// saying so if a role of that name is recorded.
	CreateRole(ctx context.Context, by audit.By, c RoleCreate) (Role, error)
	// UpdateRole sets a custom role's description and replaces its action
	// set, and records it (RoleUpdatedEvent), in one transaction. It
	// fails with an error wrapping ErrNotFound if no such role is
	// recorded, with an error wrapping ErrSystemRole if the role is a
	// built-in, which is immutable, and with an error wrapping
	// ErrLastAdmin, changing nothing, if removing the admin action from
	// the role would leave no enabled administrator and allowLastAdmin is
	// false.
	UpdateRole(ctx context.Context, by audit.By, name, description string, actions []string, allowLastAdmin bool) (Role, error)
	// DeleteRole deletes a custom role and its action set, and records
	// it (RoleDeletedEvent), in one transaction. It fails with an error
	// wrapping ErrNotFound if no such role is recorded, with an error
	// wrapping ErrSystemRole if the role is a built-in, and with an
	// error wrapping ErrRoleInUse while any grant or mapping names it.
	DeleteRole(ctx context.Context, by audit.By, name string) error
	// GrantUserRole grants a recorded role to a user and records it
	// (RoleGrantedEvent), in one transaction. It fails with an error
	// wrapping ErrNotFound if the user or the role isn't recorded, and
	// with an error saying so if the user already holds the role.
	GrantUserRole(ctx context.Context, by audit.By, username, role string) error
	// RevokeUserRole takes a role from a user and records it
	// (RoleRevokedEvent), in one transaction. It fails with an error
	// wrapping ErrNotFound if the user isn't recorded or doesn't hold
	// the role. When the role grants the admin action and the user is
	// TrueUp's only enabled holder of it, it fails with an error
	// wrapping ErrLastAdmin, changing nothing, unless allowLastAdmin.
	RevokeUserRole(ctx context.Context, by audit.By, username, role string, allowLastAdmin bool) error
	// ListGroups returns every group, sorted by name, each with its
	// source and mapped roles.
	ListGroups(ctx context.Context) ([]Group, error)
	// CreateGroup records a local group and its event (GroupAddedEvent),
	// in one transaction. It fails with an error wrapping
	// ErrInvalidRoleName if the name isn't one, and with an error saying
	// so if a local group of that name is recorded.
	CreateGroup(ctx context.Context, by audit.By, name string) (Group, error)
	// DeleteGroup deletes a group, its role mappings and its memberships,
	// and records it (GroupRemovedEvent), in one transaction. It fails
	// with an error wrapping ErrNotFound if no such group is recorded,
	// and with an error wrapping ErrLastAdmin, changing nothing, if the
	// group's mappings are the only source of the admin action for the
	// last enabled administrator and allowLastAdmin is false.
	DeleteGroup(ctx context.Context, by audit.By, source, name string, allowLastAdmin bool) error
	// GrantGroupRole maps a recorded role to a group and records it
	// (GroupRoleGrantedEvent), in one transaction. It fails with an
	// error wrapping ErrNotFound if the group or the role isn't
	// recorded, and with an error saying so if the mapping is recorded.
	GrantGroupRole(ctx context.Context, by audit.By, source, name, role string) error
	// RevokeGroupRole unmaps a role from a group and records it
	// (GroupRoleRevokedEvent), in one transaction. It fails with an
	// error wrapping ErrNotFound if the group isn't recorded or the
	// mapping isn't, and with an error wrapping ErrLastAdmin, changing
	// nothing, if the mapping is the only source of the admin action for
	// the last enabled administrator and allowLastAdmin is false.
	RevokeGroupRole(ctx context.Context, by audit.By, source, name, role string, allowLastAdmin bool) error
	// RecordEvents records audit events, all of them or none, for actions
	// that change nothing else TrueUp records, such as a write to NetBox.
	// It returns an error, recording nothing, if an event isn't as
	// PrepareEvent says. Events are never changed or deleted.
	RecordEvents(ctx context.Context, events []audit.Event) error
	// Events returns the latest audit events that a filter chooses, oldest
	// first, in their IDs' order.
	Events(ctx context.Context, f audit.Filter) (audit.Page, error)
	// Close closes the database.
	Close() error
}

// ErrNotFound means the database holds nothing of what was asked for.
var ErrNotFound = errors.New("not recorded")

// SourceConfig is a source as configured.
type SourceConfig struct {
	Name string
	Kind string
	URL  string
	// Ref is the branch or tag to follow, or "" for the default branch.
	Ref string
}

// Fetch is one fetch of a source, to record.
type Fetch struct {
	// Source is the source as configured when it was fetched.
	Source SourceConfig
	// FetchedAt is when the fetch started. It orders the fetches of a
	// source.
	FetchedAt time.Time
	// Error says why the fetch failed, or is "" if it succeeded.
	Error string
	// Version, Ref, Files and Skipped are the snapshot a successful fetch
	// took: the version, such as a Git commit's hash, what it was resolved
	// from, such as the branch master, the files, and the entries left
	// out. A failed fetch has none of them.
	Version string
	Ref     string
	Files   []File
	Skipped []Skipped
}

// File is a file in a snapshot.
type File struct {
	// Path is the file's path from the top of the source, its segments
	// separated by slashes.
	Path string
	Size int64
	// Digest is the SHA-256 of the file's content, as "sha256:" and 64
	// lowercase hexadecimal digits.
	Digest string
}

// Skipped is an entry that a snapshot's patterns choose but the snapshot
// leaves out.
type Skipped struct {
	// Path is the entry's path, as far as it could be read. It can hold
	// any bytes, invalid UTF-8 included, so escape it before showing it.
	Path string
	// Reason says why it was left out, such as "too_large".
	Reason string
}

// Source is what is recorded about a source.
type Source struct {
	// SourceConfig is the source as its latest fetch found it configured.
	SourceConfig
	// FetchedAt is when the latest fetch started, and Error why it failed,
	// or "" if it succeeded.
	FetchedAt time.Time
	Error     string
	// Snapshot is the latest snapshot, without its Files and Skipped, or
	// nil if no fetch of the source has succeeded. Store.Snapshot returns
	// it with them.
	Snapshot *Snapshot
}

// Snapshot is the latest snapshot of a source.
type Snapshot struct {
	Source string
	// URL is the URL fetched.
	URL     string
	Version string
	Ref     string
	// FetchedAt is when the fetch that took the snapshot started.
	FetchedAt time.Time
	// Files are sorted by path, and Skipped in the order of the fetch that
	// took the snapshot.
	Files   []File
	Skipped []Skipped
}

// Prepare checks a fetch and returns it as an engine records it: its time in
// UTC to the microsecond, as precise as PostgreSQL keeps one, and its error,
// version and resolved ref with invalid UTF-8 and NUL bytes replaced, since
// they are text that a source or a server can supply and PostgreSQL's text
// can't hold either. Every engine calls it first, so that all of them store
// the same.
func (f Fetch) Prepare() (Fetch, error) {
	if f.Source.Name == "" {
		return Fetch{}, errors.New("a fetch must name its source")
	}
	for _, field := range []struct{ name, value string }{
		{"name", f.Source.Name}, {"kind", f.Source.Kind}, {"url", f.Source.URL}, {"ref", f.Source.Ref},
	} {
		if !isText(field.value) {
			return Fetch{}, fmt.Errorf("source %s: its %s isn't UTF-8 text", printable(f.Source.Name), field.name)
		}
	}
	if f.FetchedAt.IsZero() {
		return Fetch{}, fmt.Errorf("source %s: a fetch must say when it started", f.Source.Name)
	}
	f.FetchedAt = f.FetchedAt.UTC().Truncate(time.Microsecond)
	f.Error, f.Version, f.Ref = cleanText(f.Error), cleanText(f.Version), cleanText(f.Ref)

	if f.Error != "" {
		if f.Version != "" || f.Ref != "" || len(f.Files) > 0 || len(f.Skipped) > 0 {
			return Fetch{}, fmt.Errorf("source %s: a failed fetch has no snapshot", f.Source.Name)
		}
		return f, nil
	}
	if f.Version == "" {
		return Fetch{}, fmt.Errorf("source %s: a successful fetch must give its version", f.Source.Name)
	}
	for _, file := range f.Files {
		switch {
		case file.Path == "" || !isText(file.Path):
			return Fetch{}, fmt.Errorf("source %s: a file's path %q isn't a path", f.Source.Name, file.Path)
		case file.Size < 0:
			return Fetch{}, fmt.Errorf("source %s: file %q has a negative size", f.Source.Name, file.Path)
		case !validDigest(file.Digest):
			return Fetch{}, fmt.Errorf("source %s: file %q has no SHA-256 digest", f.Source.Name, file.Path)
		}
	}
	skipped := make([]Skipped, len(f.Skipped))
	for i, s := range f.Skipped {
		skipped[i] = Skipped{Path: s.Path, Reason: cleanText(s.Reason)}
	}
	f.Skipped = skipped
	return f, nil
}

// isText reports whether s is valid UTF-8 without NUL bytes, which both
// engines can store as text.
func isText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// cleanText replaces invalid UTF-8 and NUL bytes in s with U+FFFD.
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "�")
}

// printable quotes s if it isn't plain text, for an error message.
func printable(s string) string {
	if isText(s) {
		return s
	}
	return fmt.Sprintf("%q", s)
}

func validDigest(d string) bool {
	hex, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(hex) != 64 {
		return false
	}
	return !strings.ContainsFunc(hex, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// SchemaTooNewError means the database's schema is newer than this release
// of TrueUp knows, so it may have tables or rules this release would break.
type SchemaTooNewError struct {
	// Version is the database's schema version, and Known the newest this
	// release knows.
	Version, Known int64
}

func (e *SchemaTooNewError) Error() string {
	return fmt.Sprintf("the database's schema is at version %d, newer than this release of TrueUp knows (%d): use a newer release", e.Version, e.Known)
}

// Migrated says what opening a database did to its schema.
type Migrated struct {
	// Engine is the database engine: "sqlite" or "postgres".
	Engine string
	// Location is where the database is: a SQLite database's file, or a
	// PostgreSQL database's URL with its hosts, ports and name alone, never
	// its user name or password.
	Location string
	// VersionBefore and Version are the schema's version before and after
	// opening: 0 before for a new database.
	VersionBefore, Version int64
	// Applied are the migrations applied, in order.
	Applied []Migration
}

// Migration is a schema migration.
type Migration struct {
	Version int64
	// Name is the migration's file name, such as "00001_sources.sql".
	Name string
}
