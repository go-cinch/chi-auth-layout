package user

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func creationBucketsForTest(input SummaryInput, now time.Time) ([]report.ManagementPoint, error) {
	days, location, err := summaryWindow(input)
	if err != nil {
		return nil, err
	}
	return buildCreationBuckets(days, location, now), nil
}

func TestCreationBuckets(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 13, 3, 12, 30, 123000000, time.UTC)
	points, err := creationBucketsForTest(SummaryInput{}, now)
	if err != nil || len(points) != 14 || points[0].Date != "2026-09-30" || points[13].To != time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("default buckets: %#v %v", points, err)
	}
	for _, tc := range []struct {
		zone  string
		at    time.Time
		hours int64
		date  string
	}{
		{"America/New_York", time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC), 23, "2026-03-08"},
		{"America/New_York", time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC), 25, "2026-11-01"},
		{"Asia/Shanghai", now, 24, "2026-10-12"},
		{"America/Havana", time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC), 23, "2026-03-08"},
		{"America/Santiago", time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC), 23, "2026-09-06"},
	} {
		points, err = creationBucketsForTest(SummaryInput{Days: 30, TimeZone: tc.zone}, tc.at)
		if err != nil || len(points) != 30 {
			t.Fatalf("%s: %v", tc.zone, err)
		}
		found := false
		for i, p := range points {
			if i > 0 && points[i-1].To != p.From {
				t.Fatal("calendar buckets are not contiguous")
			}
			if p.To <= p.From {
				t.Fatalf("invalid bucket: %#v", p)
			}
			if p.Date == tc.date {
				found = true
				if p.To-p.From != tc.hours*int64(time.Hour/time.Millisecond) {
					t.Fatalf("DST duration: %#v", p)
				}
			}
		}
		if !found {
			t.Fatal("missing expected calendar date")
		}
		if last := points[len(points)-1]; last.From > tc.at.UnixMilli() || last.To <= tc.at.UnixMilli() {
			t.Fatalf("today must expose full containing day: %#v", last)
		}
	}
	for _, input := range []SummaryInput{ {Days: 1}, {Days: -1}, {Days: 31}, {TimeZone: "Local"}, {TimeZone: "Not/A_Zone"}} {
		if _, err := creationBucketsForTest(input, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %#v: %v", input, err)
		}
	}
}

func TestUserSummary(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	// Clear seeded users so exact counts are deterministic.
	dbtest.Exec(t, store, `DELETE FROM t_user`)
	nowMS, err := store.NowMS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Insert 4 users:
	// 1) pending (status=0), never logged in
	// 2) active (status=1), logged in today
	// 3) expired temp lock (status=2, lock_expired_at=1 -> effective active!), logged in 2 days ago
	// 4) permanently locked (status=2, lock_expired_at=0), logged in 40 days ago (outside 14d window)
	twoDaysAgo := nowMS - 2*int64(24*time.Hour/time.Millisecond)
	fortyDaysAgo := nowMS - 40*int64(24*time.Hour/time.Millisecond)
	dbtest.Exec(t, store, `
INSERT INTO t_user (username, code, status, lock_expired_at, created_at, last_logged_in_at) VALUES
	('sum_pending', 'SUMP0001', 0, NULL, $1, NULL),
	('sum_active',  'SUMA0002', 1, NULL, $1, $1),
	('sum_expired', 'SUME0003', 2, 1,    $2, $2),
	('sum_locked',  'SUML0004', 2, 0,    $3, $3)`, nowMS-1000, twoDaysAgo, fortyDaysAgo)

	value, err := m.Summary(ctx, SummaryInput{TimeZone: "Asia/Shanghai"})
	if err != nil || value.Total != 4 ||
		value.Counts["pending"] != 1 ||
		value.Counts["active"] != 2 ||
		value.Counts["locked"] != 1 ||
		value.Counts["recent_logged_in_users"] != 2 ||
		len(value.Trend) != 14 || value.Groups == nil {
		t.Fatalf("summary: %#v %v", value, err)
	}
	// Verify the last bucket exposes the full containing local day end.
	location, _ := time.LoadLocation("Asia/Shanghai")
	localNow := time.UnixMilli(nowMS).In(location)
	end := time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, 0, 0, 0, 0, location).UnixMilli()
	if value.Trend[len(value.Trend)-1].To != end {
		t.Fatalf("public day end unexpected: got %d want %d", value.Trend[len(value.Trend)-1].To, end)
	}

	// 30-day window.
	thirty, err := m.Summary(ctx, SummaryInput{Days: 30, TimeZone: "America/New_York"})
	if err != nil || len(thirty.Trend) != 30 || thirty.Counts["recent_logged_in_users"] != 2 {
		t.Fatalf("30-day summary: %#v %v", thirty, err)
	}

	// Selected fields: total only, counts only, trend only.
	totalOnly, err := m.Summary(ctx, SummaryInput{Fields: report.Fields{"total"}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(totalOnly)
	if err != nil || string(data) != `{"total":4}` {
		t.Fatalf("total only: %s %v", data, err)
	}
	countsOnly, err := m.Summary(ctx, SummaryInput{Fields: report.Fields{"counts"}})
	if err != nil || countsOnly.Counts["active"] != 2 || countsOnly.Counts["recent_logged_in_users"] != 2 {
		t.Fatalf("counts only: %#v %v", countsOnly, err)
	}
	trendOnly, err := m.Summary(ctx, SummaryInput{Fields: report.Fields{"trend"}})
	if err != nil || len(trendOnly.Trend) != 14 {
		t.Fatalf("trend only: %#v %v", trendOnly, err)
	}

	// Invalid inputs and DB error.
	if _, err := m.Summary(ctx, SummaryInput{Days: 2}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Summary(ctx, SummaryInput{Fields: report.Fields{"unknown"}}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := newRawTestModule(t).Summary(ctx, SummaryInput{}); err == nil {
		t.Fatal("expected summary error on empty schema")
	}
}

func TestUserSummaryHTTP(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	handler := m.HTTP()
	request := func(target string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	for _, q := range []string{"f=", "f=unknown", "f=total&f=counts", "f=total,total", "days=0", "days=15", "days=a", "days=14&days=30", "time_zone=", "time_zone=Local", "time_zone=Not/A_Zone", "x=y", "days=%zz"} {
		request("/summary?"+q, http.StatusBadRequest)
	}

	body := request("/summary?days=14&time_zone=Asia%2FShanghai", http.StatusOK)
	if !strings.Contains(body, `"pending":`) || !strings.Contains(body, `"recent_logged_in_users":`) || !strings.Contains(body, `"groups":[]`) {
		t.Fatal(body)
	}
	totalBody := request("/summary?f=total", http.StatusOK)
	if !strings.Contains(totalBody, `"total":`) || strings.Contains(totalBody, `"counts"`) {
		t.Fatal(totalBody)
	}

	w := httptest.NewRecorder()
	newRawTestModule(t).HTTP().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/summary", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("summary 500: %d %s", w.Code, w.Body.String())
	}

	for _, q := range []string{"created_from=", "created_from=-1", "created_to=9007199254740992", "created_to=no", "created_from=1&created_from=2", "created_from=2&created_to=2"} {
		request("/?"+q, http.StatusBadRequest)
	}
	request("/?created_from=100&created_to=200", http.StatusOK)
}
