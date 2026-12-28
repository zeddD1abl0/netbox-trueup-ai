package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"
	sqlitedriver "modernc.org/sqlite"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/filelock"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/storetest"
)

// openNew opens a new database in a directory of the test's own, and
// closes it when the test ends.
func openNew(t *testing.T) *Store {
	t.Helper()
	s, _, err := Open(t.Context(), Options{Path: filepath.Join(t.TempDir(), "trueup.db")})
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

// rawDB opens the database at dbPath as no release of TrueUp would: without
// its checks or its lock, to look at the database or change it.
func rawDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	connector, err := sqlitedriver.NewConnector(dsn(dbPath, "rw"))
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// openForeign opens a database file as another program would, with the
// driver's defaults.
func openForeign(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// query returns the first column of every row a query returns, as text.
func query(t *testing.T, db *sql.DB, q string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// withMigration returns this release's migrations and one more.
// shipped returns the migrations this release ships, in order.
func shipped(t *testing.T) []store.Migration {
	t.Helper()
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Migration
	for _, e := range entries {
		v, err := strconv.ParseInt(strings.SplitN(e.Name(), "_", 2)[0], 10, 64)
		if err != nil {
			t.Fatalf("migration %s: %v", e.Name(), err)
		}
		out = append(out, store.Migration{Version: v, Name: e.Name()})
	}
	return out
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

func withMigration(t *testing.T, name, content string) fs.FS {
	t.Helper()
	files := fstest.MapFS{name: {Data: []byte(content)}}
	err := fs.WalkDir(migrationFiles, "migrations", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := migrationFiles.ReadFile(p)
		files[filepath.Base(p)] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func failedFetch() store.Fetch {
	return store.Fetch{
		Source:    store.SourceConfig{Name: "lib", Kind: "git", URL: "https://git.example.com/lib.git"},
		FetchedAt: time.Now(),
		Error:     "down",
	}
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStore(t *testing.T) {
	t.Parallel()
	storetest.Run(t, func(t *testing.T) store.Store {
		return openNew(t)
	})
}

func TestMigrations(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := store.Migrated{
		Engine: "sqlite", Location: dbPath, VersionBefore: 0, Version: latest(t),
		Applied: shipped(t),
	}
	if diff := cmp.Diff(want, migrated); diff != "" {
		t.Errorf("opening a new database (-want +got):\n%s", diff)
	}
	tables := query(t, s.db, "SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name")
	wantTables := []string{
		"audit_events", "branches", "comparisons", "definition_loads", "definition_problems", "definitions", "goose_db_version", "group_role_mappings", "groups", "links",
		"plan_files", "plan_operations", "plan_sources", "plans", "role_actions", "role_grants", "roles", "runs", "sessions",
		"snapshot_files", "snapshot_skipped", "snapshots", "sources", "sqlite_sequence", "user_groups", "users",
	}
	if diff := cmp.Diff(wantTables, tables); diff != "" {
		t.Errorf("tables (-want +got):\n%s", diff)
	}
	if id := query(t, s.db, "PRAGMA application_id"); !slices.Equal(id, []string{"1414681936"}) {
		t.Errorf("application_id = %v, want TrueUp's", id)
	}
	closeStore(t, s)

	// Opening it again applies nothing.
	again, migrated, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	closeStore(t, again)
	want.VersionBefore, want.Applied = latest(t), nil
	if diff := cmp.Diff(want, migrated); diff != "" {
		t.Errorf("opening it again (-want +got):\n%s", diff)
	}
}

func TestDefinitionsMigrationKeepsData(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 2)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 3)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForComparisonsMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	s, _, err := Open(t.Context(), Options{Path: filepath.Join(t.TempDir(), "trueup.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckComparisonsSchema(t, s, func(statement string) error {
		_, err := s.db.ExecContext(t.Context(), statement)
		return err
	})
}

func TestTargetsMigrationKeepsData(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 5)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForTargetsMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	s, _, err := Open(t.Context(), Options{Path: filepath.Join(t.TempDir(), "trueup.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckLinksSchema(t, s, func(statement string) error {
		_, err := s.db.ExecContext(t.Context(), statement)
		return err
	})
}

func TestLinksMigrationKeepsData(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 6)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForLinksMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 7)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForLinkedOutcomesMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	s, _, err := Open(t.Context(), Options{Path: filepath.Join(t.TempDir(), "trueup.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckPlansSchema(t, s, func(statement string) error {
		_, err := s.db.ExecContext(t.Context(), statement)
		return err
	})
}

func TestPlansMigrationKeepsData(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 8)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForPlansMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	s, _, err := Open(t.Context(), Options{Path: filepath.Join(t.TempDir(), "trueup.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckApplySchema(t, s, func(statement string) error {
		_, err := s.db.ExecContext(t.Context(), statement)
		return err
	})
}

func TestApplyMigrationKeepsData(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 9)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForApplyMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	s, _, err := Open(t.Context(), Options{Path: filepath.Join(t.TempDir(), "trueup.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	storetest.CheckBranchesSchema(t, func(statement string) error {
		_, err := s.db.ExecContext(t.Context(), statement)
		return err
	})
}

func TestBranchesMigrationKeepsData(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	files, after := storetest.MigrationsUpTo(t, migrationFiles, 10)
	before, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	check := storetest.FillForBranchesMigration(t, before, sqlOn(before))
	closeStore(t, before)
	s, migrated, err := Open(t.Context(), Options{Path: dbPath})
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
	return storetest.SQL{Exec: execOn(s), Bytes: func(b []byte) string { return "X'" + hex.EncodeToString(b) + "'" }}
}

// execOn returns a function that runs a statement on a store's database.
func execOn(s *Store) func(*testing.T, string) {
	return func(t *testing.T, statement string) {
		t.Helper()
		if _, err := s.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func TestNewerSchemaRefused(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	s, _, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	closeStore(t, s)
	db := rawDB(t, dbPath)
	newer := latest(t) + 1
	if _, err := db.ExecContext(t.Context(), "INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)", newer); err != nil {
		t.Fatal(err)
	}

	_, _, err = Open(t.Context(), Options{Path: dbPath})
	var tooNew *store.SchemaTooNewError
	if !errors.As(err, &tooNew) || tooNew.Version != newer || tooNew.Known != latest(t) {
		t.Fatalf("Open = %v, want a SchemaTooNewError for version %d against %d", err, newer, latest(t))
	}
	if v := query(t, db, "SELECT MAX(version_id) FROM goose_db_version"); !slices.Equal(v, []string{strconv.FormatInt(newer, 10)}) {
		t.Errorf("the schema's version after refusing = %v, want it left at %d", v, newer)
	}
}

func TestFailedMigration(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	name, _ := next(t, "two")
	files := withMigration(t, name,
		// The second statement fails, so the first must be undone too.
		"-- +goose Up\nCREATE TABLE two (x INTEGER) STRICT;\nINSERT INTO nowhere VALUES (1);\n")
	_, migrated, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err == nil || !strings.Contains(err.Error(), "migrate the database's schema from version 0: migration "+name+" failed: ") {
		t.Fatalf("Open = %v, want an error from the failed migration", err)
	}
	if diff := cmp.Diff(shipped(t), migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	db := rawDB(t, dbPath)
	if tables := query(t, db, "SELECT name FROM sqlite_schema WHERE name IN ('sources', 'two')"); !slices.Equal(tables, []string{"sources"}) {
		t.Errorf("tables after the failed migration = %v, want only the first migration's", tables)
	}
	if v := query(t, db, "SELECT MAX(version_id) FROM goose_db_version"); !slices.Equal(v, []string{strconv.FormatInt(latest(t), 10)}) {
		t.Errorf("schema version = %v, want %d", v, latest(t))
	}
}

func TestConcurrentOpeners(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "new", "trueup.db")
	const openers = 8
	var wg sync.WaitGroup
	results := make([]store.Migrated, openers)
	errs := make([]error, openers)
	stores := make([]*Store, openers)
	start := time.Now()
	// Each keeps its store open until all have opened theirs, as processes
	// that start at once do.
	for i := range openers {
		wg.Go(func() { stores[i], results[i], errs[i] = Open(t.Context(), Options{Path: dbPath}) })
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
		if n := query(t, rawDB(t, dbPath), fmt.Sprintf("SELECT COUNT(*) FROM goose_db_version WHERE version_id = %d", m.Version)); !slices.Equal(n, []string{"1"}) {
			t.Errorf("migration %d is recorded %v times, want once", m.Version, n)
		}
	}
}

// TestOwnerCheckedDuringTheFirstMigration checks a new database's owner over
// and over while another opener migrates it, as processes that start at once
// do. Read apart, the file's application ID could be read before the first
// migration commits and its tables after, which looks like another
// application's database.
func TestOwnerCheckedDuringTheFirstMigration(t *testing.T) {
	t.Parallel()
	for range 20 {
		dbPath := filepath.Join(t.TempDir(), "trueup.db")
		if err := createFile(t.Context(), dbPath, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
		var migrated atomic.Bool
		checked := make(chan error, 1)
		go func() {
			for {
				done := migrated.Load()
				if err := checkOwner(t.Context(), dbPath); err != nil || done {
					checked <- err
					return
				}
			}
		}()
		s, _, err := Open(t.Context(), Options{Path: dbPath})
		migrated.Store(true)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		closeStore(t, s)
		if err := <-checked; err != nil {
			t.Fatalf("checkOwner during the first migration: %v", err)
		}
	}
}

func TestAMigrationWaitsForOpenStores(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	older, _, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	more, version := next(t, "more")
	files := withMigration(t, more, "-- +goose Up\nALTER TABLE sources ADD COLUMN note TEXT;\n")

	// A newer release can't migrate while an older one has the database
	// open, and gives up after its wait.
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	started := time.Now()
	_, _, err = open(t.Context(), Options{Path: dbPath, Logger: logger}, files, 1500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "other TrueUp processes have had the database open for over 1.5s, so it can't be migrated") ||
		!errors.Is(err, filelock.ErrTimeout) {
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
	// it waiting for ever.
	type result struct {
		s        *Store
		migrated store.Migrated
		err      error
	}
	done := make(chan result)
	go func() {
		s, migrated, err := open(t.Context(), Options{Path: dbPath}, files, 10*time.Second)
		done <- result{s, migrated, err}
	}()
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := Open(ctx, Options{Path: dbPath}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("opening while a migration waits = %v, want it to wait for the migration", err)
	}

	// Once the older store closes, the migration goes ahead, and the older
	// release then refuses the database.
	closeStore(t, older)
	r := <-done
	if r.err != nil {
		t.Fatalf("migrating once the store closed: %v", r.err)
	}
	defer closeStore(t, r.s)
	if diff := cmp.Diff([]store.Migration{{Version: version, Name: more}}, r.migrated.Applied); diff != "" {
		t.Errorf("applied (-want +got):\n%s", diff)
	}
	if _, _, err := Open(t.Context(), Options{Path: dbPath}); !errors.As(err, new(*store.SchemaTooNewError)) {
		t.Errorf("the older release opening the migrated database = %v, want a SchemaTooNewError", err)
	}
}

func TestOpeningWaitsForAMigration(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	if err := createFile(t.Context(), dbPath, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	// As another process does while it migrates.
	migrating, err := filelock.Exclusive(t.Context(), dbPath+gateSuffix, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := next(t, "x")
	_, _, err = open(t.Context(), Options{Path: dbPath}, withMigration(t, name, "-- +goose Up\n"), 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "another TrueUp process has been migrating the database, or waiting to, for over 300ms") ||
		!errors.Is(err, filelock.ErrTimeout) {
		t.Errorf("Open during a migration = %v, want it to wait and give up", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := Open(ctx, Options{Path: dbPath}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Open during a migration = %v, want it to wait until the context ends", err)
	}
	if err := migrating.Unlock(); err != nil {
		t.Fatal(err)
	}
	s, _, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatalf("Open once the migration is over: %v", err)
	}
	closeStore(t, s)
}

func TestFileModes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows doesn't use Unix file modes")
	}
	dir := filepath.Join(t.TempDir(), "data")
	dbPath := filepath.Join(dir, "trueup.db")
	s, _, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	if err := s.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Fatal(err)
	}
	// While the store is open, SQLite keeps the -wal and -shm files.
	want := map[string]os.FileMode{dir: 0o700 | os.ModeDir, dbPath: 0o600, dbPath + "-wal": 0o600, dbPath + "-shm": 0o600, dbPath + lockSuffix: 0o600}
	for p, mode := range want {
		info, err := os.Stat(p)
		if err != nil {
			t.Errorf("stat %s: %v", p, err)
			continue
		}
		if info.Mode() != mode {
			t.Errorf("%s has mode %v, want %v", filepath.Base(p), info.Mode(), mode)
		}
	}
}

func TestExistingFiles(t *testing.T) {
	t.Parallel()

	// foreign returns a database another program made, as SQLite makes
	// them: in its default rollback journal mode.
	foreign := func(t *testing.T, stmts ...string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "other.db")
		db := openForeign(t, p)
		for _, q := range stmts {
			if _, err := db.ExecContext(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}

	tests := []struct {
		name string
		path func(t *testing.T) string
		want string // a substring of the error, or "" to open
	}{
		{name: "an empty file", path: func(t *testing.T) string { return writeFile(t, "") }},
		{name: "a database TrueUp began but didn't migrate", path: func(t *testing.T) string {
			return foreign(t, "CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))",
				"INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)")
		}},
		{name: "another application's database", path: func(t *testing.T) string { return foreign(t, "CREATE TABLE dashboards (id INTEGER)") }, want: "holds another application's database, not TrueUp's"},
		{name: "another application's marked database", path: func(t *testing.T) string { return foreign(t, "PRAGMA application_id = 42") }, want: "holds another application's database, not TrueUp's"},
		{name: "a directory", path: func(t *testing.T) string { return t.TempDir() }, want: "isn't a file"},
		{name: "a relative path", path: func(*testing.T) string { return "trueup.db" }, want: "must be absolute"},
		{name: "a file that isn't a database", path: func(t *testing.T) string {
			return writeFile(t, strings.Repeat("not a database, but more than a header's worth of text, to be sure of it", 20))
		}, want: "file is not a database"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _, err := Open(t.Context(), Options{Path: tt.path(t)})
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				closeStore(t, s)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Open = %v, want an error saying %q", err, tt.want)
			}
		})
	}

	t.Run("another application's WAL database is left as it was", func(t *testing.T) {
		t.Parallel()
		// As a program that crashed leaves it: with writes still in its WAL,
		// which an open that can write would recover, and checkpoint into the
		// file when it closes.
		dir := t.TempDir()
		db := openForeign(t, filepath.Join(dir, "running.db"))
		db.SetMaxOpenConns(1)
		for _, q := range []string{"PRAGMA journal_mode = WAL", "PRAGMA wal_autocheckpoint = 0", "CREATE TABLE dashboards (id INTEGER)", "INSERT INTO dashboards VALUES (1)"} {
			if _, err := db.ExecContext(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		other := filepath.Join(dir, "crashed.db")
		files := map[string][]byte{}
		for _, suffix := range []string{"", "-wal"} {
			data, err := os.ReadFile(filepath.Join(dir, "running.db"+suffix)) //nolint:gosec // G304: a file in the test's own directory
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(other+suffix, data, 0o600); err != nil { //nolint:gosec // G703: a file in the test's own directory
				t.Fatal(err)
			}
			files[suffix] = data
		}
		if len(files["-wal"]) == 0 {
			t.Fatal("the WAL holds nothing to recover")
		}

		if _, _, err := Open(t.Context(), Options{Path: other}); err == nil || !strings.Contains(err.Error(), "holds another application's database") {
			t.Fatalf("Open = %v, want the database refused", err)
		}
		for suffix, want := range files {
			if got, err := os.ReadFile(other + suffix); err != nil || !bytes.Equal(got, want) { //nolint:gosec // G304: a file in the test's own directory
				t.Errorf("the other application's file %q changed: %v", "crashed.db"+suffix, err)
			}
		}
	})

	t.Run("another application's database is left as it was", func(t *testing.T) {
		t.Parallel()
		other := foreign(t, "CREATE TABLE dashboards (id INTEGER)")
		if _, _, err := Open(t.Context(), Options{Path: other}); err == nil {
			t.Fatal("Open of another application's database succeeded")
		}
		db := openForeign(t, other)
		if mode := query(t, db, "PRAGMA journal_mode"); !slices.Equal(mode, []string{"delete"}) {
			t.Errorf("the other database's journal mode = %v, want it left at delete", mode)
		}
		if tables := query(t, db, "SELECT name FROM sqlite_schema ORDER BY name"); !slices.Equal(tables, []string{"dashboards"}) {
			t.Errorf("the other database's tables = %v, want only its own", tables)
		}
	})
}

func TestWorldReadableWarning(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows doesn't use Unix file modes")
	}
	dbPath := writeFile(t, "")
	if err := os.Chmod(dbPath, 0o644); err != nil { //nolint:gosec // G302: the mode the test warns about
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s, _, err := Open(t.Context(), Options{Path: dbPath, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeStore(t, s)
	if !strings.Contains(logs.String(), "every user on this host can read the database file") {
		t.Errorf("no warning about the file's mode:\n%s", logs.String())
	}
	if info, err := os.Stat(dbPath); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("the file's mode changed: %v, %v", info.Mode(), err)
	}
}

func TestPathsThatNeedEscaping(t *testing.T) {
	t.Parallel()
	name := "a dir?x=1#frag%41&mode=ro"
	if runtime.GOOS == "windows" {
		name = "a dir#frag%41&mode=ro" // no ? on Windows
	}
	dir := filepath.Join(t.TempDir(), name)
	dbPath := filepath.Join(dir, "trueup.db")
	s, _, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatalf("open a database whose path holds URI syntax: %v", err)
	}
	if err := s.RecordFetch(t.Context(), storetest.By, failedFetch()); err != nil {
		t.Fatal(err)
	}
	closeStore(t, s)
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Errorf("the database's parent holds %v, want only %q", entries, name)
	}
	if info, err := os.Stat(dbPath); err != nil || info.Size() == 0 {
		t.Errorf("the database file at %s: %v, %v", dbPath, info, err)
	}
}

func TestConnectionSettings(t *testing.T) {
	t.Parallel()
	s := openNew(t)
	// Each connection in the pool gets the settings, not just the first.
	var conns []*sql.Conn
	for range 3 {
		conn, err := s.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	want := map[string]string{"journal_mode": "wal", "foreign_keys": "1", "synchronous": "2", "busy_timeout": "30000"}
	for i, conn := range conns {
		for pragma, value := range want {
			var got string
			if err := conn.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil {
				t.Fatalf("PRAGMA %s: %v", pragma, err)
			}
			if got != value {
				t.Errorf("connection %d: %s = %s, want %s", i, pragma, got, value)
			}
		}
		_ = conn.Close()
	}

	// Foreign keys hold.
	_, err := s.db.ExecContext(t.Context(),
		"INSERT INTO snapshots (source, url, version, ref, fetched_at) VALUES ('nowhere', '', 'v1', '', '2026-10-26T00:00:00.000000Z')")
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("a snapshot of an unknown source = %v, want a foreign key error", err)
	}
	// So does the time format.
	_, err = s.db.ExecContext(t.Context(),
		"INSERT INTO sources (name, kind, url, ref, fetched_at) VALUES ('lib', 'git', '', '', '2026-10-26 00:00:00')")
	if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Errorf("a time in another format = %v, want a check error", err)
	}
}

func TestBrokenForeignKeysRefusedOnEveryOpen(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	s, _, err := Open(t.Context(), Options{Path: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	closeStore(t, s)
	// Another program, or a migration, with foreign keys off.
	conn, err := rawDB(t, dbPath).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"PRAGMA foreign_keys = OFF",
		"INSERT INTO snapshot_files (source, path, size, digest) VALUES ('nowhere', 'a.yaml', 1, 'sha256:" + strings.Repeat("0", 64) + "')",
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	_ = conn.Close()
	for i := range 2 {
		if _, _, err := Open(t.Context(), Options{Path: dbPath}); err == nil || !strings.Contains(err.Error(), "the database holds 1 rows that break foreign keys, in table snapshot_files") {
			t.Errorf("open %d = %v, want the broken row refused", i, err)
		}
	}
}

func TestAMigrationsSettingsDontOutliveIt(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	keysOff, _ := next(t, "keys_off")
	files := withMigration(t, keysOff, "-- +goose NO TRANSACTION\n-- +goose Up\nPRAGMA foreign_keys = OFF;\n")
	s, _, err := open(t.Context(), Options{Path: dbPath}, files, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	for range 3 {
		_, err := s.db.ExecContext(t.Context(),
			"INSERT INTO snapshots (source, url, version, ref, fetched_at) VALUES ('nowhere', '', 'v1', '', '2026-10-26T00:00:00.000000Z')")
		if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			t.Fatalf("after a migration that turned foreign keys off, an orphan = %v, want a foreign key error", err)
		}
	}
}

func TestAuditEventsNeverChange(t *testing.T) {
	t.Parallel()
	s := openNew(t)
	event := audit.Event{By: storetest.By, Action: audit.SourceAdded, Result: audit.Succeeded, Source: "lib"}
	if err := s.RecordEvents(t.Context(), []audit.Event{event}); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{"UPDATE audit_events SET actor = 'mallory'", "DELETE FROM audit_events"} {
		if _, err := s.db.ExecContext(t.Context(), statement); err == nil || !strings.Contains(err.Error(), "audit events are never") {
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
	s := openNew(t)
	insert := func(details string) error {
		_, err := s.db.ExecContext(t.Context(), `INSERT INTO audit_events
			(occurred_at, actor_kind, actor, actor_id, host, through, action, result, details)
			VALUES ('2026-11-25T01:02:03.000000Z', 'os_user', 'mallory', '1001', 'h', 'cli', 'source.added', 'succeeded', ?)`, details)
		return err
	}
	if err := insert(`{"a":1}`); err != nil {
		t.Fatalf("a well-formed row: %v", err)
	}
	for _, details := range []string{"", "[1]", `{"a":`, "null", "{} x", "'{}'"} {
		if err := insert(details); err == nil {
			t.Errorf("a row with details %q was recorded", details)
		}
	}
}

// TestAuditEventsGoWithTheirChange checks that an event is recorded in the
// transaction of the change it describes: a change that fails takes its
// event with it.
func TestAuditEventsGoWithTheirChange(t *testing.T) {
	t.Parallel()
	s := openNew(t)
	exec := execOn(s)
	exec(t, `CREATE TRIGGER refuse_source BEFORE INSERT ON sources WHEN NEW.name = 'refused'
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	exec(t, `CREATE TRIGGER keep_source BEFORE DELETE ON sources WHEN OLD.name = 'kept'
		BEGIN SELECT RAISE(ABORT, 'kept'); END`)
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
// from taking it, and that the file left beside the database is its owner's.
func TestApplyLockAcrossStores(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "trueup.db")
	var stores [2]*Store
	for i := range stores {
		s, _, err := Open(t.Context(), Options{Path: dbPath})
		if err != nil {
			t.Fatal(err)
		}
		defer closeStore(t, s)
		stores[i] = s
	}
	const url = "https://netbox.example.com"
	held, err := stores[0].LockApply(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stores[1].LockApply(t.Context(), url); !errors.Is(err, store.ErrApplyLocked) {
		t.Errorf("LockApply in another store = %v, want ErrApplyLocked", err)
	}
	info, err := os.Stat(dbPath + fmt.Sprintf(applyLockSuffix, store.ApplyLockKey(url)))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the apply lock's file has mode %v, not 0600", info.Mode().Perm())
	}
	if err := held.Unlock(); err != nil {
		t.Fatal(err)
	}
	again, err := stores[1].LockApply(t.Context(), url)
	if err != nil {
		t.Fatalf("LockApply once the other unlocked: %v", err)
	}
	if err := again.Unlock(); err != nil {
		t.Fatal(err)
	}
}
