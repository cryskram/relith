package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/cryskram/relith/sql/migrations"
)

// Migrate brings the schema up to date. Agents start their servers at the same
// time, so another process may apply a migration between our checking for it and
// running it. Ours then fails, but the schema has moved on and we try again.
func Migrate(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(
		goose.DialectSQLite3,
		db,
		migrations.Content,
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("goose provider: %w", err)
	}

	const maxStalls = 3
	version := int64(-1)
	stalls := 0
	for {
		_, err := provider.Up(ctx)
		if err == nil {
			return nil
		}
		current, versionErr := provider.GetDBVersion(ctx)
		if versionErr == nil && current > version {
			version, stalls = current, 0
			continue
		}
		stalls++
		if stalls == maxStalls {
			return fmt.Errorf("migration up: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
