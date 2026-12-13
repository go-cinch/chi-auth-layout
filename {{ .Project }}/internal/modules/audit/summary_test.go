package audit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

func TestConfiguredAuditChartWindow(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	m.settings.MaxWindow = 4 * time.Hour
	from, to := int64(1000), int64(1000)+int64(4*time.Hour/time.Millisecond)+1
	if _, err := m.Summary(t.Context(), Filter{Kind: "login", From: &from, To: &to}, "trend"); !errors.Is(err, ErrFilter) {
		t.Fatal("paired chart range ignored maximum", err)
	}
	wantTo := from + int64(4*time.Hour/time.Millisecond)
	summary, err := m.Summary(t.Context(), Filter{Kind: "login", From: &from}, "trend")
	if err != nil {
		t.Fatalf("from-only summary failed: %v", err)
	}
	if summary.From == nil || summary.To == nil || *summary.From != from || *summary.To != wantTo {
		t.Fatalf("clamped summary bounds = [%v,%v], want [%d,%d]", summary.From, summary.To, from, wantTo)
	}
}

func TestSummaryChartsShareOptionalBounds(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	m.settings.MaxWindow = 2 * time.Hour
	for _, test := range []struct {
		name     string
		from, to *int64
		wantFrom int64
		wantTo   int64
	}{
		{"from", auditTime(3600000), nil, 3600000, 3600000 + int64(2*time.Hour/time.Millisecond)},
		{"to", nil, auditTime(10800000), 10800000 - int64(2*time.Hour/time.Millisecond), 10800000},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, err := m.Summary(t.Context(), Filter{Kind: "login", From: test.from, To: test.to}, "trend", "heatmap")
			if err != nil {
				t.Fatal(err)
			}
			if value.From == nil || value.To == nil || *value.From != test.wantFrom || *value.To != test.wantTo {
				t.Fatalf("summary bounds = [%v,%v], want [%d,%d]", value.From, value.To, test.wantFrom, test.wantTo)
			}
			if len(value.Trend) != 2 || value.BucketMS != 3600000 {
				t.Fatalf("trend: %+v", value)
			}
			if len(value.Heatmap) != 2 {
				t.Fatalf("heatmap: %+v", value.Heatmap)
			}
		})
	}
}

func TestSummaryMetricsBreakdownsAndTx(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	ctx := t.Context()

	const base int64 = 1760000000000 // aligned cleanly inside a range
	// Seed 11 login events:
	// - alice: 5 failures + 2 successes (total 7, failed 5)
	// - bob: 2 failures + 1 success (total 3, failed 2)
	// - carol: 1 mfa_challenge (total 1, failed 0, success 0)
	// Overall: total=11, success=3, failed=7, mfa_challenge=1, completed=10, success_rate=30.0
	for i := range 5 {
		mustRecord(t, m, auditctx.Event{
			Kind: "login", UserID: 1, Username: "alice", Module: "auth", Method: http.MethodPost,
			Path: "/pub/login", IP: "127.0.0.1", Status: 401, DurationMS: 20, OccurredAt: base + int64(i)*1000,
		})
	}
	for i := range 2 {
		mustRecord(t, m, auditctx.Event{
			Kind: "login", UserID: 1, Username: "alice", Module: "auth", Method: http.MethodPost,
			Path: "/pub/login", IP: "127.0.0.1", Status: 200, DurationMS: 10, OccurredAt: base + int64(10+i)*1000,
		})
	}
	for i := range 2 {
		mustRecord(t, m, auditctx.Event{
			Kind: "login", UserID: 2, Username: "bob", Module: "auth", Method: http.MethodPost,
			Path: "/pub/login", IP: "10.0.0.2", Status: 401, DurationMS: 40, OccurredAt: base + int64(20+i)*1000,
		})
	}
	mustRecord(t, m, auditctx.Event{
		Kind: "login", UserID: 2, Username: "bob", Module: "auth", Method: http.MethodPost,
		Path: "/pub/login", IP: "10.0.0.2", Status: 200, DurationMS: 30, OccurredAt: base + 30000,
	})
	mustRecord(t, m, auditctx.Event{
		Kind: "login", UserID: 3, Username: "carol", Module: "auth", Method: http.MethodPost,
		Path: "/pub/login", IP: "10.0.0.3", Status: 403, ErrorCode: "AUTH_LOGIN_MFA_REQUIRED", DurationMS: 15, OccurredAt: base + 40000,
	})

	for _, span := range []int64{3600000, 7 * 86400000} {
		s, err := m.Summary(ctx, Filter{Kind: "login", From: auditTime(base), To: auditTime(base + span), Timezone: "Asia/Shanghai"})
		if err != nil {
			t.Fatal(err)
		}
		if s.Total != 11 || s.Success != 3 || s.Failed != 7 || s.UniqueUsers != 3 || s.UniqueIPs != 3 || s.SuccessRate != 30 {
			t.Fatalf("metrics mismatch: %+v", s)
		}
		if len(s.Heatmap) == 0 || s.Heatmap[0].StartedAt != base || s.Heatmap[len(s.Heatmap)-1].EndedAt != base+span || s.Heatmap[0].Count != 11 || s.Heatmap[0].Failed != 7 || s.Heatmap[0].MFAChallenge != 1 {
			t.Fatalf("heatmap mismatch: %+v", s.Heatmap[0])
		}
		if len(s.Trend) == 0 || s.Trend[0].Success != 3 || s.Trend[0].Failure != 7 || s.Trend[0].MFAChallenge != 1 {
			t.Fatalf("trend mismatch: %+v", s.Trend[0])
		}
		if len(s.Modules) != 1 || s.Modules[0].Name != "auth" || len(s.Accounts) != 3 || len(s.RepeatedFailures) != 1 || s.RepeatedFailures[0].Name != "alice" || len(s.Sources) != 3 {
			t.Fatalf("breakdowns mismatch: modules=%+v accounts=%+v repeated=%+v sources=%+v", s.Modules, s.Accounts, s.RepeatedFailures, s.Sources)
		}
	}

	// Standalone repeated_failures query uses HAVING >= 5.
	rf, err := m.Summary(ctx, Filter{Kind: "login", From: auditTime(base), To: auditTime(base + 3600000)}, "repeated_failures")
	if err != nil || len(rf.RepeatedFailures) != 1 || rf.RepeatedFailures[0].Name != "alice" {
		t.Fatalf("standalone repeated_failures = %+v, %v", rf, err)
	}

	// Summary called inside an existing transaction reuses caller's tx.
	if err := store.Tx(ctx, func(txCtx context.Context) error {
		s, err := m.Summary(txCtx, Filter{Kind: "login", From: auditTime(base), To: auditTime(base + 3600000)}, "metrics", "modules")
		if err != nil || s.Total != 11 {
			return errors.New("in-tx summary mismatch")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Raw schema propagates query errors.
	raw := openRawModule(t)
	if _, err := raw.Summary(ctx, Filter{Kind: "operation"}); err == nil {
		t.Fatal("expected Summary error on raw schema")
	}
}

func TestBreakdownRejectsIdentifiers(t *testing.T) {
	t.Parallel()
	limits, _ := pagination.New(100, 100)
	m := New(&db.Store{}, limits, config.DefaultAudit())
	if _, err := m.breakdown(t.Context(), "", nil, "injected", 0); err == nil {
		t.Fatal("accepted unsafe identifier")
	}
}

func TestSummarySelectionFields(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	for _, fields := range [][]string{
		{"metrics", "trend", "modules"}, {"accounts", "repeated_failures"}, {"metrics"}, {"trend"}, {"heatmap"}, {"accounts"}, {"sources"}, {"repeated_failures"}, {"modules"},
	} {
		t.Run(strings.Join(fields, ","), func(t *testing.T) {
			has := func(field string) bool { return slices.Contains(fields, field) }
			value, err := m.Summary(t.Context(), Filter{Kind: "operation", From: auditTime(1), To: auditTime(3600000)}, fields...)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			body := map[string]json.RawMessage{}
			if err := json.Unmarshal(data, &body); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"total", "success", "failed", "unique_users", "unique_ips", "average_ms", "p95_ms", "success_rate", "trend", "bucket_ms", "heatmap", "heatmap_granularity", "accounts", "sources", "modules", "repeated_failures"} {
				field := name
				switch name {
				case "total", "success", "failed", "unique_users", "unique_ips", "average_ms", "p95_ms", "success_rate":
					field = "metrics"
				case "bucket_ms":
					field = "trend"
				case "heatmap_granularity":
					field = "heatmap"
				}
				if _, exists := body[name]; exists != has(field) {
					t.Fatalf("%s: %s", name, data)
				}
			}
			if has("metrics") && string(body["total"]) != "0" {
				t.Fatal(string(data))
			}
			if has("modules") && string(body["modules"]) != "[]" {
				t.Fatal(string(data))
			}
		})
	}
	if _, err := m.Summary(t.Context(), Filter{Kind: "login"}, "unknown"); err == nil {
		t.Fatal("accepted unknown field")
	}
}

func TestLoginAccountRankingLimitAndTies(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	recordUser := func(username string, total, failed int) {
		for i := range total {
			status := 200
			if i < failed {
				status = 401
			}
			mustRecord(t, m, auditctx.Event{
				Kind: "login", Username: username, Module: "auth", Method: http.MethodPost,
				Path: "/pub/login", Status: status, OccurredAt: 100 + int64(i),
			})
		}
	}
	recordUser("bravo", 3, 2)
	recordUser("alpha", 3, 2)
	recordUser("larger-total", 6, 2)
	recordUser("most-failures", 3, 3)

	result, err := m.Summary(t.Context(), Filter{Kind: "login", From: auditTime(1), To: auditTime(1000)}, "accounts")
	if err != nil {
		t.Fatal(err)
	}
	want := []Breakdown{
		{Name: "most-failures", Total: 3, Failed: 3},
		{Name: "larger-total", Total: 6, Failed: 2},
		{Name: "alpha", Total: 3, Failed: 2},
		{Name: "bravo", Total: 3, Failed: 2},
	}
	if !slices.Equal(result.Accounts, want) {
		t.Fatalf("ranked accounts = %+v, want %+v", result.Accounts, want)
	}
}

func TestDailyTrendUsesActualDayLength(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		month      time.Month
		day, hours int
	}{
		{time.March, 8, 23},
		{time.November, 1, 25},
	} {
		start := time.Date(2026, tc.month, tc.day, 0, 0, 0, 0, location)
		end := start.AddDate(0, 0, 1)
		from, to := start.Add(-time.Hour).UnixMilli(), end.Add(time.Hour).UnixMilli()
		s, err := m.Summary(t.Context(), Filter{Kind: "login", Timezone: location.String(), From: &from, To: &to}, "trend")
		if err != nil {
			t.Fatal(err)
		}
		want := []Bucket{
			{At: from, EndedAt: start.UnixMilli()},
			{At: start.UnixMilli(), EndedAt: start.Add(time.Duration(tc.hours) * time.Hour).UnixMilli()},
			{At: end.UnixMilli(), EndedAt: to},
		}
		if !slices.Equal(s.Trend, want) {
			t.Fatalf("%s daily intervals = %+v, want %+v", start, s.Trend, want)
		}
	}
}

func TestSummaryHeatmapExcludesUpperBound(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	from := int64(3600000)
	end := int64(7200000)
	mustRecord(t, m, auditctx.Event{Kind: "login", Username: "in", Module: "auth", Method: http.MethodPost, Path: "/pub/login", Status: 200, OccurredAt: from + 100})
	mustRecord(t, m, auditctx.Event{Kind: "login", Username: "in-fail", Module: "auth", Method: http.MethodPost, Path: "/pub/login", Status: 401, OccurredAt: from + 200})
	mustRecord(t, m, auditctx.Event{Kind: "login", Username: "at-end", Module: "auth", Method: http.MethodPost, Path: "/pub/login", Status: 401, OccurredAt: end})

	s, err := m.Summary(t.Context(), Filter{Kind: "login", From: &from, To: &end}, "heatmap")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Heatmap) != 1 || s.Heatmap[0].Count != 2 || s.Heatmap[0].Failed != 1 {
		t.Fatalf("heatmap included upper boundary event: %+v", s.Heatmap)
	}
}
