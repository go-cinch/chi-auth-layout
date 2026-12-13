package audit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func openModule(t *testing.T) (*Module, *db.Store) {
	t.Helper()
	store := dbtest.Open(t)
	limits, _ := pagination.New(100, 100)
	return New(store, limits, config.DefaultAudit()), store
}

func openRawModule(t *testing.T) *Module {
	t.Helper()
	limits, _ := pagination.New(100, 100)
	return New(dbtest.OpenRaw(t), limits, config.DefaultAudit())
}

func auditTime(value int64) *int64 { return &value }

func mustRecord(t *testing.T, m *Module, ev auditctx.Event) {
	t.Helper()
	if err := m.RecordHTTP(t.Context(), ev); err != nil {
		t.Fatalf("RecordHTTP(%+v): %v", ev, err)
	}
}

func latestEventID(t *testing.T, store *db.Store, kind string) int64 {
	t.Helper()
	code, ok := auditKindCode(kind)
	if !ok {
		t.Fatalf("bad kind %q", kind)
	}
	var id int64
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_audit_event WHERE kind = $1 ORDER BY id DESC LIMIT 1`, code).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLoginRecoveryAuditPairedWriteAndRollback(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	ctx := t.Context()
	now := time.Now().UnixMilli()

	// Paired login + recovery operation commits both rows and auto-fills user resource_id.
	mustRecord(t, m, auditctx.Event{
		Kind:                    "login",
		UserID:                  42,
		Username:                "alice",
		Module:                  "auth",
		Method:                  http.MethodPost,
		Path:                    "/pub/login",
		Status:                  200,
		Operation:               "login",
		ResourceType:            "session",
		OccurredAt:              now,
		AdditionalUserOperation: "recover_totp_recovery_code",
	})
	var resourceID string
	if err := store.DB.QueryRow(ctx, `SELECT resource_id FROM t_audit_event WHERE kind = $1 AND operation = 'recover_totp_recovery_code'`, auditKindOperation).Scan(&resourceID); err != nil {
		t.Fatal(err)
	}
	if resourceID != "42" {
		t.Fatalf("resource_id = %q, want 42", resourceID)
	}

	// Failure on the second insert rolls back the first login insert in the same transaction.
	dbtest.Exec(t, store, `ALTER TABLE t_audit_event ADD CONSTRAINT ck_test_fail_op CHECK (operation <> 'boom_op')`)
	err := m.RecordHTTP(ctx, auditctx.Event{
		Kind:                    "login",
		Username:                "rollback-user",
		Module:                  "auth",
		Method:                  http.MethodPost,
		Path:                    "/pub/login",
		Status:                  200,
		Operation:               "login",
		OccurredAt:              now,
		AdditionalUserOperation: "boom_op",
	})
	if err == nil {
		t.Fatal("expected recovery operation write error")
	}
	var count int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event WHERE username = 'rollback-user'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected rollback to leave 0 rows, got %d", count)
	}
}

func TestRecordAndRead(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	ctx := t.Context()

	if err := m.RecordHTTP(ctx, auditctx.Event{Kind: "invalid"}); !errors.Is(err, ErrFilter) {
		t.Fatal(err)
	}
	if err := m.RecordHTTP(ctx, auditctx.Event{Kind: "login", UserID: -1}); !errors.Is(err, ErrFilter) {
		t.Fatal(err)
	}
	if clean(" \nabc\t ", 2) != "ab" {
		t.Fatal("clean")
	}

	now := time.Now().UnixMilli()
	// Record a long unicode username with control chars, plus a matching failure event.
	mustRecord(t, m, auditctx.Event{
		Kind:       "login",
		UserID:     1,
		Username:   strings.Repeat("中", 300) + "\n",
		Module:     "auth",
		Method:     http.MethodPost,
		Path:       "/pub/login",
		IP:         "127.0.0.1",
		Status:     200,
		DurationMS: 12,
		OccurredAt: now - 2000,
	})
	mustRecord(t, m, auditctx.Event{
		Kind:       "login",
		UserID:     2,
		Username:   "a%_alice",
		Module:     "auth",
		Method:     http.MethodPost,
		Path:       "/pub/login",
		IP:         "10.0.0.1",
		TraceID:    "trace-fail",
		ErrorCode:  "AUTH_INVALID",
		Status:     401,
		DurationMS: 35,
		OccurredAt: now - 1000,
	})
	loginID := latestEventID(t, store, "login")

	e, err := m.GetSelected(ctx, "login", loginID, nil)
	if err != nil || e.Username != "a%_alice" || e.OccurredAt != now-1000 || e.Outcome != "failure" {
		t.Fatalf("GetSelected = %+v, %v", e, err)
	}
	if _, err := m.GetSelected(ctx, "operation", loginID, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong kind GetSelected = %v, want ErrNotFound", err)
	}
	if _, err := m.GetSelected(ctx, "login", 999999, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing id GetSelected = %v, want ErrNotFound", err)
	}
	if _, err := m.GetSelected(ctx, "login", 0, nil); !errors.Is(err, ErrFilter) {
		t.Fatalf("zero id GetSelected = %v, want ErrFilter", err)
	}

	// List with escaped ILIKE metacharacters, module, and failure result.
	f := Filter{Kind: "login", Query: "a%_", Module: "auth", Result: "failure", From: auditTime(now - 10000), To: auditTime(now + 10000)}
	p, err := m.List(ctx, f)
	if err != nil || p.Total != 1 || len(p.Items) != 1 || p.Items[0].Username != "a%_alice" {
		t.Fatalf("List = %+v, %v", p, err)
	}

	// Sorting variants (oldest, failure, duration) and pagination boundary.
	pageSize := int32(10)
	for _, sortKey := range []string{"newest", "oldest", "failure", "duration"} {
		page, err := m.List(ctx, Filter{Kind: "login", Sort: sortKey, Size: &pageSize, From: auditTime(now - 10000), To: auditTime(now + 10000)})
		if err != nil || page.Total != 2 || len(page.Items) != 2 {
			t.Fatalf("List sort=%s: %+v, %v", sortKey, page, err)
		}
	}
	zero := int32(0)
	f.Page = &zero
	p, err = m.List(ctx, f)
	if err != nil || p.Total != 0 || len(p.Items) != 0 {
		t.Fatalf("invalid page List = %+v, %v", p, err)
	}
	f.Page = nil

	// Options returns distinct non-empty usernames.
	v, err := m.Options(ctx, f)
	if err != nil || len(v) != 1 || v[0] != "a%_alice" {
		t.Fatalf("Options = %v, %v", v, err)
	}

	// Export returns matching events.
	items, err := m.Export(ctx, f)
	if err != nil || len(items) != 1 || items[0].Username != "a%_alice" {
		t.Fatalf("Export = %+v, %v", items, err)
	}

	// DB errors propagate on an unmigrated schema.
	raw := openRawModule(t)
	if _, err := raw.GetSelected(ctx, "login", 1, nil); err == nil {
		t.Fatal("expected GetSelected error on raw schema")
	}
	if _, err := raw.List(ctx, f); err == nil {
		t.Fatal("expected List error on raw schema")
	}
	if _, err := raw.Options(ctx, f); err == nil {
		t.Fatal("expected Options error on raw schema")
	}
	if _, err := raw.Export(ctx, f); err == nil {
		t.Fatal("expected Export error on raw schema")
	}
}

func TestReadProjectionCompatibility(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	ctx := t.Context()

	now := time.Now().UnixMilli()
	mustRecord(t, m, auditctx.Event{
		Kind:              "login",
		UserID:            1,
		Username:          "alice",
		Module:            "auth",
		Method:            http.MethodPost,
		Path:              "/pub/login",
		IP:                "127.0.0.1",
		UserAgent:         "agent",
		TraceID:           "trace",
		Status:            200,
		DurationMS:        12,
		Operation:         "login",
		ResourceType:      "session",
		StepUpFingerprint: "fingerprint",
		StepUpVerifiedAt:  90000,
		Header:            json.RawMessage(`{"x-test":"header"}`),
		RequestParams:     json.RawMessage(`{"input":1}`),
		ResponseParams:    json.RawMessage(`{"output":2}`),
		OccurredAt:        now,
	})
	id := latestEventID(t, store, "login")

	for _, operation := range []string{"list", "export", "detail_default", "detail_all"} {
		t.Run(operation, func(t *testing.T) {
			detail := operation != "list" && operation != "export"
			var value *Event
			var err error
			switch operation {
			case "list":
				var page *Page
				page, err = m.List(ctx, Filter{Kind: "login", From: auditTime(now - 1000), To: auditTime(now + 1000)})
				if err == nil && len(page.Items) == 1 {
					value = &page.Items[0]
				}
			case "export":
				var items []Event
				// Export has always used its fixed metadata shape, independent of f.
				items, err = m.Export(ctx, Filter{Kind: "login", Fields: []string{"username"}, From: auditTime(now - 1000), To: auditTime(now + 1000)})
				if err == nil && len(items) == 1 {
					value = &items[0]
				}
			case "detail_default":
				value, err = m.GetSelected(ctx, "login", id, nil)
			case "detail_all":
				value, err = m.GetSelected(ctx, "login", id, detailFields)
			}
			if err != nil || value == nil {
				t.Fatalf("read: %+v, %v", value, err)
			}
			if !detail && (string(value.Header) != "null" || string(value.RequestParams) != "null" || string(value.ResponseParams) != "null") {
				t.Fatal("metadata reads must preserve RawMessage null values")
			}
			want := map[string]any{
				"id":                  float64(id),
				"occurred_at":         float64(now),
				"kind":                "login",
				"user_id":             float64(1),
				"username":            "alice",
				"module":              "auth",
				"method":              "POST",
				"path":                "/pub/login",
				"ip":                  "127.0.0.1",
				"user_agent":          "agent",
				"trace_id":            "trace",
				"error_code":          "",
				"status":              float64(200),
				"outcome":             "success",
				"duration_ms":         float64(12),
				"operation":           "login",
				"resource_type":       "session",
				"resource_id":         "",
				"step_up_fingerprint": "fingerprint",
				"step_up_verified_at": float64(90000),
				"header":              nil,
				"request_params":      nil,
				"response_params":     nil,
			}
			if detail {
				want["header"] = map[string]any{"x-test": "header"}
				want["request_params"] = map[string]any{"input": float64(1)}
				want["response_params"] = map[string]any{"output": float64(2)}
			}
			data, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]any{}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("response changed: %s", data)
			}
		})
	}
}

func TestFilters(t *testing.T) {
	t.Parallel()
	for _, f := range []Filter{
		{Kind: "login", From: auditTime(253402300799999), To: auditTime(253402300800000)},
		{Kind: "login", Timezone: "Local"},
		{Kind: "bad"},
		{Kind: "login", From: auditTime(-1)},
		{Kind: "login", From: auditTime(2), To: auditTime(1)},
		{Kind: "login", From: auditTime(1), To: auditTime(1000000000000)},
		{Kind: "login", Result: "bad"},
		{Kind: "login", Timezone: "missing/zone"},
		{Kind: "login", Query: strings.Repeat("x", 257)},
		{Kind: "login", IP: "not-an-ip"},
	} {
		if _, err := normalize(f, config.DefaultAudit()); !errors.Is(err, ErrFilter) {
			t.Fatal(f, err)
		}
	}
	f, err := normalize(Filter{Kind: "operation", Result: "success"}, config.DefaultAudit())
	if err != nil || f.Timezone != "UTC" {
		t.Fatal(f, err)
	}
	clause, _ := where(f)
	if !strings.Contains(clause, "status < 400") {
		t.Fatal(clause)
	}
	limits, _ := pagination.New(100, 100)
	m := New(&db.Store{}, limits, config.DefaultAudit())
	ctx := t.Context()
	bad := Filter{Kind: "bad"}
	if _, err := m.List(ctx, bad); err == nil {
		t.Fatal("invalid list")
	}
	if _, err := m.Options(ctx, bad); err == nil {
		t.Fatal("invalid options")
	}
	if _, err := m.Export(ctx, bad); err == nil {
		t.Fatal("invalid export")
	}
	if _, err := m.Summary(ctx, bad); err == nil {
		t.Fatal("invalid summary")
	}
}

func TestAuditOldestAndMFAChallengeFilters(t *testing.T) {
	t.Parallel()
	f, err := normalize(Filter{Kind: "login", Result: "mfa_challenge", Sort: "oldest"}, config.DefaultAudit())
	if err != nil {
		t.Fatal(err)
	}
	clause, _ := where(f)
	if !strings.Contains(clause, " AND "+challengeSQL) {
		t.Fatal(clause)
	}
	if got := order(f); got != " ORDER BY created_at ASC,id ASC" {
		t.Fatalf("unexpected oldest ordering: %s", got)
	}
	f.Kind = "operation"
	if _, err := normalize(f, config.DefaultAudit()); !errors.Is(err, ErrFilter) {
		t.Fatalf("operation audit accepted an MFA challenge filter: %v", err)
	}
}

func TestInvestigationFilters(t *testing.T) {
	t.Parallel()
	day, hour := int32(0), int32(8)
	actorID := int64(17)
	f, err := normalize(Filter{Kind: "login", UserID: &actorID, Weekday: &day, Hour: &hour, Timezone: "Asia/Shanghai", Username: "alice", IP: " 2001:0db8::1 ", Path: "/pub/login", Sort: "failure"}, config.DefaultAudit())
	if err != nil {
		t.Fatal(err)
	}
	if f.IP != "2001:db8::1" {
		t.Fatalf("expected canonical IPv6, got %q", f.IP)
	}
	if got := ipValue("127.0.0.1"); got != "127.0.0.1" {
		t.Fatalf("ipValue IPv4 = %v", got)
	}
	if got := ipValue("::ffff:127.0.0.1"); got != "127.0.0.1" {
		t.Fatalf("ipValue IPv4-mapped = %v", got)
	}
	if got := ipValue("fe80::1%en0"); got != "fe80::1" {
		t.Fatalf("ipValue IPv6 zone = %v", got)
	}
	if got := ipValue(""); got != nil {
		t.Fatalf("ipValue empty = %v, want nil", got)
	}
	if got := ipValue("not-an-ip"); got != nil {
		t.Fatalf("ipValue invalid = %v, want nil", got)
	}
	clause, args := where(f)
	for _, part := range []string{"username=$4 AND username <> ''", "ip=$5", "path=$6", "user_id=$7", "EXTRACT(ISODOW", "EXTRACT(HOUR"} {
		if !strings.Contains(clause, part) {
			t.Fatal(clause)
		}
	}
	if len(args) != 10 || args[6] != actorID || args[7] != "Asia/Shanghai" {
		t.Fatal(args)
	}
	if !strings.Contains(order(f), "status < 200") {
		t.Fatal(order(f))
	}
	f.Sort = "duration"
	if !strings.Contains(order(f), "duration_ms DESC") {
		t.Fatal(order(f))
	}
	f.Sort = "bad"
	if _, err := normalize(f, config.DefaultAudit()); err == nil {
		t.Fatal("invalid sort")
	}
	f.Sort = ""
	f.Hour = nil
	if _, err := normalize(f, config.DefaultAudit()); err == nil {
		t.Fatal("incomplete cell")
	}
	f.Hour = &hour
	day = 7
	if _, err := normalize(f, config.DefaultAudit()); err == nil {
		t.Fatal("invalid weekday")
	}
	day = 0
	hour = 24
	if _, err := normalize(f, config.DefaultAudit()); err == nil {
		t.Fatal("invalid hour")
	}
	for _, invalid := range []Filter{
		{Kind: "login", Query: "a\x00b"},
		{Kind: "login", Module: "a\x00b"},
		{Kind: "login", Username: "a\x00b"},
		{Kind: "login", Path: "/a\x00b"},
	} {
		if _, err := normalize(invalid, config.DefaultAudit()); !errors.Is(err, ErrFilter) {
			t.Fatalf("NUL audit filter accepted: %+v err=%v", invalid, err)
		}
	}
}

func TestConfiguredAuditWindowAndExportLimit(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	m.settings.DefaultWindow = 2 * time.Hour
	m.settings.MaxWindow = 4 * time.Hour
	m.settings.ExportMaxRows = 2

	f, err := normalize(Filter{Kind: "login"}, m.settings)
	if err != nil || *f.To-*f.From != int64(2*time.Hour/time.Millisecond) {
		t.Fatal("default window ignored", err)
	}
	from := int64(1000)
	to := from + int64(4*time.Hour/time.Millisecond)
	f = Filter{Kind: "login", From: &from, To: &to}
	if _, err := normalize(f, m.settings); err != nil {
		t.Fatal("configured boundary rejected", err)
	}
	to++
	if _, err := m.List(t.Context(), f); !errors.Is(err, ErrFilter) {
		t.Fatal("list ignored maximum window", err)
	}
	if _, err := m.Options(t.Context(), f); !errors.Is(err, ErrFilter) {
		t.Fatal("options ignored maximum window", err)
	}
	if _, err := m.Export(t.Context(), f); !errors.Is(err, ErrFilter) {
		t.Fatal("export ignored maximum window", err)
	}
	to--

	// Insert 2 rows -> boundary export succeeds.
	for i := range 2 {
		mustRecord(t, m, auditctx.Event{
			Kind: "login", UserID: 1, Username: "alice", Module: "auth",
			Method: http.MethodPost, Path: "/pub/login", IP: "127.0.0.1",
			Status: 200, DurationMS: 12, OccurredAt: from + int64(i+1)*100,
		})
	}
	items, err := m.Export(t.Context(), f)
	if err != nil || len(items) != 2 {
		t.Fatalf("export boundary rejected: len=%d err=%v", len(items), err)
	}
	// Insert a 3rd row -> exceeds ExportMaxRows=2 -> ErrExportLimit.
	mustRecord(t, m, auditctx.Event{
		Kind: "login", UserID: 1, Username: "alice", Module: "auth",
		Method: http.MethodPost, Path: "/pub/login", IP: "127.0.0.1",
		Status: 200, DurationMS: 12, OccurredAt: from + 300,
	})
	if _, err := m.Export(t.Context(), f); !errors.Is(err, ErrExportLimit) {
		t.Fatalf("extra row did not trigger export limit: %v", err)
	}
}

func TestOptionalTimeBoundsAndBlankKeyword(t *testing.T) {
	t.Parallel()
	settings := config.DefaultAudit()
	maxWindowMs := settings.MaxWindow.Milliseconds()
	for _, input := range []Filter{
		{Kind: "login", From: auditTime(123), Query: "   "},
		{Kind: "login", To: auditTime(456), Query: "  alice  "},
	} {
		value, err := normalize(input, settings)
		if err != nil {
			t.Fatal(err)
		}
		if value.From == nil || value.To == nil {
			t.Fatal("single-sided filter was left unbounded", value)
		}
		if *value.To <= *value.From || *value.To-*value.From > maxWindowMs {
			t.Fatalf("clamped window out of bounds: from=%d to=%d max=%d", *value.From, *value.To, maxWindowMs)
		}
		if input.From != nil && (*value.From != *input.From || *value.To != *input.From+maxWindowMs) {
			t.Fatalf("from-only filter clamp = [%d,%d]", *value.From, *value.To)
		}
		if input.To != nil && (*value.To != *input.To || *value.From != 0) {
			t.Fatalf("to-only filter clamp = [%d,%d]", *value.From, *value.To)
		}
		clause, args := where(value)
		if !strings.Contains(clause, "created_at >= $2") || !strings.Contains(clause, "created_at < $3") {
			t.Fatal(clause)
		}
		if value.Query == "" && strings.Contains(clause, "ILIKE") {
			t.Fatal(clause)
		}
		if value.Query != "" && (value.Query != "alice" || args[len(args)-1] != "%alice%" || !strings.Contains(clause, "HOST(ip) ILIKE $4")) {
			t.Fatal(value.Query, clause, args)
		}
	}
}

func TestListSelfScopesToAuthenticatedUser(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	ctx := context.Background()
	for _, userID := range []int64{0, -1} {
		if _, err := m.ListSelf(ctx, userID, Filter{Kind: "login"}); !errors.Is(err, ErrFilter) {
			t.Fatalf("userID=%d: got %v, want ErrFilter", userID, err)
		}
	}
	from, to := int64(1000), int64(2000)
	mustRecord(t, m, auditctx.Event{Kind: "login", UserID: 7, Username: "alice", Module: "auth", Method: http.MethodPost, Path: "/pub/login", Status: 200, OccurredAt: 1500})
	mustRecord(t, m, auditctx.Event{Kind: "login", UserID: 99, Username: "other", Module: "auth", Method: http.MethodPost, Path: "/pub/login", Status: 200, OccurredAt: 1600})

	otherID := int64(99)
	f := Filter{Kind: "login", UserID: &otherID, Username: "other", From: &from, To: &to}
	page, err := m.ListSelf(ctx, 7, f)
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].UserID != 7 {
		t.Fatalf("ListSelf = %+v, %v", page, err)
	}
}

func TestJSONValueSanitizesNullEscapes(t *testing.T) {
	t.Parallel()
	if got := jsonValue(json.RawMessage(`{"a":"\u0000","b\u0000":"x\u0000y","nested":["\u0000"],"id":9007199254740991}`)); got != `{"a":"","b":"xy","id":9007199254740991,"nested":[""]}` {
		t.Fatalf("got %v", got)
	}
	// Escaped backslash before u0000 is literal text and must remain intact.
	if got := jsonValue(json.RawMessage(`{"literal":"\\u0000"}`)); got != `{"literal":"\\u0000"}` {
		t.Fatalf("literal backslash corrupted: %v", got)
	}
	// Unpaired UTF-16 surrogates are normalized to U+FFFD so PostgreSQL JSONB accepts them.
	if got := jsonValue(json.RawMessage(`{"lone":"\uD800"}`)); got != "{\"lone\":\"\ufffd\"}" {
		t.Fatalf("lone surrogate not normalized: %v", got)
	}
	if got := jsonValue(json.RawMessage(`null`)); got != nil {
		t.Fatalf("expected nil for JSON null, got %v", got)
	}
}

func TestAuditEnumsAndScanners(t *testing.T) {
	t.Parallel()
	methods := []string{
		"", http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodHead, http.MethodOptions, http.MethodConnect, http.MethodTrace,
	}
	for _, method := range methods {
		code := auditMethodCode(method)
		name, err := auditMethodName(code)
		if err != nil || name != method {
			t.Fatalf("method %q -> code %d -> (%q, %v)", method, code, name, err)
		}
	}
	if _, err := auditMethodName(99); err == nil {
		t.Fatal("expected error for unknown method code")
	}
	if _, err := auditKindName(99); err == nil {
		t.Fatal("expected error for unknown kind code")
	}

	var out string
	scanner := scanAuditKind(&out)
	for _, input := range []any{int16(1), int32(2), int64(1), int(2)} {
		if err := scanner.Scan(input); err != nil {
			t.Fatalf("Scan(%T) failed: %v", input, err)
		}
	}
	if err := scanner.Scan("bad"); err == nil {
		t.Fatal("expected error scanning string into enumScanner")
	}
	if err := scanner.Scan(int16(99)); err == nil {
		t.Fatal("expected error scanning unknown enum code")
	}
}
