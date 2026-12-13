package dbtest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

const (
	EnvDSN        = "CHI_AUTH_TEST_DSN"
	EnvDBParallel = "CHI_AUTH_TEST_DB_PARALLEL"
)

type adminState struct {
	pool        *pgxpool.Pool
	sem         chan struct{}
	activeMu    sync.Mutex
	activeRoots map[string]int
}

var (
	schemaSeq  atomic.Uint64
	adminMu    sync.Mutex
	adminCache = map[string]*adminState{}
)

func isTooManyConnections(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "53300"
}

func retryOnConnLimit(ctx context.Context, fn func() error) error {
	delay := 50 * time.Millisecond
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := fn()
		if err == nil || !isTooManyConnections(err) || time.Now().After(deadline) {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if delay < 500*time.Millisecond {
			delay *= 2
		}
	}
}

func getAdminState(ctx context.Context, dsn string) (*adminState, error) {
	adminMu.Lock()
	defer adminMu.Unlock()
	if state, ok := adminCache[dsn]; ok {
		return state, nil
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 1
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 500 * time.Millisecond
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, err
	}
	limit := resolveParallelLimit(ctx, pool)
	state := &adminState{
		pool:        pool,
		sem:         make(chan struct{}, limit),
		activeRoots: make(map[string]int),
	}
	adminCache[dsn] = state
	return state, nil
}

func resolveParallelLimit(ctx context.Context, pool *pgxpool.Pool) int {
	if raw := os.Getenv(EnvDBParallel); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	limit := min(runtime.GOMAXPROCS(0), 6)
	if limit < 2 {
		limit = 2
	}
	var rawMax string
	err := retryOnConnLimit(ctx, func() error {
		return pool.QueryRow(ctx, "SHOW max_connections").Scan(&rawMax)
	})
	if err == nil {
		if maxConns, err := strconv.Atoi(rawMax); err == nil && maxConns > 0 {
			budget := (maxConns - 20) / 20
			if budget < 2 {
				budget = 2
			}
			if budget < limit {
				limit = budget
			}
		}
	}
	return limit
}

func rootTestName(name string) string {
	if root, _, ok := strings.Cut(name, "/"); ok {
		return root
	}
	return name
}

func (s *adminState) acquire(ctx context.Context, root string) (func(), error) {
	s.activeMu.Lock()
	if s.activeRoots[root] > 0 {
		s.activeRoots[root]++
		s.activeMu.Unlock()
		return func() { s.release(root) }, nil
	}
	s.activeMu.Unlock()

	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	s.activeMu.Lock()
	if s.activeRoots[root] > 0 {
		s.activeRoots[root]++
		s.activeMu.Unlock()
		<-s.sem
		return func() { s.release(root) }, nil
	}
	s.activeRoots[root] = 1
	s.activeMu.Unlock()
	return func() { s.release(root) }, nil
}

func (s *adminState) release(root string) {
	s.activeMu.Lock()
	s.activeRoots[root]--
	done := s.activeRoots[root] <= 0
	if done {
		delete(s.activeRoots, root)
	}
	s.activeMu.Unlock()
	if done {
		<-s.sem
	}
}

// OpenRawPool creates an isolated, empty PostgreSQL schema for the test and
// returns a connection pool scoped to that schema via search_path.
// When CHI_AUTH_TEST_DSN is unset, the test is skipped.
func OpenRawPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv(EnvDSN)
	if dsn == "" {
		t.Skipf("set %s to an isolated PostgreSQL test database", EnvDSN)
	}
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		t.Fatalf("%s must be a PostgreSQL URL", EnvDSN)
	}
	state, err := getAdminState(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	releaseSlot, err := state.acquire(t.Context(), rootTestName(t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	// Register semaphore release first so LIFO t.Cleanup releases it after pool.Close and DROP SCHEMA.
	t.Cleanup(releaseSlot)

	schema := fmt.Sprintf("t_%d_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000, schemaSeq.Add(1))
	ident := pgx.Identifier{schema}.Sanitize()
	if err := retryOnConnLimit(t.Context(), func() error {
		_, err := state.pool.Exec(t.Context(), "CREATE SCHEMA "+ident)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := retryOnConnLimit(ctx, func() error {
			_, err := state.pool.Exec(ctx, "DROP SCHEMA "+ident+" CASCADE")
			return err
		}); err != nil {
			t.Errorf("drop test schema %s: %v", schema, err)
		}
	})

	query := parsed.Query()
	query.Set("search_path", schema)
	query.Set("application_name", schema)
	parsed.RawQuery = query.Encode()

	poolCfg, err := pgxpool.ParseConfig(parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	poolCfg.MaxConns = 4
	poolCfg.MinConns = 0
	poolCfg.MaxConnIdleTime = 2 * time.Second
	pool, err := pgxpool.NewWithConfig(t.Context(), poolCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := retryOnConnLimit(t.Context(), func() error {
		return pool.Ping(t.Context())
	}); err != nil {
		t.Fatal(err)
	}
	return pool
}

// OpenRaw creates an isolated empty PostgreSQL schema wrapped in *db.Store.
func OpenRaw(t testing.TB) *db.Store {
	t.Helper()
	return &db.Store{DB: OpenRawPool(t)}
}

// OpenPool creates an isolated schema with all embedded migrations applied.
func OpenPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool := OpenRawPool(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

// Open creates an isolated, migrated PostgreSQL schema wrapped in *db.Store.
func Open(t testing.TB) *db.Store {
	t.Helper()
	return &db.Store{DB: OpenPool(t)}
}

// SeedParticipants inserts fixture users 2..8 and group 1 when the template was
// generated with only_super=true so business tests have standard participants.
func SeedParticipants(t testing.TB, store *db.Store) {
	t.Helper()
{{ if .Computed.only_super_final }}
	Exec(t, store, `
INSERT INTO t_user (id, username, code, status)
SELECT id, username, 'TESTUSR' || id, 1
FROM (VALUES (2, 'guest'), (3, 'readonly'), (4, 'write'), (5, 'nodelete'),
    (6, 'admin'), (7, 'developer'), (8, 'operator')) AS fixture(id, username);
INSERT INTO t_user_action_relation (user_id, action_id)
SELECT u.id, a.id
FROM t_user AS u
CROSS JOIN t_action AS a
WHERE u.id > 1 AND a.word = 'admin:default:system:default';
INSERT INTO t_user_security (user_id, password_hash)
SELECT id, 'unused' FROM t_user WHERE id > 1;
INSERT INTO t_user_group (id, name, word) VALUES (1, 'Test group', 'test-group');
INSERT INTO t_user_msg_status (user_id) SELECT id FROM t_user WHERE id > 1;
SELECT setval(pg_get_serial_sequence('t_user', 'id'), (SELECT MAX(id) FROM t_user), TRUE);
SELECT setval(pg_get_serial_sequence('t_user_group', 'id'), (SELECT MAX(id) FROM t_user_group), TRUE);
`)
{{ end }}
}

// Exec executes a SQL statement against the test store and fails the test on error.
func Exec(t testing.TB, store *db.Store, query string, args ...any) {
	t.Helper()
	if _, err := store.DB.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// ActionCode looks up the migrated action code for a stable action word.
func ActionCode(t testing.TB, store *db.Store, word string) string {
	t.Helper()
	var code string
	if err := store.DB.QueryRow(t.Context(), `SELECT code FROM t_action WHERE word = $1`, word).Scan(&code); err != nil {
		t.Fatalf("lookup action code for %q: %v", word, err)
	}
	return code
}
