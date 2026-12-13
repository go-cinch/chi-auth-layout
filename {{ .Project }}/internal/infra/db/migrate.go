package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	migrate "github.com/rubenv/sql-migrate"
)

const (
	migrationTable          = "schema_migrations"
	postgresDialect         = "postgres"
	SQLRoot                 = "migrations"
	SQLMigrationLockKeyExpr = "hashtextextended(COALESCE(current_schema(), ''), 173529021106)"
	riverMigrationLockSQL   = "SELECT pg_advisory_xact_lock(hashtextextended(COALESCE(current_schema(), ''), 173529021105))"
	sqlMigrationLockSQL     = "SELECT pg_advisory_lock(" + SQLMigrationLockKeyExpr + ")"
	sqlMigrationUnlockSQL   = "SELECT pg_advisory_unlock(" + SQLMigrationLockKeyExpr + ")"
	migrationUnlockBudget   = 5 * time.Second
)

//go:embed migrations
var SQLFiles embed.FS

func MigrateUp(ctx context.Context, pool Pool) error {
	hasFiles, err := hasEmbeddedMigrations()
	if err != nil || !hasFiles {
		return err
	}
	rawPool, ok := pool.(*pgxpool.Pool)
	if !ok || rawPool == nil {
		return fmt.Errorf("database migration requires *pgxpool.Pool, got %T", pool)
	}
	sqlDB := sql.OpenDB(&singleUseConnector{base: stdlib.GetPoolConnector(rawPool)})
	defer func() { _ = sqlDB.Close() }()
	return migrateUp(ctx, pool, sqlDB)
}

func hasEmbeddedMigrations() (bool, error) {
	files, err := fs.Glob(SQLFiles, SQLRoot+"/*.sql")
	if err != nil {
		return false, fmt.Errorf("list database migrations: %w", err)
	}
	return len(files) > 0, nil
}

func migrateUp(ctx context.Context, pool Pool, sqlDB *sql.DB) error {
	hasFiles, err := hasEmbeddedMigrations()
	if err != nil || !hasFiles {
		return err
	}

	if err := migrateRiver(ctx, pool); err != nil {
		return err
	}

	// Pin sql-migrate to one session-locked connection so concurrent replicas serialize
	// without table locks, without idle-in-transaction timeouts, and without needing a second pool slot.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	if _, err := sqlDB.ExecContext(ctx, sqlMigrationLockSQL); err != nil {
		closeSingleConn(sqlDB)
		return fmt.Errorf("acquire database migration lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), migrationUnlockBudget)
		defer cancel()
		if _, err := sqlDB.ExecContext(unlockCtx, sqlMigrationUnlockSQL); err != nil {
			closeSingleConn(sqlDB)
		}
	}()

	source := migrate.EmbedFileSystemMigrationSource{
		FileSystem: SQLFiles,
		Root:       SQLRoot,
	}
	logger := slog.Default()
	migrations := migrate.MigrationSet{TableName: migrationTable}
	applied, err := migrations.ExecContext(ctx, sqlDB, postgresDialect, source, migrate.Up)
	if err != nil {
		return fmt.Errorf("run database migrations: %w", err)
	}
	logger.InfoContext(ctx, "database migrations applied: "+strconv.Itoa(applied), slog.String("operation", "database_migrate"), slog.String("outcome", "success"), slog.Int("applied", applied), slog.String("driver", postgresDriver))
	return nil
}

type singleUseConnector struct {
	base driver.Connector
	used atomic.Bool
}

func (c *singleUseConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if c.used.Swap(true) {
		return nil, errors.New("database migration lock connection lost")
	}
	return c.base.Connect(ctx)
}

func (c *singleUseConnector) Driver() driver.Driver {
	return c.base.Driver()
}

func closeSingleConn(sqlDB *sql.DB) {
	closeCtx, cancel := context.WithTimeout(context.Background(), migrationUnlockBudget)
	defer cancel()
	conn, err := sqlDB.Conn(closeCtx)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.Raw(func(driverConn any) error {
		if stdConn, ok := driverConn.(*stdlib.Conn); ok && stdConn.Conn() != nil {
			return stdConn.Conn().Close(closeCtx)
		}
		return nil
	})
}
