package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/postgres/postgresdb"
)

// Local accounts, their sessions and their role grants
// (docs/adr/0047-sessions-and-openid-connect-library.md). The commands
// that change or delete a user lock its row while they check the last-
// administrator guard, so that two commands can't remove the last two
// administrators between them.

// userRow is the columns every user read returns, so that one helper can
// build a store.User from them.
type userRow struct {
	id           int64
	username     string
	kind         string
	passwordHash pgtype.Text
	oidcIssuer   pgtype.Text
	oidcSubject  pgtype.Text
	email        pgtype.Text
	displayName  pgtype.Text
	disabledAt   pgtype.Timestamptz
	createdAt    pgtype.Timestamptz
	lastSignInAt pgtype.Timestamptz
	theme        pgtype.Text
}

// userFromRow builds a store.User with its roles and groups.
func userFromRow(ctx context.Context, q *postgresdb.Queries, r userRow) (store.User, error) {
	u := store.User{
		ID: r.id, Username: r.username, Kind: r.kind,
		OIDCIssuer: r.oidcIssuer.String, OIDCSubject: r.oidcSubject.String,
		Email: r.email.String, DisplayName: r.displayName.String,
		PasswordHash: r.passwordHash.String, Theme: r.theme.String,
	}
	var err error
	if u.CreatedAt, err = readTime(r.createdAt); err != nil {
		return store.User{}, fmt.Errorf("user %s: created_at: %w", r.username, err)
	}
	if r.disabledAt.Valid {
		if u.DisabledAt, err = readTime(r.disabledAt); err != nil {
			return store.User{}, fmt.Errorf("user %s: disabled_at: %w", r.username, err)
		}
		u.Disabled = true
	}
	if r.lastSignInAt.Valid {
		if u.LastSignInAt, err = readTime(r.lastSignInAt); err != nil {
			return store.User{}, fmt.Errorf("user %s: last_sign_in_at: %w", r.username, err)
		}
	}
	roles, err := q.ListRoleGrants(ctx, r.id)
	if err != nil {
		return store.User{}, fmt.Errorf("read user %s's roles: %w", r.username, err)
	}
	if roles == nil {
		roles = []string{}
	}
	u.Roles = roles
	groups, err := q.ListUserGroups(ctx, r.id)
	if err != nil {
		return store.User{}, fmt.Errorf("read user %s's groups: %w", r.username, err)
	}
	if groups == nil {
		groups = []string{}
	}
	u.Groups = groups
	return u, nil
}

// Users returns every account, sorted by username, each with its roles and
// groups, and no password hash.
func (s *Store) Users(ctx context.Context) ([]store.User, error) {
	rows, err := s.q.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", withoutUser(err))
	}
	users := make([]store.User, 0, len(rows))
	for _, r := range rows {
		u, err := userFromRow(ctx, s.q, userRow{
			id: r.ID, username: r.Username, kind: r.Kind,
			oidcIssuer: r.OidcIssuer, oidcSubject: r.OidcSubject,
			email: r.Email, displayName: r.DisplayName,
			disabledAt: r.DisabledAt, createdAt: r.CreatedAt,
			lastSignInAt: r.LastSignInAt, theme: r.Theme,
		})
		if err != nil {
			return nil, fmt.Errorf("list users: %w", err)
		}
		users = append(users, u)
	}
	return users, nil
}

// UserByName returns an account with its roles, groups and password hash.
func (s *Store) UserByName(ctx context.Context, username string) (store.User, error) {
	if !store.ValidUsername(username) {
		return store.User{}, fmt.Errorf("user %q: %w", username, store.ErrInvalidUsername)
	}
	row, err := s.q.GetUserByName(ctx, username)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.User{}, fmt.Errorf("user %q: %w", username, store.ErrNotFound)
	}
	if err != nil {
		return store.User{}, fmt.Errorf("read user %q: %w", username, err)
	}
	u, err := userFromRow(ctx, s.q, userRow{
		id: row.ID, username: row.Username, kind: row.Kind,
		passwordHash: row.PasswordHash, oidcIssuer: row.OidcIssuer, oidcSubject: row.OidcSubject,
		email: row.Email, displayName: row.DisplayName,
		disabledAt: row.DisabledAt, createdAt: row.CreatedAt,
		lastSignInAt: row.LastSignInAt, theme: row.Theme,
	})
	if err != nil {
		return store.User{}, fmt.Errorf("read user %q: %w", username, err)
	}
	return u, nil
}

// UserByOIDC returns the account an OpenID Connect identity belongs to,
// with its roles and groups.
func (s *Store) UserByOIDC(ctx context.Context, issuer, subject string) (store.User, error) {
	if issuer == "" || subject == "" {
		return store.User{}, errors.New("read a user by OpenID Connect: it needs the issuer and subject")
	}
	row, err := s.q.GetUserByOIDC(ctx, postgresdb.GetUserByOIDCParams{
		OidcIssuer: nullText(issuer), OidcSubject: nullText(subject),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.User{}, fmt.Errorf("OpenID Connect identity %q: %w", subject, store.ErrNotFound)
	}
	if err != nil {
		return store.User{}, fmt.Errorf("read the OpenID Connect account: %w", err)
	}
	u, err := userFromRow(ctx, s.q, userRow{
		id: row.ID, username: row.Username, kind: row.Kind,
		passwordHash: row.PasswordHash, oidcIssuer: row.OidcIssuer, oidcSubject: row.OidcSubject,
		email: row.Email, displayName: row.DisplayName,
		disabledAt: row.DisabledAt, createdAt: row.CreatedAt,
		lastSignInAt: row.LastSignInAt, theme: row.Theme,
	})
	if err != nil {
		return store.User{}, fmt.Errorf("read the OpenID Connect account: %w", err)
	}
	return u, nil
}

// CountUsers returns how many accounts TrueUp holds.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	n, err := s.q.CountUsers(ctx)
	if err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return int(n), nil
}

// CreateUser records a local account, its administrator role when asked,
// and the events of both, in one transaction.
func (s *Store) CreateUser(ctx context.Context, by audit.By, c store.UserCreate) (store.User, error) {
	events, err := store.CreatedEvents(by, c.Username, c.Admin)
	if err != nil {
		return store.User{}, fmt.Errorf("create user %q: %w", c.Username, err)
	}
	if !store.ValidUsername(c.Username) {
		return store.User{}, fmt.Errorf("create user: %w", store.ErrInvalidUsername)
	}
	if c.PasswordHash == "" {
		return store.User{}, errors.New("create user: a local account needs a password")
	}
	var id int64
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		_, err := q.LockUserByName(ctx, c.Username)
		switch {
		case err == nil:
			return fmt.Errorf("user %q: already recorded", c.Username)
		case errors.Is(err, pgx.ErrNoRows):
			// Locking a row that isn't there still takes the key,
			// so a racing create waits rather than racing.
		default:
			return fmt.Errorf("read user %q: %w", c.Username, err)
		}
		id, err = q.InsertUser(ctx, postgresdb.InsertUserParams{
			Username:     c.Username,
			PasswordHash: nullText(c.PasswordHash),
			CreatedAt:    nowParam(),
		})
		if err != nil {
			return fmt.Errorf("record user %q: %w", c.Username, err)
		}
		if c.Admin {
			if err := q.InsertRoleGrant(ctx, postgresdb.InsertRoleGrantParams{UserID: id, Role: store.RoleAdministrator}); err != nil {
				return fmt.Errorf("grant the administrator role to %q: %w", c.Username, err)
			}
		}
		return insertEvents(ctx, q, events)
	})
	if err != nil {
		return store.User{}, fmt.Errorf("create user %q: %w", c.Username, err)
	}
	roles := []string{}
	if c.Admin {
		roles = []string{store.RoleAdministrator}
	}
	return store.User{ID: id, Username: c.Username, Kind: "local", Roles: roles}, nil
}

// SetPassword gives a user a new password hash and revokes their
// sessions, recording what it revoked, in one transaction.
func (s *Store) SetPassword(ctx context.Context, by audit.By, username, passwordHash string) (int, error) {
	if passwordHash == "" {
		return 0, errors.New("set a password: a local account needs a password")
	}
	revoked := 0
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		u, err := q.LockUserByName(ctx, username)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("user %q: %w", username, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read user %q: %w", username, err)
		}
		n, err := q.RevokeUserSessions(ctx, postgresdb.RevokeUserSessionsParams{RevokedAt: nowParam(), UserID: u.ID})
		if err != nil {
			return fmt.Errorf("revoke %s's sessions: %w", username, err)
		}
		revoked = int(n)
		if err := q.SetPassword(ctx, postgresdb.SetPasswordParams{PasswordHash: nullText(passwordHash), ID: u.ID}); err != nil {
			return fmt.Errorf("set %s's password: %w", username, err)
		}
		event, err := store.PasswordChangedEvent(by, username, revoked)
		if err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return 0, fmt.Errorf("change the password of %q: %w", username, err)
	}
	return revoked, nil
}

// DisableUser disables an account and revokes its sessions, recording
// what it revoked, in one transaction; an account already disabled
// succeeds with nothing recorded.
func (s *Store) DisableUser(ctx context.Context, by audit.By, username string, allowLastAdmin bool) (int, error) {
	revoked := 0
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		u, err := q.LockUserByName(ctx, username)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("user %q: %w", username, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read user %q: %w", username, err)
		}
		if u.DisabledAt.Valid {
			return nil
		}
		if err := checkLastAdmin(ctx, q, u.ID, allowLastAdmin); err != nil {
			return err
		}
		at := nowParam()
		if _, err := q.DisableUser(ctx, postgresdb.DisableUserParams{DisabledAt: at, ID: u.ID}); err != nil {
			return fmt.Errorf("disable user %q: %w", username, err)
		}
		n, err := q.RevokeUserSessions(ctx, postgresdb.RevokeUserSessionsParams{RevokedAt: at, UserID: u.ID})
		if err != nil {
			return fmt.Errorf("revoke %s's sessions: %w", username, err)
		}
		revoked = int(n)
		event, err := store.DisabledEvent(by, username, revoked)
		if err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return 0, fmt.Errorf("disable user %q: %w", username, err)
	}
	return revoked, nil
}

// DeleteUser deletes an account, its sessions and its role grants, and
// records what went with them, in one transaction.
func (s *Store) DeleteUser(ctx context.Context, by audit.By, username string, allowLastAdmin bool) error {
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		u, err := q.LockUserByName(ctx, username)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("user %q: %w", username, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read user %q: %w", username, err)
		}
		roles, err := q.ListRoleGrants(ctx, u.ID)
		if err != nil {
			return fmt.Errorf("read user %q's roles: %w", username, err)
		}
		if !u.DisabledAt.Valid {
			if err := checkLastAdmin(ctx, q, u.ID, allowLastAdmin); err != nil {
				return err
			}
		}
		n, err := q.RevokeUserSessions(ctx, postgresdb.RevokeUserSessionsParams{RevokedAt: nowParam(), UserID: u.ID})
		if err != nil {
			return fmt.Errorf("revoke %s's sessions: %w", username, err)
		}
		if _, err := q.DeleteUser(ctx, u.ID); err != nil {
			return fmt.Errorf("delete user %q: %w", username, err)
		}
		event, err := store.DeletedEvent(by, username, roles, int(n))
		if err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("delete user %q: %w", username, err)
	}
	return nil
}

// checkLastAdmin fails with an error wrapping store.ErrLastAdmin if user
// ID is TrueUp's only enabled holder of the admin action and the caller
// hasn't allowed that (docs/adr/0049-custom-roles-and-permissions.md).
// The caller holds the user's row lock; a second command for another
// administrator waits for its lock while checking.
func checkLastAdmin(ctx context.Context, q *postgresdb.Queries, id int64, allowLastAdmin bool) error {
	if allowLastAdmin {
		return nil
	}
	n, err := q.UserHoldsAdminAction(ctx, id)
	if err != nil {
		return fmt.Errorf("read the user's actions: %w", err)
	}
	if n == 0 {
		return nil
	}
	m, err := q.CountEnabledAdminsExcept(ctx, id)
	if err != nil {
		return fmt.Errorf("count the other enabled administrators: %w", err)
	}
	if m == 0 {
		return fmt.Errorf("%w: create another administrator first", store.ErrLastAdmin)
	}
	return nil
}

// SignIn records a successful sign-in: the new session, any session
// rotated away, the user's new hash when the password was rehashed, when
// they last signed in, and the event, in one transaction.
func (s *Store) SignIn(ctx context.Context, in store.SignIn) (store.Session, error) {
	in, err := in.Prepare()
	if err != nil {
		return store.Session{}, err
	}
	at := pgtype.Timestamptz{Time: in.At, Valid: true}
	absolute := in.At.Add(in.AbsoluteTimeout)
	idle := in.At.Add(in.IdleTimeout)
	if idle.After(absolute) {
		idle = absolute
	}
	var session store.Session
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		u, err := q.GetUserByName(ctx, in.Username)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("user %q: %w", in.Username, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read user %q: %w", in.Username, err)
		}
		if u.DisabledAt.Valid {
			return fmt.Errorf("user %q: %w", in.Username, store.ErrNotFound)
		}
		if in.PasswordHash != "" {
			if err := q.SetPassword(ctx, postgresdb.SetPasswordParams{PasswordHash: nullText(in.PasswordHash), ID: u.ID}); err != nil {
				return fmt.Errorf("rehash %s's password: %w", in.Username, err)
			}
		}
		if in.RotateTokenHash != "" {
			if old, err := q.GetSessionByToken(ctx, in.RotateTokenHash); err == nil && !old.RevokedAt.Valid {
				if err := q.RevokeSession(ctx, postgresdb.RevokeSessionParams{RevokedAt: at, ID: old.ID}); err != nil {
					return fmt.Errorf("revoke the session signed out of: %w", err)
				}
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("read the session to rotate: %w", err)
			}
		}
		id, err := q.InsertSession(ctx, postgresdb.InsertSessionParams{
			UserID: u.ID, TokenHash: in.TokenHash, AuthMethod: in.AuthMethod,
			CreatedAt: at, LastSeenAt: at,
			IdleExpiresAt:     pgtype.Timestamptz{Time: idle, Valid: true},
			AbsoluteExpiresAt: pgtype.Timestamptz{Time: absolute, Valid: true},
			ClientAddress:     nullText(in.ClientAddress),
			UserAgent:         in.UserAgent,
		})
		if err != nil {
			return fmt.Errorf("record the session: %w", err)
		}
		if err := q.SetLastSignIn(ctx, postgresdb.SetLastSignInParams{LastSignInAt: at, ID: u.ID}); err != nil {
			return fmt.Errorf("record %s's sign-in: %w", in.Username, err)
		}
		roles, err := q.ListRoleGrants(ctx, u.ID)
		if err != nil {
			return fmt.Errorf("read %s's roles: %w", in.Username, err)
		}
		if roles == nil {
			roles = []string{}
		}
		rawActions, err := q.ListUserActions(ctx, u.ID)
		if err != nil {
			return fmt.Errorf("read %s's actions: %w", in.Username, err)
		}
		actions := store.EffectiveActions(rawActions)
		event := store.SignedInEvent(u.ID, u.Username, in.AuthMethod, in.ClientAddress, nil)
		if err := insertEvents(ctx, q, []audit.Event{event}); err != nil {
			return err
		}
		session = store.Session{
			ID: id, UserID: u.ID, Username: u.Username, Theme: u.Theme.String,
			Roles: roles, Actions: actions, AuthMethod: in.AuthMethod,
			LastSeenAt: in.At, IdleExpires: idle, AbsoluteExpires: absolute,
		}
		return nil
	})
	if err != nil {
		return store.Session{}, fmt.Errorf("sign in %q: %w", in.Username, err)
	}
	return session, nil
}

// SignInOIDC records an OpenID Connect sign-in: the account, provisioned
// when the identity is new, its profile, its OIDC groups, the session and
// the events, in one transaction. A unique conflict, from a concurrent
// first sign-in for the same identity or username, is retried.
func (s *Store) SignInOIDC(ctx context.Context, in store.OIDCSignIn) (store.Session, error) {
	in, err := in.Prepare()
	if err != nil {
		return store.Session{}, err
	}
	var session store.Session
	for range 5 {
		session, err = s.signInOIDCOnce(ctx, in)
		if err == nil {
			return session, nil
		}
		if !isUniqueViolation(err) {
			break
		}
	}
	return store.Session{}, fmt.Errorf("sign in %q with OpenID Connect: %w", in.Subject, err)
}

func (s *Store) signInOIDCOnce(ctx context.Context, in store.OIDCSignIn) (store.Session, error) {
	at := pgtype.Timestamptz{Time: in.At, Valid: true}
	absolute := in.At.Add(in.AbsoluteTimeout)
	idle := in.At.Add(in.IdleTimeout)
	if idle.After(absolute) {
		idle = absolute
	}
	var session store.Session
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		u, err := q.GetUserByOIDC(ctx, postgresdb.GetUserByOIDCParams{
			OidcIssuer: nullText(in.Issuer), OidcSubject: nullText(in.Subject),
		})
		provisioned := false
		var userID int64
		var username, theme string
		switch {
		case err == nil:
			locked, lockErr := q.LockUserByName(ctx, u.Username)
			if lockErr != nil {
				return fmt.Errorf("lock user %q: %w", u.Username, lockErr)
			}
			if locked.DisabledAt.Valid {
				return fmt.Errorf("user %q: %w", u.Username, store.ErrNotFound)
			}
			userID, username, theme = u.ID, u.Username, u.Theme.String
			if err := q.UpdateOIDCUserProfile(ctx, postgresdb.UpdateOIDCUserProfileParams{
				Email: nullText(in.Email), DisplayName: nullText(in.DisplayName), ID: u.ID,
			}); err != nil {
				return fmt.Errorf("update %s's profile: %w", u.Username, err)
			}
		case errors.Is(err, pgx.ErrNoRows):
			username, err = provisionUsername(ctx, q, in.UsernameBase)
			if err != nil {
				return err
			}
			userID, err = q.InsertOIDCUser(ctx, postgresdb.InsertOIDCUserParams{
				Username: username, OidcIssuer: nullText(in.Issuer), OidcSubject: nullText(in.Subject),
				Email: nullText(in.Email), DisplayName: nullText(in.DisplayName), CreatedAt: at,
			})
			if err != nil {
				return fmt.Errorf("record user %q: %w", username, err)
			}
			provisioned = true
		default:
			return fmt.Errorf("read the OpenID Connect account: %w", err)
		}
		createdGroups, err := syncOIDCGroups(ctx, q, userID, in.Groups, at)
		if err != nil {
			return err
		}
		if in.RotateTokenHash != "" {
			if old, err := q.GetSessionByToken(ctx, in.RotateTokenHash); err == nil && !old.RevokedAt.Valid {
				if err := q.RevokeSession(ctx, postgresdb.RevokeSessionParams{RevokedAt: at, ID: old.ID}); err != nil {
					return fmt.Errorf("revoke the session signed out of: %w", err)
				}
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("read the session to rotate: %w", err)
			}
		}
		id, err := q.InsertSession(ctx, postgresdb.InsertSessionParams{
			UserID: userID, TokenHash: in.TokenHash, AuthMethod: in.AuthMethod,
			CreatedAt: at, LastSeenAt: at,
			IdleExpiresAt:     pgtype.Timestamptz{Time: idle, Valid: true},
			AbsoluteExpiresAt: pgtype.Timestamptz{Time: absolute, Valid: true},
			ClientAddress:     nullText(in.ClientAddress),
			UserAgent:         in.UserAgent,
		})
		if err != nil {
			return fmt.Errorf("record the session: %w", err)
		}
		if err := q.SetLastSignIn(ctx, postgresdb.SetLastSignInParams{LastSignInAt: at, ID: userID}); err != nil {
			return fmt.Errorf("record %s's sign-in: %w", username, err)
		}
		roles, err := q.ListRoleGrants(ctx, userID)
		if err != nil {
			return fmt.Errorf("read %s's roles: %w", username, err)
		}
		if roles == nil {
			roles = []string{}
		}
		rawActions, err := q.ListUserActions(ctx, userID)
		if err != nil {
			return fmt.Errorf("read %s's actions: %w", username, err)
		}
		actions := store.EffectiveActions(rawActions)
		by := audit.By{
			Actor:         audit.Actor{Kind: audit.WebUser, Name: username, ID: strconv.FormatInt(userID, 10)},
			Through:       audit.Web,
			AuthMethod:    in.AuthMethod,
			ClientAddress: in.ClientAddress,
		}
		var events []audit.Event
		if provisioned {
			event, err := store.ProvisionedEvent(by, username)
			if err != nil {
				return err
			}
			events = append(events, event)
		}
		for _, g := range createdGroups {
			event, err := store.GroupAddedEvent(by, g, "oidc")
			if err != nil {
				return err
			}
			events = append(events, event)
		}
		events = append(events, store.SignedInEvent(userID, username, in.AuthMethod, in.ClientAddress, in.Groups))
		if err := insertEvents(ctx, q, events); err != nil {
			return err
		}
		session = store.Session{
			ID: id, UserID: userID, Username: username, Theme: theme,
			Roles: roles, Actions: actions, AuthMethod: in.AuthMethod,
			LastSeenAt: in.At, IdleExpires: idle, AbsoluteExpires: absolute,
		}
		return nil
	})
	if err != nil {
		return store.Session{}, err
	}
	return session, nil
}

// provisionUsername returns the first free username from base, base-2,
// base-3 and so on.
func provisionUsername(ctx context.Context, q *postgresdb.Queries, base string) (string, error) {
	for n := 1; n <= 100; n++ {
		candidate := store.UsernameWithSuffix(base, n)
		_, err := q.GetUserByName(ctx, candidate)
		if errors.Is(err, pgx.ErrNoRows) {
			return candidate, nil
		}
		if err != nil {
			return "", fmt.Errorf("read user %q: %w", candidate, err)
		}
	}
	return "", fmt.Errorf("no free username for %q after 100 tries", base)
}

// syncOIDCGroups replaces a user's OIDC group memberships with groups,
// creating unknown groups, and returns the names of the groups it created.
func syncOIDCGroups(ctx context.Context, q *postgresdb.Queries, userID int64, groups []string, at pgtype.Timestamptz) ([]string, error) {
	if err := q.DeleteUserGroupsBySource(ctx, postgresdb.DeleteUserGroupsBySourceParams{UserID: userID, Source: "oidc"}); err != nil {
		return nil, fmt.Errorf("clear the user's OpenID Connect groups: %w", err)
	}
	var created []string
	for _, name := range groups {
		g, err := q.GetGroupByNameAndSource(ctx, postgresdb.GetGroupByNameAndSourceParams{Name: name, Source: "oidc"})
		if errors.Is(err, pgx.ErrNoRows) {
			id, err := q.InsertOIDCGroup(ctx, postgresdb.InsertOIDCGroupParams{Name: name, CreatedAt: at})
			if err != nil {
				return nil, fmt.Errorf("record group %q: %w", name, err)
			}
			created = append(created, name)
			g = postgresdb.Group{ID: id, Name: name, Source: "oidc"}
		} else if err != nil {
			return nil, fmt.Errorf("read group %q: %w", name, err)
		}
		if err := q.InsertUserGroup(ctx, postgresdb.InsertUserGroupParams{UserID: userID, GroupID: g.ID}); err != nil {
			return nil, fmt.Errorf("add the user to group %q: %w", name, err)
		}
	}
	return created, nil
}

// isUniqueViolation reports whether err is PostgreSQL's unique_violation.
func isUniqueViolation(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == "23505"
}

// UseSession returns the live session a token hash names, extending its
// idle expiry when it was last seen a minute ago or longer.
func (s *Store) UseSession(ctx context.Context, tokenHash string, now time.Time, idleTimeout time.Duration) (store.Session, error) {
	if !store.ValidTokenHash(tokenHash) {
		return store.Session{}, fmt.Errorf("use a session: the token hash isn't 64 lowercase hexadecimal digits")
	}
	if idleTimeout <= 0 {
		return store.Session{}, errors.New("use a session: it needs an idle timeout")
	}
	now = now.UTC().Truncate(time.Microsecond)
	row, err := s.q.GetSessionByToken(ctx, tokenHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Session{}, fmt.Errorf("session: %w", store.ErrNotFound)
	}
	if err != nil {
		return store.Session{}, fmt.Errorf("read the session: %w", err)
	}
	if row.RevokedAt.Valid || row.DisabledAt.Valid {
		return store.Session{}, fmt.Errorf("session: %w", store.ErrNotFound)
	}
	lastSeen, err := readTime(row.LastSeenAt)
	if err != nil {
		return store.Session{}, fmt.Errorf("read the session: last_seen_at: %w", err)
	}
	idleExpires, err := readTime(row.IdleExpiresAt)
	if err != nil {
		return store.Session{}, fmt.Errorf("read the session: idle_expires_at: %w", err)
	}
	absolute, err := readTime(row.AbsoluteExpiresAt)
	if err != nil {
		return store.Session{}, fmt.Errorf("read the session: absolute_expires_at: %w", err)
	}
	if !now.Before(idleExpires) || !now.Before(absolute) {
		return store.Session{}, fmt.Errorf("session: %w", store.ErrNotFound)
	}
	if now.Sub(lastSeen) >= time.Minute {
		next := now.Add(idleTimeout)
		if next.After(absolute) {
			next = absolute
		}
		if err := s.q.TouchSession(ctx, postgresdb.TouchSessionParams{
			LastSeenAt:    pgtype.Timestamptz{Time: now, Valid: true},
			IdleExpiresAt: pgtype.Timestamptz{Time: next, Valid: true},
			ID:            row.ID,
		}); err != nil {
			return store.Session{}, fmt.Errorf("record the session's use: %w", err)
		}
		lastSeen, idleExpires = now, next
	}
	roles, err := s.q.ListRoleGrants(ctx, row.UserID)
	if err != nil {
		return store.Session{}, fmt.Errorf("read %s's roles: %w", row.Username, err)
	}
	if roles == nil {
		roles = []string{}
	}
	rawActions, err := s.q.ListUserActions(ctx, row.UserID)
	if err != nil {
		return store.Session{}, fmt.Errorf("read %s's actions: %w", row.Username, err)
	}
	actions := store.EffectiveActions(rawActions)
	return store.Session{
		ID: row.ID, UserID: row.UserID, Username: row.Username, Theme: row.Theme.String,
		Roles: roles, Actions: actions, AuthMethod: row.AuthMethod,
		LastSeenAt: lastSeen, IdleExpires: idleExpires, AbsoluteExpires: absolute,
	}, nil
}

// SignOut revokes the live session a token hash names and records it, in
// one transaction.
func (s *Store) SignOut(ctx context.Context, tokenHash, clientAddress string) error {
	if !store.ValidTokenHash(tokenHash) {
		return fmt.Errorf("sign out: the token hash isn't 64 lowercase hexadecimal digits")
	}
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		row, err := q.GetSessionByToken(ctx, tokenHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the session: %w", err)
		}
		if row.RevokedAt.Valid {
			return nil
		}
		if err := q.RevokeSession(ctx, postgresdb.RevokeSessionParams{RevokedAt: nowParam(), ID: row.ID}); err != nil {
			return fmt.Errorf("revoke the session: %w", err)
		}
		event := audit.Event{
			By: audit.By{
				Actor:         audit.Actor{Kind: audit.WebUser, Name: row.Username, ID: strconv.FormatInt(row.UserID, 10)},
				Through:       audit.Web,
				AuthMethod:    row.AuthMethod,
				ClientAddress: store.CleanUserAgent(clientAddress),
			},
			Action: audit.AuthSignedOut, Result: audit.Succeeded,
			Details: json.RawMessage("{}"),
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("sign out: %w", err)
	}
	return nil
}

// DeleteExpiredSessions deletes every session that is revoked or past
// either expiry and returns how many went.
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error) {
	if now.IsZero() {
		return 0, errors.New("delete expired sessions: it must say when now is")
	}
	at := pgtype.Timestamptz{Time: now.UTC().Truncate(time.Microsecond), Valid: true}
	ids, err := s.q.DeleteExpiredSessions(ctx, at)
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return len(ids), nil
}

// SetUserTheme sets an account's theme preference, or clears it with "".
func (s *Store) SetUserTheme(ctx context.Context, userID int64, theme string) error {
	rows, err := s.q.SetUserTheme(ctx, postgresdb.SetUserThemeParams{Theme: nullText(theme), ID: userID})
	if err != nil {
		return fmt.Errorf("set the theme of user %d: %w", userID, err)
	}
	if rows == 0 {
		return fmt.Errorf("user %d: %w", userID, store.ErrNotFound)
	}
	return nil
}

// nowParam is now, as a PostgreSQL timestamp parameter.
func nowParam() pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Now().UTC().Truncate(time.Microsecond), Valid: true}
}
