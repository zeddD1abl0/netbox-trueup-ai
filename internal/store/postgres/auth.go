package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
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

// Users returns every account, sorted by username, each with its roles,
// and no password hash.
func (s *Store) Users(ctx context.Context) ([]store.User, error) {
	rows, err := s.q.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", withoutUser(err))
	}
	users := make([]store.User, 0, len(rows))
	for _, r := range rows {
		roles, err := s.q.ListRoleGrants(ctx, r.ID)
		if err != nil {
			return nil, fmt.Errorf("list user %s's roles: %w", r.Username, err)
		}
		u := store.User{ID: r.ID, Username: r.Username, Kind: r.Kind, Roles: roles, Theme: r.Theme.String}
		if u.CreatedAt, err = readTime(r.CreatedAt); err != nil {
			return nil, fmt.Errorf("list user %s: created_at: %w", r.Username, err)
		}
		if r.DisabledAt.Valid {
			if u.DisabledAt, err = readTime(r.DisabledAt); err != nil {
				return nil, fmt.Errorf("list user %s: disabled_at: %w", r.Username, err)
			}
			u.Disabled = true
		}
		if r.LastSignInAt.Valid {
			if u.LastSignInAt, err = readTime(r.LastSignInAt); err != nil {
				return nil, fmt.Errorf("list user %s: last_sign_in_at: %w", r.Username, err)
			}
		}
		users = append(users, u)
	}
	return users, nil
}

// UserByName returns an account with its roles and its password hash.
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
	u := store.User{
		ID: row.ID, Username: row.Username, Kind: row.Kind,
		PasswordHash: row.PasswordHash.String, Theme: row.Theme.String,
	}
	if u.CreatedAt, err = readTime(row.CreatedAt); err != nil {
		return store.User{}, fmt.Errorf("read user %q: created_at: %w", username, err)
	}
	if row.DisabledAt.Valid {
		if u.DisabledAt, err = readTime(row.DisabledAt); err != nil {
			return store.User{}, fmt.Errorf("read user %q: disabled_at: %w", username, err)
		}
		u.Disabled = true
	}
	if row.LastSignInAt.Valid {
		if u.LastSignInAt, err = readTime(row.LastSignInAt); err != nil {
			return store.User{}, fmt.Errorf("read user %q: last_sign_in_at: %w", username, err)
		}
	}
	roles, err := s.q.ListRoleGrants(ctx, row.ID)
	if err != nil {
		return store.User{}, fmt.Errorf("read user %q's roles: %w", username, err)
	}
	if roles == nil {
		roles = []string{}
	}
	u.Roles = roles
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
		event := audit.Event{
			By: audit.By{
				Actor:         audit.Actor{Kind: audit.WebUser, Name: u.Username, ID: strconv.FormatInt(u.ID, 10)},
				Through:       audit.Web,
				AuthMethod:    in.AuthMethod,
				ClientAddress: in.ClientAddress,
			},
			Action: audit.AuthSignedIn, Result: audit.Succeeded,
			Details: json.RawMessage("{}"),
		}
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
