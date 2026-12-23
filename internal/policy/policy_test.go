package policy

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestBuiltinMatrix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		role Role
		want []Action
	}{
		{RoleViewer, []Action{ActionView}},
		{RoleOperator, []Action{ActionView, ActionImport, ActionEdit, ActionPlan, ActionApply}},
		{RoleApprover, []Action{ActionView, ActionApprove, ActionApply}},
		{RoleAdministrator, AllActions()},
	}
	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			t.Parallel()
			got := ActionsForRoles([]string{string(tt.role)})
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("ActionsForRoles(%q) (-want +got):\n%s", tt.role, diff)
			}
		})
	}
}

func TestActionsForRoles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		roles []string
		want  []Action
	}{
		{"nothing grants nothing", nil, nil},
		{"an unknown role grants nothing", []string{"wizard"}, nil},
		{"an empty name grants nothing", []string{""}, nil},
		{"a repeated role is not repeated", []string{"viewer", "viewer"}, []Action{ActionView}},
		{
			"grants union in matrix order",
			[]string{"approver", "operator"},
			[]Action{ActionView, ActionImport, ActionEdit, ActionPlan, ActionApprove, ActionApply},
		},
		{"an unknown role adds nothing to a real one", []string{"viewer", "wizard"}, []Action{ActionView}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := ActionsForRoles(tt.roles)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("ActionsForRoles(%v) (-want +got):\n%s", tt.roles, diff)
			}
		})
	}
}

func TestPolicyFromSets(t *testing.T) {
	t.Parallel()

	resolve := PolicyFromSets(map[string][]Action{
		"viewer":        {ActionView},
		"auditor":       {ActionView, ActionPlan},
		"deployer":      {ActionApply, ActionBranch},
		"nonsense-role": {},
	})

	tests := []struct {
		name  string
		roles []string
		want  []Action
	}{
		{"nothing grants nothing", nil, nil},
		{"an unknown role grants nothing", []string{"wizard"}, nil},
		{"a custom role grants its set", []string{"auditor"}, []Action{ActionView, ActionPlan}},
		{
			"sets union in matrix order without repeats",
			[]string{"deployer", "auditor", "viewer"},
			[]Action{ActionView, ActionPlan, ActionApply, ActionBranch},
		},
		{"a repeated role is not repeated", []string{"viewer", "viewer"}, []Action{ActionView}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := resolve(tt.roles)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("resolve(%v) (-want +got):\n%s", tt.roles, diff)
			}
		})
	}

	// An unknown action in a set is ignored on read, as the store
	// refuses one on write.
	messy := PolicyFromSets(map[string][]Action{"mixed": {ActionView, Action("delete")}})
	if diff := cmp.Diff([]Action{ActionView}, messy([]string{"mixed"})); diff != "" {
		t.Errorf("unknown action leaked: %s", diff)
	}

	// The built-in action sets resolve the same as the matrix.
	builtin := PolicyFromSets(BuiltinActionSets())
	for _, role := range BuiltinRoles() {
		if diff := cmp.Diff(ActionsForRoles([]string{string(role)}),
			builtin([]string{string(role)})); diff != "" {
			t.Errorf("BuiltinActionSets(%q) (-want +got):\n%s", role, diff)
		}
	}
}

func TestAllows(t *testing.T) {
	t.Parallel()

	viewer := ActionsForRoles([]string{string(RoleViewer)})
	if !Allows(viewer, ActionView) {
		t.Error("a viewer isn't allowed to view")
	}
	if Allows(viewer, ActionApply) {
		t.Error("a viewer is allowed to apply")
	}
	if Allows(nil, ActionView) {
		t.Error("no actions allow something")
	}
	if Allows(AllActions(), ActionAdmin) == false {
		t.Error("every actions doesn't allow admin")
	}
}

// TestEveryActionInSomeBuiltinRole keeps the matrix honest: an action
// no built-in role grants would be unreachable.
func TestEveryActionInSomeBuiltinRole(t *testing.T) {
	t.Parallel()

	for _, action := range AllActions() {
		granted := false
		for _, role := range BuiltinRoles() {
			if Allows(ActionsForRoles([]string{string(role)}), action) {
				granted = true
				break
			}
		}
		if !granted {
			t.Errorf("action %q is granted by no built-in role", action)
		}
	}
}

func TestValidNames(t *testing.T) {
	t.Parallel()

	for _, role := range append(BuiltinRoles(), "administrator", "viewer", "operator", "approver") {
		if !ValidRole(string(role)) {
			t.Errorf("ValidRole(%q) = false, want true", role)
		}
	}
	for _, name := range []string{"", "Administrator", "admin", "wizard", "VIEWER"} {
		if ValidRole(name) {
			t.Errorf("ValidRole(%q) = true, want false", name)
		}
	}
	for _, action := range AllActions() {
		if !ValidAction(action) {
			t.Errorf("ValidAction(%q) = false, want true", action)
		}
	}
	for _, action := range []Action{"", "View", "administer", "delete"} {
		if ValidAction(action) {
			t.Errorf("ValidAction(%q) = true, want false", action)
		}
	}
}
