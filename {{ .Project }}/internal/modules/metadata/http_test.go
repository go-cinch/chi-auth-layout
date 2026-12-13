package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

type fakePublishGuardPolicy struct {
	fakeAdminPolicy
	publishErr error
}

func (f fakePublishGuardPolicy) RequireMetadataPublishAllowed(context.Context, localization.Catalog, localization.Catalog, map[string]string, map[string]string, map[string]string) error {
	return f.publishErr
}

func TestHTTPGetAndPublish(t *testing.T) {
	t.Parallel()
	m, store, _ := openMinimalModule(t)
	handler := m.HTTP()
	if m.Name() != "/metadata" {
		t.Fatalf("Name() = %q, want /metadata", m.Name())
	}

	// GET 200
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Unmatched route 404
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/unknown", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unmatched route status = %d, want 404", rec.Code)
	}

	// PATCH 400 invalid JSON
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewBufferString("{bad")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH invalid JSON status = %d, want 400", rec.Code)
	}

	// PATCH 400 missing expected_revisions
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewBufferString(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH missing revisions status = %d, want 400", rec.Code)
	}

	revs := Revisions{Core: 1, Scopes: map[string]int32{"admin": 1, "h5": 1}, Locales: map[string]int32{"zh-CN": 1, "en-US": 1}}
	body, _ := json.Marshal(PublishInput{ExpectedRevisions: &revs})

	// PATCH 403 forbidden
	m.SetPermissionAdministration(fakeAdminPolicy{allow: false})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PATCH forbidden status = %d, want 403", rec.Code)
	}

	// PATCH 403 forbidden (ErrPermissionGrantRequired from publish guard)
	m.SetPermissionAdministration(fakePublishGuardPolicy{
		fakeAdminPolicy: fakeAdminPolicy{allow: true},
		publishErr:      authn.ErrPermissionGrantRequired,
	})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PATCH publish guard forbidden status = %d, want 403", rec.Code)
	}

	// PATCH 409 version conflict
	m.SetPermissionAdministration(fakeAdminPolicy{allow: true})
	wrongRevs := Revisions{Core: 99, Scopes: map[string]int32{"admin": 1, "h5": 1}, Locales: map[string]int32{"zh-CN": 1, "en-US": 1}}
	conflictBody, _ := json.Marshal(PublishInput{ExpectedRevisions: &wrongRevs})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(conflictBody)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("PATCH conflict status = %d, want 409", rec.Code)
	}

	// PATCH 200 success (no-op revision match)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH success status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Missing metadata row -> GET 404 and PATCH 404
	dbtest.Exec(t, store, `DELETE FROM t_system_metadata WHERE id = 1`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing status = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(body)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("PATCH missing status = %d, want 404", rec.Code)
	}

	// DB error on empty schema -> GET 500 and PATCH 500
	rawStore := dbtest.OpenRaw(t)
	rawMod, err := New(rawStore, localization.New())
	if err != nil {
		t.Fatal(err)
	}
	rawMod.SetPermissionAdministration(fakeAdminPolicy{allow: true})
	rawHandler := rawMod.HTTP()

	rec = httptest.NewRecorder()
	rawHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET db error status = %d, want 500", rec.Code)
	}
	rec = httptest.NewRecorder()
	rawHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(body)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("PATCH db error status = %d, want 500", rec.Code)
	}
}
