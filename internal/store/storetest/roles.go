package storetest

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// Custom roles, their grants and groups (docs/adr/0049-custom-roles-and-
// permissions.md): every engine seeds the built-ins the same way the
// policy matrix spells them, keeps them immutable, and records each
// change and its audit event in the same transaction.

// policyActions returns what policy says a built-in role grants, as a
// store spells actions.
func policyActions(role string) []string {
	actions := policy.ActionsForRoles([]string{role})
	names := make([]string, 0, len(actions))
	for _, a := range actions {
		names = append(names, string(a))
	}
	return names
}

func testRoles(t *testing.T, s store.Store) {
	from := time.Now()

	// A new store holds the built-ins, seeded as the matrix spells
	// them, and marked so that they can't be changed.
	roles, err := s.ListRoles(t.Context())
	if err != nil {
		t.Fatalf("ListRoles: %v", err)
	}
	// The actions come from policy's matrix, so the test says the seed
	// and the oracle agree rather than repeating the seed.
	wantBuiltin := []store.Role{
		{Name: "administrator", Description: "Everything, including administration.", IsSystem: true, Actions: policyActions("administrator")},
		{Name: "approver", Description: "Review plans, approve and apply them.", IsSystem: true, Actions: policyActions("approver")},
		{Name: "operator", Description: "Fetch, import, plan and apply changes.", IsSystem: true, Actions: policyActions("operator")},
		{Name: "viewer", Description: "Look at TrueUp without changing anything.", IsSystem: true, Actions: policyActions("viewer")},
	}
	if diff := cmp.Diff(wantBuiltin, roles, cmpopts.IgnoreFields(store.Role{}, "CreatedAt", "UpdatedAt"), equateEmpty); diff != "" {
		t.Errorf("ListRoles of a new store (-want +got):\n%s", diff)
	}
	for _, r := range roles {
		if r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() {
			t.Errorf("built-in role %s has no timestamps", r.Name)
		}
	}

	// Names follow the username's rules, actions are TrueUp's, and a
	// description stays short.
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "Bad Role", Actions: []string{"view"}}); !errors.Is(err, store.ErrInvalidRoleName) {
		t.Errorf("CreateRole with an invalid name = %v; want an error wrapping ErrInvalidRoleName", err)
	}
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "netops", Actions: []string{"delete"}}); !errors.Is(err, store.ErrInvalidAction) {
		t.Errorf("CreateRole with an unknown action = %v; want an error wrapping ErrInvalidAction", err)
	}
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "netops", Description: strings.Repeat("x", store.MaxRoleDescription+1)}); err == nil || !strings.Contains(err.Error(), "use at most") {
		t.Errorf("CreateRole with a description too long = %v; want an error saying how long it may be", err)
	}
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "viewer", Actions: []string{"view"}}); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Errorf("CreateRole over a built-in = %v; want an error saying it is already recorded", err)
	}

	// A custom role keeps its actions sorted in the matrix's order,
	// without repeats.
	netops, err := s.CreateRole(t.Context(), By, store.RoleCreate{
		Name: "netops", Description: "network operations", Actions: []string{"edit", "view", "view"},
	})
	if err != nil {
		t.Fatalf("CreateRole netops: %v", err)
	}
	wantNetops := store.Role{
		Name: "netops", Description: "network operations", IsSystem: false,
		Actions: []string{"view", "edit"}, UserGrantCount: 0, GroupGrantCount: 0,
	}
	if diff := cmp.Diff(wantNetops, netops, cmpopts.IgnoreFields(store.Role{}, "CreatedAt", "UpdatedAt"), equateEmpty); diff != "" {
		t.Errorf("CreateRole netops (-want +got):\n%s", diff)
	}
	if netops.CreatedAt.Before(from.Truncate(time.Microsecond)) || netops.CreatedAt.After(time.Now()) {
		t.Errorf("CreateRole netops: created at %v, not during the test", netops.CreatedAt)
	}
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "netops"}); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Errorf("CreateRole of a recorded name = %v; want an error saying it is already recorded", err)
	}

	// A built-in role can be neither changed nor deleted; an unknown
	// one is neither updatable nor deletable.
	if _, err := s.UpdateRole(t.Context(), By, "viewer", "different", []string{"view"}, false); !errors.Is(err, store.ErrSystemRole) {
		t.Errorf("UpdateRole of a built-in = %v; want an error wrapping ErrSystemRole", err)
	}
	if err := s.DeleteRole(t.Context(), By, "administrator"); !errors.Is(err, store.ErrSystemRole) {
		t.Errorf("DeleteRole of a built-in = %v; want an error wrapping ErrSystemRole", err)
	}
	if _, err := s.UpdateRole(t.Context(), By, "nothere", "", nil, false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UpdateRole of an unknown role = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.DeleteRole(t.Context(), By, "nothere"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteRole of an unknown role = %v; want an error wrapping ErrNotFound", err)
	}

	// Updating replaces the whole action set, and re-reads the role.
	updated, err := s.UpdateRole(t.Context(), By, "netops", "still network", []string{"plan", "apply"}, false)
	if err != nil {
		t.Fatalf("UpdateRole netops: %v", err)
	}
	if updated.Description != "still network" {
		t.Errorf("UpdateRole netops: description %q, want %q", updated.Description, "still network")
	}
	if diff := cmp.Diff([]string{"plan", "apply"}, updated.Actions, equateEmpty); diff != "" {
		t.Errorf("UpdateRole netops actions (-want +got):\n%s", diff)
	}
	if updated.UpdatedAt.Before(updated.CreatedAt) {
		t.Errorf("UpdateRole netops: updated at %v before created at %v", updated.UpdatedAt, updated.CreatedAt)
	}
	// An unknown action is refused, and empties are allowed: a role
	// with no actions grants nothing until it gains some.
	if _, err := s.UpdateRole(t.Context(), By, "netops", "still network", []string{"wizard"}, false); !errors.Is(err, store.ErrInvalidAction) {
		t.Errorf("UpdateRole with an unknown action = %v; want an error wrapping ErrInvalidAction", err)
	}
	if _, err := s.UpdateRole(t.Context(), By, "netops", "no actions", nil, false); err != nil {
		t.Fatalf("UpdateRole netops to no actions: %v", err)
	}
	roles, err = s.ListRoles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if r.Name == "netops" {
			if diff := cmp.Diff(store.Role{
				Name: "netops", Description: "no actions", Actions: []string{},
			}, store.Role{Name: r.Name, Description: r.Description, Actions: r.Actions}, equateEmpty); diff != "" {
				t.Errorf("ListRoles netops after emptying (-want +got):\n%s", diff)
			}
		}
	}

	// While any grant names a role it can't be deleted, so deleting one
	// can never take the admin action from anyone.
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "h"}); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := s.GrantUserRole(t.Context(), By, "ann", "netops"); err != nil {
		t.Fatalf("GrantUserRole ann netops: %v", err)
	}
	if err := s.DeleteRole(t.Context(), By, "netops"); !errors.Is(err, store.ErrRoleInUse) {
		t.Errorf("DeleteRole of a granted role = %v; want an error wrapping ErrRoleInUse", err)
	}
	if err := s.RevokeUserRole(t.Context(), By, "ann", "netops", false); err != nil {
		t.Fatalf("RevokeUserRole ann netops: %v", err)
	}
	if err := s.DeleteRole(t.Context(), By, "netops"); err != nil {
		t.Fatalf("DeleteRole netops after the last grant: %v", err)
	}
	roles, err = s.ListRoles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 4 {
		names := make([]string, 0, len(roles))
		for _, r := range roles {
			names = append(names, r.Name)
		}
		t.Errorf("ListRoles after deleting netops = %v; want only the built-ins", names)
	}
	// The user the role was granted to is untouched by the deletion.
	if u, err := s.UserByName(t.Context(), "ann"); err != nil || len(u.Roles) != 0 {
		t.Errorf("UserByName ann after deleting her only role = %+v, %v; want no roles", u, err)
	}

	roleEvent := func(action audit.Action, details string) audit.Event {
		return audit.Event{
			By: By, Action: action, Result: audit.Succeeded,
			ObjectType: "role", Object: "netops", Details: json.RawMessage(details),
		}
	}
	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{
		audit.RoleCreated, audit.RoleUpdated, audit.RoleDeleted,
	}}).Events, from, time.Now(),
		roleEvent(audit.RoleCreated, `{"description":"network operations","actions":["view","edit"]}`),
		roleEvent(audit.RoleUpdated, `{"description":"still network","actions":["plan","apply"]}`),
		roleEvent(audit.RoleUpdated, `{"description":"no actions","actions":[]}`),
		roleEvent(audit.RoleDeleted, `{"actions":[]}`),
	)
}

func testRoleGrants(t *testing.T, s store.Store) {
	from := time.Now()
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "netops", Actions: []string{"edit", "view"}}); err != nil {
		t.Fatal(err)
	}

	// Granting needs a recorded user and role, and holding a role
	// twice is a refusal, not a second row.
	if err := s.GrantUserRole(t.Context(), By, "nobody", "viewer"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GrantUserRole of an unknown user = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.GrantUserRole(t.Context(), By, "ann", "nothere"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GrantUserRole of an unknown role = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.GrantUserRole(t.Context(), By, "ann", "viewer"); err != nil {
		t.Fatalf("GrantUserRole ann viewer: %v", err)
	}
	if err := s.GrantUserRole(t.Context(), By, "ann", "viewer"); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Errorf("GrantUserRole twice = %v; want an error saying the user already holds the role", err)
	}
	if err := s.GrantUserRole(t.Context(), By, "ann", "netops"); err != nil {
		t.Fatalf("GrantUserRole ann netops: %v", err)
	}
	roles, err := s.UserByName(t.Context(), "ann")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"netops", "viewer"}, roles.Roles, equateEmpty); diff != "" {
		t.Errorf("UserByName ann roles (-want +got):\n%s", diff)
	}

	// A session carries the union of its user's roles' actions, in the
	// matrix's order, and UseSession does too.
	at := time.Now().UTC().Truncate(time.Microsecond)
	ses := signIn(t, s, store.User{ID: roles.ID, Username: "ann"}, "s1", at, time.Hour, 24*time.Hour)
	if diff := cmp.Diff([]string{"view", "edit"}, ses.Actions, equateEmpty); diff != "" {
		t.Errorf("SignIn ann actions (-want +got):\n%s", diff)
	}
	use, err := s.UseSession(t.Context(), tokenHash("s1"), at, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(ses.Actions, use.Actions, equateEmpty); diff != "" {
		t.Errorf("UseSession ann actions (-want +got):\n%s", diff)
	}

	// A new grant reaches a live session on its next use: the actions
	// are read with the session, not kept with it.
	if err := s.GrantUserRole(t.Context(), By, "ann", "operator"); err != nil {
		t.Fatal(err)
	}
	use, err = s.UseSession(t.Context(), tokenHash("s1"), at, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"view", "import", "edit", "plan", "apply"}, use.Actions, equateEmpty); diff != "" {
		t.Errorf("UseSession ann actions after another grant (-want +got):\n%s", diff)
	}

	// Revoking takes the grant and records it; revoking what the user
	// doesn't hold fails, and a grant count follows.
	if err := s.RevokeUserRole(t.Context(), By, "ann", "viewer", false); err != nil {
		t.Fatalf("RevokeUserRole ann viewer: %v", err)
	}
	if err := s.RevokeUserRole(t.Context(), By, "ann", "viewer", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RevokeUserRole again = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.RevokeUserRole(t.Context(), By, "nobody", "viewer", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RevokeUserRole of an unknown user = %v; want an error wrapping ErrNotFound", err)
	}
	roles2, err := s.ListRoles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles2 {
		switch r.Name {
		case "netops":
			if r.UserGrantCount != 1 {
				t.Errorf("netops UserGrantCount = %d, want 1", r.UserGrantCount)
			}
		case "operator":
			if r.UserGrantCount != 1 {
				t.Errorf("operator UserGrantCount = %d, want 1", r.UserGrantCount)
			}
		case "viewer":
			if r.UserGrantCount != 0 {
				t.Errorf("viewer UserGrantCount = %d after the revoke, want 0", r.UserGrantCount)
			}
		}
	}

	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{
		audit.RoleGranted, audit.RoleRevoked,
	}}).Events, from, time.Now(),
		userEvent(audit.RoleGranted, "ann", `{"role":"viewer"}`),
		userEvent(audit.RoleGranted, "ann", `{"role":"netops"}`),
		userEvent(audit.RoleGranted, "ann", `{"role":"operator"}`),
		userEvent(audit.RoleRevoked, "ann", `{"role":"viewer"}`),
	)
}

func testLastAdminCustomRoles(t *testing.T, s store.Store) {
	from := time.Now()
	// Ann is the last administrator the built-in way; Bob holds the
	// admin action through a custom role, and a revocation checks the
	// action through roles, not the role's name.
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "h", Admin: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "bob", PasswordHash: "h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "overlord", Actions: []string{"admin"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.GrantUserRole(t.Context(), By, "bob", "overlord"); err != nil {
		t.Fatal(err)
	}

	if err := s.RevokeUserRole(t.Context(), By, "ann", "administrator", false); err != nil {
		t.Errorf("RevokeUserRole of the administrator role, with another holder of the admin action = %v; want it allowed", err)
	}
	// Bob keeps the admin action only through overlord now: revoking
	// that would leave no enabled holder.
	if err := s.RevokeUserRole(t.Context(), By, "bob", "overlord", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("RevokeUserRole from the last holder of the admin action = %v; want an error wrapping ErrLastAdmin", err)
	}
	if err := s.RevokeUserRole(t.Context(), By, "bob", "nothere", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RevokeUserRole of a role that was never granted = %v; want an error wrapping ErrNotFound", err)
	}
	// The refusal changed nothing: Bob still holds overlord.
	if u, err := s.UserByName(t.Context(), "bob"); err != nil || len(u.Roles) != 1 || u.Roles[0] != "overlord" {
		t.Errorf("UserByName bob after the refusal = %+v, %v; want only overlord", u, err)
	}
	// A user with no admin action can be revoked freely; and a command
	// that allows it, because another way in is enabled, may strip the
	// last holder.
	if err := s.GrantUserRole(t.Context(), By, "bob", "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeUserRole(t.Context(), By, "bob", "viewer", false); err != nil {
		t.Errorf("RevokeUserRole of a role without the admin action = %v; want it allowed", err)
	}
	if err := s.RevokeUserRole(t.Context(), By, "bob", "overlord", true); err != nil {
		t.Errorf("RevokeUserRole from the last holder, allowed = %v; want it allowed", err)
	}

	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.RoleGranted, audit.RoleRevoked}}).Events, from, time.Now(),
		userEvent(audit.RoleGranted, "ann", `{"role":"administrator"}`),
		userEvent(audit.RoleGranted, "bob", `{"role":"overlord"}`),
		userEvent(audit.RoleRevoked, "ann", `{"role":"administrator"}`),
		userEvent(audit.RoleGranted, "bob", `{"role":"viewer"}`),
		userEvent(audit.RoleRevoked, "bob", `{"role":"viewer"}`),
		userEvent(audit.RoleRevoked, "bob", `{"role":"overlord"}`),
	)
}

func testGroups(t *testing.T, s store.Store) {
	from := time.Now()
	if groups, err := s.ListGroups(t.Context()); err != nil || len(groups) != 0 {
		t.Fatalf("ListGroups of a new store = %v, %v; want none", groups, err)
	}

	if _, err := s.CreateGroup(t.Context(), By, "Bad Group"); !errors.Is(err, store.ErrInvalidRoleName) {
		t.Errorf("CreateGroup with an invalid name = %v; want an error wrapping ErrInvalidRoleName", err)
	}
	if _, err := s.CreateRole(t.Context(), By, store.RoleCreate{Name: "netrole", Actions: []string{"view"}}); err != nil {
		t.Fatal(err)
	}
	netops, err := s.CreateGroup(t.Context(), By, "netops")
	if err != nil {
		t.Fatalf("CreateGroup netops: %v", err)
	}
	want := store.Group{Name: "netops", Source: "local", Roles: []string{}}
	if diff := cmp.Diff(want, netops, cmpopts.IgnoreFields(store.Group{}, "CreatedAt"), equateEmpty); diff != "" {
		t.Errorf("CreateGroup netops (-want +got):\n%s", diff)
	}
	if netops.CreatedAt.Before(from.Truncate(time.Microsecond)) || netops.CreatedAt.After(time.Now()) {
		t.Errorf("CreateGroup netops: created at %v, not during the test", netops.CreatedAt)
	}
	if _, err := s.CreateGroup(t.Context(), By, "netops"); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Errorf("CreateGroup of a recorded name = %v; want an error saying it is already recorded", err)
	}

	// Mappings need a recorded group and role, and one mapping each.
	if err := s.GrantGroupRole(t.Context(), By, "local", "nothere", "viewer"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GrantGroupRole to an unknown group = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.GrantGroupRole(t.Context(), By, "local", "netops", "nothere"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GrantGroupRole of an unknown role = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.GrantGroupRole(t.Context(), By, "local", "netops", "viewer"); err != nil {
		t.Fatalf("GrantGroupRole netops viewer: %v", err)
	}
	if err := s.GrantGroupRole(t.Context(), By, "local", "netops", "viewer"); err == nil || !strings.Contains(err.Error(), "already maps") {
		t.Errorf("GrantGroupRole twice = %v; want an error saying the mapping is recorded", err)
	}
	if err := s.GrantGroupRole(t.Context(), By, "local", "netops", "netrole"); err != nil {
		t.Fatal(err)
	}
	groups, err := s.ListGroups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantGroups := []store.Group{{Name: "netops", Source: "local", Roles: []string{"netrole", "viewer"}}}
	if diff := cmp.Diff(wantGroups, groups, cmpopts.IgnoreFields(store.Group{}, "CreatedAt"), equateEmpty); diff != "" {
		t.Errorf("ListGroups (-want +got):\n%s", diff)
	}

	// While a mapping names a role it can't be deleted, whatever the
	// mapping's group; deleting a group takes its mappings with it.
	if err := s.DeleteRole(t.Context(), By, "netrole"); !errors.Is(err, store.ErrRoleInUse) {
		t.Errorf("DeleteRole of a mapped role = %v; want an error wrapping ErrRoleInUse", err)
	}
	if err := s.RevokeGroupRole(t.Context(), By, "local", "netops", "approver", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RevokeGroupRole of an unmapped role = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.RevokeGroupRole(t.Context(), By, "local", "nothere", "viewer", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RevokeGroupRole of an unknown group = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.RevokeGroupRole(t.Context(), By, "local", "netops", "viewer", false); err != nil {
		t.Fatalf("RevokeGroupRole netops viewer: %v", err)
	}
	if err := s.DeleteGroup(t.Context(), By, "local", "netops", false); err != nil {
		t.Fatalf("DeleteGroup netops: %v", err)
	}
	if groups, err := s.ListGroups(t.Context()); err != nil || len(groups) != 0 {
		t.Errorf("ListGroups after deleting the group = %v, %v; want none", groups, err)
	}
	if err := s.DeleteGroup(t.Context(), By, "local", "netops", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteGroup again = %v; want an error wrapping ErrNotFound", err)
	}
	// The role is deletable once nothing names it.
	if err := s.DeleteRole(t.Context(), By, "netrole"); err != nil {
		t.Errorf("DeleteRole netrole after its mapping went = %v; want it deleted", err)
	}
	if err := s.DeleteRole(t.Context(), By, "viewer"); !errors.Is(err, store.ErrSystemRole) {
		t.Errorf("DeleteRole of a built-in = %v; want an error wrapping ErrSystemRole", err)
	}

	groupEvent := func(action audit.Action, details string) audit.Event {
		return audit.Event{
			By: By, Action: action, Result: audit.Succeeded,
			ObjectType: "group", Object: "netops", Details: json.RawMessage(details),
		}
	}
	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{
		audit.GroupAdded, audit.GroupRemoved, audit.GroupRoleGranted, audit.GroupRoleRevoked,
	}}).Events, from, time.Now(),
		groupEvent(audit.GroupAdded, `{"source":"local"}`),
		groupEvent(audit.GroupRoleGranted, `{"role":"viewer"}`),
		groupEvent(audit.GroupRoleGranted, `{"role":"netrole"}`),
		groupEvent(audit.GroupRoleRevoked, `{"role":"viewer"}`),
		groupEvent(audit.GroupRemoved, `{"roles":["netrole"]}`),
	)
}
