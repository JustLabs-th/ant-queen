package db

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate applies the migrations the database has not seen.
//
// A migration whose number is lower than one already applied is applied too, not refused. Branches add
// migrations in parallel, and what is deployed first takes the higher numbers: with 12 and 13 on a
// server, a 11 that arrives later is still run. goose's default is to stop with an error, which
// would block every later deploy until someone renumbered the file. This relies on migrations not
// depending on the order in which independent ones run, so give a migration the number after the
// last one it needs and write it to stand on that.
func Migrate(ctx context.Context, dsn string) error {
	return migrate(ctx, dsn, migrationsFS())
}

func migrate(ctx context.Context, dsn string, files fs.FS) error {
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, conn, files, goose.WithAllowOutofOrder(true))
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

func migrationsFS() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return f
}
