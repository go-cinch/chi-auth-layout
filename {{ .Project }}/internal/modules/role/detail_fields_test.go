package role

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestDetailSelection(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateRoleInput{
		Name:        "Detail Role",
		Word:        "detail_role",
		ActionCodes: []string{dbtest.ActionCode(t, store, testWordDashboard)},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Nil fields delegates to full Get.
	full, err := m.GetSelected(ctx, created.ID, nil)
	if err != nil || full.ID != created.ID || len(full.Actions) != 1 {
		t.Fatalf("nil fields get: %#v %v", full, err)
	}

	// Selecting only "id" skips association lookups even with nil actions module.
	noActions := &Module{store: m.store}
	value, err := noActions.GetSelected(ctx, created.ID, report.Fields{"id"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil || string(encoded) != fmt.Sprintf(`{"id":%d}`, created.ID) {
		t.Fatal(string(encoded), err)
	}

	// Selecting only "manageable" fetches id internally and computes manageable.
	m.SetPermissionAdministration(rolePermissionPolicy{grant: true, manageable: map[int64]bool{created.ID: true}})
	managed, err := m.GetSelected(authenticatedContext(t), created.ID, report.Fields{"manageable"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(managed)
	if err != nil || string(encoded) != `{"manageable":true}` {
		t.Fatalf("manageable projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{
		{},
		{"unknown"},
		{"id", "id"},
	} {
		if _, err := m.GetSelected(ctx, created.ID, fields); err == nil {
			t.Fatal("accepted invalid selector", fields)
		}
	}
	if _, err := m.GetSelected(ctx, 0, report.Fields{"id"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.GetSelected(ctx, 999999, report.Fields{"id"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	rawModule, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.GetSelected(ctx, 1, report.Fields{"id"}); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestDetailHTTPSelectors(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	created, err := m.Create(t.Context(), CreateRoleInput{Name: "HTTP Detail", Word: "http_detail"})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/%d", created.ID)
	handler := m.HTTP()

	for _, q := range []string{"f=", "f=unknown", "f=id,id", "f=id&f=id", "broken=%ZZ"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?f=id", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != fmt.Sprintf(`{"id":%d}`, created.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
}
