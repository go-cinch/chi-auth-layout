# Database Guidelines

## Boundaries

- Keep database connection setup, optional database creation, pool configuration, transactions, and embedded migrations in this package.
- Keep business SQL and domain queries inside their owning capability packages.
- Expose small database abstractions only when they are used by multiple capabilities; prefer `*pgxpool.Pool`, `pgx.Tx`, and the existing `SQLExecutor` interface.
- Propagate `context.Context` through every database operation.

## Connection Lifecycle

- Validate the PostgreSQL DSN before opening a connection.
- Use `database.autoCreate` only when the configured account is allowed to create databases. Production deployments should normally provision databases outside the application.
- Configure pool limits and connection lifetime through `conf/database.yml`; do not hardcode environment-specific values.
- Close partially initialized resources on every startup failure path.

## Transactions

- Keep transaction boundaries explicit. Use `Store.Tx` and execute transactional SQL through `Store.SQL(txCtx)`, where `txCtx` is the context received by the transaction callback.
- Pass that callback context to every operation and downstream helper participating in the transaction. Using the outer context or calling `Store.DB` directly can execute SQL outside the transaction.
- Return operation errors from the callback so `Store.Tx` can roll back; a nil callback result allows it to commit. Propagate the error returned by `Store.Tx`, including commit failures.
- `Store.Tx` does not reuse an existing transaction or provide savepoints for nested calls. Open the transaction at the coordinating operation; helpers join it through the supplied context and `Store.SQL(ctx)` instead of calling `Store.Tx` again.
- Acquire row/table locks in a consistent order within multi-table transactions to avoid deadlocks; when updating a parent table and its 1:1 companion table together, always lock the parent first (e.g., `t_user` before `t_user_security`).
- Scope every PostgreSQL advisory lock (`pg_advisory_lock`, `pg_advisory_xact_lock`, `pg_try_advisory_xact_lock`, and shared variants) to `COALESCE(current_schema(), '')` (or `TG_TABLE_SCHEMA` inside trigger functions) via `hashtextextended(...)` so production replicas in the same schema serialize identically while concurrent tests running in isolated `dbtest` schemas never contend or interfere.

Correct: both executor selection and the operation use the callback context.

```go
return store.Tx(ctx, func(txCtx context.Context) error {
    _, err := store.SQL(txCtx).Exec(txCtx, query, args...)
    return err
})
```

Incorrect: the outer context selects a non-transactional executor when it has no transaction; direct `store.DB` calls also bypass the callback's transaction.

```go
return store.Tx(ctx, func(txCtx context.Context) error {
    _, err := store.SQL(ctx).Exec(ctx, query, args...)
    // store.DB.Exec(txCtx, query, args...) also bypasses the transaction.
    return err
})
```

## Queries

- Never rely on implicit PostgreSQL heap scan order; every query requiring deterministic ordering, pagination, or lock ordering must specify an explicit `ORDER BY` with a unique tie-breaker (e.g., `ORDER BY user_id` or `ORDER BY created_at DESC, id DESC`).

## Schema

### Naming, Keys, and Column Layout

- Name business tables with `t_` followed by a singular snake-case noun, such as `t_user` or `t_user_group`. Avoid reserved or ambiguous identifiers when practical; quote intentional reserved names consistently for PostgreSQL.
- Name constraints and indexes with descriptive prefixes: `pk_`, `idx_`, `uk_`, `ck_`, and `fk_`.
- Choose primary keys by table kind:

| Table Kind | Primary Key | Notes |
| --- | --- | --- |
| Standard entity, event, relation, or batch-cleaned table | `id BIGSERIAL PRIMARY KEY` | Keep business identity separate via named `uk_` constraints or indexes. Also keep `id BIGSERIAL` when a relation or transient table relies on `id` for ordering or batch cleanup (e.g., `t_auth_email_cooldown`, `t_sensitive_scan`). |
| Partitioned table | `CONSTRAINT pk_<table> PRIMARY KEY (id, <partition_key>)` | Include the partition key as required by PostgreSQL (e.g., `t_audit_event`). |
| Strict 1:1 parent-owned companion table (cascade-deletes with parent, no independent identity) | `<parent>_id BIGINT PRIMARY KEY` | Omit any surrogate `id` column/sequence and redundant single-column `uk_` constraints (e.g., `t_user_security`, `t_user_totp`). |
| Pure composite-key table (join table, delivery matrix, or parent-scoped credential set without `id`-based ordering/cleanup) | `CONSTRAINT pk_<table> PRIMARY KEY (...)` | Omit any surrogate `id` column/sequence and redundant `uk_` constraints matching the key (e.g., `t_role_action_relation`, `t_msg_recipient`, `t_user_recovery_code`). |
| Single-row state anchor | `id BIGINT PRIMARY KEY DEFAULT 1` with `CHECK (id = 1)` | Omit any sequence (e.g., `t_msg_broadcast_state`). |

- In new `CREATE TABLE` definitions, place the fixed-width primary key column(s) and `created_at` (plus `updated_at` on mutable tables) first, then order remaining columns by PostgreSQL alignment width to avoid unnecessary padding: 8-byte aligned (`BIGINT`), 4-byte aligned (`INTEGER`), 2-byte aligned (`SMALLINT`), 1-byte aligned fixed types (`BOOLEAN`, `UUID`), and finally variable-length types (`TEXT`, `VARCHAR`, `INET`, `BYTEA`, `JSONB`) — including any variable-length column participating in a composite `PRIMARY KEY`. Do not require table rewrites for subsequent online `ALTER TABLE ... ADD COLUMN` migrations.
- Add `COMMENT ON TABLE` and `COMMENT ON COLUMN` for non-obvious identifiers, state codes, counters, timestamps, and JSON columns.

### Timestamps and Clock

- Every mutable business table must place `created_at`, then `updated_at`, immediately after the fixed-width primary key column(s); both use `BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint)`. Append-only or immutable tables (event logs, version snapshots, and insert/delete-only relations, credentials, or scan batches — e.g., `t_audit_event`, `t_mail_template_version`, `t_user_recovery_code`) must place `created_at` immediately after the fixed-width primary key column(s), omit `updated_at`, and state `Append-only` or `Immutable` in `COMMENT ON TABLE`.
- Store all business instants (including nullable timestamps) as Unix-millisecond `BIGINT` values matching Go and HTTP; never store timezone-dependent wall-clock timestamps or explicitly convert values to UTC.
- Use PostgreSQL's database clock (`db.NowMSExpr`, or `Store.NowMS` / `db.NowMS` when Go needs the exact database millisecond value for derived deadlines, MAC signing, or response fields) as the single time source for all database-persisted timestamps and SQL timestamp comparisons. On inserts, omit `created_at`/`updated_at` to rely on defaults (or derive deadlines from `db.NowMSExpr`, `RETURNING`, or `db.NowMS`); on updates to mutable tables, preserve `created_at` and explicitly set `updated_at` via `db.NowMSExpr` in SQL because the default applies only to inserts.
- Never mix Go `time.Now().UnixMilli()` with PostgreSQL `statement_timestamp()` on persisted columns or SQL comparisons. Reserve `time.Now().UnixMilli()` strictly for non-database ephemeral timestamps (JWT/Redis/in-memory TTLs, TOTP step evaluation) and explicitly documented request-capture instants such as `t_audit_event.created_at` (HTTP request start recorded before asynchronous delivery).

### Column Types and Nullability

- **Low-cardinality enums** (status, type, scope, kind, action, category, purpose, HTTP method): always use `SMALLINT` with a named `ck_` `CHECK` constraint and document every numeric code in `COMMENT ON COLUMN`; never use `TEXT`, `VARCHAR`, `CHAR`, `INTEGER`, `BIGINT`, or `CREATE TYPE ... AS ENUM`. Map between `SMALLINT` codes and canonical strings in each module's `enum.go` helpers when external APIs expose strings.
- **Fixed-length character columns**: prefer `VARCHAR(n)` or `TEXT` with explicit `CHECK` constraints over `CHAR(n)` (`bpchar`), which provides no storage or performance advantage in PostgreSQL while introducing trailing-space padding, comparison, and implicit-cast pitfalls.
- **Cryptographic digests and MACs** (e.g., SHA-256, HMAC-SHA-256): store raw bytes as `BYTEA` with a named `CHECK (OCTET_LENGTH(<col>) = 32)` (or `<col> IS NULL OR OCTET_LENGTH(<col>) = 32` when nullable); do not store hex-encoded `TEXT`.
- **IP addresses** (IPv4 and IPv6): always use `INET` (`INET NULL` when absent or unparseable) rather than `TEXT` or `VARCHAR`. Validate and canonicalize addresses with `net/netip` (`ParseAddr`, unmapping IPv4-mapped IPv6 and stripping zone IDs) before writing or filtering, and project with `HOST(<col>)` (or `COALESCE(HOST(<col>), '')`) when returning strings or matching substrings so `/32` or `/128` masks are omitted.
- **Optional `JSONB` and nullable checks**: store SQL `NULL` rather than `'null'::jsonb` for optional payloads, and write nullable `CHECK` constraints with an explicit `<col> IS NULL OR ...` guard instead of relying on SQL `UNKNOWN` evaluation.
- **No zero-value sentinels**: use SQL `NULL` rather than `0` for absent optional foreign keys, unset optional timestamps, or unscheduled deadlines (e.g., `t_msg.sender_id`, `t_auth_email_outbox.delivery_after`); map `NULL` to `0` at the Go/API boundary only when an external contract requires a non-null integer.

### Constraints, Foreign Keys, and Indexes

- Declare nullability, defaults, uniqueness, referential integrity, and domain checks explicitly in SQL. Prefer database constraints over application-only validation: mirror business-key regexes, non-empty trimmed text checks, positive/non-negative numeric bounds, and required JSON object keys as named `ck_` constraints, and keep immutable snapshot/version tables (e.g., `t_mail_template_version`) in parity with their parent table's domain checks.
- Declare explicit `fk_` foreign keys with an appropriate `ON DELETE` action (`CASCADE`, `SET NULL`, or `RESTRICT`) whenever a column references another table, and ensure every referencing column is backed by an index usable for parent deletes (a partial `WHERE <col> IS NOT NULL` index for nullable FKs, or a full index whose leading column is the FK).
- Keep the baseline schema free of optional PostgreSQL extensions by default. Only when a table hits slow substring searches (`LIKE`/`ILIKE '%...%'`), enable `pg_trgm` (`CREATE EXTENSION IF NOT EXISTS pg_trgm;`) and add a `gin_trgm_ops` GIN index (using `CONCURRENTLY` on live large tables); drop only the index—not the extension—in `-- +migrate Down`. For multi-column `OR` `ILIKE` predicates, index every column or use a matching combined expression GIN index, and verify usage with `EXPLAIN ANALYZE`.

## Migrations

- Express every schema change as a SQL migration embedded in the service.

- Use `YYYYMMDDHH-NN-description.sql`: a ten-digit year/month/day/hour prefix, a two-digit sequence starting at `01` each hour (including the first file), and lowercase hyphen-separated description words.
- Replace the template placeholder `YYYYMMDDHH` with an actual timestamp in service filenames. For example, `2026092314-01-create-user.sql` precedes `2026092314-02-seed-user.sql`; sequence numbers follow dependencies, not description text.
- Keep filenames unique and sort new migrations after their dependencies. Never edit, rename, or renumber committed migrations; add a new migration for corrections or extensions. Use a later hour prefix after sequence `99` or when depending on an older unnumbered migration.
- Include both `-- +migrate Up` and `-- +migrate Down` sections. Keep `Down` symmetrical with `Up`, removing dependent objects before the object introduced by the migration.
- When the embedded migrations directory contains no `.sql` files, migration execution must be skipped without touching the database handle.
- An uncommitted migration may be revised with its related code. Keep one table's complete initial definition together instead of immediately adding follow-up alterations.
- Format every SQL migration consistently: four-space indentation, uppercase SQL keywords, one column or constraint per line, a blank line between statements and between table definitions, comments and indexes, and spaces after commas. Preserve intentional newlines inside seeded permission strings; do not mix indentation styles. Keep schema in the schema migration and seed rows in the data migration.
- Keep migrations simple and readable.
- The scaffold initialization baseline contains six files: schema, dictionary defaults, metadata defaults, action defaults, auth defaults, and mail-template defaults. Fold uncommitted feature iterations into this baseline when explicitly requested; this is not an upgrade path for retained databases. Mail-template seed revisions and publications start at 1. Menu sorts start at 0 and increase by 1 per scope and parent, preserving explicit child order.

## Security and Observability

- Never log database credentials, raw SQL arguments, or sensitive query results.
- Never log a raw DSN. Use `redact.DSN` whenever a DSN appears in a log message.
- Keep SQL values parameterized. Never build values into SQL strings; dynamic identifiers must be validated and quoted.
- Database log messages follow the [root logging rules](../../../AGENTS.md#logging) and include trace correlation when a request context is available.

## Testing

- Put tests requiring a real database in `internal/tests` and use an isolated test database via `dbtest` (which isolates each test in its own schema, bounds concurrent schemas per test binary via `CHI_AUTH_TEST_DB_PARALLEL` / `max_connections`, and retries transient `SQLSTATE 53300` connection-limit bursts).
- Database tests must be safe for concurrent execution (both package-level parallelism and `t.Parallel()`): never assert on cluster-wide or database-wide `pg_locks` without filtering by the current schema's lock key, and never rely on fixed schema names.
- Do not use `pgxmock` to simulate database connections in unit tests.
