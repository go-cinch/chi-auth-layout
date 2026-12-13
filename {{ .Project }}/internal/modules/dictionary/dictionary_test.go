package dictionary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

type trackingValueCache struct {
	ValueCache
	invalidations int
}

func (c *trackingValueCache) Invalidate(ctx context.Context) error {
	c.invalidations++
	return c.ValueCache.Invalidate(ctx)
}

func newTestModule(t *testing.T) (*Module, *trackingValueCache, *db.Store) {
	t.Helper()
	return newTestModuleWithStore(t, dbtest.Open(t))
}

func newTestModuleWithStore(t *testing.T, store *db.Store) (*Module, *trackingValueCache, *db.Store) {
	t.Helper()
	cache := &trackingValueCache{ValueCache: NewMemoryValueCache()}
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	const testCacheTTL = 10 * time.Minute
	m, err := New(store, cache, testCacheTTL, limits)
	if err != nil {
		t.Fatal(err)
	}
	return m, cache, store
}

func lookupDictionaryID(t *testing.T, store *db.Store, key string) int64 {
	t.Helper()
	var id int64
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_dictionary WHERE dictionary_key = $1`, key).Scan(&id); err != nil {
		t.Fatalf("lookup dictionary %s: %v", key, err)
	}
	return id
}

func TestDictionaryUpdateExpectedRevision(t *testing.T) {
	t.Parallel()
	m, cache, _ := newTestModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateDictionaryInput{
		Key:   "REV_TEST",
		Name:  "Rev Test",
		Value: json.RawMessage(`{"a":1}`),
	})
	if err != nil || created.Revision != 1 {
		t.Fatalf("create: value=%+v err=%v", created, err)
	}
	cache.invalidations = 0

	// Matching revision succeeds and bumps revision.
	rev1 := int32(1)
	next := json.RawMessage(`{"a":2}`)
	updated, err := m.Update(ctx, created.ID, UpdateDictionaryInput{Value: next, ExpectedRevision: &rev1})
	if err != nil || updated == nil || updated.Revision != 2 || cache.invalidations != 1 {
		t.Fatalf("matched update: value=%+v err=%v invalidations=%d", updated, err, cache.invalidations)
	}

	// Stale revision fails with ErrVersionConflict and does not invalidate cache.
	if _, err := m.Update(ctx, created.ID, UpdateDictionaryInput{Value: json.RawMessage(`{"a":3}`), ExpectedRevision: &rev1}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
	if cache.invalidations != 1 {
		t.Fatalf("stale update invalidated cache: %d", cache.invalidations)
	}

	// Missing id with ExpectedRevision returns ErrNotFound.
	if _, err := m.Update(ctx, 999999, UpdateDictionaryInput{Value: next, ExpectedRevision: &rev1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected missing dictionary, got %v", err)
	}

	// Zero ExpectedRevision returns ErrInvalid.
	invalid := int32(0)
	if _, err := m.Update(ctx, created.ID, UpdateDictionaryInput{Value: json.RawMessage(`{}`), ExpectedRevision: &invalid}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected invalid revision, got %v", err)
	}

	// Database error propagates and does not invalidate cache.
	rawModule, rawCache, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.Update(ctx, 1, UpdateDictionaryInput{Value: next, ExpectedRevision: &rev1}); err == nil || rawCache.invalidations != 0 {
		t.Fatalf("raw update: err=%v invalidations=%d", err, rawCache.invalidations)
	}
}

func TestDictionaryValueUsesCache(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateDictionaryInput{
		Key:   "TEST_VALUES",
		Name:  "Test Values",
		Value: json.RawMessage(`["A","B"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	if _, err := m.Create(ctx, CreateDictionaryInput{
		Key:     "DISABLED_VALUES",
		Name:    "Disabled",
		Value:   json.RawMessage(`["X"]`),
		Enabled: &disabled,
	}); err != nil {
		t.Fatal(err)
	}

	first, err := m.DictionaryValue(ctx, " TEST_VALUES ")
	if err != nil || string(first) != `["A", "B"]` && string(first) != `["A","B"]` {
		t.Fatalf("first value = %s, %v", first, err)
	}
	// Mutate DB directly without invalidating cache; second read must serve cached value.
	dbtest.Exec(t, store, `UPDATE t_dictionary SET value = '["C"]'::jsonb WHERE id = $1`, created.ID)
	second, err := m.DictionaryValue(ctx, "TEST_VALUES")
	if err != nil || string(second) != string(first) {
		t.Fatalf("cached value = %s, want %s, err = %v", second, first, err)
	}
	if _, err := m.DictionaryValue(ctx, "DISABLED_VALUES"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled value error = %v", err)
	}
	if _, err := m.DictionaryValue(ctx, "BAD\x00KEY"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL dictionary value key = %v", err)
	}

	// Value keys are namespaced separately from record:<id> keys populated by getCached.
	if _, _, err := m.getCached(ctx, created.ID); err != nil {
		t.Fatalf("get record: %v", err)
	}
	if _, err := m.DictionaryValue(ctx, fmt.Sprintf("record:%d", created.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("record namespace leaked into DictionaryValue: %v", err)
	}
}

func TestDictionaryCRUD(t *testing.T) {
	t.Parallel()
	m, cache, _ := newTestModule(t)
	ctx := t.Context()

	if _, _, err := m.getCached(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := m.getCached(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateDictionaryInput{Key: "lower", Name: "Name", Value: json.RawMessage(`[1]`)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid create = %v", err)
	}
	for _, invalid := range []CreateDictionaryInput{
		{Key: "NUL_NAME", Name: "bad\x00name", Value: json.RawMessage(`[1]`)},
		{Key: "NUL_DESC", Name: "Name", Description: "bad\x00desc", Value: json.RawMessage(`[1]`)},
		{Key: "NUL_VAL", Name: "Name", Value: json.RawMessage(`{"a":"x\u0000y"}`)},
		{Key: "NUL_KEY_VAL", Name: "Name", Value: json.RawMessage(`{"a\u0000b":1}`)},
	} {
		if _, err := m.Create(ctx, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected NUL rejection for %+v, got %v", invalid, err)
		}
	}
	if _, err := m.List(ctx, ListDictionariesInput{Key: "A\x00B"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL list key = %v", err)
	}
	if _, err := m.List(ctx, ListDictionariesInput{Name: "A\x00B"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL list name = %v", err)
	}
	if !validValue(json.RawMessage(`{"literal":"\\u0000"}`)) {
		t.Fatal("escaped literal \\u0000 should be valid")
	}

	enabled := false
	first, err := m.Create(ctx, CreateDictionaryInput{
		Key:         " TEST_VALUES ",
		Name:        " Test Values ",
		Value:       json.RawMessage(`[1,2]`),
		Description: " description ",
		Enabled:     &enabled,
	})
	if err != nil || first.Key != "TEST_VALUES" || first.Name != "Test Values" || first.Description != "description" || first.Enabled || cache.invalidations != 1 {
		t.Fatalf("create = %#v, invalidations %d, %v", first, cache.invalidations, err)
	}
	if _, err := m.Create(ctx, CreateDictionaryInput{Key: "TEST_VALUES", Name: "Dup", Value: json.RawMessage(`{}`)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create = %v", err)
	}

	loaded, hit, err := m.getCached(ctx, first.ID)
	if err != nil || hit || loaded.Key != "TEST_VALUES" {
		t.Fatalf("get = %#v, hit=%v, %v", loaded, hit, err)
	}

	if _, err := m.Update(ctx, first.ID, UpdateDictionaryInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty update = %v", err)
	}
	badKey := "lower"
	badDesc := strings.Repeat("a", 2001)
	if _, err := m.Update(ctx, first.ID, UpdateDictionaryInput{Key: &badKey}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid key update = %v", err)
	}
	if _, err := m.Update(ctx, first.ID, UpdateDictionaryInput{Description: &badDesc}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid desc update = %v", err)
	}
	if _, err := m.Update(ctx, first.ID, UpdateDictionaryInput{Value: json.RawMessage(`{broken`)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid value update = %v", err)
	}

	description := "updated"
	reEnabled := true
	updated, err := m.Update(ctx, first.ID, UpdateDictionaryInput{Description: &description, Enabled: &reEnabled})
	if err != nil || updated.Description != "updated" || !updated.Enabled || cache.invalidations != 2 {
		t.Fatalf("update = %#v, invalidations %d, %v", updated, cache.invalidations, err)
	}
	name := "Missing"
	if _, err := m.Update(ctx, 999999, UpdateDictionaryInput{Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing update = %v", err)
	}

	second, err := m.Create(ctx, CreateDictionaryInput{Key: "TEST_SECOND", Name: "Second", Value: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	// Renaming onto an existing key yields ErrConflict.
	conflictKey := second.Key
	if _, err := m.Update(ctx, first.ID, UpdateDictionaryInput{Key: &conflictKey}); !errors.Is(err, ErrConflict) {
		t.Fatalf("update conflict = %v", err)
	}

	if err := m.Delete(ctx, -1); !errors.Is(err, ErrIDs) {
		t.Fatalf("invalid delete = %v", err)
	}
	if err := m.Delete(ctx); !errors.Is(err, ErrIDs) {
		t.Fatalf("empty delete = %v", err)
	}
	prevInvalidations := cache.invalidations
	if err := m.Delete(ctx, first.ID, second.ID, first.ID); err != nil || cache.invalidations != prevInvalidations+1 {
		t.Fatalf("delete invalidations %d: %v", cache.invalidations, err)
	}
	if err := m.Delete(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing delete = %v", err)
	}
}

func TestDictionaryListAndFailures(t *testing.T) {
	t.Parallel()
	m, _, _ := newTestModule(t)
	ctx := t.Context()

	if _, err := m.Create(ctx, CreateDictionaryInput{Key: "FILTER_ALPHA_1", Name: "Alpha 100%_Name", Value: json.RawMessage(`[]`)}); err != nil {
		t.Fatal(err)
	}
	disabled := false
	if _, err := m.Create(ctx, CreateDictionaryInput{Key: "FILTER_ALPHA_2", Name: "Alpha Disabled", Value: json.RawMessage(`[]`), Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}

	enabled := true
	size := int32(10)
	result, err := m.List(ctx, ListDictionariesInput{Key: "filter_alpha", Name: "100%_", Enabled: &enabled, PageSize: &size})
	if err != nil || result.Total != 1 || len(result.Items) != 1 || result.Items[0].Key != "FILTER_ALPHA_1" {
		t.Fatalf("list = %#v, %v", result, err)
	}

	// Out-of-range page returns empty slice without hitting DB error.
	invalid := int32(0)
	result, err = m.List(ctx, ListDictionariesInput{Page: &invalid})
	if err != nil || len(result.Items) != 0 {
		t.Fatalf("out-of-range list = %#v, %v", result, err)
	}

	// Offset beyond total returns empty items with accurate total.
	farPage := int32(99)
	result, err = m.List(ctx, ListDictionariesInput{Key: "FILTER_ALPHA", Page: &farPage, PageSize: &size})
	if err != nil || result.Total != 2 || len(result.Items) != 0 {
		t.Fatalf("past-end list = %#v, %v", result, err)
	}

	// Database failure on List.
	rawModule, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.List(ctx, ListDictionariesInput{}); err == nil {
		t.Fatal("list database failure ignored")
	}
}

func TestMemoryValueCacheAndValidation(t *testing.T) {
	t.Parallel()
	cache := NewMemoryValueCache()
	_, hit, version, err := cache.Load(t.Context(), "KEY")
	if err != nil || hit || version != "0" {
		t.Fatalf("empty cache = %v, %q, %v", hit, version, err)
	}
	if err := cache.Store(t.Context(), "KEY", `[]`, version, time.Minute); err != nil {
		t.Fatal(err)
	}
	value, hit, _, err := cache.Load(t.Context(), "KEY")
	if err != nil || !hit || value != `[]` {
		t.Fatalf("cache value = %q, %v, %v", value, hit, err)
	}
	if err := cache.Invalidate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, hit, version, _ = cache.Load(t.Context(), "KEY"); hit || version != "1" {
		t.Fatalf("invalidated cache = %v, %q", hit, version)
	}
	if err := cache.Store(t.Context(), "KEY", `[]`, "bad", time.Minute); err == nil {
		t.Fatal("invalid cache version accepted")
	}
	if err := cache.Store(t.Context(), "KEY", `[]`, "1", 0); err == nil {
		t.Fatal("zero ttl accepted")
	}
	if _, err := New(nil, cache, 10*time.Minute, pagination.Limits{}); err == nil {
		t.Fatal("nil store accepted")
	}
	store := dbtest.OpenRaw(t)
	if _, err := New(store, nil, 10*time.Minute, pagination.Limits{}); err == nil {
		t.Fatal("nil cache accepted")
	}
	if _, err := New(store, cache, 0, pagination.Limits{}); err == nil {
		t.Fatal("invalid ttl accepted")
	}
}

type faultValueCache struct {
	ValueCache
	load       func(context.Context, string) (string, bool, string, error)
	store      func(context.Context, string, string, string, time.Duration) error
	invalidate func(context.Context) error
}

func (c *faultValueCache) Load(ctx context.Context, key string) (string, bool, string, error) {
	if c.load != nil {
		return c.load(ctx, key)
	}
	return c.ValueCache.Load(ctx, key)
}

func (c *faultValueCache) Store(ctx context.Context, key, value, version string, ttl time.Duration) error {
	if c.store != nil {
		return c.store(ctx, key, value, version, ttl)
	}
	return c.ValueCache.Store(ctx, key, value, version, ttl)
}

func (c *faultValueCache) Invalidate(ctx context.Context) error {
	return c.invalidate(ctx)
}

func TestCommittedWritesSurviveCacheFailure(t *testing.T) {
	for _, operation := range []string{"create", "update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			m, _, store := newTestModule(t)
			ctx := t.Context()

			var targetID int64
			if operation != "create" {
				seeded, err := m.Create(ctx, CreateDictionaryInput{Key: "SURVIVE_TEST", Name: "Initial", Value: json.RawMessage(`[1]`)})
				if err != nil {
					t.Fatal(err)
				}
				targetID = seeded.ID
			}

			attempts := 0
			m.cache = &faultValueCache{invalidate: func(ctx context.Context) error {
				attempts++
				return errors.New("redis unavailable")
			}}
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			defer slog.SetDefault(previous)

			var err error
			switch operation {
			case "create":
				var value *Dictionary
				value, err = m.Create(ctx, CreateDictionaryInput{Key: "SURVIVE_CREATE", Name: "Test", Value: json.RawMessage(`[1]`)})
				if value == nil || value.ID <= 0 {
					t.Fatalf("committed result lost: %#v err=%v", value, err)
				}
				targetID = value.ID
			case "update":
				name := "Updated"
				var value *Dictionary
				value, err = m.Update(ctx, targetID, UpdateDictionaryInput{Name: &name})
				if value == nil || value.Name != name {
					t.Fatalf("committed result lost: %#v err=%v", value, err)
				}
			case "delete":
				err = m.Delete(ctx, targetID)
				var exists bool
				if qErr := store.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM t_dictionary WHERE id = $1)`, targetID).Scan(&exists); qErr != nil || exists {
					t.Fatalf("delete did not commit: exists=%v err=%v", exists, qErr)
				}
			}
			if err != nil || attempts != 3 {
				t.Fatalf("write error = %v, attempts = %d", err, attempts)
			}
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatalf("decode cache failure log: %v: %s", err, logs.String())
			}
			for key, want := range map[string]any{
				"event": "dictionary_cache_invalidation_failed", "db_committed": true,
				"operation": "invalidate_dictionary_cache", "write_operation": operation,
				"outcome": "failure", "attempts": float64(3), "error": "redis unavailable",
			} {
				if entry[key] != want {
					t.Fatalf("%s = %#v, want %#v: %s", key, entry[key], want, logs.String())
				}
			}
			duration, ok := entry["duration_ms"].(float64)
			if !ok || duration < 0 || duration != float64(int64(duration)) {
				t.Fatalf("duration_ms is not a non-negative integer: %#v", entry["duration_ms"])
			}
			ids, ok := entry["dictionary_ids"].([]any)
			if !ok || len(ids) != 1 || ids[0] != float64(targetID) {
				t.Fatalf("dictionary_ids = %#v, want [%d]", entry["dictionary_ids"], targetID)
			}
			wantMessage := fmt.Sprintf("dictionary %s saved but cache invalidation failed after 3 attempts in %dms: redis unavailable", operation, int64(duration))
			if entry["msg"] != wantMessage {
				t.Fatalf("message does not agree with fields: %s", logs.String())
			}
		})
	}
}

func TestInvalidationRetriesWithIndependentDeadline(t *testing.T) {
	t.Parallel()
	for _, succeedsAt := range []int{1, 2, 3, 0} {
		t.Run(fmt.Sprint(succeedsAt), func(t *testing.T) {
			type traceKey struct{}
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), traceKey{}, "trace"))
			cancel()
			attempts := 0
			m := &Module{cache: &faultValueCache{invalidate: func(ctx context.Context) error {
				attempts++
				if ctx.Err() != nil || ctx.Value(traceKey{}) != "trace" {
					t.Fatal("request cancellation or trace propagation is wrong")
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 200*time.Millisecond {
					t.Fatal("missing attempt deadline")
				}
				if attempts == succeedsAt {
					return nil
				}
				if succeedsAt == 0 {
					<-ctx.Done()
					return ctx.Err()
				}
				return errors.New("temporary failure")
			}}}
			started := time.Now()
			m.invalidate(ctx, "update", 1)
			want := succeedsAt
			if want == 0 {
				want = 3
			}
			if attempts != want {
				t.Fatalf("attempts = %d, want %d", attempts, want)
			}
			if time.Since(started) > 1500*time.Millisecond {
				t.Fatal("invalidation exceeded short retry budget")
			}
		})
	}
}

func TestDatabaseFailureDoesNotInvalidate(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"create", "update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			m, cache, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
			var err error
			switch operation {
			case "create":
				_, err = m.Create(t.Context(), CreateDictionaryInput{Key: "TEST", Name: "Test", Value: json.RawMessage(`[]`)})
			case "update":
				name := "Updated"
				_, err = m.Update(t.Context(), 1, UpdateDictionaryInput{Name: &name})
			case "delete":
				err = m.Delete(t.Context(), 1)
			}
			if err == nil || cache.invalidations != 0 {
				t.Fatalf("error = %v, invalidations = %d", err, cache.invalidations)
			}
		})
	}
}

func TestDictionaryReadCacheFailures(t *testing.T) {
	for _, read := range []string{"value", "record"} {
		for _, failure := range []string{"load", "store", "corrupt", "database"} {
			t.Run(read+"/"+failure, func(t *testing.T) {
				var m *Module
				var targetID int64 = 1
				if failure == "database" {
					m, _, _ = newTestModuleWithStore(t, dbtest.OpenRaw(t))
				} else {
					m, _, _ = newTestModule(t)
					created, err := m.Create(t.Context(), CreateDictionaryInput{Key: "CACHE_FAIL_TEST", Name: "Test", Value: json.RawMessage(`[1]`)})
					if err != nil {
						t.Fatal(err)
					}
					targetID = created.ID
				}
				var logs bytes.Buffer
				previous := slog.Default()
				slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
				defer slog.SetDefault(previous)

				stores := 0
				m.cache = &faultValueCache{
					load: func(context.Context, string) (string, bool, string, error) {
						if failure == "load" {
							return "", false, "", errors.New("redis down")
						}
						if failure == "corrupt" {
							return "{broken", true, "7", nil
						}
						return "", false, "7", nil
					},
					store: func(_ context.Context, _, _ string, version string, ttl time.Duration) error {
						stores++
						if version != "7" || ttl != 10*time.Minute {
							t.Fatalf("refill version = %s, ttl = %s", version, ttl)
						}
						if failure == "store" {
							return errors.New("redis down")
						}
						return nil
					},
				}

				var err error
				if read == "value" {
					var value json.RawMessage
					value, err = m.DictionaryValue(t.Context(), "CACHE_FAIL_TEST")
					if failure != "database" && string(value) != `[1]` {
						t.Fatalf("value = %s", value)
					}
				} else {
					var hit bool
					_, hit, err = m.getCached(t.Context(), targetID)
					if hit {
						t.Fatal("database response marked as cache hit")
					}
				}
				if (err != nil) != (failure == "database") {
					t.Fatalf("read error = %v", err)
				}
				wantStores := 1
				if failure == "load" || failure == "database" {
					wantStores = 0
				}
				if stores != wantStores {
					t.Fatalf("cache stores = %d", stores)
				}
				if failure == "load" || failure == "store" {
					var entry map[string]any
					if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
						t.Fatalf("decode cache warning: %v: %s", err, logs.String())
					}
					operation := "read_dictionary_cache"
					if failure == "store" {
						operation = "write_dictionary_cache"
					}
					if entry["operation"] != operation || entry["cache_kind"] != read || entry["outcome"] != "failure" || entry["error"] != "redis down" {
						t.Fatalf("cache warning fields: %#v", entry)
					}
					if read == "record" && entry["dictionary_id"] != float64(targetID) {
						t.Fatalf("dictionary_id is not numeric: %#v", entry["dictionary_id"])
					}
					if message, ok := entry["msg"].(string); !ok || !strings.Contains(message, "cache failed: redis down") {
						t.Fatalf("unreadable cache warning: %#v", entry["msg"])
					}
				} else if logs.Len() != 0 {
					t.Fatalf("unexpected cache warning: %s", logs.String())
				}
			})
		}
	}
}

func TestDictionaryCacheTTLAndGeneration(t *testing.T) {
	t.Parallel()
	m, cache, store := newTestModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateDictionaryInput{Key: "TTL_TEST", Name: "Old", Value: json.RawMessage(`[1]`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, hit, err := m.getCached(ctx, created.ID); err != nil || hit {
		t.Fatalf("first read: %v %v", hit, err)
	}
	if _, hit, err := m.getCached(ctx, created.ID); err != nil || !hit {
		t.Fatalf("cached read: %v %v", hit, err)
	}

	recordKey := fmt.Sprintf("record:%d", created.ID)
	memory := cache.ValueCache.(*memoryValueCache)
	memory.mu.Lock()
	stale := memory.values[recordKey]
	expired := stale
	expired.expiresAt = time.Now().Add(-time.Second)
	memory.values[recordKey] = expired
	memory.mu.Unlock()

	dbtest.Exec(t, store, `UPDATE t_dictionary SET name = 'Fresh', value = '[2]'::jsonb WHERE id = $1`, created.ID)
	value, hit, err := m.getCached(ctx, created.ID)
	if err != nil || hit || value.Name != "Fresh" {
		t.Fatalf("expired read: %#v %v %v", value, hit, err)
	}

	m.invalidate(ctx, "update", created.ID)
	if err := memory.Store(ctx, recordKey, stale.value, "0", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_dictionary SET name = 'New generation', value = '[3]'::jsonb WHERE id = $1`, created.ID)
	value, hit, err = m.getCached(ctx, created.ID)
	if err != nil || hit || value.Name != "New generation" {
		t.Fatalf("stale refill: %#v %v %v", value, hit, err)
	}
}
