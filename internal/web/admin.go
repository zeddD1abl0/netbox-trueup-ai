package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// The admin pages: users, roles and groups
// (docs/adr/0049-custom-roles-and-permissions.md). Every route they
// register requires the admin action, which the store resolves from the
// user's effective actions, so a custom role that grants admin reaches
// these pages exactly as the built-in one does. A POST that the store
// refuses — a last administrator, a built-in role, a name in use — is shown
// again on the page as a message; the page is never left with a change
// half-made, because each store call is one transaction.

// sessionActions returns the identity's actions as policy actions, as the
// store resolved them with the session
// (docs/adr/0049-custom-roles-and-permissions.md). A name that isn't one of
// TrueUp's actions is ignored, so a row this server doesn't know can't
// grant anything unknown.
func sessionActions(names []string) []policy.Action {
	var out []policy.Action
	for _, name := range names {
		a := policy.Action(name)
		if policy.ValidAction(a) {
			out = append(out, a)
		}
	}
	return out
}

// adminBy returns the audit actor of a signed-in admin's request.
func adminBy(r *http.Request, id identity) audit.By {
	return audit.By{
		Actor:         audit.Actor{Kind: audit.WebUser, Name: id.session.Username, ID: strconv.FormatInt(id.session.UserID, 10)},
		Through:       audit.Web,
		AuthMethod:    id.session.AuthMethod,
		ClientAddress: clientIP(r),
	}
}

// adminSentinels are the store errors an admin page can show as its own
// message; any other error is internal and gets a plain 500.
var adminSentinels = []error{
	store.ErrNotFound,
	store.ErrLastAdmin,
	store.ErrInvalidUsername,
	store.ErrInvalidRoleName,
	store.ErrInvalidAction,
	store.ErrSystemRole,
	store.ErrRoleInUse,
}

// adminMessage returns the message an admin page can show for err, and
// whether err is one of the store's refusals rather than an internal
// failure.
func adminMessage(err error) (string, bool) {
	for _, sentinel := range adminSentinels {
		if errors.Is(err, sentinel) {
			return err.Error(), true
		}
	}
	return "", false
}

// adminIdentity answers the way every admin handler starts: a guard-approved
// request always carries an identity, and one that doesn't goes back to the
// sign-in page as if its session had just ended.
func (s *Server) adminIdentity(w http.ResponseWriter, r *http.Request) (identity, bool) {
	id, ok := identityFrom(r.Context())
	if !ok {
		s.redirectToSignin(w, r)
		return identity{}, false
	}
	return id, true
}

// adminFormOK parses a posted form, answering for a body too large or a
// form that can't be read. It reports whether the handler may go on.
func (s *Server) adminFormOK(w http.ResponseWriter, r *http.Request) bool {
	err := r.ParseForm()
	if err == nil {
		return true
	}
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		s.renderError(w, r, http.StatusRequestEntityTooLarge, "Request too large")
		return false
	}
	s.renderError(w, r, http.StatusBadRequest, "Bad request")
	return false
}

// adminTail returns the path under an admin prefix as its parts, so that
// /admin/users/alice/roles/grant under /admin/users/ is ["alice","roles","grant"].
func adminTail(r *http.Request, prefix string) []string {
	rest := strings.Trim(r.URL.Path[len(prefix):], "/")
	if rest == "" {
		return nil
	}
	return strings.Split(rest, "/")
}

// allowLastAdmin says whether the web may take the last administrator
// away, mirroring the CLI: with local sign-in on, it may not, because that
// is how anyone gets back in; with it off, the accounts are managed
// elsewhere and a person doing that means it.
func (s *Server) allowLastAdmin() bool { return !s.cfg.LocalEnabled }

// adminRedirect sends the browser back to an admin page after a POST did
// its one change: the Post/Redirect/Get pattern, so a reload doesn't repeat it.
func (s *Server) adminRedirect(w http.ResponseWriter, r *http.Request, page string) {
	http.Redirect(w, r, s.basePath+page, http.StatusSeeOther)
}

// adminFailed answers a POST the store refused: rerender shows the page
// again with the refusal's message, for a refusal the person can act on;
// anything else is internal and gets a plain 500.
func (s *Server) adminFailed(w http.ResponseWriter, r *http.Request, err error, rerender func(string)) {
	if msg, known := adminMessage(err); known {
		rerender(msg)
		return
	}
	s.renderInternal(w, r, err)
}

// renderInternal logs an internal failure and answers 500.
func (s *Server) renderInternal(w http.ResponseWriter, r *http.Request, err error) {
	s.logger.Error("admin page", "error", err, "request_id", requestIDFrom(r.Context()))
	s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
}

// --- Users ---

// adminUsersView is the users page as built for rendering.
type adminUsersView struct {
	Error      string
	CreateURL  string
	ShowCreate bool
	// PasswordHint tells the shortest password a new account may have.
	PasswordHint string
	// Roles lists every role's name for the initial-role checkboxes.
	Roles []string
	Rows  []adminUserRow
}

type adminUserRow struct {
	Username   string
	Email      string
	Kind       string
	Status     string
	Roles      []string
	Groups     []string
	Available  []string
	LastSignIn string
	GrantURL   string
	RevokeURL  string
	DisableURL string
	DeleteURL  string
}

// handleAdminUsers lists the users and takes in a new account.
func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.renderAdminUsers(w, r, http.StatusOK, "")
	case http.MethodPost:
		s.adminUserCreate(w, r)
	default:
		s.allowMethods(w, r, http.MethodGet, http.MethodHead, http.MethodPost)
	}
}

func (s *Server) renderAdminUsers(w http.ResponseWriter, r *http.Request, status int, message string) {
	users, err := s.cfg.Auth.Users(r.Context())
	if err != nil {
		s.renderInternal(w, r, err)
		return
	}
	roles, err := s.cfg.Auth.ListRoles(r.Context())
	if err != nil {
		s.renderInternal(w, r, err)
		return
	}
	names := make([]string, 0, len(roles))
	for _, role := range roles {
		names = append(names, role.Name)
	}
	view := adminUsersView{
		Error:      message,
		CreateURL:  s.basePath + "/admin/users",
		ShowCreate: s.cfg.LocalEnabled,
		Roles:      names,
	}
	if s.cfg.PasswordMinLength > 1 {
		view.PasswordHint = fmt.Sprintf("%d characters at least.", s.cfg.PasswordMinLength)
	}
	for _, u := range users {
		status := "Enabled"
		if u.Disabled {
			status = "Disabled"
		}
		email := u.Email
		if email == "" {
			email = u.DisplayName
		}
		row := adminUserRow{
			Username:   u.Username,
			Email:      email,
			Kind:       u.Kind,
			Status:     status,
			Roles:      u.Roles,
			Groups:     u.Groups,
			LastSignIn: formatWhen(u.LastSignInAt),
		}
		for _, name := range names {
			if !slices.Contains(u.Roles, name) {
				row.Available = append(row.Available, name)
			}
		}
		escaped := url.PathEscape(u.Username)
		row.GrantURL = s.basePath + "/admin/users/" + escaped + "/roles/grant"
		row.RevokeURL = s.basePath + "/admin/users/" + escaped + "/roles/revoke"
		row.DisableURL = s.basePath + "/admin/users/" + escaped + "/disable"
		row.DeleteURL = s.basePath + "/admin/users/" + escaped + "/delete"
		view.Rows = append(view.Rows, row)
	}
	data := s.layoutData(r, "Users")
	data.Breadcrumbs = []crumb{{Label: "Home", Href: data.HomeURL()}, {Label: "Users"}}
	//nolint:contextcheck // templ components take their context when rendered
	data.Content = usersPage(view)
	//nolint:contextcheck // templ components take their context when rendered
	s.render(w, r, status, layout(data))
}

// adminUserCreate records a local account with its password and initial
// roles. The password is checked and hashed here and never echoed back;
// roles other than administrator are granted after the account exists,
// and a refusal of one is shown with the account already recorded.
func (s *Server) adminUserCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := s.adminIdentity(w, r)
	if !ok {
		return
	}
	if !s.cfg.LocalEnabled {
		s.renderAdminUsers(w, r, http.StatusBadRequest, "Local accounts are disabled.")
		return
	}
	if !s.adminFormOK(w, r) {
		return
	}
	fail := func(message string) { s.renderAdminUsers(w, r, http.StatusBadRequest, message) }

	username := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	if !store.ValidUsername(username) {
		fail(store.ErrInvalidUsername.Error())
		return
	}
	password := r.FormValue("password")
	if password != r.FormValue("password_repeat") {
		fail("The passwords don't match.")
		return
	}
	if password == "" {
		fail("A password is required.")
		return
	}
	if err := auth.CheckPasswordPolicy(password, s.cfg.PasswordMinLength); err != nil {
		fail(err.Error())
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.renderInternal(w, r, err)
		return
	}
	if _, err := s.cfg.Auth.UserByName(r.Context(), username); err == nil {
		fail(fmt.Sprintf("user %q: already recorded", username))
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		s.renderInternal(w, r, err)
		return
	}

	admin := r.FormValue("administrator") == "true"
	var extra []string
	for _, name := range r.Form["role"] {
		if name != store.RoleAdministrator {
			extra = append(extra, name)
		}
	}
	by := adminBy(r, id)
	if _, err := s.cfg.Auth.CreateUser(r.Context(), by, store.UserCreate{
		Username: username, PasswordHash: hash, Admin: admin,
	}); err != nil {
		s.adminFailed(w, r, err, fail)
		return
	}
	for _, name := range extra {
		if err := s.cfg.Auth.GrantUserRole(r.Context(), by, username, name); err != nil {
			s.adminFailed(w, r, err, func(string) {
				fail(fmt.Sprintf("The account was created, but granting role %q failed: %v", name, err))
			})
			return
		}
	}
	s.adminRedirect(w, r, "/admin/users")
}

// handleAdminUserAction dispatches the per-user POSTs: disable, delete,
// and the role grant and revoke.
func (s *Server) handleAdminUserAction(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodPost) {
		return
	}
	id, ok := s.adminIdentity(w, r)
	if !ok {
		return
	}
	if !s.adminFormOK(w, r) {
		return
	}
	parts := adminTail(r, s.basePath+"/admin/users/")
	if len(parts) != 2 && len(parts) != 3 {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	username := parts[0]
	if !store.ValidUsername(username) {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	by := adminBy(r, id)
	action := strings.Join(parts[1:], "/")
	var err error
	switch action {
	case "disable":
		_, err = s.cfg.Auth.DisableUser(r.Context(), by, username, s.allowLastAdmin())
	case "delete":
		err = s.cfg.Auth.DeleteUser(r.Context(), by, username, s.allowLastAdmin())
	case "roles/grant":
		err = s.cfg.Auth.GrantUserRole(r.Context(), by, username, r.FormValue("role"))
	case "roles/revoke":
		err = s.cfg.Auth.RevokeUserRole(r.Context(), by, username, r.FormValue("role"), s.allowLastAdmin())
	default:
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	if err != nil {
		s.adminFailed(w, r, err, func(msg string) { s.renderAdminUsers(w, r, http.StatusBadRequest, msg) })
		return
	}
	s.adminRedirect(w, r, "/admin/users")
}

// --- Roles ---

// adminRolesView is the roles page as built for rendering.
type adminRolesView struct {
	Error      string
	CreateURL  string
	AllActions []string
	Rows       []adminRoleRow
}

type adminRoleRow struct {
	Name        string
	Description string
	IsSystem    bool
	ActionSet   map[string]bool
	Actions     []string
	UserGrants  string
	GroupGrants string
	UpdateURL   string
	DeleteURL   string
}

// handleAdminRoles lists the roles and takes in a new custom role.
func (s *Server) handleAdminRoles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.renderAdminRoles(w, r, http.StatusOK, "")
	case http.MethodPost:
		s.adminRoleCreate(w, r)
	default:
		s.allowMethods(w, r, http.MethodGet, http.MethodHead, http.MethodPost)
	}
}

func (s *Server) renderAdminRoles(w http.ResponseWriter, r *http.Request, status int, message string) {
	roles, err := s.cfg.Auth.ListRoles(r.Context())
	if err != nil {
		s.renderInternal(w, r, err)
		return
	}
	view := adminRolesView{
		Error:      message,
		CreateURL:  s.basePath + "/admin/roles",
		AllActions: store.ActionNames(policy.AllActions()),
	}
	for _, role := range roles {
		set := make(map[string]bool, len(role.Actions))
		for _, a := range role.Actions {
			set[a] = true
		}
		escaped := url.PathEscape(role.Name)
		view.Rows = append(view.Rows, adminRoleRow{
			Name:        role.Name,
			Description: role.Description,
			IsSystem:    role.IsSystem,
			ActionSet:   set,
			Actions:     role.Actions,
			UserGrants:  strconv.Itoa(role.UserGrantCount),
			GroupGrants: strconv.Itoa(role.GroupGrantCount),
			UpdateURL:   s.basePath + "/admin/roles/" + escaped,
			DeleteURL:   s.basePath + "/admin/roles/" + escaped + "/delete",
		})
	}
	data := s.layoutData(r, "Roles")
	data.Breadcrumbs = []crumb{{Label: "Home", Href: data.HomeURL()}, {Label: "Roles"}}
	//nolint:contextcheck // templ components take their context when rendered
	data.Content = rolesPage(view)
	//nolint:contextcheck // templ components take their context when rendered
	s.render(w, r, status, layout(data))
}

// adminRoleTaken reports whether a role of that name is already recorded,
// so the create form can say so instead of the store's plain error.
func (s *Server) adminRoleTaken(r *http.Request, name string) (bool, error) {
	roles, err := s.cfg.Auth.ListRoles(r.Context())
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(roles, func(role store.Role) bool {
		return role.Name == name
	}), nil
}

// adminRoleCreate records a custom role.
func (s *Server) adminRoleCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := s.adminIdentity(w, r)
	if !ok {
		return
	}
	if !s.adminFormOK(w, r) {
		return
	}
	fail := func(message string) { s.renderAdminRoles(w, r, http.StatusBadRequest, message) }

	name := strings.ToLower(strings.TrimSpace(r.FormValue("name")))
	if !store.ValidRoleName(name) {
		fail(store.ErrInvalidRoleName.Error())
		return
	}
	taken, err := s.adminRoleTaken(r, name)
	if err != nil {
		s.adminFailed(w, r, err, fail)
		return
	}
	if taken {
		fail(fmt.Sprintf("role %q: already recorded", name))
		return
	}
	role, ok := s.adminRoleForm(r, fail)
	if !ok {
		return
	}
	if _, err := s.cfg.Auth.CreateRole(r.Context(), adminBy(r, id), store.RoleCreate{
		Name: name, Description: role.description, Actions: role.actions,
	}); err != nil {
		s.adminFailed(w, r, err, fail)
		return
	}
	s.adminRedirect(w, r, "/admin/roles")
}

// handleAdminRoleAction dispatches the per-role POSTs: update and delete.
func (s *Server) handleAdminRoleAction(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodPost) {
		return
	}
	id, ok := s.adminIdentity(w, r)
	if !ok {
		return
	}
	parts := adminTail(r, s.basePath+"/admin/roles/")
	if len(parts) != 1 && len(parts) != 2 {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	name := parts[0]
	if !store.ValidRoleName(name) {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	by := adminBy(r, id)
	var err error
	switch {
	case len(parts) == 1:
		if !s.adminFormOK(w, r) {
			return
		}
		role, ok := s.adminRoleForm(r, func(message string) {
			s.renderAdminRoles(w, r, http.StatusBadRequest, message)
		})
		if !ok {
			return
		}
		_, err = s.cfg.Auth.UpdateRole(r.Context(), by, name, role.description, role.actions, s.allowLastAdmin())
	case parts[1] == "delete":
		err = s.cfg.Auth.DeleteRole(r.Context(), by, name)
	default:
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	if err != nil {
		s.adminFailed(w, r, err, func(msg string) { s.renderAdminRoles(w, r, http.StatusBadRequest, msg) })
		return
	}
	s.adminRedirect(w, r, "/admin/roles")
}

// adminRoleFields is a role form's description and action names, once read.
type adminRoleFields struct {
	description string
	actions     []string
}

// adminRoleForm reads a role form's description and action checkboxes,
// answering through fail when the store would refuse them.
func (s *Server) adminRoleForm(r *http.Request, fail func(string)) (adminRoleFields, bool) {
	description := strings.TrimSpace(r.FormValue("description"))
	if utf8.RuneCountInString(description) > store.MaxRoleDescription {
		fail(fmt.Sprintf("the description is longer than %d characters", store.MaxRoleDescription))
		return adminRoleFields{}, false
	}
	actions, err := store.NormalizeActions(r.Form["action"])
	if err != nil {
		fail(err.Error())
		return adminRoleFields{}, false
	}
	return adminRoleFields{description: description, actions: store.ActionNames(actions)}, true
}

// --- Groups ---

// adminGroupsView is the groups page as built for rendering.
type adminGroupsView struct {
	Error     string
	CreateURL string
	AllRoles  []string
	Rows      []adminGroupRow
}

type adminGroupRow struct {
	Name      string
	Source    string
	Roles     []string
	Available []string
	GrantURL  string
	RevokeURL string
	DeleteURL string
}

// handleAdminGroups lists the groups and takes in a new local group.
func (s *Server) handleAdminGroups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.renderAdminGroups(w, r, http.StatusOK, "")
	case http.MethodPost:
		s.adminGroupCreate(w, r)
	default:
		s.allowMethods(w, r, http.MethodGet, http.MethodHead, http.MethodPost)
	}
}

func (s *Server) renderAdminGroups(w http.ResponseWriter, r *http.Request, status int, message string) {
	groups, err := s.cfg.Auth.ListGroups(r.Context())
	if err != nil {
		s.renderInternal(w, r, err)
		return
	}
	roles, err := s.cfg.Auth.ListRoles(r.Context())
	if err != nil {
		s.renderInternal(w, r, err)
		return
	}
	names := make([]string, 0, len(roles))
	for _, role := range roles {
		names = append(names, role.Name)
	}
	view := adminGroupsView{
		Error:     message,
		CreateURL: s.basePath + "/admin/groups",
		AllRoles:  names,
	}
	for _, group := range groups {
		var available []string
		for _, name := range names {
			if !slices.Contains(group.Roles, name) {
				available = append(available, name)
			}
		}
		prefix := s.basePath + "/admin/groups/" + url.PathEscape(group.Source) + "/" + url.PathEscape(group.Name)
		view.Rows = append(view.Rows, adminGroupRow{
			Name:      group.Name,
			Source:    group.Source,
			Roles:     group.Roles,
			Available: available,
			GrantURL:  prefix + "/roles/grant",
			RevokeURL: prefix + "/roles/revoke",
			DeleteURL: prefix + "/delete",
		})
	}
	data := s.layoutData(r, "Groups")
	data.Breadcrumbs = []crumb{{Label: "Home", Href: data.HomeURL()}, {Label: "Groups"}}
	//nolint:contextcheck // templ components take their context when rendered
	data.Content = groupsPage(view)
	//nolint:contextcheck // templ components take their context when rendered
	s.render(w, r, status, layout(data))
}

// adminGroupCreate records a local group.
func (s *Server) adminGroupCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := s.adminIdentity(w, r)
	if !ok {
		return
	}
	if !s.adminFormOK(w, r) {
		return
	}
	fail := func(message string) { s.renderAdminGroups(w, r, http.StatusBadRequest, message) }

	name := strings.ToLower(strings.TrimSpace(r.FormValue("name")))
	if !store.ValidRoleName(name) {
		fail(store.ErrInvalidRoleName.Error())
		return
	}
	groups, err := s.cfg.Auth.ListGroups(r.Context())
	if err != nil {
		s.renderInternal(w, r, err)
		return
	}
	for _, group := range groups {
		if group.Name == name && group.Source == "local" {
			fail(fmt.Sprintf("group %q: already recorded", name))
			return
		}
	}
	if _, err := s.cfg.Auth.CreateGroup(r.Context(), adminBy(r, id), name); err != nil {
		s.adminFailed(w, r, err, fail)
		return
	}
	s.adminRedirect(w, r, "/admin/groups")
}

// handleAdminGroupAction dispatches the per-group POSTs: delete, and the
// role grant and revoke.
func (s *Server) handleAdminGroupAction(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodPost) {
		return
	}
	id, ok := s.adminIdentity(w, r)
	if !ok {
		return
	}
	if !s.adminFormOK(w, r) {
		return
	}
	parts := adminTail(r, s.basePath+"/admin/groups/")
	if len(parts) != 3 && len(parts) != 4 {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	source, name := parts[0], parts[1]
	if (source != "local" && source != "oidc") || !store.ValidRoleName(name) {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	by := adminBy(r, id)
	action := strings.Join(parts[2:], "/")
	var err error
	switch action {
	case "delete":
		err = s.cfg.Auth.DeleteGroup(r.Context(), by, source, name, s.allowLastAdmin())
	case "roles/grant":
		err = s.cfg.Auth.GrantGroupRole(r.Context(), by, source, name, r.FormValue("role"))
	case "roles/revoke":
		err = s.cfg.Auth.RevokeGroupRole(r.Context(), by, source, name, r.FormValue("role"), s.allowLastAdmin())
	default:
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	if err != nil {
		s.adminFailed(w, r, err, func(msg string) { s.renderAdminGroups(w, r, http.StatusBadRequest, msg) })
		return
	}
	s.adminRedirect(w, r, "/admin/groups")
}

// formatWhen shows a time for a table, and "never" for a zero one.
func formatWhen(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.UTC().Format("2006-01-02 15:04")
}
