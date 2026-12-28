package storetest

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// OpenID Connect sign-in: provisioning, identity lookup, profile updates,
// group memberships, the guard through groups and the audit events, on
// every engine (docs/handoff/decisions/step32-oidc-decisions.md).

const testOIDCIssuer = "https://idp.example.com"

func oidcSignIn(t *testing.T, s store.Store, subject, base string, groups []string, token string, at time.Time) store.Session {
	t.Helper()
	ses, err := s.SignInOIDC(t.Context(), store.OIDCSignIn{
		Issuer: testOIDCIssuer, Subject: subject, Email: subject + "@example.com", DisplayName: "User " + subject,
		UsernameBase: base, Groups: groups, TokenHash: tokenHash(token), AuthMethod: "oidc",
		IdleTimeout: time.Hour, AbsoluteTimeout: 24 * time.Hour,
		ClientAddress: "192.0.2.1", UserAgent: "storetest", At: at,
	})
	if err != nil {
		t.Fatalf("SignInOIDC %s: %v", subject, err)
	}
	return ses
}

func oidcBy(userID int64, username string) audit.By {
	return audit.By{
		Actor:         audit.Actor{Kind: audit.WebUser, Name: username, ID: strconv.FormatInt(userID, 10)},
		Through:       audit.Web,
		AuthMethod:    "oidc",
		ClientAddress: "192.0.2.1",
	}
}

func testOIDCUsers(t *testing.T, s store.Store) {
	from := time.Now()
	at := time.Now().UTC().Truncate(time.Microsecond)

	// A first sign-in provisions an account with no roles, and records it.
	ses := oidcSignIn(t, s, "sub-1", "alice", nil, "t1", at)
	if ses.Username != "alice" || ses.AuthMethod != "oidc" || len(ses.Roles) != 0 || len(ses.Actions) != 0 {
		t.Errorf("first OIDC sign-in = %+v, want alice with no roles or actions", ses)
	}
	u, err := s.UserByOIDC(t.Context(), testOIDCIssuer, "sub-1")
	if err != nil {
		t.Fatalf("UserByOIDC: %v", err)
	}
	if u.Username != "alice" || u.Kind != "oidc" || u.OIDCIssuer != testOIDCIssuer ||
		u.OIDCSubject != "sub-1" || u.Email != "sub-1@example.com" || u.DisplayName != "User sub-1" {
		t.Errorf("UserByOIDC = %+v, want the provisioned account", u)
	}
	if _, err := s.UserByOIDC(t.Context(), testOIDCIssuer, "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UserByOIDC of an unknown identity = %v; want an error wrapping ErrNotFound", err)
	}

	// A second sign-in finds the same account, updates its profile and
	// rotates the session.
	at2 := at.Add(time.Minute)
	ses2, err := s.SignInOIDC(t.Context(), store.OIDCSignIn{
		Issuer: testOIDCIssuer, Subject: "sub-1", Email: "alice@example.com", DisplayName: "Alice",
		UsernameBase: "ignored", TokenHash: tokenHash("t2"), AuthMethod: "oidc",
		IdleTimeout: time.Hour, AbsoluteTimeout: 24 * time.Hour,
		ClientAddress: "192.0.2.1", UserAgent: "storetest", RotateTokenHash: tokenHash("t1"), At: at2,
	})
	if err != nil {
		t.Fatalf("second SignInOIDC: %v", err)
	}
	if ses2.UserID != ses.UserID || ses2.Username != "alice" {
		t.Errorf("second sign-in = %+v, want the same account", ses2)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("t1"), at2, time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession of the rotated session = %v; want an error wrapping ErrNotFound", err)
	}
	u, err = s.UserByOIDC(t.Context(), testOIDCIssuer, "sub-1")
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "alice@example.com" || u.DisplayName != "Alice" {
		t.Errorf("UserByOIDC after the second sign-in = %+v, want the updated profile", u)
	}

	// A username collision gets a suffix, and a different identity with
	// the same base gets the next one.
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "bob", PasswordHash: "h"}); err != nil {
		t.Fatal(err)
	}
	bob2 := oidcSignIn(t, s, "sub-2", "bob", nil, "t3", at)
	bob3 := oidcSignIn(t, s, "sub-3", "bob", nil, "t4", at)
	if bob2.Username != "bob-2" || bob3.Username != "bob-3" {
		t.Errorf("colliding usernames = %q, %q; want bob-2 and bob-3", bob2.Username, bob3.Username)
	}

	// Groups from the claim are created with source oidc, mapped roles
	// grant actions, and a group removed from the claim stops granting.
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "netrole", Actions: []string{"view", "plan"}}); err != nil {
		t.Fatal(err)
	}
	// A local group with the same name is a different group: its mapping
	// must not reach the OIDC user.
	if _, err := s.CreateGroup(t.Context(), By, "netops"); err != nil {
		t.Fatal(err)
	}
	if err := s.GrantGroupRole(t.Context(), By, "local", "netops", "administrator"); err != nil {
		t.Fatal(err)
	}
	at3 := at.Add(2 * time.Minute)
	ses3 := oidcSignIn(t, s, "sub-1", "alice", []string{"netops", "viewers"}, "t5", at3)
	if len(ses3.Actions) != 0 {
		t.Errorf("actions before any OIDC group mapping = %v, want none", ses3.Actions)
	}
	groups, err := s.ListGroups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantGroups := []store.Group{
		{Name: "netops", Source: "local", Roles: []string{"administrator"}},
		{Name: "netops", Source: "oidc", Roles: []string{}},
		{Name: "viewers", Source: "oidc", Roles: []string{}},
	}
	if diff := cmp.Diff(wantGroups, groups, cmpopts.IgnoreFields(store.Group{}, "CreatedAt"), equateEmpty); diff != "" {
		t.Errorf("ListGroups (-want +got):\n%s", diff)
	}
	if err := s.GrantGroupRole(t.Context(), By, "oidc", "netops", "netrole"); err != nil {
		t.Fatal(err)
	}
	use, err := s.UseSession(t.Context(), tokenHash("t5"), at3, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"view", "plan"}, use.Actions, equateEmpty); diff != "" {
		t.Errorf("actions through the OIDC group (-want +got):\n%s", diff)
	}
	u, err = s.UserByOIDC(t.Context(), testOIDCIssuer, "sub-1")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"netops", "viewers"}, u.Groups, equateEmpty); diff != "" {
		t.Errorf("User.Groups (-want +got):\n%s", diff)
	}
	// The claim drops viewers: the membership goes, the group stays.
	at4 := at3.Add(time.Minute)
	ses4 := oidcSignIn(t, s, "sub-1", "alice", []string{"netops"}, "t6", at4)
	if diff := cmp.Diff([]string{"view", "plan"}, ses4.Actions, equateEmpty); diff != "" {
		t.Errorf("actions after dropping viewers (-want +got):\n%s", diff)
	}
	u, err = s.UserByOIDC(t.Context(), testOIDCIssuer, "sub-1")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"netops"}, u.Groups, equateEmpty); diff != "" {
		t.Errorf("User.Groups after dropping viewers (-want +got):\n%s", diff)
	}
	// The claim drops netops: the action goes on the next session read.
	at5 := at4.Add(time.Minute)
	oidcSignIn(t, s, "sub-1", "alice", nil, "t7", at5)
	use, err = s.UseSession(t.Context(), tokenHash("t7"), at5, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(use.Actions) != 0 {
		t.Errorf("actions after dropping every group = %v, want none", use.Actions)
	}

	// A disabled account stays refused.
	if _, err := s.DisableUser(t.Context(), By, "alice", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignInOIDC(t.Context(), store.OIDCSignIn{
		Issuer: testOIDCIssuer, Subject: "sub-1", UsernameBase: "alice",
		TokenHash: tokenHash("t8"), AuthMethod: "oidc",
		IdleTimeout: time.Hour, AbsoluteTimeout: 24 * time.Hour, At: at5,
	}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SignInOIDC for a disabled account = %v; want an error wrapping ErrNotFound", err)
	}

	// The events: provisioning, the groups created on sight, and the
	// sign-ins with the groups applied.
	provisioned := func(userID int64, username string) audit.Event {
		return audit.Event{
			By: oidcBy(userID, username), Action: audit.UserProvisioned, Result: audit.Succeeded,
			ObjectType: "user", Object: username, Details: json.RawMessage(`{"auth_method":"oidc"}`),
		}
	}
	groupAdded := func(userID int64, username, group string) audit.Event {
		return audit.Event{
			By: oidcBy(userID, username), Action: audit.GroupAdded, Result: audit.Succeeded,
			ObjectType: "group", Object: group, Details: json.RawMessage(`{"source":"oidc"}`),
		}
	}
	signedIn := func(userID int64, username, details string) audit.Event {
		return audit.Event{
			By: oidcBy(userID, username), Action: audit.AuthSignedIn, Result: audit.Succeeded,
			Details: json.RawMessage(details),
		}
	}
	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{
		audit.UserProvisioned, audit.GroupAdded, audit.AuthSignedIn,
	}}).Events, from, time.Now(),
		provisioned(ses.UserID, "alice"),
		signedIn(ses.UserID, "alice", `{}`),
		signedIn(ses.UserID, "alice", `{}`),
		provisioned(bob2.UserID, "bob-2"),
		signedIn(bob2.UserID, "bob-2", `{}`),
		provisioned(bob3.UserID, "bob-3"),
		signedIn(bob3.UserID, "bob-3", `{}`),
		audit.Event{
			By: By, Action: audit.GroupAdded, Result: audit.Succeeded,
			ObjectType: "group", Object: "netops", Details: json.RawMessage(`{"source":"local"}`),
		},
		groupAdded(ses.UserID, "alice", "netops"),
		groupAdded(ses.UserID, "alice", "viewers"),
		signedIn(ses.UserID, "alice", `{"groups":["netops","viewers"]}`),
		signedIn(ses.UserID, "alice", `{"groups":["netops"]}`),
		signedIn(ses.UserID, "alice", `{}`),
	)
}

func testLastAdminThroughGroups(t *testing.T, s store.Store) {
	// An OIDC user holds the admin action only through a group mapping.
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "overlord", Actions: []string{"admin"}}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	oidcSignIn(t, s, "sub-1", "alice", []string{"admins"}, "t1", at)
	if err := s.GrantGroupRole(t.Context(), By, "oidc", "admins", "overlord"); err != nil {
		t.Fatal(err)
	}
	use, err := s.UseSession(t.Context(), tokenHash("t1"), at, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"admin"}, use.Actions, equateEmpty); diff != "" {
		t.Errorf("actions through the group (-want +got):\n%s", diff)
	}
	// Revoking the mapping, deleting the group, or removing admin from
	// the role would leave no enabled administrator.
	if err := s.RevokeGroupRole(t.Context(), By, "oidc", "admins", "overlord", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("RevokeGroupRole of the last admin's only mapping = %v; want ErrLastAdmin", err)
	}
	if err := s.DeleteGroup(t.Context(), By, "oidc", "admins", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("DeleteGroup of the last admin's only group = %v; want ErrLastAdmin", err)
	}
	if _, err := s.UpdateRole(t.Context(), By, "overlord", "", []string{"view"}, false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("UpdateRole removing admin from the last admin's role = %v; want ErrLastAdmin", err)
	}
	if _, err := s.DisableUser(t.Context(), By, "alice", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("DisableUser of the last admin through a group = %v; want ErrLastAdmin", err)
	}
	if err := s.DeleteUser(t.Context(), By, "alice", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("DeleteUser of the last admin through a group = %v; want ErrLastAdmin", err)
	}
	// A direct grant of the same role means revoking the group mapping
	// leaves the admin action, so it is allowed.
	if err := s.GrantUserRole(t.Context(), By, "alice", "overlord"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeGroupRole(t.Context(), By, "oidc", "admins", "overlord", false); err != nil {
		t.Errorf("RevokeGroupRole with a direct grant keeping admin = %v; want it allowed", err)
	}
	// Now the direct grant is the only path: revoking it is refused.
	if err := s.RevokeUserRole(t.Context(), By, "alice", "overlord", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("RevokeUserRole of the last admin's direct grant = %v; want ErrLastAdmin", err)
	}
	// With allowLastAdmin, the guard lifts.
	if err := s.RevokeUserRole(t.Context(), By, "alice", "overlord", true); err != nil {
		t.Errorf("RevokeUserRole allowed = %v; want it allowed", err)
	}
}
