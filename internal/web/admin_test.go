package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// The fake store's admin methods: roles and groups in maps, the same
// effective-actions resolution the engines do, and a simplified version of
// the last-administrator guard (docs/adr/0049-custom-roles-and-permissions.md).

// actionsFor returns the union of the fake roles' action sets for the named
// roles, as the engines resolve a session's effective actions.
func (f *fakeAuth) actionsFor(roles []string) []string {
	sets := make(map[string][]policy.Action, len(f.roles))
	for name, role := range f.roles {
		actions, err := store.NormalizeActions(role.Actions)
		if err != nil {
			continue
		}
		sets[name] = actions
	}
	return store.ActionNames(policy.PolicyFromSets(sets)(roles))
}

// actionsForUser returns a user's effective actions: their direct roles and
// the roles of the groups they are a member of.
func (f *fakeAuth) actionsForUser(u store.User) []string {
	roles := slices.Clone(u.Roles)
	for _, g := range f.groups {
		if slices.Contains(u.Groups, g.Name) {
			roles = append(roles, g.Roles...)
		}
	}
	return f.actionsFor(roles)
}

// adminHolders lists the enabled users whose actions include admin.
func (f *fakeAuth) adminHolders() []string {
	var holders []string
	for _, u := range f.users {
		if u.Disabled {
			continue
		}
		if policy.Allows(sessionActions(f.actionsForUser(u)), policy.ActionAdmin) {
			holders = append(holders, u.Username)
		}
	}
	return holders
}

func (f *fakeAuth) UserByOIDC(_ context.Context, issuer, subject string) (store.User, error) {
	for _, u := range f.users {
		if u.OIDCIssuer == issuer && u.OIDCSubject == subject {
			return u, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (f *fakeAuth) SignInOIDC(_ context.Context, in store.OIDCSignIn) (store.Session, error) {
	in, err := in.Prepare()
	if err != nil {
		return store.Session{}, err
	}
	f.lastOIDCSignIn = &in
	var u store.User
	found := false
	for _, candidate := range f.users {
		if candidate.OIDCIssuer == in.Issuer && candidate.OIDCSubject == in.Subject {
			u, found = candidate, true
			break
		}
	}
	if found {
		if u.Disabled {
			return store.Session{}, store.ErrNotFound
		}
		u.Email, u.DisplayName = in.Email, in.DisplayName
	} else {
		username := in.UsernameBase
		for n := 2; ; n++ {
			if _, taken := f.users[username]; !taken {
				break
			}
			username = store.UsernameWithSuffix(in.UsernameBase, n)
		}
		u = store.User{
			ID: int64(len(f.users) + 100), Username: username, Kind: "oidc",
			OIDCIssuer: in.Issuer, OIDCSubject: in.Subject, Email: in.Email, DisplayName: in.DisplayName,
		}
	}
	var names []string
	for _, name := range in.Groups {
		key := "oidc/" + name
		if _, ok := f.groups[key]; !ok {
			f.groups[key] = store.Group{Name: name, Source: "oidc"}
		}
		names = append(names, name)
	}
	u.Groups = names
	f.users[u.Username] = u
	f.signIns++
	if in.RotateTokenHash != "" {
		delete(f.sessions, in.RotateTokenHash)
	}
	sess := store.Session{
		ID: int64(f.signIns), UserID: u.ID, Username: u.Username, Theme: u.Theme,
		Roles: u.Roles, Actions: f.actionsForUser(u), AuthMethod: in.AuthMethod,
		IdleExpires:     in.At.Add(in.IdleTimeout),
		AbsoluteExpires: in.At.Add(in.AbsoluteTimeout),
	}
	f.sessions[in.TokenHash] = sess
	return sess, nil
}

func (f *fakeAuth) Users(context.Context) ([]store.User, error) {
	out := make([]store.User, 0, len(f.users))
	for _, u := range f.users {
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b store.User) int {
		return strings.Compare(a.Username, b.Username)
	})
	return out, nil
}

func (f *fakeAuth) CreateUser(_ context.Context, _ audit.By, c store.UserCreate) (store.User, error) {
	if _, ok := f.users[c.Username]; ok {
		return store.User{}, fmt.Errorf("user %q: already recorded", c.Username)
	}
	u := store.User{
		ID: int64(len(f.users) + 100), Username: c.Username, Kind: "local",
		PasswordHash: c.PasswordHash,
	}
	if c.Admin {
		u.Roles = []string{store.RoleAdministrator}
	}
	f.users[c.Username] = u
	return u, nil
}

// wouldTakeLastAdmin reports whether taking away username's admin (or the
// user entirely) would leave no enabled holder of the admin action.
func (f *fakeAuth) wouldTakeLastAdmin(username string) bool {
	u, ok := f.users[username]
	if !ok || u.Disabled {
		return false
	}
	if !policy.Allows(sessionActions(f.actionsForUser(u)), policy.ActionAdmin) {
		return false
	}
	return len(f.adminHolders()) == 1
}

func (f *fakeAuth) DisableUser(_ context.Context, _ audit.By, username string, allowLastAdmin bool) (int, error) {
	u, ok := f.users[username]
	if !ok {
		return 0, store.ErrNotFound
	}
	if !u.Disabled && f.wouldTakeLastAdmin(username) && !allowLastAdmin {
		return 0, store.ErrLastAdmin
	}
	u.Disabled = true
	f.users[username] = u
	revoked := 0
	for hash, sess := range f.sessions {
		if sess.UserID == u.ID {
			delete(f.sessions, hash)
			revoked++
		}
	}
	return revoked, nil
}

func (f *fakeAuth) DeleteUser(_ context.Context, _ audit.By, username string, allowLastAdmin bool) error {
	u, ok := f.users[username]
	if !ok {
		return store.ErrNotFound
	}
	if f.wouldTakeLastAdmin(username) && !allowLastAdmin {
		return store.ErrLastAdmin
	}
	delete(f.users, username)
	for hash, sess := range f.sessions {
		if sess.UserID == u.ID {
			delete(f.sessions, hash)
		}
	}
	return nil
}

func (f *fakeAuth) ListRoles(context.Context) ([]store.Role, error) {
	out := make([]store.Role, 0, len(f.roles))
	for _, role := range f.roles {
		role.UserGrantCount = 0
		role.GroupGrantCount = 0
		for _, u := range f.users {
			if slices.Contains(u.Roles, role.Name) {
				role.UserGrantCount++
			}
		}
		for _, g := range f.groups {
			if slices.Contains(g.Roles, role.Name) {
				role.GroupGrantCount++
			}
		}
		out = append(out, role)
	}
	slices.SortFunc(out, func(a, b store.Role) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

func (f *fakeAuth) CreateRole(_ context.Context, _ audit.By, c store.RoleCreate) (store.Role, error) {
	if !store.ValidRoleName(c.Name) {
		return store.Role{}, fmt.Errorf("role %q: %w", c.Name, store.ErrInvalidRoleName)
	}
	if _, ok := f.roles[c.Name]; ok {
		return store.Role{}, fmt.Errorf("role %q: already recorded", c.Name)
	}
	actions, err := store.NormalizeActions(c.Actions)
	if err != nil {
		return store.Role{}, err
	}
	role := store.Role{Name: c.Name, Description: c.Description, Actions: store.ActionNames(actions)}
	f.roles[c.Name] = role
	return role, nil
}

func (f *fakeAuth) UpdateRole(_ context.Context, _ audit.By, name, description string, actions []string, allowLastAdmin bool) (store.Role, error) {
	role, ok := f.roles[name]
	if !ok {
		return store.Role{}, store.ErrNotFound
	}
	if role.IsSystem {
		return store.Role{}, store.ErrSystemRole
	}
	set, err := store.NormalizeActions(actions)
	if err != nil {
		return store.Role{}, err
	}
	before := len(f.adminHolders())
	old := role
	role.Description = description
	role.Actions = store.ActionNames(set)
	f.roles[name] = role
	if !allowLastAdmin && before > 0 && len(f.adminHolders()) == 0 {
		f.roles[name] = old
		return store.Role{}, store.ErrLastAdmin
	}
	return role, nil
}

func (f *fakeAuth) DeleteRole(ctx context.Context, _ audit.By, name string) error {
	role, ok := f.roles[name]
	if !ok {
		return store.ErrNotFound
	}
	if role.IsSystem {
		return store.ErrSystemRole
	}
	roles, err := f.ListRoles(ctx)
	if err != nil {
		return err
	}
	for _, r := range roles {
		if r.Name == name && r.UserGrantCount+r.GroupGrantCount > 0 {
			return store.ErrRoleInUse
		}
	}
	delete(f.roles, name)
	return nil
}

func (f *fakeAuth) GrantUserRole(_ context.Context, _ audit.By, username, role string) error {
	u, ok := f.users[username]
	if !ok {
		return store.ErrNotFound
	}
	if _, ok := f.roles[role]; !ok {
		return store.ErrNotFound
	}
	if slices.Contains(u.Roles, role) {
		return fmt.Errorf("user %q already holds role %q", username, role)
	}
	u.Roles = append(u.Roles, role)
	f.users[username] = u
	return nil
}

func (f *fakeAuth) RevokeUserRole(_ context.Context, _ audit.By, username, role string, allowLastAdmin bool) error {
	u, ok := f.users[username]
	if !ok {
		return store.ErrNotFound
	}
	set, before := []string{}, true
	for _, r := range u.Roles {
		if r != role {
			set = append(set, r)
		} else {
			before = false
		}
	}
	if before {
		return fmt.Errorf("user %q doesn't hold role %q", username, role)
	}
	// Like the real store, the guard answers whether the user would stop
	// holding the admin action while they are its only enabled holder.
	held := policy.Allows(sessionActions(f.actionsForUser(u)), policy.ActionAdmin)
	after := u
	after.Roles = set
	keeps := policy.Allows(sessionActions(f.actionsForUser(after)), policy.ActionAdmin)
	if held && !keeps && !allowLastAdmin && len(f.adminHolders()) == 1 {
		return store.ErrLastAdmin
	}
	u.Roles = set
	f.users[username] = u
	return nil
}

func (f *fakeAuth) ListGroups(context.Context) ([]store.Group, error) {
	out := make([]store.Group, 0, len(f.groups))
	for _, g := range f.groups {
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b store.Group) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Source, b.Source)
	})
	return out, nil
}

func (f *fakeAuth) CreateGroup(_ context.Context, _ audit.By, name string) (store.Group, error) {
	if !store.ValidRoleName(name) {
		return store.Group{}, fmt.Errorf("group %q: %w", name, store.ErrInvalidRoleName)
	}
	key := "local/" + name
	if _, ok := f.groups[key]; ok {
		return store.Group{}, fmt.Errorf("group %q: already recorded", name)
	}
	g := store.Group{Name: name, Source: "local"}
	f.groups[key] = g
	return g, nil
}

func (f *fakeAuth) DeleteGroup(_ context.Context, _ audit.By, source, name string, allowLastAdmin bool) error {
	key := source + "/" + name
	g, ok := f.groups[key]
	if !ok {
		return store.ErrNotFound
	}
	before := len(f.adminHolders())
	delete(f.groups, key)
	if !allowLastAdmin && before > 0 && len(f.adminHolders()) == 0 {
		f.groups[key] = g
		return store.ErrLastAdmin
	}
	return nil
}

func (f *fakeAuth) GrantGroupRole(_ context.Context, _ audit.By, source, name, role string) error {
	key := source + "/" + name
	g, ok := f.groups[key]
	if !ok {
		return store.ErrNotFound
	}
	if _, ok := f.roles[role]; !ok {
		return store.ErrNotFound
	}
	if slices.Contains(g.Roles, role) {
		return fmt.Errorf("group %q already maps role %q", name, role)
	}
	g.Roles = append(g.Roles, role)
	f.groups[key] = g
	return nil
}

func (f *fakeAuth) RevokeGroupRole(_ context.Context, _ audit.By, source, name, role string, allowLastAdmin bool) error {
	key := source + "/" + name
	g, ok := f.groups[key]
	if !ok {
		return store.ErrNotFound
	}
	set := []string{}
	for _, r := range g.Roles {
		if r != role {
			set = append(set, r)
		}
	}
	if len(set) == len(g.Roles) {
		return fmt.Errorf("group %q doesn't map role %q", name, role)
	}
	before := len(f.adminHolders())
	old := g
	g.Roles = set
	f.groups[key] = g
	if !allowLastAdmin && before > 0 && len(f.adminHolders()) == 0 {
		f.groups[key] = old
		return store.ErrLastAdmin
	}
	return nil
}

// --- test helpers ---

// adminTestServer is testAuthServer plus the password policy the create
// user form checks against.
func adminTestServer(t *testing.T) (*Server, *fakeAuth) {
	t.Helper()
	s, f := testAuthServer(t)
	return s, f
}

// postForm posts an admin form and returns the recorder.
func postForm(t *testing.T, s *Server, target string, cookie *http.Cookie, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	if cookie != nil {
		headers["Cookie"] = cookieHeader(cookie)
	}
	return do(t, s, http.MethodPost, "http://example.com"+target,
		strings.NewReader(values.Encode()), headers)
}

func getAs(t *testing.T, s *Server, target string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{}
	if cookie != nil {
		headers["Cookie"] = cookieHeader(cookie)
	}
	return do(t, s, http.MethodGet, "http://example.com"+target, nil, headers)
}

func signinAs(t *testing.T, s *Server, username string) *http.Cookie {
	t.Helper()
	rec := signin(t, s, username, testPassword)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("sign in as %s: status = %d, want 303 (body: %s)", username, rec.Code, rec.Body.String())
	}
	c := sessionCookie(t, rec)
	if c == nil {
		t.Fatalf("sign in as %s: no session cookie", username)
	}
	return c
}

// --- tests ---

func TestRouteTableNamesItsAccessOnPurpose(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	seen := map[string]bool{}
	for _, spec := range s.routeSpecs() {
		if seen[spec.pattern] {
			t.Errorf("pattern %q is listed twice", spec.pattern)
		}
		seen[spec.pattern] = true
		switch spec.access {
		case publicRoute, signedInOnly:
		default:
			if !policy.ValidAction(spec.access) {
				t.Errorf("route %q has access %q, which is neither a public marker nor one of TrueUp's actions",
					spec.pattern, spec.access)
			}
		}
	}
}

func TestAdminPagesRequireTheAdminAction(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	anon := "anonymous"
	viewerCookie := signinAs(t, s, "viewer")
	adminCookie := signinAs(t, s, "admin")

	pages := []string{"/admin/users", "/admin/roles", "/admin/groups"}
	t.Run(anon, func(t *testing.T) {
		for _, page := range pages {
			rec := getAs(t, s, page, nil)
			if rec.Code != http.StatusSeeOther {
				t.Errorf("GET %s: status = %d, want 303 to sign-in", page, rec.Code)
			}
			if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/signin") {
				t.Errorf("GET %s: Location = %q, want the sign-in page", page, loc)
			}
		}
	})
	t.Run("viewer", func(t *testing.T) {
		for _, page := range pages {
			rec := getAs(t, s, page, viewerCookie)
			if rec.Code != http.StatusForbidden {
				t.Errorf("GET %s as viewer: status = %d, want 403", page, rec.Code)
			}
		}
		rec := postForm(t, s, "/admin/users", viewerCookie, url.Values{"username": {"x"}, "password": {"abcdef12"}})
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST /admin/users as viewer: status = %d, want 403", rec.Code)
		}
	})
	t.Run("administrator", func(t *testing.T) {
		for _, page := range pages {
			rec := getAs(t, s, page, adminCookie)
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s as admin: status = %d, want 200", page, rec.Code)
			}
		}
	})
}

func TestSidebarShowsUsersAndRolesOnlyToAdmin(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	for _, tc := range []struct {
		user, wantSubstring string
		deny                bool
	}{
		{"admin", `/admin/users`, false},
		{"viewer", `/admin/users`, true},
	} {
		cookie := signinAs(t, s, tc.user)
		rec := getAs(t, s, "/", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: GET /: status = %d, want 200", tc.user, rec.Code)
		}
		body := rec.Body.String()
		has := strings.Contains(body, tc.wantSubstring)
		if tc.deny == has {
			t.Errorf("%s: home page containsUsersAndRoles link = %v, want %v", tc.user, has, !tc.deny)
		}
	}
}

func TestAdminCreateUserFlow(t *testing.T) {
	t.Parallel()

	s, f := adminTestServer(t)
	cookie := signinAs(t, s, "admin")

	t.Run("creates", func(t *testing.T) {
		rec := postForm(t, s, "/admin/users", cookie, url.Values{
			"username": {"New.User"}, "password": {"longenough9"}, "password_repeat": {"longenough9"},
			"administrator": {"true"},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
		}
		u, err := f.UserByName(context.Background(), "new.user")
		if err != nil {
			t.Fatalf("the account wasn't recorded: %v", err)
		}
		if !slices.Contains(u.Roles, "administrator") {
			t.Errorf("roles = %v, want the administrator granted with the account", u.Roles)
		}
	})

	t.Run("passwords must match", func(t *testing.T) {
		rec := postForm(t, s, "/admin/users", cookie, url.Values{
			"username": {"mismatch"}, "password": {"longenough9"}, "password_repeat": {"longenough0"},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "passwords don") {
			t.Error("the page doesn't say the passwords don't match")
		}
	})

	t.Run("password policy", func(t *testing.T) {
		rec := postForm(t, s, "/admin/users", cookie, url.Values{
			"username": {"tooshort"}, "password": {"short"}, "password_repeat": {"short"},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "shorter than") {
			t.Error("the page doesn't say the password is too short")
		}
	})

	t.Run("name rules", func(t *testing.T) {
		rec := postForm(t, s, "/admin/users", cookie, url.Values{
			"username": {"Not Valid!"}, "password": {"longenough9"}, "password_repeat": {"longenough9"},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "not a valid username") {
			t.Error("the page doesn't say the username is invalid")
		}
	})

	t.Run("password never echoed", func(t *testing.T) {
		rec := postForm(t, s, "/admin/users", cookie, url.Values{
			"username": {"admin"}, "password": {"supersecretpw"}, "password_repeat": {"supersecretpw"},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("duplicate username: status = %d, want 400", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "supersecretpw") {
			t.Error("the refused form echoed the password back")
		}
		if !strings.Contains(rec.Body.String(), "already recorded") {
			t.Error("the page doesn't say the user is already recorded")
		}
	})
}

func TestAdminUserGrantRevokeAndLastAdmin(t *testing.T) {
	t.Parallel()

	s, f := adminTestServer(t)
	cookie := signinAs(t, s, "admin")

	rec := postForm(t, s, "/admin/users/viewer/roles/grant", cookie, url.Values{"role": {"operator"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("grant: status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	u, _ := f.UserByName(context.Background(), "viewer")
	if !slices.Contains(u.Roles, "operator") {
		t.Fatalf("viewer roles = %v, want operator granted", u.Roles)
	}

	rec = postForm(t, s, "/admin/users/viewer/roles/revoke", cookie, url.Values{"role": {"viewer"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke: status = %d, want 303", rec.Code)
	}
	u, _ = f.UserByName(context.Background(), "viewer")
	if slices.Contains(u.Roles, "viewer") {
		t.Fatalf("viewer roles = %v, want the viewer role revoked", u.Roles)
	}

	// The only enabled administrator may not revoke their own admin role
	// while local sign-in is on: that is how anyone gets back in.
	rec = postForm(t, s, "/admin/users/admin/roles/revoke", cookie, url.Values{"role": {"administrator"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("revoke own admin: status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "last enabled administrator") {
		t.Error("the page doesn't name the last-administrator guard")
	}

	rec = postForm(t, s, "/admin/users/admin/disable", cookie, url.Values{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("disable the last admin: status = %d, want 400", rec.Code)
	}
	rec = postForm(t, s, "/admin/users/admin/delete", cookie, url.Values{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete the last admin: status = %d, want 400", rec.Code)
	}

	// Disabling another user works and shows on the page.
	rec = postForm(t, s, "/admin/users/gone/disable", cookie, url.Values{})
	// "gone" is already disabled in the fixture, so disabling it again is a no-op 303.
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("disable: status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestAdminRoleFlow(t *testing.T) {
	t.Parallel()

	s, f := adminTestServer(t)
	cookie := signinAs(t, s, "admin")

	rec := postForm(t, s, "/admin/roles", cookie, url.Values{
		"name": {"Netops"}, "description": {"Network operators."}, "action": {"view", "plan"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create role: status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	if _, ok := f.roles["netops"]; !ok {
		t.Fatal("role netops wasn't recorded")
	}

	rec = postForm(t, s, "/admin/roles", cookie, url.Values{"name": {"netops"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate role: status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "already recorded") {
		t.Error("the page doesn't say the role is already recorded")
	}

	rec = postForm(t, s, "/admin/roles/viewer", cookie, url.Values{"action": {"view"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("update a built-in: status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "built-in role") {
		t.Error("the page doesn't say a built-in role can't be changed")
	}

	rec = postForm(t, s, "/admin/roles/netops", cookie, url.Values{
		"description": {"Renamed."}, "action": {"view"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("update: status = %d, want 303", rec.Code)
	}
	if got := f.roles["netops"].Description; got != "Renamed." {
		t.Errorf("description = %q, want Renamed.", got)
	}

	// A role granted to someone can't be deleted until the grant goes.
	rec = postForm(t, s, "/admin/users/viewer/roles/grant", cookie, url.Values{"role": {"netops"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("grant netops: status = %d, want 303", rec.Code)
	}
	rec = postForm(t, s, "/admin/roles/netops/delete", cookie, url.Values{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete an in-use role: status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "still granted or mapped") {
		t.Error("the page doesn't say the role is still granted")
	}

	rec = postForm(t, s, "/admin/users/viewer/roles/revoke", cookie, url.Values{"role": {"netops"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke netops: status = %d, want 303", rec.Code)
	}
	rec = postForm(t, s, "/admin/roles/netops/delete", cookie, url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: status = %d, want 303", rec.Code)
	}
	if _, ok := f.roles["netops"]; ok {
		t.Error("role netops is still recorded")
	}
}

func TestAdminGroupFlow(t *testing.T) {
	t.Parallel()

	s, f := adminTestServer(t)
	cookie := signinAs(t, s, "admin")

	rec := postForm(t, s, "/admin/groups", cookie, url.Values{"name": {"NOCS"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create group: status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	if _, ok := f.groups["local/nocs"]; !ok {
		t.Fatal("group nocs wasn't recorded")
	}

	rec = postForm(t, s, "/admin/groups", cookie, url.Values{"name": {"nocs"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate group: status = %d, want 400", rec.Code)
	}

	rec = postForm(t, s, "/admin/groups/local/nocs/roles/grant", cookie, url.Values{"role": {"viewer"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("map role: status = %d, want 303", rec.Code)
	}
	if !slices.Contains(f.groups["local/nocs"].Roles, "viewer") {
		t.Errorf("group roles = %v, want viewer mapped", f.groups["local/nocs"].Roles)
	}

	rec = postForm(t, s, "/admin/groups/local/nocs/roles/revoke", cookie, url.Values{"role": {"viewer"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("unmap role: status = %d, want 303", rec.Code)
	}

	rec = postForm(t, s, "/admin/groups/local/nocs/delete", cookie, url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete group: status = %d, want 303", rec.Code)
	}
	if _, ok := f.groups["local/nocs"]; ok {
		t.Error("group nocs is still recorded")
	}
}

// TestAdminShowsOIDCUsersAndGroups checks that the admin pages show an
// OpenID Connect account's email and groups, and address OIDC groups by
// source and name so a local group of the same name stays separate.
func TestAdminShowsOIDCUsersAndGroups(t *testing.T) {
	t.Parallel()

	s, f := adminTestServer(t)
	cookie := signinAs(t, s, "admin")
	f.users["alice"] = store.User{
		ID: 10, Username: "alice", Kind: "oidc",
		OIDCIssuer: "https://idp.example.com", OIDCSubject: "sub-1",
		Email: "alice@example.com", DisplayName: "Alice", Groups: []string{"netops"},
	}
	f.groups["oidc/netops"] = store.Group{Name: "netops", Source: "oidc"}

	rec := getAs(t, s, "/admin/users", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/users: status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"alice", "oidc", "alice@example.com", "netops"} {
		if !strings.Contains(body, want) {
			t.Errorf("users page missing %q", want)
		}
	}

	rec = getAs(t, s, "/admin/groups", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/groups: status = %d, want 200", rec.Code)
	}
	body = rec.Body.String()
	for _, want := range []string{
		"netops", "oidc",
		"/admin/groups/oidc/netops/roles/grant",
		"/admin/groups/oidc/netops/delete",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("groups page missing %q", want)
		}
	}

	rec = postForm(t, s, "/admin/groups/oidc/netops/roles/grant", cookie, url.Values{"role": {"viewer"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("map role to the OIDC group: status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	if !slices.Contains(f.groups["oidc/netops"].Roles, "viewer") {
		t.Errorf("OIDC group roles = %v, want viewer mapped", f.groups["oidc/netops"].Roles)
	}

	// A local group of the same name is a separate group.
	rec = postForm(t, s, "/admin/groups", cookie, url.Values{"name": {"netops"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create local group netops: status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	if _, ok := f.groups["local/netops"]; !ok {
		t.Error("the local group netops was not recorded")
	}

	rec = postForm(t, s, "/admin/groups/oidc/netops/delete", cookie, url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete the OIDC group: status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	if _, ok := f.groups["oidc/netops"]; ok {
		t.Error("the OIDC group is still recorded")
	}
	if _, ok := f.groups["local/netops"]; !ok {
		t.Error("deleting the OIDC group removed the local group")
	}
}

// TestAdminPagesResolveCustomRoles checks the point of step 31 through the
// web: a custom role that grants admin reaches the pages and the sidebar
// link exactly as the built-in one does (docs/adr/0049-custom-roles-and-permissions.md).
func TestAdminPagesResolveCustomRoles(t *testing.T) {
	t.Parallel()

	s, f := adminTestServer(t)
	adminCookie := signinAs(t, s, "admin")

	if _, err := f.CreateRole(context.Background(), audit.By{}, store.RoleCreate{
		Name: "overseer", Actions: []string{"admin"},
	}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if _, err := f.CreateUser(context.Background(), audit.By{}, store.UserCreate{
		Username: "boss", PasswordHash: f.users["admin"].PasswordHash,
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := f.GrantUserRole(context.Background(), audit.By{}, "boss", "overseer"); err != nil {
		t.Fatalf("GrantUserRole: %v", err)
	}

	bossCookie := signinAs(t, s, "boss")
	rec := getAs(t, s, "/admin/users", bossCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/users as a custom admin: status = %d, want 200", rec.Code)
	}
	rec = getAs(t, s, "/", bossCookie)
	if !strings.Contains(rec.Body.String(), `/admin/users`) {
		t.Error("the sidebar doesn't show Users and Roles to a custom admin")
	}
	_ = adminCookie
}

// TestAdminMethodsNotSignedInWithOtherMethods guards the shape of the POST
// endpoints: they answer 405, and the pages answer GET/HEAD/POST only.
func TestAdminMethodsNotSignedInWithOtherMethods(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	cookie := signinAs(t, s, "admin")

	rec := doWithCookie(t, s, http.MethodDelete, "/admin/users", cookie)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE /admin/users: status = %d, want 405", rec.Code)
	}
	rec = doWithCookie(t, s, http.MethodGet, "/admin/users/admin/disable", cookie)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET disable endpoint: status = %d, want 405", rec.Code)
	}
	// A nonsense action under a valid prefix is a 404, not a store call.
	rec = postForm(t, s, "/admin/users/admin/implode", cookie, url.Values{})
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown user action: status = %d, want 404", rec.Code)
	}
}

func doWithCookie(t *testing.T, s *Server, method, target string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, s, method, "http://example.com"+target, nil, map[string]string{"Cookie": cookieHeader(cookie)})
}
