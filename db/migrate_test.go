package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func migration(up, down string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("-- +goose Up\n" + up + "\n-- +goose Down\n" + down + "\n")}
}

// scoped gives the test a schema of its own and a connection string that uses it.
func scoped(t *testing.T) (dsn string, conn *sql.DB) {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	conn, e := sql.Open("pgx", base)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { conn.Close() })
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "mig_" + hex.EncodeToString(b)
	if _, e = conn.Exec("CREATE SCHEMA " + schema); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _, _ = conn.Exec("DROP SCHEMA " + schema + " CASCADE") })
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	dsn = base + sep + "search_path=" + schema
	// The checks run through a connection that sees the same schema as the migrations.
	inside, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { inside.Close() })
	return dsn, inside
}

// A migration numbered below one already applied is run when it arrives, not refused, so two branches
// that took the same number do not block each other's deploys.
func TestMigrateAppliesALowerNumberThatArrivedLate(t *testing.T) {
	dsn, conn := scoped(t)
	ctx := context.Background()
	files := fstest.MapFS{
		"00001_a.sql": migration("CREATE TABLE a(id int);", "DROP TABLE a;"),
		"00003_c.sql": migration("CREATE TABLE c(id int);", "DROP TABLE c;"),
	}
	if e := migrate(ctx, dsn, files); e != nil {
		t.Fatal(e)
	}
	// What was on the server: 1 and 3. Now 2 turns up, with 4.
	files["00002_b.sql"] = migration("CREATE TABLE b(id int);", "DROP TABLE b;")
	files["00004_d.sql"] = migration("CREATE TABLE d(id int);", "DROP TABLE d;")
	if e := migrate(ctx, dsn, files); e != nil {
		t.Fatalf("a late migration blocked the deploy: %v", e)
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		var n int
		if e := conn.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_name=$1 AND table_schema=current_schema()`, name).Scan(&n); e != nil || n != 1 {
			t.Errorf("table %s: %d, %v", name, n, e)
		}
	}
	// The late one is applied first, then the new one; nothing runs twice.
	if e := migrate(ctx, dsn, files); e != nil {
		t.Fatalf("a second run: %v", e)
	}
	rows, e := conn.Query(`SELECT version_id FROM goose_db_version ORDER BY id`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var v int
		_ = rows.Scan(&v)
		got = append(got, string(rune('0'+v)))
	}
	if strings.Join(got, "") != "013"+"24" {
		t.Errorf("applied in the order %v", got)
	}
}

// The shipped migrations apply to an empty database, in order, without a hitch.
func TestShippedMigrationsApplyToAnEmptyDatabase(t *testing.T) {
	dsn, conn := scoped(t)
	if e := Migrate(context.Background(), dsn); e != nil {
		t.Fatal(e)
	}
	var n int
	if e := conn.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_name='users' AND column_name IN ('granted_role','email_verified') AND table_schema=current_schema()`).Scan(&n); e != nil || n != 2 {
		t.Fatalf("the latest migrations did not run: %d, %v", n, e)
	}
	if e := conn.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_name='tool_sets' AND column_name='spec' AND table_schema=current_schema()`).Scan(&n); e != nil || n != 0 {
		t.Fatalf("a tool set keeps no document: %d, %v", n, e)
	}
	var described string
	if e := conn.QueryRow(`SELECT description FROM roles WHERE name='reader' AND builtin`).Scan(&described); e != nil || !strings.Contains(described, "Drones policy") {
		t.Fatalf("the ready-made roles say what holds now: %q, %v", described, e)
	}
}

// Roles replace the lists of groups kept as settings and the groups a policy named for itself. A server that
// had them keeps what each group could do: the lists become roles with console access, and each policy becomes
// a role that gives it to its groups.
func TestRolesMigrationKeepsWhatGroupsHad(t *testing.T) {
	dsn, conn := scoped(t)
	ctx := context.Background()
	all := migrationsFS()
	before := fstest.MapFS{}
	entries, e := fs.ReadDir(all, ".")
	if e != nil {
		t.Fatal(e)
	}
	for _, en := range entries {
		if en.Name() < "00021" {
			b, e := fs.ReadFile(all, en.Name())
			if e != nil {
				t.Fatal(e)
			}
			before[en.Name()] = &fstest.MapFile{Data: b}
		}
	}
	if e := migrate(ctx, dsn, before); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{
		`INSERT INTO settings(key, value) VALUES ('owner_groups', '["/org-owners"]'), ('admin_groups', '["org-admins","/ops"]'), ('payload_groups', '["auditors"]')`,
		// A policy named like its group, one that lists groups, one for a service client and one named like a
		// ready-made role.
		`INSERT INTO policies(name, allowed_models, rpm, concurrency) VALUES ('llm-users', '{fast}', 10, 1)`,
		`INSERT INTO policies(name, allowed_models, rpm, concurrency, groups) VALUES ('engineering', '{fast}', 10, 1, '{finance,/ops}')`,
		`INSERT INTO policies(name, allowed_models, rpm, concurrency) VALUES ('client:ai-service', '{fast}', 10, 1)`,
		`INSERT INTO policies(name, allowed_models, rpm, concurrency) VALUES ('developer', '{fast}', 10, 1)`,
	} {
		if _, e := conn.Exec(q); e != nil {
			t.Fatalf("%s: %v", q, e)
		}
	}
	if e := Migrate(ctx, dsn); e != nil {
		t.Fatal(e)
	}
	roles := func(group string) string {
		rows, e := conn.Query(`SELECT role FROM role_bindings WHERE kind='group' AND subject=$1 ORDER BY role`, group)
		if e != nil {
			t.Fatal(e)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var r string
			_ = rows.Scan(&r)
			out = append(out, r)
		}
		return strings.Join(out, ",")
	}
	for group, want := range map[string]string{
		"org-owners":        "queen-owner",
		"org-admins":        "queen-admin",
		"ops":               "engineering,queen-admin",
		"auditors":          "queen-auditor",
		"llm-users":         "llm-users",
		"finance":           "engineering",
		"client:ai-service": "",
	} {
		if got := roles(group); got != want {
			t.Errorf("group %s has roles %q, want %q", group, got, want)
		}
	}
	var console string
	var read bool
	if e := conn.QueryRow(`SELECT console, read_conversations FROM roles WHERE name='queen-auditor'`).Scan(&console, &read); e != nil || console != "viewer" || !read {
		t.Errorf("auditors: %q %v %v", console, read, e)
	}
	var tool, pol string
	if e := conn.QueryRow(`SELECT tool_set, policies[1] FROM roles WHERE name='llm-users'`).Scan(&tool, &pol); e != nil || tool != "reader" || pol != "llm-users" {
		t.Errorf("a policy's role gives the policy and the reader tool set: %q %q %v", tool, pol, e)
	}
	var builtin bool
	var policy1 string
	if e := conn.QueryRow(`SELECT builtin, COALESCE(policies[1],'') FROM roles WHERE name='developer'`).Scan(&builtin, &policy1); e != nil || !builtin || policy1 != "" {
		t.Errorf("a policy named like a ready-made role must not change that role: %v %q %v", builtin, policy1, e)
	}
	var n int
	if e := conn.QueryRow(`SELECT count(*) FROM roles WHERE name='developer-access' AND policies = '{developer}'`).Scan(&n); e != nil || n != 1 {
		t.Errorf("it gets its own role instead: %d %v", n, e)
	}
	if e := conn.QueryRow(`SELECT count(*) FROM settings WHERE key IN ('owner_groups','admin_groups','payload_groups','tool_groups')`).Scan(&n); e != nil || n != 0 {
		t.Errorf("the old lists must go: %d %v", n, e)
	}
}

// A build knows when the database has not run all of its migrations, a late lower-numbered one included.
func TestPendingSeesMigrationsTheDatabaseHasNotRun(t *testing.T) {
	dsn, _ := scoped(t)
	ctx := context.Background()
	files := fstest.MapFS{"00001_a.sql": migration("CREATE TABLE a(id int);", "DROP TABLE a;")}
	if has, e := pending(ctx, dsn, files); e != nil || !has {
		t.Fatalf("an empty database: pending=%v, %v", has, e)
	}
	if e := migrate(ctx, dsn, files); e != nil {
		t.Fatal(e)
	}
	if has, e := pending(ctx, dsn, files); e != nil || has {
		t.Fatalf("after migrating: pending=%v, %v", has, e)
	}
	files["00003_c.sql"] = migration("CREATE TABLE c(id int);", "DROP TABLE c;")
	if e := migrate(ctx, dsn, files); e != nil {
		t.Fatal(e)
	}
	files["00002_b.sql"] = migration("CREATE TABLE b(id int);", "DROP TABLE b;")
	if has, e := pending(ctx, dsn, files); e != nil || !has {
		t.Fatalf("a late lower-numbered migration: pending=%v, %v", has, e)
	}
}
