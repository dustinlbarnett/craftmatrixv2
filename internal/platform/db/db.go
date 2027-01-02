// Package db opens the control plane's PostgreSQL database.
package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"craftmatrix/contracts"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// Querier is a pool or a transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// migrations run in order, each once. Add new ones at the end.
var migrations = []string{contracts.Schema, contracts.SchemaBackups, contracts.SchemaBackupStorage, contracts.SchemaAgentUpdates, contracts.SchemaVersionChanges, contracts.SchemaSharedPlayers, contracts.SchemaAlerts, contracts.SchemaTrustedDevices, contracts.SchemaModpacks, contracts.SchemaPacks, contracts.SchemaWorlds, contracts.SchemaBackupModpacks, contracts.SchemaBedrock, contracts.SchemaBedrockPlayers, contracts.SchemaLobbies, contracts.SchemaServerPacks, contracts.SchemaFirewalledHosts, contracts.SchemaServerSpeed, contracts.SchemaMoreSchedules, contracts.SchemaMoves, contracts.SchemaNeoForge, contracts.SchemaServerAccess, contracts.SchemaLagAlerts, contracts.SchemaRestoreParts, contracts.SchemaPlayerHistory}

const migrationLock = 0x43726d78 // any number that nothing else uses

// Open connects and brings the schema up to date, including River's tables.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("updating the database schema: %w", err)
	}
	return pool, nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	c, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	if _, err := c.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return err
	}
	defer c.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrationLock)

	if _, err := c.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version integer PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	var done int
	if err := c.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&done); err != nil {
		return err
	}
	for i := done; i < len(migrations); i++ {
		// The files carry their own BEGIN and COMMIT. The version is recorded
		// inside the same transaction.
		body, ok := strings.CutSuffix(strings.TrimSpace(migrations[i]), "COMMIT;")
		if !ok {
			return fmt.Errorf("migration %d does not end with COMMIT;", i+1)
		}
		sql := fmt.Sprintf("%s\nINSERT INTO schema_migrations (version) VALUES (%d);\nCOMMIT;", body, i+1)
		if _, err := c.Conn().PgConn().Exec(ctx, sql).ReadAll(); err != nil {
			c.Conn().PgConn().Exec(ctx, "ROLLBACK").ReadAll()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	m, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return err
	}
	_, err = m.Migrate(ctx, rivermigrate.DirectionUp, nil)
	return err
}

// IsUnique reports whether err breaks the named unique index or constraint.
func IsUnique(err error, name string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == name
}

// NotFound reports whether a query returned no row.
func NotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
