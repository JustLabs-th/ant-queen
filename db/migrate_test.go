package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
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
}
