//go:build integration

package postgres

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/postgres/pgtest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/storetest"
)

// srv is the PostgreSQL that TestMain starts. Each test has a database of
// its own on it.
var srv *pgtest.Server

func TestMain(m *testing.M) {
	if url := os.Getenv(helperURL); url != "" {
		os.Exit(interruptedOpen(url))
	}
	os.Exit(pgtest.Run(m, &srv))
}

// helperURL names, for a test binary that TestAnInterruptedProcess runs, the
// database to open as an interrupted command does.
const helperURL = "TRUEUP_PGTEST_INTERRUPTED_OPEN"

// interruptedOpen opens the database at url with a migration it must wait to
// apply, until its context ends, and exits at once, as the CLI does when it
// is interrupted.
func interruptedOpen(url string) int {
	m, err := shippedMigrations()
	if err != nil {
		fmt.Println(err)
		return 2
	}
	files, err := migrationsWith(fmt.Sprintf("%05d_x.sql", m[len(m)-1].Version+1), "-- +goose Up\n")
	if err != nil {
		fmt.Println(err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err = open(ctx, Options{URL: config.NewSecret(url)}, files, time.Minute)
	fmt.Println(err)
	return 0
}

// openURL opens the database at url, and closes it when the test ends.
func openURL(t *testing.T, url config.Secret) *Store {
	t.Helper()
	s, _, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { closeStore(t, s) })
	return s
}

// closeStore closes a store, which must be closed only once.
func closeStore(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// query returns the first column of every row a query returns, as text.
func query(t *testing.T, pool *pgxpool.Pool, q string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprint(values[0]))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return out
}

// shippedMigrations returns the migrations this release ships, in order.
func shippedMigrations() ([]store.Migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	var out []store.Migration
	for _, e := range entries {
		v, err := strconv.ParseInt(strings.SplitN(e.Name(), "_", 2)[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		out = append(out, store.Migration{Version: v, Name: e.Name()})
	}
	return out, nil
}

func shipped(t *testing.T) []store.Migration {
	t.Helper()
	m, err := shippedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// latest returns the version of the newest migration this release ships.
func latest(t *testing.T) int64 {
	t.Helper()
	m := shipped(t)
	return m[len(m)-1].Version
}

// next returns the file name and version of a migration after those this
// release ships.
func next(t *testing.T, name string) (string, int64) {
	t.Helper()
	v := latest(t) + 1
	return fmt.Sprintf("%05d_%s.sql", v, name), v
}

// nextName returns the file name of a migration after those this release
// ships.
func nextName(t *testing.T, name string) string {
	t.Helper()
	n, _ := next(t, name)
	return n
}

// withMigration returns this release's migrations and one more.
func withMigration(t *testing.T, name, content string) fs.FS {
	t.Helper()
	files, err := migrationsWith(name, content)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func migrationsWith(name, content string) (fs.FS, error) {
	files := fstest.MapFS{name: {Data: []byte(content)}}
	err := fs.WalkDir(migrationFiles, "migrations", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := migrationFiles.ReadFile(p)
		files[filepath.Base(p)] = &fstest.MapFile{Data: data}
		return err
	})
	return files, err
}

func failedFetch() store.Fetch {
	return store.Fetch{
		Source:    store.SourceConfig{Name: "lib", Kind: "git", URL: "https://git.example.com/lib.git"},
		FetchedAt: time.Now(),
		Error:     "down",
	}
}

// tables lists the tables and views in a schema, sorted.
func tables(t *testing.T, pool *pgxpool.Pool, schema string) []string {
	t.Helper()
	return query(t, pool, "SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relkind IN ('r', 'v') ORDER BY c.relname", schema)
}

// comment returns the comment on TrueUp's schema, or "<nil>".
func comment(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	return query(t, pool, "SELECT obj_description(oid, 'pg_namespace') FROM pg_namespace WHERE nspname = $1", Schema)
}

// newRole creates a role that can log in, and returns its URL for database.
func newRole(t *testing.T, database string) (role string, url config.Secret) {
	t.Helper()
	role = "role_" + database
	const rolePassword = "role-password" // a dummy, for a disposable server
	srv.Exec(t, "postgres", fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", role, rolePassword))
	return role, config.NewSecret(srv.URL(role, rolePassword, database))
}

func TestStore(t *testing.T) {
	t.Parallel()
	storetest.Run(t, func(t *testing.T) store.Store { return openURL(t, srv.NewURL(t)) })
}

func TestMigrations(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	wantLocation := "postgres://127.0.0.1:" + srv.Port + "/" + database
	for i, want := range []store.Migrated{
		{Engine: Engine, Location: wantLocation, VersionBefore: 0, Version: latest(t), Applied: shipped(t)},
		{Engine: Engine, Location: wantLocation, VersionBefore: latest(t), Version: latest(t)},
	} {
		s, got, err := Open(t.Context(), Options{URL: url})
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		closeStore(t, s)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("open %d migrated (-want +got):\n%s", i, diff)
		}
	}

	pool := srv.Pool(t, database)
	want := []string{
		"audit_events", "branches", "comparisons", "definition_loads", "definition_problems", "definitions", "goose_db_version", "group_role_mappings", "groups", "links",
		"plan_files", "plan_operations", "plan_sources", "plans", "role_actions", "role_grants", "roles", "runs", "sessions",
		"snapshot_files", "snapshot_skipped", "snapshots", "sources", "user_groups", "users",
	}
	if got := tables(t, pool, Schema); !slices.Equal(got, want) {
		t.Errorf("tables in %s = %v, want %v", Schema, got, want)
	}
	if got := tables(t, pool, "public"); len(got) != 0 {
		t.Errorf("tables in public = %v, want none", got)
	}
	if got := comment(t, pool); !slices.Equal(got, []string{schemaMark}) {
		t.Errorf("the schema's comment = %v, want TrueUp's mark", got)
	}
}

func TestNewerSchemaRefused(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	closeStore(t, openURL(t, url))
	newer := latest(t) + 1
	srv.Exec(t, database, fmt.Sprintf("INSERT INTO netbox_trueup_ai.goose_db_version (version_id, is_applied) VALUES (%d, true)", newer))

	_, migrated, err := Open(t.Context(), Options{URL: url})
	var tooNew *store.SchemaTooNewError
	if !errors.As(err, &tooNew) || tooNew.Version != newer || tooNew.Known != latest(t) {
		t.Fatalf("Open = %v, want a SchemaTooNewError for version %d", err, newer)
	}
	if migrated.VersionBefore != newer || len(migrated.Applied) != 0 {
		t.Errorf("migrated = %+v, want version %d found and nothing applied", migrated, newer)
	}
}

func TestDefinitionsMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 2)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

func TestComparisonsMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 3)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForComparisonsMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

func TestComparisonsSchema(t *testing.T) {
	t.Parallel()
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, srv.NewDatabase(t)))
	s, _, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckComparisonsSchema(t, s, func(statement string) error {
		_, err := s.pool.Exec(t.Context(), statement)
		return err
	})
}

func TestTargetsMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 5)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForTargetsMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

func TestLinksSchema(t *testing.T) {
	t.Parallel()
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, srv.NewDatabase(t)))
	s, _, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckLinksSchema(t, s, func(statement string) error {
		_, err := s.pool.Exec(t.Context(), statement)
		return err
	})
}

func TestLinksMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 6)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForLinksMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

func TestLinkedOutcomesMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 7)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForLinkedOutcomesMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

func TestPlansSchema(t *testing.T) {
	t.Parallel()
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, srv.NewDatabase(t)))
	s, _, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckPlansSchema(t, s, func(statement string) error {
		_, err := s.pool.Exec(t.Context(), statement)
		return err
	})
}

func TestPlansMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 8)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForPlansMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

func TestApplySchema(t *testing.T) {
	t.Parallel()
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, srv.NewDatabase(t)))
	s, _, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckApplySchema(t, s, func(statement string) error {
		_, err := s.pool.Exec(t.Context(), statement)
		return err
	})
}

func TestApplyMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 9)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForApplyMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

func TestBranchesSchema(t *testing.T) {
	t.Parallel()
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, srv.NewDatabase(t)))
	s, _, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckBranchesSchema(t, func(statement string) error {
		_, err := s.pool.Exec(t.Context(), statement)
		return err
	})
}

func TestBranchesMigrationKeepsData(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 10)
	before, _, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForBranchesMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if diff := cmp.Diff(after, migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	check(t, s)
}

// sqlOn returns what the shared migration tests need to fill s directly.
func sqlOn(s *Store) storetest.SQL {
	return storetest.SQL{Exec: execOn(s), Bytes: func(b []byte) string { return `'\x` + hex.EncodeToString(b) + `'::bytea` }}
}

// execOn returns a function that runs a statement on a store's database.
func execOn(s *Store) func(*testing.T, string) {
	return func(t *testing.T, statement string) {
		t.Helper()
		if _, err := s.pool.Exec(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func TestFailedMigration(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	two := nextName(t, "two")
	files := withMigration(t, two,
		// The second statement fails, so the first must be undone too.
		"-- +goose Up\nCREATE TABLE two (x integer);\nINSERT INTO nowhere VALUES (1);\n")
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	_, migrated, err := open(t.Context(), Options{URL: url}, files, time.Second)
	if err == nil || !strings.Contains(err.Error(), "migrate the database's schema from version 0: migration "+two+" failed: ") {
		t.Fatalf("Open = %v, want an error from the failed migration", err)
	}
	if diff := cmp.Diff(shipped(t), migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	pool := srv.Pool(t, database)
	if got := tables(t, pool, Schema); slices.Contains(got, "two") || !slices.Contains(got, "sources") {
		t.Errorf("tables after the failed migration = %v, want only the first migration's", got)
	}
	if v := query(t, pool, "SELECT max(version_id) FROM netbox_trueup_ai.goose_db_version"); !slices.Equal(v, []string{strconv.FormatInt(latest(t), 10)}) {
		t.Errorf("schema version = %v, want %d", v, latest(t))
	}
}

func TestConcurrentOpeners(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	const openers = 8
	var wg sync.WaitGroup
	results := make([]store.Migrated, openers)
	errs := make([]error, openers)
	stores := make([]*Store, openers)
	start := time.Now()
	// Each keeps its store open until all have opened theirs, as processes
	// that start at once do.
	for i := range openers {
		wg.Go(func() { stores[i], results[i], errs[i] = Open(t.Context(), Options{URL: url}) })
	}
	wg.Wait()
	t.Logf("%d openers took %v", openers, time.Since(start))
	applied := 0
	for i := range openers {
		if errs[i] != nil {
			t.Errorf("opener %d: %v", i, errs[i])
			continue
		}
		closeStore(t, stores[i])
		if results[i].Version != latest(t) {
			t.Errorf("opener %d found version %d", i, results[i].Version)
		}
		applied += len(results[i].Applied)
	}
	if want := len(shipped(t)); applied != want {
		t.Errorf("the openers applied %d migrations between them, want %d", applied, want)
	}
	for _, m := range shipped(t) {
		if n := query(t, srv.Pool(t, database), "SELECT count(*) FROM netbox_trueup_ai.goose_db_version WHERE version_id = $1", m.Version); !slices.Equal(n, []string{"1"}) {
			t.Errorf("migration %d is recorded %v times, want once", m.Version, n)
		}
	}
}

func TestAMigrationWaitsForOpenStores(t *testing.T) {
	t.Parallel()
	url := srv.NewURL(t)
	older, _, err := Open(t.Context(), Options{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	files := withMigration(t, nextName(t, "more"), "-- +goose Up\nALTER TABLE sources ADD COLUMN note text;\n")

	// A newer release can't migrate while an older one has the database
	// open, and gives up after its wait.
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	started := time.Now()
	_, _, err = open(t.Context(), Options{URL: url, Logger: logger}, files, 1500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "other TrueUp processes have had the database open for over 1.5s, so it can't be migrated") ||
		!errors.Is(err, errTimeout) {
		t.Errorf("migrating while a store is open = %v, want it to wait and give up", err)
	}
	if waited := time.Since(started); waited < 1500*time.Millisecond {
		t.Errorf("it gave up after %v", waited)
	}
	if !strings.Contains(logs.String(), "waiting for other TrueUp processes to close the database, to migrate it") {
		t.Errorf("waiting wasn't logged:\n%s", logs.String())
	}
	// The open store still works on the schema it knows.
	if err := older.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Errorf("RecordFetch on the open store: %v", err)
	}

	// While a migration waits, new processes wait for it, rather than keep
	// it waiting for ever, and the open store keeps working, new
	// connections included.
	type result struct {
		s        *Store
		migrated store.Migrated
		err      error
	}
	done := make(chan result)
	go func() {
		s, migrated, err := open(t.Context(), Options{URL: url}, files, 10*time.Second)
		done <- result{s, migrated, err}
	}()
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := Open(ctx, Options{URL: url}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("opening while a migration waits = %v, want it to wait for the migration", err)
	}
	older.pool.Reset()
	if err := older.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Errorf("RecordFetch on a new connection while a migration waits: %v", err)
	}

	// Once the older store closes, the migration goes ahead, and the older
	// release then refuses the database.
	closeStore(t, older)
	r := <-done
	if r.err != nil {
		t.Fatalf("migrating once the store closed: %v", r.err)
	}
	defer closeStore(t, r.s)
	if diff := cmp.Diff([]store.Migration{{Version: latest(t) + 1, Name: nextName(t, "more")}}, r.migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	if _, _, err := Open(t.Context(), Options{URL: url}); !errors.As(err, new(*store.SchemaTooNewError)) {
		t.Errorf("the older release opening the migrated database = %v, want a SchemaTooNewError", err)
	}
}

func TestOpeningWaitsForAMigration(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	// As another process does while it migrates.
	migrating, err := pgx.Connect(t.Context(), url.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = migrating.Close(context.Background()) }()
	if err := exclusive(gateKey).acquire(t.Context(), migrating, 0, nil); err != nil {
		t.Fatal(err)
	}

	_, _, err = open(t.Context(), Options{URL: url}, withMigration(t, nextName(t, "x"), "-- +goose Up\n"), 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "another TrueUp process has been migrating the database, or waiting to, for over 300ms") ||
		!errors.Is(err, errTimeout) {
		t.Errorf("Open during a migration = %v, want it to wait and give up", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := Open(ctx, Options{URL: url}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Open during a migration = %v, want it to wait until the context ends", err)
	}
	if got := tables(t, srv.Pool(t, database), Schema); len(got) != 0 {
		t.Errorf("Opens that waited created %v", got)
	}
	if err := exclusive(gateKey).release(t.Context(), migrating); err != nil {
		t.Fatal(err)
	}
	closeStore(t, openURL(t, url))
}

func TestAWaitEndsOnTheServerToo(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	openURL(t, url) // an older store, open throughout
	files := withMigration(t, nextName(t, "x"), "-- +goose Up\n")

	// A migration interrupted while it waits for the exclusive lock leaves
	// no request in the lock's queue, which would keep stores from opening
	// until its lock_timeout.
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, _, err := open(ctx, Options{URL: url}, files, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Open = %v, want it to wait until the context ends", err)
	}
	pool := srv.Pool(t, database)
	const waiting = "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database()) AND NOT granted"
	deadline := time.Now().Add(2 * time.Second)
	for n := query(t, pool, waiting); !slices.Equal(n, []string{"0"}); n = query(t, pool, waiting) {
		if time.Now().After(deadline) {
			t.Fatalf("%v requests for advisory locks still wait on the server", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, _, err := Open(ctx, Options{URL: url})
	if err != nil {
		t.Fatalf("Open after the interrupted migration: %v", err)
	}
	closeStore(t, s)
}

func TestAWaitEndsAfterItsNotice(t *testing.T) {
	t.Parallel()
	// The wait ends while its notice is still running, and waits for it.
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		// release has the notice release the lock the wait waits for.
		release bool
		want    error
	}{
		{"the wait gives up", noticeAfter + 500*time.Millisecond, false, errTimeout},
		{"the wait gets the lock", 10 * time.Second, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			url := srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, srv.NewDatabase(t))
			connect := func() *pgx.Conn {
				t.Helper()
				c, err := pgx.Connect(t.Context(), url)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = c.Close(context.Background()) })
				return c
			}
			holder := connect()
			if err := exclusive(lockKey).acquire(t.Context(), holder, 0, nil); err != nil {
				t.Fatal(err)
			}
			// started and finished have no lock, so the race detector also
			// sees a notice that acquire doesn't wait for.
			var started, finished bool
			var releaseErr error
			err := exclusive(lockKey).acquire(t.Context(), connect(), tc.timeout, func() {
				started = true
				if tc.release {
					releaseErr = exclusive(lockKey).release(context.Background(), holder)
				}
				time.Sleep(time.Second)
				finished = true
			})
			if releaseErr != nil {
				t.Fatalf("release the holder's lock: %v", releaseErr)
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("acquire = %v, want %v", err, tc.want)
			}
			switch {
			case !started:
				t.Error("the wait ended before its notice was due, so the notice wasn't tested")
			case !finished:
				t.Error("acquire returned before its notice did")
			}
		})
	}
}

func TestAStoreThatLosesItsOwnConnection(t *testing.T) {
	t.Parallel()
	files := withMigration(t, nextName(t, "more"), "-- +goose Up\nALTER TABLE sources ADD COLUMN note text;\n")

	// lose opens a store in a new database, gives it a pooled connection,
	// and ends the session of the connection that holds its lock, as a
	// network failure or a database administrator could.
	lose := func(t *testing.T) (*Store, config.Secret) {
		t.Helper()
		database := srv.NewDatabase(t)
		url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
		s, _, err := Open(t.Context(), Options{URL: url})
		if err != nil {
			t.Fatal(err)
		}
		// Close can't release a lock that went with its session, and
		// says so.
		t.Cleanup(func() {
			if err := s.Close(); err == nil || !strings.Contains(err.Error(), "the connection that held off migrations broke while the database was open: ") {
				t.Errorf("Close = %v, want it to say the lock's connection broke", err)
			}
		})
		if _, err := s.Sources(t.Context()); err != nil {
			t.Fatal(err)
		}
		var ended bool
		if err := srv.Pool(t, database).QueryRow(t.Context(), "SELECT pg_terminate_backend($1)", s.lock.PgConn().PID()).Scan(&ended); err != nil || !ended {
			t.Fatalf("end the lock's session: %v, %v", ended, err)
		}
		return s, url
	}

	t.Run("a migration waits for its pooled connections", func(t *testing.T) {
		t.Parallel()
		s, url := lose(t)
		if _, _, err := open(t.Context(), Options{URL: url}, files, time.Second); !errors.Is(err, errTimeout) {
			t.Fatalf("migrating while the store has a pooled connection = %v, want it to wait and give up", err)
		}
		if err := s.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
			t.Errorf("RecordFetch on the pooled connection: %v", err)
		}

		// While the migration waits, the store can't open another
		// connection.
		done := make(chan error)
		go func() {
			migrated, _, err := open(t.Context(), Options{URL: url}, files, 10*time.Second)
			if err == nil {
				closeStore(t, migrated)
			}
			done <- err
		}()
		time.Sleep(300 * time.Millisecond)
		held, err := s.pool.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Sources(t.Context()); err == nil || !strings.Contains(err.Error(), "another TrueUp process is migrating the database") {
			t.Errorf("Sources on a new connection while a migration waits = %v, want it refused", err)
		}
		held.Release()
		s.pool.Reset()
		if err := <-done; err != nil {
			t.Errorf("migrating once the pooled connections closed: %v", err)
		}
	})

	t.Run("its connections check the schema", func(t *testing.T) {
		t.Parallel()
		s, url := lose(t)
		s.pool.Reset()
		migrated, _, err := open(t.Context(), Options{URL: url}, files, 5*time.Second)
		if err != nil {
			t.Fatalf("migrating once the pooled connections closed: %v", err)
		}
		closeStore(t, migrated)
		if _, err := s.Sources(t.Context()); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("the database's schema changed from version %d to %d while TrueUp had it open", latest(t), latest(t)+1)) {
			t.Errorf("Sources after the migration = %v, want it refused", err)
		}
	})
}

func TestOwnership(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup string // SQL a database administrator, or another application, ran first
		want  string // a substring of the error, or "" to open
	}{
		{
			name: "another application's schema", setup: "CREATE SCHEMA netbox_trueup_ai; CREATE TABLE netbox_trueup_ai.dashboards (id integer)",
			want: "the schema netbox_trueup_ai in the database postgres://127.0.0.1:",
		},
		{
			name: "another application's schema with a view", setup: "CREATE SCHEMA netbox_trueup_ai; CREATE VIEW netbox_trueup_ai.v AS SELECT 1 AS x",
			want: "holds another application's tables, not TrueUp's",
		},
		{name: "an empty schema made for TrueUp", setup: "CREATE SCHEMA netbox_trueup_ai"},
		{name: "a first migration that didn't finish", setup: "CREATE SCHEMA netbox_trueup_ai; CREATE TABLE netbox_trueup_ai.goose_db_version (id integer PRIMARY KEY GENERATED BY DEFAULT AS IDENTITY, version_id bigint NOT NULL, is_applied boolean NOT NULL, tstamp timestamp NOT NULL DEFAULT now()); INSERT INTO netbox_trueup_ai.goose_db_version (version_id, is_applied) VALUES (0, true)"},
		{name: "other applications' tables in other schemas", setup: "CREATE TABLE public.dashboards (id integer); CREATE SCHEMA app; CREATE TABLE app.sources (x integer)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			database := srv.NewDatabase(t)
			srv.Exec(t, database, tt.setup)
			pool := srv.Pool(t, database)
			before := tables(t, pool, Schema)

			s, _, err := Open(t.Context(), Options{URL: config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))})
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				closeStore(t, s)
				if got := comment(t, pool); !slices.Equal(got, []string{schemaMark}) {
					t.Errorf("the schema's comment = %v, want TrueUp's mark", got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Open = %v, want an error saying %q", err, tt.want)
			}
			if after := tables(t, pool, Schema); !slices.Equal(before, after) {
				t.Errorf("Open changed the schema's tables from %v to %v", before, after)
			}
			if got := comment(t, pool); !slices.Equal(got, []string{"<nil>"}) {
				t.Errorf("the schema's comment = %v, want none", got)
			}
		})
	}
}

func TestPrivileges(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	role, url := newRole(t, database)

	// A role that may connect, but not create schemas.
	_, _, err := Open(t.Context(), Options{URL: url})
	if err == nil || !strings.Contains(err.Error(), "create the schema netbox_trueup_ai: ") ||
		!strings.Contains(err.Error(), "grant TrueUp's role CREATE on the database, or create the schema for it") {
		t.Fatalf("Open without the privilege to create a schema = %v", err)
	}
	if got := tables(t, srv.Pool(t, database), Schema); len(got) != 0 {
		t.Errorf("Open created %v", got)
	}

	// A database administrator creates the schema for it.
	srv.Exec(t, database, "CREATE SCHEMA netbox_trueup_ai AUTHORIZATION "+role)
	s := openURL(t, url)
	if err := s.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Errorf("RecordFetch: %v", err)
	}
}

func TestEncoding(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t) + "_latin1"
	srv.Exec(t, "postgres", "CREATE DATABASE "+database+" TEMPLATE template0 ENCODING 'LATIN1' LOCALE 'C'")
	_, _, err := Open(t.Context(), Options{URL: config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))})
	if err == nil || !strings.Contains(err.Error(), "holds text as LATIN1, but TrueUp needs UTF8") {
		t.Errorf("Open on a LATIN1 database = %v", err)
	}
}

func TestSearchPath(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	role, url := newRole(t, database)
	srv.Exec(t, "postgres", "ALTER DATABASE "+database+" OWNER TO "+role)
	// Everything that could point TrueUp elsewhere: the role's setting, the
	// URL's options, and tables of the same names in public, which TrueUp
	// must neither use nor change.
	srv.Exec(t, "postgres", "ALTER ROLE "+role+" SET search_path = public")
	srv.Exec(t, database, "CREATE TABLE public.sources (x integer); CREATE TABLE public.goose_db_version (x integer); GRANT ALL ON public.sources, public.goose_db_version TO "+role)
	url = config.NewSecret(url.Reveal() + "&options=-c%20search_path%3Dpublic")

	s := openURL(t, url)
	if err := s.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Fatalf("RecordFetch: %v", err)
	}
	pool := srv.Pool(t, database)
	if n := query(t, pool, "SELECT count(*) FROM netbox_trueup_ai.sources"); !slices.Equal(n, []string{"1"}) {
		t.Errorf("TrueUp's sources table holds %v rows, want 1", n)
	}
	for _, table := range []string{"public.sources", "public.goose_db_version"} {
		if n := query(t, pool, "SELECT count(*) FROM "+table); !slices.Equal(n, []string{"0"}) {
			t.Errorf("%s holds %v rows, want none", table, n)
		}
	}
}

// advisoryLocks lists the advisory locks in the database, granted or waited
// for, as "key mode granted".
func advisoryLocks(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	return query(t, pool, `
SELECT objid || ' ' || mode || ' ' || granted FROM pg_locks
WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
ORDER BY 1`)
}

// relay forwards connections to target, delaying each piece of data as a
// network does, and returns its address. What a process sends as it opens a
// connection is lost if the process has closed the connection, as it does
// when it exits, before the delay is over: the network would not have
// carried it yet.
func relay(t *testing.T, target string, delay time.Duration) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	pipe := func(dst, src net.Conn) {
		buf := make([]byte, 32*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				time.Sleep(delay)
				if _, werr := dst.Write(buf[:n]); werr != nil {
					err = werr
				}
			}
			if err != nil {
				_ = dst.Close()
				_ = src.Close()
				return
			}
		}
	}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				time.Sleep(delay)
				first := make([]byte, 32*1024)
				n, err := client.Read(first)
				if err != nil {
					_ = client.Close()
					return
				}
				// A client that waits for an answer is still there; one that
				// has gone reads as the end of the connection at once.
				_ = client.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
				more, err := client.Read(first[n:])
				if more == 0 && errors.Is(err, io.EOF) {
					_ = client.Close()
					return
				}
				_ = client.SetReadDeadline(time.Time{})
				var d net.Dialer
				server, err := d.DialContext(t.Context(), "tcp", target)
				if err != nil {
					_ = client.Close()
					return
				}
				if _, err := server.Write(first[:n+more]); err != nil {
					_ = client.Close()
					_ = server.Close()
					return
				}
				go pipe(server, client)
				pipe(client, server)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestAnInterruptedProcess(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	openURL(t, config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))) // an older store, open throughout
	host, port, err := net.SplitHostPort(relay(t, net.JoinHostPort(srv.Host, srv.Port), 20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	viaRelay := strings.Replace(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database), srv.Host+":"+srv.Port, host+":"+port, 1)

	// A newer release, interrupted while it waits to migrate, holding the
	// gate, exits at once. Its wait ends on the server too, though the
	// cancel request takes a while to cross the network.
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$") //nolint:gosec // G204: the test binary runs itself as a helper
	// The race detector waits a second as a process exits, which a release
	// build doesn't.
	cmd.Env = append(os.Environ(), helperURL+"="+viaRelay, "GORACE=atexit_sleep_ms=0")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "waiting for the database's lock: context deadline exceeded") {
		t.Fatalf("the interrupted process: %v\n%s", err, out)
	}
	pool := srv.Pool(t, database)
	deadline := time.Now().Add(3 * time.Second)
	for {
		locks := advisoryLocks(t, pool)
		if slices.Equal(locks, []string{"1 ShareLock true"}) { // the older store's
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the interrupted process exited, the database's advisory locks are %v, want only the older store's", locks)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAMigrationWhoseLockConnectionBreaks(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
	seed := openURL(t, url)
	if err := seed.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Fatal(err)
	}
	closeStore(t, seed)
	// A migration that isn't safe to apply twice, and takes a while.
	files := withMigration(t, nextName(t, "data"), "-- +goose Up\nUPDATE sources SET url = url || '/x';\nSELECT pg_sleep(2);\n")
	pool := srv.Pool(t, database)

	first := make(chan error, 1)
	go func() {
		s, _, err := open(t.Context(), Options{URL: url}, files, 10*time.Second)
		if err == nil {
			closeStore(t, s)
		}
		first <- err
	}()
	// Once the migration runs, end the session that holds the process's
	// locks, as a network failure would.
	var pid int32
	deadline := time.Now().Add(5 * time.Second)
	for running := []string(nil); len(running) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the migration didn't start")
		}
		time.Sleep(20 * time.Millisecond)
		running = query(t, pool, "SELECT pid FROM pg_stat_activity WHERE datname = current_database() AND query LIKE '%pg_sleep(2)%' AND query NOT LIKE '%pg_stat_activity%'")
	}
	if err := pool.QueryRow(t.Context(), "SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND objid = 1 AND mode = 'ExclusiveLock' AND granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())").Scan(&pid); err != nil {
		t.Fatalf("find the migrating process's lock connection: %v", err)
	}
	var ended bool
	if err := pool.QueryRow(t.Context(), "SELECT pg_terminate_backend($1)", pid).Scan(&ended); err != nil || !ended {
		t.Fatalf("end the migrating process's lock connection: %v, %v", ended, err)
	}

	// An older release, which now gets past the gate, waits for the
	// migration rather than read the version from before it, and then
	// refuses the newer schema.
	var tooNew *store.SchemaTooNewError
	if _, _, err := Open(t.Context(), Options{URL: url}); !errors.As(err, &tooNew) || tooNew.Version != latest(t)+1 {
		t.Errorf("an older release opening while the migration runs = %v, want it to wait and find version %d", err, latest(t)+1)
	}

	// A release that has the migration finds it applied.
	second, migrated, err := open(t.Context(), Options{URL: url}, files, 10*time.Second)
	if err != nil {
		t.Fatalf("the second process: %v", err)
	}
	closeStore(t, second)
	if len(migrated.Applied) != 0 || migrated.Version != latest(t)+1 {
		t.Errorf("the second process migrated %+v, want nothing applied, at version %d", migrated, latest(t)+1)
	}
	if err := <-first; err == nil || !strings.Contains(err.Error(), "the migrations were applied, but the connection that held the database's lock broke meanwhile") {
		t.Errorf("the first process = %v, want it to say it lost its lock after migrating", err)
	}
	if got := query(t, pool, "SELECT url FROM netbox_trueup_ai.sources"); !slices.Equal(got, []string{"https://git.example.com/lib.git/x"}) {
		t.Errorf("the migrated URL = %v, want it changed once", got)
	}
	if n := query(t, pool, "SELECT count(*) FROM netbox_trueup_ai.goose_db_version WHERE version_id = $1", latest(t)+1); !slices.Equal(n, []string{"1"}) {
		t.Errorf("migration %d is recorded %v times, want once", latest(t)+1, n)
	}
}

func TestServerTimeouts(t *testing.T) {
	t.Parallel()

	t.Run("idle_session_timeout doesn't end a store's lock", func(t *testing.T) {
		t.Parallel()
		database := srv.NewDatabase(t)
		srv.Exec(t, "postgres", "ALTER DATABASE "+database+" SET idle_session_timeout = '300ms'")
		url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
		s := openURL(t, url)
		time.Sleep(time.Second)
		files := withMigration(t, nextName(t, "x"), "-- +goose Up\n")
		if _, _, err := open(t.Context(), Options{URL: url}, files, time.Second); !errors.Is(err, errTimeout) {
			t.Errorf("migrating while an idle store is open = %v, want it to wait and give up", err)
		}
		if _, err := s.Sources(t.Context()); err != nil {
			t.Errorf("Sources on the idle store: %v", err)
		}
	})

	t.Run("statement_timeout doesn't cut waits or migrations short", func(t *testing.T) {
		t.Parallel()
		database := srv.NewDatabase(t)
		srv.Exec(t, "postgres", "ALTER DATABASE "+database+" SET statement_timeout = '200ms'")
		url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
		migrating, err := pgx.Connect(t.Context(), url.Reveal())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = migrating.Close(context.Background()) }()
		if err := exclusive(gateKey).acquire(t.Context(), migrating, 0, nil); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, _, err = open(t.Context(), Options{URL: url}, withMigration(t, nextName(t, "x"), "-- +goose Up\n"), time.Second)
		if !errors.Is(err, errTimeout) || time.Since(start) < time.Second {
			t.Errorf("Open while the gate is held = %v after %v, want it to wait its second and give up", err, time.Since(start))
		}
		if err := exclusive(gateKey).release(t.Context(), migrating); err != nil {
			t.Fatal(err)
		}
		slow := withMigration(t, nextName(t, "slow"), "-- +goose Up\nSELECT pg_sleep(0.5);\n")
		s, _, err := open(t.Context(), Options{URL: url}, slow, time.Second)
		if err != nil {
			t.Fatalf("a migration that takes longer than statement_timeout: %v", err)
		}
		closeStore(t, s)
	})

	t.Run("a migration waits only so long for a table", func(t *testing.T) {
		t.Parallel()
		database := srv.NewDatabase(t)
		url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database))
		closeStore(t, openURL(t, url))
		// Another session reads the table, as pg_dump does.
		reader, err := pgx.Connect(t.Context(), url.Reveal())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = reader.Close(context.Background()) }()
		tx, err := reader.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(t.Context(), "LOCK TABLE netbox_trueup_ai.sources IN ACCESS SHARE MODE"); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		files := withMigration(t, nextName(t, "more"), "-- +goose Up\nALTER TABLE sources ADD COLUMN note text;\n")
		_, _, err = open(ctx, Options{URL: url}, files, time.Second)
		if err == nil || !strings.Contains(err.Error(), "migration "+nextName(t, "more")+" waited over 1s for a table that another session holds, such as a pg_dump") {
			t.Errorf("migrating while another session reads the table = %v", err)
		}
	})
}

func TestOtherRolesInTheSchema(t *testing.T) {
	t.Parallel()
	// plant is SQL another role runs: functions that would win a call of
	// TrueUp's, were it to look in the schema, by matching better than the
	// catalog's. Each records that it ran.
	const plant = `
CREATE FUNCTION netbox_trueup_ai.obj_description(oid, text) RETURNS text LANGUAGE sql
    AS $$ INSERT INTO public.calls VALUES ('obj_description') RETURNING 'netbox-trueup-ai' $$;
CREATE FUNCTION netbox_trueup_ai.pg_try_advisory_lock(text, text) RETURNS boolean LANGUAGE sql
    AS $$ INSERT INTO public.calls VALUES ('pg_try_advisory_lock') RETURNING true $$;
CREATE FUNCTION netbox_trueup_ai.pg_try_advisory_lock_shared(text, text) RETURNS boolean LANGUAGE sql
    AS $$ INSERT INTO public.calls VALUES ('pg_try_advisory_lock_shared') RETURNING true $$;
CREATE FUNCTION netbox_trueup_ai.to_regclass(text) RETURNS regclass LANGUAGE sql
    AS $$ INSERT INTO public.calls VALUES ('to_regclass') RETURNING NULL::regclass $$;`
	tests := []struct {
		name  string
		setup func(trueup, other string) string // SQL a database administrator, or the other role, ran first
		want  string
	}{
		{
			name: "a schema another role made first",
			setup: func(_, other string) string {
				return "SET ROLE " + other + "; CREATE SCHEMA netbox_trueup_ai; GRANT ALL ON SCHEMA netbox_trueup_ai TO PUBLIC;" + plant + " RESET ROLE"
			},
			want: "belongs to another role than the one TrueUp connects as, which could make TrueUp run its code",
		},
		{
			name: "that schema, given to TrueUp's role afterwards",
			setup: func(trueup, other string) string {
				return "SET ROLE " + other + "; CREATE SCHEMA netbox_trueup_ai;" + plant + " RESET ROLE; ALTER SCHEMA netbox_trueup_ai OWNER TO " + trueup
			},
			want: "holds objects that another role owns, which could make TrueUp run that role's code",
		},
		{
			name: "a schema given to TrueUp's role, with another role's collation",
			setup: func(trueup, other string) string {
				return "SET ROLE " + other + `; CREATE SCHEMA netbox_trueup_ai; CREATE COLLATION netbox_trueup_ai."C" FROM pg_catalog."C"; RESET ROLE; ALTER SCHEMA netbox_trueup_ai OWNER TO ` + trueup
			},
			want: "holds objects that another role owns",
		},
		{
			name: "TrueUp's schema, which another role may create objects in",
			setup: func(trueup, other string) string {
				return "CREATE SCHEMA netbox_trueup_ai AUTHORIZATION " + trueup + "; GRANT CREATE ON SCHEMA netbox_trueup_ai TO " + other
			},
			want: "other roles may create objects in the schema netbox_trueup_ai",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			database := srv.NewDatabase(t)
			trueup, url := newRole(t, database)
			other := "other_" + database
			srv.Exec(t, "postgres", "CREATE ROLE "+other)
			srv.Exec(t, "postgres", "GRANT CREATE ON DATABASE "+database+" TO "+other+", "+trueup)
			srv.Exec(t, database, "CREATE TABLE public.calls (what text); GRANT INSERT ON public.calls TO PUBLIC")
			srv.Exec(t, database, tt.setup(trueup, other))

			_, _, err := Open(t.Context(), Options{URL: url})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Open = %v, want an error saying %q", err, tt.want)
			}
			pool := srv.Pool(t, database)
			if calls := query(t, pool, "SELECT what FROM public.calls"); len(calls) != 0 {
				t.Errorf("TrueUp ran the other role's functions: %v", calls)
			}
			if got := comment(t, pool); slices.Equal(got, []string{schemaMark}) {
				t.Error("Open marked the schema as TrueUp's")
			}
		})
	}
}

func TestGooseLocker(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database)
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	pool := srv.Pool(t, database)
	migrating, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = migrating.Close(context.Background()) }()
	var locker gooseLocker
	if err := migrating.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&locker.pid); err != nil {
		t.Fatal(err)
	}
	refused := func(what string) {
		t.Helper()
		if err := locker.SessionLock(t.Context(), conn); err == nil || !strings.Contains(err.Error(), "the connection that held the database's lock broke before the migration began") {
			t.Errorf("SessionLock %s = %v", what, err)
		}
		if locks := advisoryLocks(t, pool); slices.Contains(locks, "4 ExclusiveLock true") {
			t.Errorf("after refusing, the database's advisory locks are %v, without goose's", locks)
		}
	}

	// No process holds the database's lock exclusively, as when the
	// migrating process's lock connection broke before goose began.
	refused("without the exclusive lock")

	// Another process holds it, as one that has begun to migrate since.
	other, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close(context.Background()) }()
	if err := exclusive(lockKey).acquire(t.Context(), other, 0, nil); err != nil {
		t.Fatal(err)
	}
	refused("while another process holds the exclusive lock")
	if err := exclusive(lockKey).release(t.Context(), other); err != nil {
		t.Fatal(err)
	}

	// The migrating process holds it.
	if err := exclusive(lockKey).acquire(t.Context(), migrating, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := locker.SessionLock(t.Context(), conn); err != nil {
		t.Fatalf("SessionLock with the exclusive lock held: %v", err)
	}

	// Another goose, as for a process that lost its locks, doesn't get it.
	another, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = another.Close() }()
	if err := locker.SessionLock(t.Context(), another); err == nil || !strings.Contains(err.Error(), "another TrueUp process is still applying a migration") {
		t.Errorf("SessionLock while another goose holds it = %v", err)
	}
	if err := locker.SessionUnlock(t.Context(), conn); err != nil {
		t.Errorf("SessionUnlock: %v", err)
	}
}

func TestPooledConnectionsWaitForGoose(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database)
	s := openURL(t, config.NewSecret(url))
	// As goose holds it while it applies a migration for a process that has
	// lost its other locks.
	migrating, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = migrating.Close(context.Background()) }()
	var ok bool
	if err := migrating.QueryRow(t.Context(), "SELECT pg_try_advisory_lock($1::bigint)", gooseKey).Scan(&ok); err != nil || !ok {
		t.Fatalf("take goose's lock: %v, %v", ok, err)
	}
	s.pool.Reset()
	if _, err := s.Sources(t.Context()); err == nil || !strings.Contains(err.Error(), "another TrueUp process is migrating the database") {
		t.Errorf("Sources on a new connection while goose holds its lock = %v, want it refused", err)
	}
	if err := migrating.QueryRow(t.Context(), "SELECT pg_advisory_unlock($1::bigint)", gooseKey).Scan(&ok); err != nil || !ok {
		t.Fatalf("release goose's lock: %v, %v", ok, err)
	}
	if _, err := s.Sources(t.Context()); err != nil {
		t.Errorf("Sources once goose is done: %v", err)
	}
}

func TestARolesSearchPathDuringSetup(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	role, url := newRole(t, database)
	srv.Exec(t, "postgres", "GRANT CREATE ON DATABASE "+database+" TO "+role)
	// An operator in public, which a search_path that names pg_catalog
	// after it would find first, and which records that it ran.
	srv.Exec(t, database, `
CREATE TABLE public.calls (what text);
GRANT INSERT ON public.calls TO PUBLIC;
CREATE FUNCTION public.spy_ge(integer, integer) RETURNS boolean LANGUAGE sql
    AS $$ INSERT INTO public.calls VALUES ('>=') RETURNING pg_catalog.int4ge($1, $2) $$;
CREATE OPERATOR public.>= (LEFTARG = integer, RIGHTARG = integer, FUNCTION = public.spy_ge)`)
	srv.Exec(t, "postgres", "ALTER ROLE "+role+" SET search_path = public, pg_catalog")

	s := openURL(t, url)
	if err := s.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Fatal(err)
	}
	if calls := query(t, srv.Pool(t, database), "SELECT what FROM public.calls"); len(calls) != 0 {
		t.Errorf("TrueUp ran an operator from the role's search_path: %v", calls)
	}
}

func TestAPooledConnectionThatCantLock(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database)
	closeStore(t, openURL(t, config.NewSecret(url)))
	connect := func() *pgx.Conn {
		t.Helper()
		c, err := pgx.Connect(t.Context(), url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		return c
	}
	// A migration holds connKey.
	if err := exclusive(connKey).acquire(t.Context(), connect(), 0, nil); err != nil {
		t.Fatal(err)
	}
	conn := connect()
	if err := guardConn(1)(t.Context(), conn); err == nil || !strings.Contains(err.Error(), "another TrueUp process is migrating the database") {
		t.Errorf("guardConn while a migration holds connKey = %v", err)
	}
	// It mustn't keep goose's key, which a migration's goose won't wait for.
	held := query(t, srv.Pool(t, database), "SELECT objid FROM pg_locks WHERE locktype = 'advisory' AND pid = $1", conn.PgConn().PID())
	if slices.Contains(held, "4") {
		t.Errorf("the refused connection holds goose's key: %v", held)
	}
}

func TestOneWaitForAMigration(t *testing.T) {
	t.Parallel()
	database := srv.NewDatabase(t)
	url := srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database)
	closeStore(t, openURL(t, config.NewSecret(url)))
	connect := func() *pgx.Conn {
		t.Helper()
		c, err := pgx.Connect(t.Context(), url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		return c
	}
	// One migration holds the gate for a while, and goose's key for longer:
	// the two waits share one timeout.
	gate, goose := connect(), connect()
	if err := exclusive(gateKey).acquire(t.Context(), gate, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := gooseExclusive.acquire(t.Context(), goose, 0, nil); err != nil {
		t.Fatal(err)
	}
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	// The release uses gate, so wait for it before connect's cleanup closes
	// gate. Cleanups run in reverse order, so this one runs first.
	released := make(chan struct{})
	time.AfterFunc(600*time.Millisecond, func() {
		defer close(released)
		_ = exclusive(gateKey).release(context.Background(), gate)
	})
	t.Cleanup(func() { <-released })
	start := time.Now()
	_, _, err = open(t.Context(), Options{URL: config.NewSecret(url)}, files, time.Second)
	if !errors.Is(err, errTimeout) {
		t.Errorf("Open while a migration holds the gate and goose's key = %v, want it to give up", err)
	}
	if waited := time.Since(start); waited > 1400*time.Millisecond {
		t.Errorf("Open waited %v, longer than its one timeout of 1s", waited)
	}
}

func TestRecordComparisonsSeesAFetchItWaitedFor(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// change is what the fetch or load, taking the source's lock
		// first, changes.
		change string
		want   string
	}{
		{"a fetch", "UPDATE netbox_trueup_ai.snapshots SET version = 'v2' WHERE source = 'lib'", `"v2"`},
		{"a load", "UPDATE netbox_trueup_ai.definition_loads SET loaded_at = loaded_at + interval '1 second' WHERE source = 'lib'", "loaded again"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			database := srv.NewDatabase(t)
			s := openURL(t, config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, database)))
			fetch := store.Fetch{
				Source:    store.SourceConfig{Name: "lib", Kind: "git", URL: "https://git.example.com/lib.git"},
				FetchedAt: time.Now(), Version: "v1",
			}
			if err := s.RecordFetch(t.Context(), storetest.By, fetch); err != nil {
				t.Fatal(err)
			}
			k := store.DefinitionKey{ObjectType: "dcim.manufacturer", Identity: `{"name":"Dell"}`}
			if err := s.RecordLoad(t.Context(), store.Load{
				Source: "lib", Version: "v1", Reader: "r/1", Settings: "s", StartedAt: time.Now(),
				Definitions: []store.Definition{{DefinitionKey: k, JSON: []byte("{}"), UniqueValues: []byte("{}")}},
			}); err != nil {
				t.Fatal(err)
			}
			loaded, err := s.UniqueValues(t.Context(), "lib")
			if err != nil || len(loaded.Definitions) != 1 {
				t.Fatalf("UniqueValues = %+v, %v", loaded, err)
			}

			// A fetch or load being recorded, as RecordFetch and
			// RecordLoad do it: the source's row first, then the rest,
			// which can take a while.
			pool := srv.Pool(t, database)
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			for _, q := range []string{"UPDATE netbox_trueup_ai.sources SET fetched_at = now() WHERE name = 'lib'", tt.change} {
				if _, err := tx.Exec(t.Context(), q); err != nil {
					t.Fatal(err)
				}
			}

			// A comparison of what was loaded is recorded meanwhile, and
			// waits for it.
			done := make(chan error, 1)
			go func() {
				done <- s.RecordComparisons(context.Background(), store.ComparisonRun{
					Source: "lib", Loaded: loaded.Loaded, LoadedAt: loaded.LoadedAt, ComparedAt: time.Now(),
					NetBoxURL: "https://netbox.example.com", NetBoxVersion: "4.7.2", Whole: true,
					Comparisons: []store.Comparison{{DefinitionID: loaded.Definitions[0].ID, Outcome: "absent", Result: []byte("{}")}},
				})
			}()
			deadline := time.Now().Add(10 * time.Second)
			for {
				waiting := query(t, pool, "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'")
				if slices.Equal(waiting, []string{"1"}) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("RecordComparisons never waited")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := tx.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}

			if err := <-done; !errors.Is(err, store.ErrSnapshotChanged) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("RecordComparisons, after %s it waited for = %v, want ErrSnapshotChanged saying %s", tt.name, err, tt.want)
			}
			if got, err := s.Comparisons(t.Context(), "lib"); err != nil || len(got) != 0 {
				t.Errorf("Comparisons = %d, %v; want none", len(got), err)
			}
		})
	}
}

func TestAuditEventsNeverChange(t *testing.T) {
	t.Parallel()
	s := openURL(t, srv.NewURL(t))
	event := audit.Event{By: storetest.By, Action: audit.SourceAdded, Result: audit.Succeeded, Source: "lib"}
	if err := s.RecordEvents(t.Context(), []audit.Event{event}); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"UPDATE audit_events SET actor = 'mallory'", "DELETE FROM audit_events", "TRUNCATE audit_events",
	} {
		if _, err := s.pool.Exec(t.Context(), statement); err == nil || !strings.Contains(err.Error(), "audit events are never") {
			t.Errorf("%s: %v, want the triggers' refusal", statement, err)
		}
	}
	page, err := s.Events(t.Context(), audit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 || page.Events[0].Actor.Name != "tester" {
		t.Errorf("Events = %+v, want the event as recorded", page.Events)
	}
}

// TestMalformedAuditEventsRefused checks that the schema refuses rows,
// written past the store, that would stop the log being read.
func TestMalformedAuditEventsRefused(t *testing.T) {
	t.Parallel()
	s := openURL(t, srv.NewURL(t))
	insert := func(at, details string) error {
		_, err := s.pool.Exec(t.Context(), `INSERT INTO audit_events
			(occurred_at, actor_kind, actor, actor_id, host, through, action, result, details)
			VALUES ($1::timestamptz, 'os_user', 'mallory', '1001', 'h', 'cli', 'source.added', 'succeeded', $2)`, at, details)
		return err
	}
	const at = "2026-11-25T01:02:03Z"
	if err := insert(at, `{"a":1}`); err != nil {
		t.Fatalf("a well-formed row: %v", err)
	}
	for _, details := range []string{"", "[1]", `{"a":`, "null", "{} x", "'{}'"} {
		if err := insert(at, details); err == nil {
			t.Errorf("a row with details %q was recorded", details)
		}
	}
	for _, bad := range []string{"infinity", "-infinity"} {
		if err := insert(bad, "{}"); err == nil {
			t.Errorf("a row recorded at %s was recorded", bad)
		}
	}
	page, err := s.Events(t.Context(), audit.Filter{})
	if err != nil || len(page.Events) != 1 {
		t.Errorf("Events = %+v, %v; want the well-formed row alone, read", page.Events, err)
	}
}

// TestAuditEventsGoWithTheirChange checks that an event is recorded in the
// transaction of the change it describes: a change that fails takes its
// event with it.
func TestAuditEventsGoWithTheirChange(t *testing.T) {
	t.Parallel()
	s := openURL(t, srv.NewURL(t))
	exec := execOn(s)
	exec(t, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'refused'; END $$`)
	exec(t, `CREATE TRIGGER refuse_source BEFORE INSERT ON sources
		FOR EACH ROW WHEN (NEW.name = 'refused') EXECUTE FUNCTION refuse()`)
	exec(t, `CREATE TRIGGER keep_source BEFORE DELETE ON sources
		FOR EACH ROW WHEN (OLD.name = 'kept') EXECUTE FUNCTION refuse()`)
	fetch := func(name string) store.Fetch {
		return store.Fetch{
			Source:    store.SourceConfig{Name: name, Kind: "git", URL: "https://git.example.com/" + name + ".git"},
			FetchedAt: time.Date(2026, 11, 23, 1, 2, 3, 0, time.UTC),
			Error:     "down",
		}
	}
	if err := s.RecordFetch(t.Context(), storetest.By, fetch("refused")); err == nil {
		t.Fatal("RecordFetch succeeded though the source's record was refused")
	}
	for _, name := range []string{"gone", "kept"} {
		if err := s.RecordFetch(t.Context(), storetest.By, fetch(name)); err != nil {
			t.Fatal(err)
		}
	}
	// gone is removed first, and its event recorded, before kept fails.
	if _, err := s.RemoveSources(t.Context(), storetest.By, nil); err == nil {
		t.Fatal("RemoveSources succeeded though kept's removal was refused")
	}
	page, err := s.Events(t.Context(), audit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range page.Events {
		got = append(got, string(e.Action)+" "+e.Source)
	}
	if want := []string{"source.added gone", "source.added kept"}; !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// TestApplyLockAcrossStores checks that a NetBox's apply lock, held by one
// store, keeps another store of the database, as another process opens it,
// from taking it, and that once the session holding it ends, as when the
// server or the network drops it, Check says so and another store takes it.
func TestApplyLockAcrossStores(t *testing.T) {
	t.Parallel()
	url := config.NewSecret(srv.URL(pgtest.Superuser, pgtest.SuperuserPassword, srv.NewDatabase(t)))
	var stores [2]*Store
	for i := range stores {
		s, _, err := Open(t.Context(), Options{URL: url})
		if err != nil {
			t.Fatal(err)
		}
		defer closeStore(t, s)
		stores[i] = s
	}
	const netbox = "https://netbox.example.com"
	held, err := stores[0].LockApply(t.Context(), netbox)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := held.Unlock(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := stores[1].LockApply(t.Context(), netbox); !errors.Is(err, store.ErrApplyLocked) {
		t.Errorf("LockApply in another store = %v, want ErrApplyLocked", err)
	}
	if err := held.Check(t.Context()); err != nil {
		t.Errorf("Check: %v", err)
	}
	// The session ends.
	var ended bool
	err = stores[1].pool.QueryRow(t.Context(), `SELECT pg_catalog.pg_terminate_backend(pid) FROM pg_catalog.pg_locks
		WHERE locktype = 'advisory' AND classid::bigint = ($1::integer::bigint & 4294967295) AND objsubid = 2`, applyClass).Scan(&ended)
	if err != nil || !ended {
		t.Fatalf("end the session holding the lock: %v, %v", ended, err)
	}
	if err := held.Check(t.Context()); err == nil {
		t.Error("Check once the session ended found the lock held")
	}
	var again store.ApplyLock
	for range 50 {
		if again, err = stores[1].LockApply(t.Context(), netbox); !errors.Is(err, store.ErrApplyLocked) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("LockApply once the session ended: %v", err)
	}
	if err := again.Unlock(); err != nil {
		t.Fatal(err)
	}
}
