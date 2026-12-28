package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
)

// Roles as named action subsets, their grants to users and groups, and
// local groups with their role mappings
// (docs/adr/0049-custom-roles-and-permissions.md). Each engine implements
// these methods in its roles.go, records every change's audit events in
// the same transaction as the change, and so answers alike.

// roleNamePattern is what a role or group name must match: the same shape
// as a username. The engines' roles and groups tables check the same, so
// that a row that got in some other way still satisfies it.
var roleNamePattern = usernamePattern

// ValidRoleName reports whether name is one a role or group may have.
// Names are lowercase, so commands normalize to lowercase and then check.
func ValidRoleName(name string) bool { return roleNamePattern.MatchString(name) }

// ErrInvalidRoleName says a role or group name isn't one TrueUp can
// record.
var ErrInvalidRoleName = errors.New("not a valid name: use 1 to 64 lowercase letters, digits, dots, underscores and hyphens, starting with a letter or digit")

// ErrInvalidAction says a role was given something that isn't one of
// TrueUp's actions (policy.AllActions).
var ErrInvalidAction = errors.New("not one of TrueUp's actions: " + actionList())

// ErrSystemRole says a command would update or delete a built-in role.
// They are seeded by the migration and immutable
// (docs/adr/0049-custom-roles-and-permissions.md).
var ErrSystemRole = errors.New("a built-in role can't be changed")

// ErrRoleInUse says a role is still granted to a user or mapped to a
// group, so deleting it would silently change someone's actions.
var ErrRoleInUse = errors.New("the role is still granted or mapped: revoke those first")

// MaxRoleDescription is how long a role's description may be, in
// characters; the engines' roles tables check the same.
const MaxRoleDescription = 500

func actionList() string {
	all := policy.AllActions()
	names := make([]string, 0, len(all))
	for _, a := range all {
		names = append(names, string(a))
	}
	return joinComma(names)
}

func joinComma(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += ", "
		}
		out += x
	}
	return out
}

// NormalizeActions checks action names and returns them as policy
// actions, sorted in the matrix's order and without repeats. An empty
// list is fine: a role can grant nothing.
func NormalizeActions(names []string) ([]policy.Action, error) {
	var out []policy.Action
	for _, name := range names {
		a := policy.Action(name)
		if !policy.ValidAction(a) {
			return nil, fmt.Errorf("%q: %w", name, ErrInvalidAction)
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b policy.Action) int {
		return slices.Index(policy.AllActions(), a) - slices.Index(policy.AllActions(), b)
	})
	return out, nil
}

// ActionNames returns actions as their matrix-order strings.
func ActionNames(actions []policy.Action) []string {
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		out = append(out, string(a))
	}
	return out
}

// EffectiveActions returns action names as the store reports them:
// sorted in the matrix's order and without repeats. A name that isn't
// one of TrueUp's actions is ignored, so a row made by an older or
// edited database can't grant anything unknown.
func EffectiveActions(names []string) []string {
	out := []string{}
	for _, a := range policy.AllActions() {
		if slices.Contains(names, string(a)) && !slices.Contains(out, string(a)) {
			out = append(out, string(a))
		}
	}
	return out
}

// Role is a named set of actions, built-in or custom.
type Role struct {
	Name        string
	Description string
	// IsSystem marks a seeded built-in: it can't be updated or deleted.
	IsSystem bool
	// Actions are the role's actions, sorted in the matrix's order.
	Actions []string
	// UserGrantCount and GroupGrantCount count the role grants and the
	// group-role mappings that name the role; a delete refuses while
	// either is more than zero.
	UserGrantCount  int
	GroupGrantCount int
	// CreatedAt and UpdatedAt are when the role was recorded and last
	// updated. The seeded built-ins carry the epoch.
	CreatedAt time.Time
	UpdatedAt time.Time
}

// RoleCreate is a custom role to record.
type RoleCreate struct {
	// Name must satisfy ValidRoleName and be no built-in's name.
	Name string
	// Description is what the role is for, up to 500 characters; "" is
	// fine.
	Description string
	// Actions are the action names the role grants, checked against
	// policy.AllActions.
	Actions []string
}

// Group is a group as a sign-in method knows it. Only local groups exist
// in step 31; steps 32 to 35 add their sources and the memberships, so a
// local group's mappings grant nothing yet.
type Group struct {
	Name   string
	Source string
	// Roles are the role names mapped to the group, sorted.
	Roles []string
	// CreatedAt is when the group was recorded.
	CreatedAt time.Time
}

// RoleCreatedEvent returns the audit event of recording a custom role.
func RoleCreatedEvent(by audit.By, name, description string, actions []string) (audit.Event, error) {
	details, err := roleDetails(description, actions)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.RoleCreated, err)
	}
	return audit.Event{
		By: by, Action: audit.RoleCreated, Result: audit.Succeeded,
		ObjectType: "role", Object: name, Details: details,
	}, nil
}

// RoleUpdatedEvent returns the audit event of updating a custom role.
func RoleUpdatedEvent(by audit.By, name, description string, actions []string) (audit.Event, error) {
	details, err := roleDetails(description, actions)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.RoleUpdated, err)
	}
	return audit.Event{
		By: by, Action: audit.RoleUpdated, Result: audit.Succeeded,
		ObjectType: "role", Object: name, Details: details,
	}, nil
}

// RoleDeletedEvent returns the audit event of deleting a custom role.
func RoleDeletedEvent(by audit.By, name string, actions []string) (audit.Event, error) {
	details, err := json.Marshal(struct {
		Actions []string `json:"actions"`
	}{Actions: orEmpty(actions)})
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.RoleDeleted, err)
	}
	return audit.Event{
		By: by, Action: audit.RoleDeleted, Result: audit.Succeeded,
		ObjectType: "role", Object: name, Details: details,
	}, nil
}

func roleDetails(description string, actions []string) (json.RawMessage, error) {
	return json.Marshal(struct {
		Description string   `json:"description"`
		Actions     []string `json:"actions"`
	}{Description: description, Actions: orEmpty(actions)})
}

func orEmpty(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

// RoleRevokedEvent returns the audit event of taking a role from a user.
// RoleGrantedEvent is what CreatedEvents already makes for a grant made
// with a new account.
func RoleRevokedEvent(by audit.By, username, role string) (audit.Event, error) {
	details, err := grantDetails(role)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.RoleRevoked, err)
	}
	return audit.Event{
		By: by, Action: audit.RoleRevoked, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: details,
	}, nil
}

// RoleGrantedEvent returns the audit event of granting a role to a user.
func RoleGrantedEvent(by audit.By, username, role string) (audit.Event, error) {
	details, err := grantDetails(role)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.RoleGranted, err)
	}
	return audit.Event{
		By: by, Action: audit.RoleGranted, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: details,
	}, nil
}

func grantDetails(role string) (json.RawMessage, error) {
	return json.Marshal(struct {
		Role string `json:"role"`
	}{Role: role})
}

// GroupAddedEvent returns the audit event of recording a group, with the
// source that created it: "local" or "oidc".
func GroupAddedEvent(by audit.By, name, source string) (audit.Event, error) {
	details, err := json.Marshal(struct {
		Source string `json:"source"`
	}{Source: source})
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.GroupAdded, err)
	}
	return audit.Event{
		By: by, Action: audit.GroupAdded, Result: audit.Succeeded,
		ObjectType: "group", Object: name, Details: details,
	}, nil
}

// GroupRemovedEvent returns the audit event of deleting a group and its
// mappings.
func GroupRemovedEvent(by audit.By, name string, roles []string) (audit.Event, error) {
	details, err := json.Marshal(struct {
		Roles []string `json:"roles"`
	}{Roles: orEmpty(roles)})
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.GroupRemoved, err)
	}
	return audit.Event{
		By: by, Action: audit.GroupRemoved, Result: audit.Succeeded,
		ObjectType: "group", Object: name, Details: details,
	}, nil
}

// GroupRoleGrantedEvent returns the audit event of mapping a role to a
// group.
func GroupRoleGrantedEvent(by audit.By, group, role string) (audit.Event, error) {
	details, err := grantDetails(role)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.GroupRoleGranted, err)
	}
	return audit.Event{
		By: by, Action: audit.GroupRoleGranted, Result: audit.Succeeded,
		ObjectType: "group", Object: group, Details: details,
	}, nil
}

// GroupRoleRevokedEvent returns the audit event of unmapping a role from
// a group.
func GroupRoleRevokedEvent(by audit.By, group, role string) (audit.Event, error) {
	details, err := grantDetails(role)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.GroupRoleRevoked, err)
	}
	return audit.Event{
		By: by, Action: audit.GroupRoleRevoked, Result: audit.Succeeded,
		ObjectType: "group", Object: group, Details: details,
	}, nil
}
