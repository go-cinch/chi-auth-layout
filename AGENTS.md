# Template Development Guidelines

These rules apply when developing and maintaining the `chi-auth-layout` template repository itself. Guidelines inside `{{ .Project }}/AGENTS.md` and its nested `AGENTS.md` files continue to apply to generated project code unless explicitly superseded here for template maintenance.

## 1. No Legacy Compatibility & Clean Up Unused Files

- This repository is a project template whose goal is to provide the cleanest, highest-quality starting baseline—not to preserve historical code paths.
- When developing new features or fixing bugs in existing features, do **not** keep backward-compatibility logic, legacy fallbacks, deprecated aliases, or transitional shims for old code. Refactor directly to the cleanest design.
- Proactively remove any leftover, unreferenced, or obsolete files, symbols, configurations, tests, and `scaffold.yml` feature globs instead of leaving dead code behind.

## 2. Keep Template SQL Migrations Minimal

- Template baseline SQL files live in `{{ .Project }}/internal/infra/db/migrations/`.
- When modifying existing tables, columns, constraints, indexes, or default seed data in the template, edit the existing SQL file(s) directly rather than adding incremental patch/alter migration files. (This supersedes the generated-service rule against editing committed migrations while working on the template itself.)
- Add a new SQL migration file only when the requirement clearly calls for adding new table structures or standalone permission/business initialization logic that does not fit cleanly into the existing baseline files—avoid letting the template accumulate unnecessary migration files.
- Keep `-- +migrate Up` and `-- +migrate Down` symmetrical, and continue following the SQL schema and formatting conventions in `{{ .Project }}/internal/infra/db/AGENTS.md`.

## 3. Keep Documentation Edits Minimal

- Avoid over-editing the root `README.md` (and `{{ .Project }}/README.md`), and do not create extra standalone markdown guides under `docs/*.md` unless explicitly requested.
- Explanatory and usage documentation is maintained and adjusted on demand by developers; keep automated or task-driven doc changes strictly minimal (only updating directly broken references or explicitly requested items).

## 4. Local Integration & E2E Test Service URLs and Concurrency

- When running local integration or end-to-end tests on this machine (for example via `CHI_AUTH_TEST_DSN`), use the local PostgreSQL URL:
  `postgresql://root:password@127.0.0.1:5432/auth?sslmode=disable`
- If a separate or fresh database needs to be created, name it with an auto-incrementing `auth{n}` suffix (e.g., `auth1`, `auth2`, ...).
- Using an external local Redis instance at `redis://127.0.0.1:6379` is allowed for local testing (for example via `CHI_AUTH_TEST_REDIS_DSN` or `AUTH_SESSION_TEST_REDIS_DSN`).
- Always run Go unit and integration tests concurrently (use `go test ./...` / `go test -race ./...` with Go's default package parallelism; never serialize runs with `-p 1` or `-parallel 1`). New tests that do not mutate process-global state (`t.Setenv`, `slog.SetDefault`, `otel.SetTracerProvider`, package globals) must call `t.Parallel()`.
