package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	migrate "github.com/rubenv/sql-migrate"
)

const migrationTable = "schema_migrations"

const postgresDialect = "postgres"

const SQLRoot = "migrations"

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
	sqlDB := stdlib.OpenDBFromPool(rawPool)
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

	source := migrate.EmbedFileSystemMigrationSource{
		FileSystem: SQLFiles,
		Root:       SQLRoot,
	}
	logger := slog.Default()
	migrate.SetTable(migrationTable)
	applied, err := migrate.ExecContext(ctx, sqlDB, postgresDialect, source, migrate.Up)
	if err != nil {
		return fmt.Errorf("run database migrations: %w", err)
	}
	logger.InfoContext(ctx, "database migrations applied: "+strconv.Itoa(applied), slog.String("operation", "database_migrate"), slog.String("outcome", "success"), slog.Int("applied", applied), slog.String("driver", postgresDriver))
	return nil
}
