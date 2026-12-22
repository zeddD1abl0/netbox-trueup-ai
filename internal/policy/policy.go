// Package policy says what a signed-in user may do: the actions TrueUp
// guards, the built-in roles that grant them, and how a user's role
// grants add up (docs/adr/0016-permissions-and-approval-policies.md,
// docs/adr/0047-sessions-and-openid-connect-library.md). It has no I/O:
// the caller reads the grants from the store and passes their names.
package policy

// Action is one thing TrueUp guards, named as the web route table and
// the role matrix spell it.
type Action string

// The actions. approve is unused by handlers in milestone 3, where
// applying a plan is approving it, but the matrix carries it for
// milestone 4's approval policies.
const (
	ActionView    Action = "view"
	ActionImport  Action = "import"
	ActionEdit    Action = "edit"
	ActionPlan    Action = "plan"
	ActionApprove Action = "approve"
	ActionApply   Action = "apply"
	ActionBranch  Action = "branch"
	ActionAdmin   Action = "admin"
)

// AllActions lists every action, in the matrix's order.
func AllActions() []Action {
	return []Action{
		ActionView, ActionImport, ActionEdit, ActionPlan,
		ActionApprove, ActionApply, ActionBranch, ActionAdmin,
	}
}

// Role is the name of a role, built-in in milestone 3 and custom from
// milestone 4. Role grants store the name, so one type serves both.
type Role string

// The built-in roles.
const (
	RoleViewer        Role = "viewer"
	RoleOperator      Role = "operator"
	RoleApprover      Role = "approver"
	RoleAdministrator Role = "administrator"
)

// builtin maps each built-in role to the actions it grants. Step 31
// adds custom roles, looked up from the store instead of this map,
// behind the same ActionsForRoles.
var builtin = map[Role][]Action{
	RoleViewer:        {ActionView},
	RoleOperator:      {ActionView, ActionImport, ActionEdit, ActionPlan, ActionApply},
	RoleApprover:      {ActionView, ActionApprove, ActionApply},
	RoleAdministrator: AllActions(),
}

// BuiltinRoles lists the built-in roles, in ascending power.
func BuiltinRoles() []Role {
	return []Role{RoleViewer, RoleOperator, RoleApprover, RoleAdministrator}
}

// ValidRole reports whether name is a built-in role. Step 31 asks the
// store about custom roles too.
func ValidRole(name string) bool {
	_, ok := builtin[Role(name)]
	return ok
}

// ValidAction reports whether action is one of TrueUp's actions.
func ValidAction(action Action) bool {
	for _, a := range AllActions() {
		if a == action {
			return true
		}
	}
	return false
}

// ActionsForRoles returns the union of the actions of the named roles,
// sorted in the matrix's order and without repeats. An unknown or empty
// role name grants nothing; a user with no grants has no actions.
func ActionsForRoles(roles []string) []Action {
	granted := map[Action]bool{}
	for _, name := range roles {
		for _, a := range builtin[Role(name)] {
			granted[a] = true
		}
	}
	var actions []Action
	for _, a := range AllActions() {
		if granted[a] {
			actions = append(actions, a)
		}
	}
	return actions
}

// Allows reports whether the actions a user holds include the one a
// route asks for.
func Allows(actions []Action, action Action) bool {
	for _, a := range actions {
		if a == action {
			return true
		}
	}
	return false
}
