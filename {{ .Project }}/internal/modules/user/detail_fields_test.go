package user

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestDetailSelectionSkipsAssociations(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	ctx := t.Context()

	value, err := m.GetSelected(ctx, 1, report.Fields{"id"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil || string(encoded) != `{"id":1}` {
		t.Fatal(string(encoded), err)
	}
	// Nil fields delegates to full Get.
	full, err := m.GetSelected(ctx, 1, nil)
	if err != nil || full.Username != "super" {
		t.Fatalf("full get: %#v %v", full, err)
	}
	for _, fields := range []report.Fields{ {}, {"unknown"}, {"id", "id"}} {
		if _, err := m.GetSelected(ctx, 1, fields); err == nil {
			t.Fatal("accepted invalid selector", fields)
		}
	}
	if _, err := m.GetSelected(ctx, 0, report.Fields{"id"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.GetSelected(ctx, 999999, report.Fields{"id"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := newRawTestModule(t).GetSelected(ctx, 1, report.Fields{"id"}); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected DB error on empty schema: %v", err)
	}
}

func TestUserDetailProjectsEffectiveLockStatus(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateUserInput{
		Username: "expired_lock_user",
		Password: "secret1",
		Metadata: map[string]any{"language": "zh-CN"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an expired temporary lock (lock_expired_at = 1ms in the past).
	dbtest.Exec(t, store, `UPDATE t_user SET status = 2, lock_expired_at = 1 WHERE id = $1`, created.ID)

	detail, err := m.GetSelected(ctx, created.ID, report.Fields{"status", "metadata"})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != StatusActive || len(detail.Metadata) != 1 || detail.Metadata["language"] != "zh-CN" {
		t.Fatalf("unexpected effective detail: %#v", detail)
	}

	// Selecting permission_sources without id omits id from JSON while still populating permission_sources.
	psDetail, err := m.GetSelected(ctx, created.ID, report.Fields{"permission_sources"})
	if err != nil || psDetail.PermissionSources == nil || len(*psDetail.PermissionSources) != 1 {
		t.Fatalf("permission_sources detail: %#v %v", psDetail, err)
	}
	raw, err := json.Marshal(psDetail)
	if err != nil || strings.Contains(string(raw), `"username"`) || !strings.Contains(string(raw), `"permission_sources"`) {
		t.Fatalf("permission_sources JSON: %s %v", raw, err)
	}
}

func TestDetailHTTPSelectors(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	handler := m.HTTP()

	for _, q := range []string{"f=", "f=unknown", "f=id,id", "f=id&f=id", "broken=%ZZ"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/1?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/1?f=id", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"id":1}` {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+strconv.FormatInt(1, 10)+"?f=permission_sources", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"permission_sources"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
