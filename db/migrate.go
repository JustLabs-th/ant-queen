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
	return withProvider(dsn, files, func(p *goose.Provider) error {
		_, err := p.Up(ctx)
		return err
	})
}

// Pending says whether this build has migrations the database has not run, so a gateway or worker started ahead
// of the migrate job can refuse to work on a schema it does not match.
func Pending(ctx context.Context, dsn string) (bool, error) {
	return pending(ctx, dsn, migrationsFS())
}

func pending(ctx context.Context, dsn string, files fs.FS) (has bool, err error) {
	err = withProvider(dsn, files, func(p *goose.Provider) error {
		has, err = p.HasPending(ctx)
		return err
	})
	return has, err
}

func withProvider(dsn string, files fs.FS, use func(*goose.Provider) error) error {
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, conn, files, goose.WithAllowOutofOrder(true))
	if err != nil {
		return err
	}
	return use(provider)
}

func migrationsFS() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return f
}
