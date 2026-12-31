package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/postgres/postgresdb"
)

// Roles, their grants, and groups with their role mappings
// (docs/adr/0049-custom-roles-and-permissions.md). The commands that
// revoke a role lock its user's row while they check the last-
// administrator guard, so that two commands can't take the admin action
// from the last two holders between them.

// ListRoles returns every role, built-in and custom, sorted by name,
// each with its actions and grant counts.
func (s *Store) ListRoles(ctx context.Context) ([]store.Role, error) {
	rows, err := s.q.ListRoles(ctx)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	roles := make([]store.Role, 0, len(rows))
	for _, r := range rows {
		actions, err := s.q.ListRoleActions(ctx, r.ID)
		if err != nil {
			return nil, fmt.Errorf("list role %s's actions: %w", r.Name, err)
		}
		users, err := s.q.CountRoleUserGrants(ctx, r.Name)
		if err != nil {
			return nil, fmt.Errorf("count the grants of role %s: %w", r.Name, err)
		}
		groups, err := s.q.CountRoleGroupMappings(ctx, r.Name)
		if err != nil {
			return nil, fmt.Errorf("count the mappings of role %s: %w", r.Name, err)
		}
		role := store.Role{
			Name: r.Name, Description: r.Description, IsSystem: r.IsSystem,
			Actions:        store.EffectiveActions(actions),
			UserGrantCount: int(users), GroupGrantCount: int(groups),
		}
		if role.CreatedAt, err = readTime(r.CreatedAt); err != nil {
			return nil, fmt.Errorf("list role %s: created_at: %w", r.Name, err)
		}
		if role.UpdatedAt, err = readTime(r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("list role %s: updated_at: %w", r.Name, err)
		}
		roles = append(roles, role)
	}
	return roles, nil
}

// CreateRole records a custom role, its action set and its event, in one
// transaction.
func (s *Store) CreateRole(ctx context.Context, by audit.By, c store.RoleCreate) (store.Role, error) {
	actions, err := roleSpec(c.Name, c.Description, c.Actions)
	if err != nil {
		return store.Role{}, fmt.Errorf("create role %q: %w", c.Name, err)
	}
	names := store.ActionNames(actions)
	event, err := store.RoleCreatedEvent(by, c.Name, c.Description, names)
	if err != nil {
		return store.Role{}, fmt.Errorf("create role %q: %w", c.Name, err)
	}
	now := nowParam()
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		_, err := q.GetRoleByName(ctx, c.Name)
		switch {
		case err == nil:
			return fmt.Errorf("role %q: already recorded", c.Name)
		case errors.Is(err, pgx.ErrNoRows):
			// Locking a row that isn't there still takes the key,
			// so a racing create waits rather than racing.
		default:
			return fmt.Errorf("read role %q: %w", c.Name, err)
		}
		id, err := q.InsertRole(ctx, postgresdb.InsertRoleParams{
			Name: c.Name, Description: c.Description, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return fmt.Errorf("record role %q: %w", c.Name, err)
		}
		for _, a := range actions {
			if err := q.InsertRoleAction(ctx, postgresdb.InsertRoleActionParams{RoleID: id, Action: string(a)}); err != nil {
				return fmt.Errorf("grant %s to role %q: %w", a, c.Name, err)
			}
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return store.Role{}, fmt.Errorf("create role %q: %w", c.Name, err)
	}
	return store.Role{
		Name: c.Name, Description: c.Description, Actions: names,
		CreatedAt: now.Time, UpdatedAt: now.Time,
	}, nil
}

// UpdateRole sets a custom role's description and replaces its action
// set, and records it, in one transaction, unless removing the admin
// action would leave TrueUp without an enabled holder of it.
func (s *Store) UpdateRole(ctx context.Context, by audit.By, name, description string, actionNames []string, allowLastAdmin bool) (store.Role, error) {
	actions, err := roleSpec(name, description, actionNames)
	if err != nil {
		return store.Role{}, fmt.Errorf("update role %q: %w", name, err)
	}
	names := store.ActionNames(actions)
	event, err := store.RoleUpdatedEvent(by, name, description, names)
	if err != nil {
		return store.Role{}, fmt.Errorf("update role %q: %w", name, err)
	}
	now := nowParam()
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		r, err := q.GetRoleByName(ctx, name)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("role %q: %w", name, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read role %q: %w", name, err)
		}
		if r.IsSystem {
			return fmt.Errorf("role %q: %w", name, store.ErrSystemRole)
		}
		before, err := q.CountEnabledAdmins(ctx)
		if err != nil {
			return fmt.Errorf("count the enabled administrators: %w", err)
		}
		if _, err := q.UpdateRole(ctx, postgresdb.UpdateRoleParams{
			ID: r.ID, Description: description, UpdatedAt: now,
		}); err != nil {
			return fmt.Errorf("update role %q: %w", name, err)
		}
		if err := q.DeleteRoleActions(ctx, r.ID); err != nil {
			return fmt.Errorf("clear role %q's actions: %w", name, err)
		}
		for _, a := range actions {
			if err := q.InsertRoleAction(ctx, postgresdb.InsertRoleActionParams{RoleID: r.ID, Action: string(a)}); err != nil {
				return fmt.Errorf("grant %s to role %q: %w", a, name, err)
			}
		}
		if err := checkAdminRemains(ctx, q, before, allowLastAdmin); err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return store.Role{}, fmt.Errorf("update role %q: %w", name, err)
	}
	return store.Role{
		Name: name, Description: description, Actions: names,
		UpdatedAt: now.Time,
	}, nil
}

// DeleteRole deletes a custom role, its action set and records it, in
// one transaction; a role still granted or mapped is left alone.
func (s *Store) DeleteRole(ctx context.Context, by audit.By, name string) error {
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		r, err := q.GetRoleByName(ctx, name)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("role %q: %w", name, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read role %q: %w", name, err)
		}
		if r.IsSystem {
			return fmt.Errorf("role %q: %w", name, store.ErrSystemRole)
		}
		users, err := q.CountRoleUserGrants(ctx, name)
		if err != nil {
			return fmt.Errorf("count the grants of role %q: %w", name, err)
		}
		groups, err := q.CountRoleGroupMappings(ctx, name)
		if err != nil {
			return fmt.Errorf("count the mappings of role %q: %w", name, err)
		}
		if users > 0 || groups > 0 {
			return fmt.Errorf("role %q: %w", name, store.ErrRoleInUse)
		}
		actions, err := q.ListRoleActions(ctx, r.ID)
		if err != nil {
			return fmt.Errorf("read role %q's actions: %w", name, err)
		}
		if _, err := q.DeleteRole(ctx, r.ID); err != nil {
			return fmt.Errorf("delete role %q: %w", name, err)
		}
		event, err := store.RoleDeletedEvent(by, name, store.EffectiveActions(actions))
		if err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("delete role %q: %w", name, err)
	}
	return nil
}

// GrantUserRole grants a recorded role to a user and records it, in one
// transaction.
func (s *Store) GrantUserRole(ctx context.Context, by audit.By, username, role string) error {
	event, err := store.RoleGrantedEvent(by, username, role)
	if err != nil {
		return fmt.Errorf("grant role %q to %q: %w", role, username, err)
	}
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		u, err := q.LockUserByName(ctx, username)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("user %q: %w", username, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read user %q: %w", username, err)
		}
		if _, err := q.GetRoleByName(ctx, role); errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("role %q: %w", role, store.ErrNotFound)
		} else if err != nil {
			return fmt.Errorf("read role %q: %w", role, err)
		}
		roles, err := q.ListRoleGrants(ctx, u.ID)
		if err != nil {
			return fmt.Errorf("read %s's roles: %w", username, err)
		}
		for _, r := range roles {
			if r == role {
				return fmt.Errorf("user %q: already holds role %q", username, role)
			}
		}
		if err := q.InsertRoleGrant(ctx, postgresdb.InsertRoleGrantParams{UserID: u.ID, Role: role}); err != nil {
			return fmt.Errorf("grant role %q to %q: %w", role, username, err)
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("grant role %q to %q: %w", role, username, err)
	}
	return nil
}

// RevokeUserRole takes a role from a user and records it, in one
// transaction, unless it would leave TrueUp without an enabled holder of
// the admin action.
func (s *Store) RevokeUserRole(ctx context.Context, by audit.By, username, role string, allowLastAdmin bool) error {
	event, err := store.RoleRevokedEvent(by, username, role)
	if err != nil {
		return fmt.Errorf("revoke role %q of %q: %w", role, username, err)
	}
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		u, err := q.LockUserByName(ctx, username)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("user %q: %w", username, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read user %q: %w", username, err)
		}
		n, err := q.DeleteRoleGrant(ctx, postgresdb.DeleteRoleGrantParams{UserID: u.ID, Role: role})
		if err != nil {
			return fmt.Errorf("revoke role %q of %q: %w", role, username, err)
		}
		if n == 0 {
			return fmt.Errorf("user %q: does not hold role %q: %w", username, role, store.ErrNotFound)
		}
		if err := checkLastAdminRevoke(ctx, q, u.ID, u.DisabledAt.Valid, role, allowLastAdmin); err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("revoke role %q of %q: %w", role, username, err)
	}
	return nil
}

// checkLastAdminRevoke fails with an error wrapping store.ErrLastAdmin
// if revoking role from user ID takes the admin action from TrueUp's
// only enabled holder of it and the caller hasn't allowed that. The
// grant is already deleted when it is called, inside the same
// transaction, so the counts read what the user would keep. The caller
// holds the user's row lock.
func checkLastAdminRevoke(ctx context.Context, q *postgresdb.Queries, id int64, disabled bool, role string, allowLastAdmin bool) error {
	if allowLastAdmin || disabled {
		return nil
	}
	grants, err := q.RoleGrantsAdmin(ctx, role)
	if err != nil {
		return fmt.Errorf("read role %q's actions: %w", role, err)
	}
	if grants == 0 {
		return nil
	}
	kept, err := q.CountUserAdminGrantsExceptRole(ctx, postgresdb.CountUserAdminGrantsExceptRoleParams{UserID: id, Name: role})
	if err != nil {
		return fmt.Errorf("count %d's other admin grants: %w", id, err)
	}
	if kept > 0 {
		return nil
	}
	m, err := q.CountEnabledAdminsExcept(ctx, id)
	if err != nil {
		return fmt.Errorf("count the other enabled administrators: %w", err)
	}
	if m == 0 {
		return fmt.Errorf("%w: grant another administrator's role first", store.ErrLastAdmin)
	}
	return nil
}

// ListGroups returns every group, sorted by name, each with its mapped
// roles.
func (s *Store) ListGroups(ctx context.Context) ([]store.Group, error) {
	rows, err := s.q.ListGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	groups := make([]store.Group, 0, len(rows))
	for _, g := range rows {
		roles, err := s.q.ListGroupRoleMappings(ctx, g.ID)
		if err != nil {
			return nil, fmt.Errorf("list group %s's roles: %w", g.Name, err)
		}
		if roles == nil {
			roles = []string{}
		}
		group := store.Group{Name: g.Name, Source: g.Source, Roles: roles}
		if group.CreatedAt, err = readTime(g.CreatedAt); err != nil {
			return nil, fmt.Errorf("list group %s: created_at: %w", g.Name, err)
		}
		groups = append(groups, group)
	}
	return groups, nil
}

// CreateGroup records a local group and its event, in one transaction.
func (s *Store) CreateGroup(ctx context.Context, by audit.By, name string) (store.Group, error) {
	if !store.ValidRoleName(name) {
		return store.Group{}, fmt.Errorf("create group: %w", store.ErrInvalidRoleName)
	}
	event, err := store.GroupAddedEvent(by, name, "local")
	if err != nil {
		return store.Group{}, fmt.Errorf("create group %q: %w", name, err)
	}
	now := nowParam()
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		if _, err := q.GetGroupByNameAndSource(ctx, postgresdb.GetGroupByNameAndSourceParams{Name: name, Source: "local"}); err == nil {
			return fmt.Errorf("group %q: already recorded", name)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read group %q: %w", name, err)
		}
		if _, err := q.InsertGroup(ctx, postgresdb.InsertGroupParams{
			Name: name, CreatedAt: now,
		}); err != nil {
			return fmt.Errorf("record group %q: %w", name, err)
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return store.Group{}, fmt.Errorf("create group %q: %w", name, err)
	}
	return store.Group{Name: name, Source: "local", Roles: []string{}, CreatedAt: now.Time}, nil
}

// DeleteGroup deletes a group, its role mappings and its memberships, and
// records it, in one transaction, unless it would leave TrueUp without an
// enabled holder of the admin action.
func (s *Store) DeleteGroup(ctx context.Context, by audit.By, source, name string, allowLastAdmin bool) error {
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		g, err := q.GetGroupByNameAndSource(ctx, postgresdb.GetGroupByNameAndSourceParams{Name: name, Source: source})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("group %q (%s): %w", name, source, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read group %q (%s): %w", name, source, err)
		}
		roles, err := q.ListGroupRoleMappings(ctx, g.ID)
		if err != nil {
			return fmt.Errorf("read group %q's roles: %w", name, err)
		}
		before, err := q.CountEnabledAdmins(ctx)
		if err != nil {
			return fmt.Errorf("count the enabled administrators: %w", err)
		}
		if _, err := q.DeleteGroup(ctx, g.ID); err != nil {
			return fmt.Errorf("delete group %q: %w", name, err)
		}
		if err := checkAdminRemains(ctx, q, before, allowLastAdmin); err != nil {
			return err
		}
		event, err := store.GroupRemovedEvent(by, name, roles)
		if err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("delete group %q (%s): %w", name, source, err)
	}
	return nil
}

// GrantGroupRole maps a recorded role to a group and records it, in one
// transaction.
func (s *Store) GrantGroupRole(ctx context.Context, by audit.By, source, name, role string) error {
	event, err := store.GroupRoleGrantedEvent(by, name, role)
	if err != nil {
		return fmt.Errorf("map role %q to group %q: %w", role, name, err)
	}
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		g, err := q.GetGroupByNameAndSource(ctx, postgresdb.GetGroupByNameAndSourceParams{Name: name, Source: source})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("group %q (%s): %w", name, source, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read group %q (%s): %w", name, source, err)
		}
		if _, err := q.GetRoleByName(ctx, role); errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("role %q: %w", role, store.ErrNotFound)
		} else if err != nil {
			return fmt.Errorf("read role %q: %w", role, err)
		}
		mapped, err := q.ListGroupRoleMappings(ctx, g.ID)
		if err != nil {
			return fmt.Errorf("read group %q's roles: %w", name, err)
		}
		for _, r := range mapped {
			if r == role {
				return fmt.Errorf("group %q: already maps role %q", name, role)
			}
		}
		if err := q.InsertGroupRoleMapping(ctx, postgresdb.InsertGroupRoleMappingParams{GroupID: g.ID, Role: role}); err != nil {
			return fmt.Errorf("map role %q to group %q: %w", role, name, err)
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("map role %q to group %q (%s): %w", role, name, source, err)
	}
	return nil
}

// RevokeGroupRole unmaps a role from a group and records it, in one
// transaction, unless it would leave TrueUp without an enabled holder of
// the admin action.
func (s *Store) RevokeGroupRole(ctx context.Context, by audit.By, source, name, role string, allowLastAdmin bool) error {
	event, err := store.GroupRoleRevokedEvent(by, name, role)
	if err != nil {
		return fmt.Errorf("unmap role %q from group %q: %w", role, name, err)
	}
	err = s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		g, err := q.GetGroupByNameAndSource(ctx, postgresdb.GetGroupByNameAndSourceParams{Name: name, Source: source})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("group %q (%s): %w", name, source, store.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("read group %q (%s): %w", name, source, err)
		}
		before, err := q.CountEnabledAdmins(ctx)
		if err != nil {
			return fmt.Errorf("count the enabled administrators: %w", err)
		}
		n, err := q.DeleteGroupRoleMapping(ctx, postgresdb.DeleteGroupRoleMappingParams{GroupID: g.ID, Role: role})
		if err != nil {
			return fmt.Errorf("unmap role %q from group %q: %w", role, name, err)
		}
		if n == 0 {
			return fmt.Errorf("group %q: does not map role %q: %w", name, role, store.ErrNotFound)
		}
		if err := checkAdminRemains(ctx, q, before, allowLastAdmin); err != nil {
			return err
		}
		return insertEvents(ctx, q, []audit.Event{event})
	})
	if err != nil {
		return fmt.Errorf("unmap role %q from group %q (%s): %w", role, name, source, err)
	}
	return nil
}

// checkAdminRemains fails with an error wrapping store.ErrLastAdmin if a
// change took TrueUp from at least one enabled holder of the admin action
// to none, and the caller hasn't allowed that. before is the count before
// the change; it is called after the change, inside the same transaction,
// so a refusal rolls the change back.
func checkAdminRemains(ctx context.Context, q *postgresdb.Queries, before int64, allowLastAdmin bool) error {
	if allowLastAdmin || before == 0 {
		return nil
	}
	after, err := q.CountEnabledAdmins(ctx)
	if err != nil {
		return fmt.Errorf("count the enabled administrators: %w", err)
	}
	if after == 0 {
		return fmt.Errorf("%w: grant another administrator's role first", store.ErrLastAdmin)
	}
	return nil
}

// roleSpec checks a role's name, description and action names as the
// store takes them.
func roleSpec(name, description string, actionNames []string) ([]policy.Action, error) {
	switch {
	case !store.ValidRoleName(name):
		return nil, store.ErrInvalidRoleName
	case len(description) > store.MaxRoleDescription:
		return nil, fmt.Errorf("a description of %d characters: use at most %d", len(description), store.MaxRoleDescription)
	}
	return store.NormalizeActions(actionNames)
}
