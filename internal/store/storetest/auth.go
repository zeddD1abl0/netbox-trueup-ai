package storetest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// Local accounts, their sessions and their role grants
// (docs/adr/0047-sessions-and-openid-connect-library.md): every engine
// records the same rows and, in the same transaction as each change, the
// same audit events.

// tokenHash returns what a store holds for a session whose token is
// token: the hex SHA-256 UseSession and SignOut are given.
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// webBy is who a session's events attribute the action to: u, through
// the web, signed in locally, from addr.
func webBy(u store.User, addr string) audit.By {
	return audit.By{
		Actor:         audit.Actor{Kind: audit.WebUser, Name: u.Username, ID: strconv.FormatInt(u.ID, 10)},
		Through:       audit.Web,
		AuthMethod:    "local",
		ClientAddress: addr,
	}
}

// userEvent is an event about a user that By's command changed.
func userEvent(action audit.Action, username, details string) audit.Event {
	return audit.Event{
		By: By, Action: action, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: json.RawMessage(details),
	}
}

// sessionEvent is a web session's event, with no details beyond who and
// where it names in by.
func sessionEvent(by audit.By, action audit.Action) audit.Event {
	return audit.Event{By: by, Action: action, Result: audit.Succeeded, Details: json.RawMessage("{}")}
}

// signIn signs u in locally under token, and returns the session.
func signIn(t *testing.T, s store.Store, u store.User, token string, at time.Time, idle, absolute time.Duration) store.Session {
	t.Helper()
	ses, err := s.SignIn(t.Context(), store.SignIn{
		Username: u.Username, TokenHash: tokenHash(token), AuthMethod: "local",
		IdleTimeout: idle, AbsoluteTimeout: absolute,
		ClientAddress: "192.0.2.1", UserAgent: "storetest",
		At: at,
	})
	if err != nil {
		t.Fatalf("sign in %s as %s: %v", u.Username, token, err)
	}
	return ses
}

func testUsers(t *testing.T, s store.Store) {
	from := time.Now()
	if n, err := s.CountUsers(t.Context()); err != nil || n != 0 {
		t.Fatalf("CountUsers of a new store = %d, %v; want 0, nil", n, err)
	}
	if users, err := s.Users(t.Context()); err != nil || len(users) != 0 {
		t.Fatalf("Users of a new store = %v, %v; want none", users, err)
	}

	// The name must be one TrueUp records, and a local account needs a
	// password.
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "Bad Name", PasswordHash: "h"}); !errors.Is(err, store.ErrInvalidUsername) {
		t.Errorf("CreateUser of an invalid name = %v; want an error wrapping ErrInvalidUsername", err)
	}
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: ""}); err == nil {
		t.Error("CreateUser without a password: want an error")
	}

	ann, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "hash-ann"})
	if err != nil {
		t.Fatalf("CreateUser ann: %v", err)
	}
	wantAnn := store.User{ID: ann.ID, Username: "ann", Kind: "local", Roles: []string{}}
	if diff := cmp.Diff(wantAnn, ann, equateEmpty); diff != "" {
		t.Errorf("CreateUser ann (-want +got):\n%s", diff)
	}
	bob, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "bob", PasswordHash: "hash-bob", Admin: true})
	if err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}
	wantBob := store.User{ID: bob.ID, Username: "bob", Kind: "local", Roles: []string{store.RoleAdministrator}}
	if diff := cmp.Diff(wantBob, bob, equateEmpty); diff != "" {
		t.Errorf("CreateUser bob (-want +got):\n%s", diff)
	}
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "other"}); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Errorf("CreateUser of a recorded name = %v; want an error saying it is already recorded", err)
	}

	// UserByName answers with the password hash, which no listing
	// returns, and ErrNotFound and ErrInvalidUsername alike.
	got, err := s.UserByName(t.Context(), "ann")
	if err != nil {
		t.Fatalf("UserByName ann: %v", err)
	}
	want := store.User{Username: "ann", Kind: "local", PasswordHash: "hash-ann", Roles: []string{}}
	if diff := cmp.Diff(want, got, cmpopts.IgnoreFields(store.User{}, "ID", "CreatedAt"), equateEmpty); diff != "" {
		t.Errorf("UserByName ann (-want +got):\n%s", diff)
	}
	if got.CreatedAt.Before(from.Truncate(time.Microsecond)) || got.CreatedAt.After(time.Now()) {
		t.Errorf("UserByName ann: created at %v, not during the test", got.CreatedAt)
	}
	if _, err := s.UserByName(t.Context(), "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UserByName of an unknown user = %v; want an error wrapping ErrNotFound", err)
	}
	if _, err := s.UserByName(t.Context(), "Bad Name"); !errors.Is(err, store.ErrInvalidUsername) {
		t.Errorf("UserByName of an invalid name = %v; want an error wrapping ErrInvalidUsername", err)
	}

	if n, err := s.CountUsers(t.Context()); err != nil || n != 2 {
		t.Fatalf("CountUsers = %d, %v; want 2, nil", n, err)
	}
	users, err := s.Users(t.Context())
	if err != nil {
		t.Fatalf("Users: %v", err)
	}
	wantUsers := []store.User{
		{Username: "ann", Kind: "local", Roles: []string{}},
		{Username: "bob", Kind: "local", Roles: []string{store.RoleAdministrator}},
	}
	if diff := cmp.Diff(wantUsers, users, cmpopts.IgnoreFields(store.User{}, "ID", "CreatedAt"), equateEmpty); diff != "" {
		t.Errorf("Users (-want +got):\n%s", diff)
	}

	// A theme preference is kept, and cleared with "".
	if err := s.SetUserTheme(t.Context(), ann.ID, "dark"); err != nil {
		t.Fatalf("SetUserTheme dark: %v", err)
	}
	if got, err := s.UserByName(t.Context(), "ann"); err != nil || got.Theme != "dark" {
		t.Errorf("UserByName ann after setting a theme = %+v, %v; want the theme dark", got, err)
	}
	if err := s.SetUserTheme(t.Context(), ann.ID, ""); err != nil {
		t.Fatalf("SetUserTheme clearing: %v", err)
	}
	if got, err := s.UserByName(t.Context(), "ann"); err != nil || got.Theme != "" {
		t.Errorf("UserByName ann after clearing the theme = %+v, %v; want no theme", got, err)
	}
	if err := s.SetUserTheme(t.Context(), ann.ID+1000, "dark"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetUserTheme of an unknown user = %v; want an error wrapping ErrNotFound", err)
	}

	checkEvents(t, listEvents(t, s, audit.Filter{}).Events, from, time.Now(),
		userEvent(audit.UserCreated, "ann", `{"admin":false}`),
		userEvent(audit.UserCreated, "bob", `{"admin":true}`),
		userEvent(audit.RoleGranted, "bob", `{"role":"administrator"}`),
	)
}

func testSignInSessions(t *testing.T, s store.Store) {
	ann, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "hash-ann"})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	at := time.Now().UTC().Truncate(time.Microsecond)
	th1 := tokenHash("token-1")

	ses, err := s.SignIn(t.Context(), store.SignIn{
		Username: "ann", TokenHash: th1, AuthMethod: "local",
		IdleTimeout: time.Hour, AbsoluteTimeout: 24 * time.Hour,
		ClientAddress: "192.0.2.1", UserAgent: "storetest",
		At: at,
	})
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}
	want := store.Session{
		UserID: ann.ID, Username: "ann", Roles: []string{}, AuthMethod: "local",
		LastSeenAt: at, IdleExpires: at.Add(time.Hour), AbsoluteExpires: at.Add(24 * time.Hour),
	}
	if diff := cmp.Diff(want, ses, cmpopts.IgnoreFields(store.Session{}, "ID"), equateEmpty); diff != "" {
		t.Errorf("SignIn (-want +got):\n%s", diff)
	}
	// The sign-in records when the user last signed in, and leaves the
	// hash alone when it doesn't rehash.
	u, err := s.UserByName(t.Context(), "ann")
	if err != nil {
		t.Fatal(err)
	}
	if !u.LastSignInAt.Equal(at) || u.PasswordHash != "hash-ann" {
		t.Errorf("UserByName ann after signing in: last sign in %v, hash %q; want %v and hash-ann", u.LastSignInAt, u.PasswordHash, at)
	}

	// A session is touched at most once a minute, and answers with what
	// its use makes of it either way.
	use, err := s.UseSession(t.Context(), th1, at.Add(30*time.Second), time.Hour)
	if err != nil {
		t.Fatalf("UseSession: %v", err)
	}
	if !use.LastSeenAt.Equal(at) || !use.IdleExpires.Equal(at.Add(time.Hour)) {
		t.Errorf("UseSession within a minute: last seen %v, idle expires %v; want it untouched", use.LastSeenAt, use.IdleExpires)
	}
	use, err = s.UseSession(t.Context(), th1, at.Add(time.Minute), time.Hour)
	if err != nil {
		t.Fatalf("UseSession after a minute: %v", err)
	}
	if !use.LastSeenAt.Equal(at.Add(time.Minute)) || !use.IdleExpires.Equal(at.Add(time.Hour+time.Minute)) {
		t.Errorf("UseSession after a minute: last seen %v, idle expires %v; want both a minute on", use.LastSeenAt, use.IdleExpires)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("nope"), at, time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession of an unknown token = %v; want an error wrapping ErrNotFound", err)
	}
	if _, err := s.UseSession(t.Context(), "not-a-hash", at, time.Hour); err == nil {
		t.Error("UseSession of a string that is no token hash: want an error")
	}

	// Signing in again revokes the session the cookie named, and can
	// replace a hash made with weaker parameters.
	at2 := at.Add(5 * time.Minute)
	signIn(t, s, ann, "token-2", at2, time.Hour, 24*time.Hour) // first, so only the rotation below names token-1
	ses2, err := s.SignIn(t.Context(), store.SignIn{
		Username: "ann", TokenHash: tokenHash("token-3"), AuthMethod: "local",
		PasswordHash: "hash-ann-2", RotateTokenHash: tokenHash("token-2"),
		IdleTimeout: time.Hour, AbsoluteTimeout: 24 * time.Hour,
		ClientAddress: "192.0.2.1", UserAgent: "storetest",
		At: at2,
	})
	if err != nil {
		t.Fatalf("SignIn rotating: %v", err)
	}
	if ses2.UserID != ann.ID {
		t.Errorf("SignIn rotating: session of user %d, want %d", ses2.UserID, ann.ID)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("token-2"), at2, time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession of a rotated session = %v; want an error wrapping ErrNotFound", err)
	}
	if u, err := s.UserByName(t.Context(), "ann"); err != nil || u.PasswordHash != "hash-ann-2" || !u.LastSignInAt.Equal(at2) {
		t.Errorf("UserByName ann after rehashing: %+v, %v; want the hash hash-ann-2 and last sign in %v", u, err, at2)
	}
	// The first session is still live: rotation only takes the one the
	// request named.
	if _, err := s.UseSession(t.Context(), th1, at2, time.Hour); err != nil {
		t.Errorf("UseSession of the first session after another sign-in: %v; want it live", err)
	}

	// Signing out revokes the session once; a cookie that names no live
	// session revokes and records nothing.
	if err := s.SignOut(t.Context(), tokenHash("token-3"), "192.0.2.2"); err != nil {
		t.Fatalf("SignOut: %v", err)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("token-3"), at2, time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession after signing out = %v; want an error wrapping ErrNotFound", err)
	}
	if err := s.SignOut(t.Context(), tokenHash("token-3"), "192.0.2.2"); err != nil {
		t.Errorf("SignOut twice: %v; want nothing recorded", err)
	}
	if err := s.SignOut(t.Context(), tokenHash("never"), "192.0.2.2"); err != nil {
		t.Errorf("SignOut of an unknown token: %v; want nothing recorded", err)
	}
	if err := s.SignOut(t.Context(), "not-a-hash", "192.0.2.2"); err == nil {
		t.Error("SignOut of a string that is no token hash: want an error")
	}

	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.AuthSignedIn, audit.AuthSignedOut}}).Events, from, time.Now(),
		sessionEvent(webBy(ann, "192.0.2.1"), audit.AuthSignedIn),
		sessionEvent(webBy(ann, "192.0.2.1"), audit.AuthSignedIn),
		sessionEvent(webBy(ann, "192.0.2.1"), audit.AuthSignedIn),
		sessionEvent(webBy(ann, "192.0.2.2"), audit.AuthSignedOut),
	)
}

func testSessionExpiry(t *testing.T, s store.Store) {
	ann, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)

	// A session dies at its idle expiry, however often it is used; its
	// idle expiry never passes the absolute one, and neither does a
	// longer idle timeout handed to UseSession.
	a := signIn(t, s, ann, "a", at, 10*time.Minute, time.Hour)
	if !a.IdleExpires.Equal(at.Add(10 * time.Minute)) {
		t.Errorf("session a: idle expires %v, want %v", a.IdleExpires, at.Add(10*time.Minute))
	}
	if _, err := s.UseSession(t.Context(), tokenHash("a"), at.Add(11*time.Minute), time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession a past its idle expiry = %v; want an error wrapping ErrNotFound", err)
	}
	use, err := s.UseSession(t.Context(), tokenHash("a"), at.Add(5*time.Minute), 24*time.Hour)
	if err != nil {
		t.Fatalf("UseSession a: %v", err)
	}
	if !use.IdleExpires.Equal(a.AbsoluteExpires) {
		t.Errorf("UseSession a with a day's idle timeout: idle expires %v, want the absolute expiry %v", use.IdleExpires, a.AbsoluteExpires)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("a"), at.Add(time.Hour), time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession a at its absolute expiry = %v; want an error wrapping ErrNotFound", err)
	}

	// A revoked session and a dead one wait for cleanup; a live one
	// survives it.
	signIn(t, s, ann, "b", at, time.Hour, 24*time.Hour)
	if err := s.SignOut(t.Context(), tokenHash("b"), "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	signIn(t, s, ann, "c", at, 12*time.Hour, 24*time.Hour)

	if n, err := s.DeleteExpiredSessions(t.Context(), at.Add(2*time.Hour)); err != nil || n != 2 {
		t.Errorf("DeleteExpiredSessions = %d, %v; want 2, nil", n, err)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("c"), at.Add(2*time.Hour), time.Hour); err != nil {
		t.Errorf("UseSession c after cleanup: %v; want it live", err)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("a"), at.Add(2*time.Hour), time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession a after cleanup = %v; want an error wrapping ErrNotFound", err)
	}
	if n, err := s.DeleteExpiredSessions(t.Context(), at.Add(2*time.Hour)); err != nil || n != 0 {
		t.Errorf("DeleteExpiredSessions again = %d, %v; want 0, nil", n, err)
	}
}

func testPasswordChanges(t *testing.T, s store.Store) {
	ann, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "hash-ann"})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	signIn(t, s, ann, "s1", time.Now().UTC().Truncate(time.Microsecond), time.Hour, 24*time.Hour)

	revoked, err := s.SetPassword(t.Context(), By, "ann", "hash-2")
	if err != nil || revoked != 1 {
		t.Fatalf("SetPassword = %d, %v; want 1 revoked", revoked, err)
	}
	if u, err := s.UserByName(t.Context(), "ann"); err != nil || u.PasswordHash != "hash-2" {
		t.Errorf("UserByName ann = %+v, %v; want the hash hash-2", u, err)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("s1"), time.Now(), time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession after a password change = %v; want an error wrapping ErrNotFound", err)
	}
	// Changing the password of someone with no live sessions succeeds
	// and revokes nothing; of no one, fails.
	if revoked, err := s.SetPassword(t.Context(), By, "ann", "hash-3"); err != nil || revoked != 0 {
		t.Errorf("SetPassword again = %d, %v; want 0 revoked", revoked, err)
	}
	if _, err := s.SetPassword(t.Context(), By, "nobody", "h"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetPassword of an unknown user = %v; want an error wrapping ErrNotFound", err)
	}
	if _, err := s.SetPassword(t.Context(), By, "ann", ""); err == nil {
		t.Error("SetPassword with no hash: want an error")
	}

	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.UserPasswordChanged}}).Events, from, time.Now(),
		userEvent(audit.UserPasswordChanged, "ann", `{"sessions_revoked":1}`),
		userEvent(audit.UserPasswordChanged, "ann", `{"sessions_revoked":0}`),
	)
}

func testDisableDeleteUsers(t *testing.T, s store.Store) {
	ann, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "bob", PasswordHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	at := time.Now().UTC().Truncate(time.Microsecond)
	signIn(t, s, ann, "a1", at, time.Hour, 24*time.Hour)
	signIn(t, s, ann, "a2", at, time.Hour, 24*time.Hour)
	signIn(t, s, bob, "b1", at, time.Hour, 24*time.Hour)

	revoked, err := s.DisableUser(t.Context(), By, "ann", false)
	if err != nil || revoked != 2 {
		t.Fatalf("DisableUser ann = %d, %v; want 2 revoked", revoked, err)
	}
	u, err := s.UserByName(t.Context(), "ann")
	if err != nil {
		t.Fatal(err)
	}
	if !u.Disabled || u.DisabledAt.IsZero() {
		t.Errorf("UserByName ann after disabling = %+v; want disabled with the time", u)
	}
	for _, token := range []string{"a1", "a2"} {
		if _, err := s.UseSession(t.Context(), tokenHash(token), at, time.Hour); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("UseSession %s after disabling its user = %v; want an error wrapping ErrNotFound", token, err)
		}
	}
	if _, err := s.SignIn(t.Context(), store.SignIn{
		Username: "ann", TokenHash: tokenHash("a3"), AuthMethod: "local",
		IdleTimeout: time.Hour, AbsoluteTimeout: 24 * time.Hour, At: at,
	}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SignIn of a disabled user = %v; want an error wrapping ErrNotFound", err)
	}
	// Disabling again succeeds with nothing more revoked or recorded.
	if revoked, err := s.DisableUser(t.Context(), By, "ann", false); err != nil || revoked != 0 {
		t.Errorf("DisableUser again = %d, %v; want 0 revoked", revoked, err)
	}
	if _, err := s.DisableUser(t.Context(), By, "nobody", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DisableUser of an unknown user = %v; want an error wrapping ErrNotFound", err)
	}

	// Deleting takes a user's sessions with them, and says so; deleting
	// again fails.
	if err := s.DeleteUser(t.Context(), By, "bob", false); err != nil {
		t.Fatalf("DeleteUser bob: %v", err)
	}
	if _, err := s.UserByName(t.Context(), "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UserByName bob after deleting = %v; want an error wrapping ErrNotFound", err)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("b1"), at, time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession b1 after deleting its user = %v; want an error wrapping ErrNotFound", tokenHash("b1"))
	}
	if err := s.DeleteUser(t.Context(), By, "bob", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteUser bob again = %v; want an error wrapping ErrNotFound", err)
	}
	users, err := s.Users(t.Context())
	if err != nil || len(users) != 1 || users[0].Username != "ann" {
		t.Errorf("Users after deleting bob = %v, %v; want only ann", users, err)
	}

	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.UserDisabled, audit.UserDeleted}}).Events, from, time.Now(),
		userEvent(audit.UserDisabled, "ann", `{"sessions_revoked":2}`),
		userEvent(audit.UserDeleted, "bob", `{"roles":[],"sessions_revoked":1}`),
	)
}

func testLastAdmin(t *testing.T, s store.Store) {
	from := time.Now()
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "ann", PasswordHash: "h", Admin: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "bob", PasswordHash: "h"}); err != nil {
		t.Fatal(err)
	}
	// TrueUp's only enabled administrator can be neither disabled nor
	// deleted while local accounts are the only way in, and a refusal
	// records nothing.
	if _, err := s.DisableUser(t.Context(), By, "ann", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("DisableUser of the last administrator = %v; want an error wrapping ErrLastAdmin", err)
	}
	if err := s.DeleteUser(t.Context(), By, "ann", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("DeleteUser of the last administrator = %v; want an error wrapping ErrLastAdmin", err)
	}
	if got := listEvents(t, s, audit.Filter{}).Events; len(got) != 3 {
		t.Errorf("%d events after the refusals, want 3: the accounts and the role", len(got))
	}

	// With a second administrator the first can go, and a disabled one
	// is no longer the last.
	carol, err := s.CreateUser(t.Context(), By, store.UserCreate{Username: "carol", PasswordHash: "h", Admin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DisableUser(t.Context(), By, "ann", false); err != nil {
		t.Fatalf("DisableUser ann: %v", err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	signIn(t, s, carol, "c1", at, time.Hour, 24*time.Hour)
	// A disabled administrator is not another enabled one: while ann is
	// only disabled, carol is still the last and can't go.
	if err := s.DeleteUser(t.Context(), By, "carol", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("DeleteUser of the last enabled administrator, with a disabled one still recorded = %v; want an error wrapping ErrLastAdmin", err)
	}
	if err := s.DeleteUser(t.Context(), By, "ann", false); err != nil {
		t.Fatalf("DeleteUser ann after disabling: %v", err)
	}
	// Carol is the last again: only a command that allows it, because
	// another way in is enabled, may delete her, and her session goes
	// with her.
	if err := s.DeleteUser(t.Context(), By, "carol", false); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("DeleteUser of the last administrator = %v; want an error wrapping ErrLastAdmin", err)
	}
	if err := s.DeleteUser(t.Context(), By, "carol", true); err != nil {
		t.Fatalf("DeleteUser carol, allowed: %v", err)
	}
	if _, err := s.UseSession(t.Context(), tokenHash("c1"), at, time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UseSession c1 after deleting its user = %v; want an error wrapping ErrNotFound", err)
	}
	users, err := s.Users(t.Context())
	if err != nil || len(users) != 1 || users[0].Username != "bob" {
		t.Errorf("Users = %v, %v; want only bob", users, err)
	}
	checkEvents(t, listEvents(t, s, audit.Filter{Actions: []audit.Action{
		audit.UserCreated, audit.RoleGranted, audit.UserDisabled, audit.UserDeleted,
	}}).Events, from, time.Now(),
		userEvent(audit.UserCreated, "ann", `{"admin":true}`),
		userEvent(audit.RoleGranted, "ann", `{"role":"administrator"}`),
		userEvent(audit.UserCreated, "bob", `{"admin":false}`),
		userEvent(audit.UserCreated, "carol", `{"admin":true}`),
		userEvent(audit.RoleGranted, "carol", `{"role":"administrator"}`),
		userEvent(audit.UserDisabled, "ann", `{"sessions_revoked":0}`),
		userEvent(audit.UserDeleted, "ann", `{"roles":["administrator"],"sessions_revoked":0}`),
		userEvent(audit.UserDeleted, "carol", `{"roles":["administrator"],"sessions_revoked":1}`),
	)
}
