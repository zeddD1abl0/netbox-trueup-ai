package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
)

// Local accounts, their sessions and their role grants
// (docs/adr/0047-sessions-and-openid-connect-library.md). Each engine
// implements these methods in its auth.go, records every change's audit
// events in the same transaction as the change, and so answers alike.

// RoleAdministrator is the built-in role with every action. Step 31 adds
// the rest of the built-in roles and custom roles; until then this is the
// only name the store itself names, for the last-administrator guard.
const RoleAdministrator = "administrator"

// ErrLastAdmin means a command would disable or delete TrueUp's only
// enabled administrator, which would leave no one who can sign in.
var ErrLastAdmin = errors.New("the last enabled administrator")

// usernamePattern is what a username must match: 1 to 64 characters,
// lowercase ASCII letters, digits, ".", "_" and "-", starting with a
// letter or digit. The engines' users tables check the same, so that a
// row that got in some other way still satisfies it.
var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidUsername reports whether username is one a user may have: exactly
// what engines accept, which is lowercase, so `user` commands normalize
// to lowercase and then check.
func ValidUsername(username string) bool { return usernamePattern.MatchString(username) }

// ErrInvalidUsername says a username isn't one TrueUp can record.
var ErrInvalidUsername = errors.New("not a valid username: use 1 to 64 lowercase letters, digits, dots, underscores and hyphens, starting with a letter or digit")

// User is an account TrueUp knows, however its person signs in.
type User struct {
	ID       int64
	Username string
	// Kind is how the user signs in: "local" or "oidc"; "saml" and
	// "proxy" come later.
	Kind string
	// OIDCIssuer and OIDCSubject are the OpenID Connect identity the
	// account belongs to, or "" for a local account.
	OIDCIssuer  string
	OIDCSubject string
	// Email and DisplayName are what the identity provider reported, or "".
	Email       string
	DisplayName string
	// PasswordHash is the user's argon2id hash, as auth.Hash returns it.
	// Only Store.UserByName fills it in, for verifying a sign-in; no
	// listing returns it.
	PasswordHash string
	Disabled     bool
	// DisabledAt is when the account was disabled, or its zero time.
	DisabledAt time.Time
	CreatedAt  time.Time
	// LastSignInAt is when the user last signed in, or its zero time for
	// one that never has.
	LastSignInAt time.Time
	// Theme is the user's theme preference, or "" for the default.
	Theme string
	// Roles are the roles granted to the user directly, sorted.
	Roles []string
	// Groups are the groups the user is a member of, sorted.
	Groups []string
}

// UserCreate is a local account to record.
type UserCreate struct {
	// Username must satisfy ValidUsername: `user` commands lower-case
	// what was typed and check it before they prompt for a password.
	Username string
	// PasswordHash is the account's argon2id hash, as auth.Hash returns
	// it; the command reads the password, never the store.
	PasswordHash string
	// Admin grants the administrator role with the account.
	Admin bool
}

// Session is a live web session, as Store.UseSession finds it.
type Session struct {
	ID     int64
	UserID int64
	// Username, Theme and Roles are the signed-in user's, read with the
	// session, so that one request needs no second read to say who is
	// acting and what they may do.
	Username string
	Theme    string
	Roles    []string
	// Actions are the user's effective actions, the union of the action
	// sets of their roles (docs/adr/0049-custom-roles-and-permissions.md),
	// resolved with the session and sorted in the matrix's order.
	Actions []string
	// AuthMethod is how the user signed in: "local" now.
	AuthMethod  string
	LastSeenAt  time.Time
	IdleExpires time.Time
	// AbsoluteExpires is when the session ends however often it is used;
	// the idle expiry never passes it.
	AbsoluteExpires time.Time
}

// SignIn is a successful sign-in to record: the new session, its user,
// and, for a session the request's cookie named, the hash of that
// token, so that rotation revokes it in the same transaction.
type SignIn struct {
	// Username names the user, who must exist and not be disabled;
	// a command verifies the password before it gets here.
	Username string
	// TokenHash is the hex SHA-256 of the new session's token; the
	// token itself never reaches the store.
	TokenHash string
	// AuthMethod is how the user signed in: "local" now.
	AuthMethod string
	// PasswordHash, when not "", replaces the user's hash, for a
	// sign-in verified against a hash made with weaker parameters.
	PasswordHash string
	// IdleTimeout and AbsoluteTimeout bound the new session; its idle
	// expiry is the earlier of now plus the one and its absolute expiry.
	IdleTimeout, AbsoluteTimeout time.Duration
	// ClientAddress is where the request came from, as far as it is
	// known, and UserAgent its User-Agent header; the store cleans and
	// truncates them (CleanUserAgent).
	ClientAddress string
	UserAgent     string
	// RotateTokenHash is the hash of the token the request's cookie
	// named, or "" for a request that carried no session cookie. That
	// session is revoked here (docs/adr/0047-sessions-and-openid-connect-library.md).
	RotateTokenHash string
	// At is when the sign-in happened.
	At time.Time
}

// OIDCSignIn is an OpenID Connect sign-in to record: the identity, the
// claims, the groups and the session.
type OIDCSignIn struct {
	// Issuer and Subject identify the account; the pair is unique.
	Issuer  string
	Subject string
	// Email and DisplayName are the claims to keep on the account.
	Email       string
	DisplayName string
	// UsernameBase is the username to provision if the identity is new;
	// the store suffixes it if another account has it.
	UsernameBase string
	// Groups are the normalized group names from the groups claim; the
	// user's OIDC group memberships are replaced with them.
	Groups []string
	// TokenHash is the hex SHA-256 of the new session's token.
	TokenHash string
	// AuthMethod is how the user signed in: "oidc".
	AuthMethod string
	// IdleTimeout and AbsoluteTimeout bound the new session.
	IdleTimeout, AbsoluteTimeout time.Duration
	// ClientAddress and UserAgent are where the sign-in came from.
	ClientAddress string
	UserAgent     string
	// RotateTokenHash is the hash of the token the request's cookie named,
	// or "".
	RotateTokenHash string
	// At is when the sign-in happened.
	At time.Time
}

// Prepare checks an OpenID Connect sign-in and returns it as an engine
// records it.
func (in OIDCSignIn) Prepare() (OIDCSignIn, error) {
	switch {
	case in.Issuer == "" || in.Subject == "":
		return OIDCSignIn{}, errors.New("OpenID Connect sign-in: it needs the issuer and subject")
	case !ValidUsername(in.UsernameBase):
		return OIDCSignIn{}, fmt.Errorf("OpenID Connect sign-in: %q: %w", in.UsernameBase, ErrInvalidUsername)
	case !ValidTokenHash(in.TokenHash):
		return OIDCSignIn{}, errors.New("OpenID Connect sign-in: the session token's hash isn't 64 lowercase hexadecimal digits")
	case in.AuthMethod == "":
		return OIDCSignIn{}, errors.New("OpenID Connect sign-in: it must say how the user signed in")
	case in.IdleTimeout <= 0 || in.AbsoluteTimeout <= 0:
		return OIDCSignIn{}, errors.New("OpenID Connect sign-in: the session needs its idle and absolute timeouts")
	case in.IdleTimeout > in.AbsoluteTimeout:
		return OIDCSignIn{}, errors.New("OpenID Connect sign-in: the idle timeout is longer than the absolute timeout")
	case in.At.IsZero():
		return OIDCSignIn{}, errors.New("OpenID Connect sign-in: it must say when the sign-in happened")
	}
	if in.RotateTokenHash != "" && !ValidTokenHash(in.RotateTokenHash) {
		return OIDCSignIn{}, errors.New("OpenID Connect sign-in: the session to rotate has no valid token hash")
	}
	groups := make([]string, 0, len(in.Groups))
	for _, g := range in.Groups {
		if !ValidRoleName(g) {
			return OIDCSignIn{}, fmt.Errorf("OpenID Connect sign-in: group %q: %w", g, ErrInvalidRoleName)
		}
		if !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	slices.Sort(groups)
	in.Groups = groups
	in.Email = cleanTextLimit(in.Email, maxEmail)
	in.DisplayName = cleanTextLimit(in.DisplayName, maxDisplayName)
	in.ClientAddress = cleanText(in.ClientAddress)
	in.UserAgent = CleanUserAgent(in.UserAgent)
	in.At = in.At.UTC().Truncate(time.Microsecond)
	return in, nil
}

// maxEmail and maxDisplayName bound what TrueUp keeps of an identity
// provider's claims.
const (
	maxEmail       = 320
	maxDisplayName = 256
)

// UsernameWithSuffix returns base for n = 1, and base with "-n" appended
// for n > 1, cutting base so the result is at most 64 characters.
func UsernameWithSuffix(base string, n int) string {
	if n <= 1 {
		return base
	}
	suffix := "-" + strconv.Itoa(n)
	if len(base)+len(suffix) > 64 {
		base = base[:64-len(suffix)]
	}
	return base + suffix
}

// PrepareSignIn checks a sign-in and returns it as an engine records it.
func (in SignIn) Prepare() (SignIn, error) {
	switch {
	case !ValidUsername(in.Username):
		return SignIn{}, fmt.Errorf("sign in: %q: %w", in.Username, ErrInvalidUsername)
	case !ValidTokenHash(in.TokenHash):
		return SignIn{}, fmt.Errorf("sign in: the session token's hash isn't 64 lowercase hexadecimal digits")
	case in.AuthMethod == "":
		return SignIn{}, errors.New("sign in: it must say how the user signed in")
	case in.IdleTimeout <= 0 || in.AbsoluteTimeout <= 0:
		return SignIn{}, errors.New("sign in: the session needs its idle and absolute timeouts")
	case in.IdleTimeout > in.AbsoluteTimeout:
		return SignIn{}, errors.New("sign in: the idle timeout is longer than the absolute timeout")
	case in.At.IsZero():
		return SignIn{}, errors.New("sign in: it must say when the sign-in happened")
	}
	if in.RotateTokenHash != "" && !ValidTokenHash(in.RotateTokenHash) {
		return SignIn{}, errors.New("sign in: the session to rotate has no valid token hash")
	}
	in.ClientAddress = cleanText(in.ClientAddress)
	in.UserAgent = CleanUserAgent(in.UserAgent)
	in.At = in.At.UTC().Truncate(time.Microsecond)
	return in, nil
}

// ValidTokenHash reports whether h is the hex SHA-256 of a session
// token: 64 lowercase hexadecimal digits, which is what the engines'
// sessions tables check.
func ValidTokenHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	return !strings.ContainsFunc(h, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// maxUserAgent is how much of a User-Agent header the store keeps, in
// bytes; it is the size that truncation cuts to, whichever engine a
// session is recorded in.
const maxUserAgent = 512

// CleanUserAgent returns s as an engine records a session's user agent:
// its text cleaned as PrepareEvent cleans it, truncated to 512 bytes on
// a UTF-8 boundary.
func CleanUserAgent(s string) string {
	return cleanTextLimit(s, maxUserAgent)
}

// cleanTextLimit cleans s as PrepareEvent cleans text and truncates it to
// max bytes on a UTF-8 boundary.
func cleanTextLimit(s string, max int) string {
	s = cleanText(s)
	if len(s) <= max {
		return s
	}
	b := []byte(s[:max])
	for len(b) > 0 && !utf8.RuneStart(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	// b can still end with the first byte of a longer rune; drop it.
	if n := len(b); n > 0 && b[n-1] >= utf8.RuneSelf {
		if _, size := utf8.DecodeRune(b[n-1:]); size == 1 {
			b = b[:n-1]
		}
	}
	return string(b)
}

// ProvisionedEvent returns the audit event of provisioning an account for
// an OpenID Connect sign-in, as by's action.
func ProvisionedEvent(by audit.By, username string) (audit.Event, error) {
	details, err := json.Marshal(struct {
		AuthMethod string `json:"auth_method"`
	}{AuthMethod: by.AuthMethod})
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.UserProvisioned, err)
	}
	return audit.Event{
		By: by, Action: audit.UserProvisioned, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: details,
	}, nil
}

// SignedInEvent returns the audit event of a successful sign-in, with the
// groups the sign-in applied when there are any.
func SignedInEvent(userID int64, username, authMethod, clientAddress string, groups []string) audit.Event {
	details := json.RawMessage("{}")
	if len(groups) > 0 {
		if b, err := json.Marshal(struct {
			Groups []string `json:"groups"`
		}{Groups: groups}); err == nil {
			details = b
		}
	}
	return audit.Event{
		By: audit.By{
			Actor:         audit.Actor{Kind: audit.WebUser, Name: username, ID: strconv.FormatInt(userID, 10)},
			Through:       audit.Web,
			AuthMethod:    authMethod,
			ClientAddress: clientAddress,
		},
		Action: audit.AuthSignedIn, Result: audit.Succeeded,
		Details: details,
	}
}

// CreatedEvents returns the audit events of creating a local account as
// by's actions: the account, and with admin the administrator role
// granted with it (docs/adr/0034-audit-what-changes-what-trueup-manages.md).
func CreatedEvents(by audit.By, username string, admin bool) ([]audit.Event, error) {
	details, err := json.Marshal(struct {
		Admin bool `json:"admin"`
	}{Admin: admin})
	if err != nil {
		return nil, fmt.Errorf("the details of %s: %w", audit.UserCreated, err)
	}
	events := []audit.Event{{
		By: by, Action: audit.UserCreated, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: details,
	}}
	if admin {
		roleDetails, err := json.Marshal(struct {
			Role string `json:"role"`
		}{Role: RoleAdministrator})
		if err != nil {
			return nil, fmt.Errorf("the details of %s: %w", audit.RoleGranted, err)
		}
		events = append(events, audit.Event{
			By: by, Action: audit.RoleGranted, Result: audit.Succeeded,
			ObjectType: "user", Object: username, Details: roleDetails,
		})
	}
	return events, nil
}

// PasswordChangedEvent returns the audit event of changing a user's
// password, as by's action, with how many of their sessions it revoked.
func PasswordChangedEvent(by audit.By, username string, revoked int) (audit.Event, error) {
	details, err := revokedDetails(revoked)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.UserPasswordChanged, err)
	}
	return audit.Event{
		By: by, Action: audit.UserPasswordChanged, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: details,
	}, nil
}

// DisabledEvent returns the audit event of disabling a user, as by's
// action, with how many of their sessions it revoked.
func DisabledEvent(by audit.By, username string, revoked int) (audit.Event, error) {
	details, err := revokedDetails(revoked)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.UserDisabled, err)
	}
	return audit.Event{
		By: by, Action: audit.UserDisabled, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: details,
	}, nil
}

// DeletedEvent returns the audit event of deleting a user, as by's
// action, with the roles they held and how many sessions went with them.
func DeletedEvent(by audit.By, username string, roles []string, revoked int) (audit.Event, error) {
	if roles == nil {
		roles = []string{}
	}
	details, err := json.Marshal(struct {
		Roles           []string `json:"roles"`
		SessionsRevoked int      `json:"sessions_revoked"`
	}{Roles: roles, SessionsRevoked: revoked})
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.UserDeleted, err)
	}
	return audit.Event{
		By: by, Action: audit.UserDeleted, Result: audit.Succeeded,
		ObjectType: "user", Object: username, Details: details,
	}, nil
}

func revokedDetails(revoked int) (json.RawMessage, error) {
	return json.Marshal(struct {
		SessionsRevoked int `json:"sessions_revoked"`
	}{SessionsRevoked: revoked})
}
