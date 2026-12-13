package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

type uiDefaultsStub struct {
	calls int
	err   error
}

func (s *uiDefaultsStub) UIPreferenceDefaults(context.Context, string) (dictionary.UIPreferences, error) {
	s.calls++
	return dictionary.UIPreferences{"theme": map[string]any{"mode": "dark", "radius": "0.25"}}, s.err
}

func uiChanges(raw string) map[string]dictionary.UIPreferences {
	var value map[string]dictionary.UIPreferences
	_ = json.Unmarshal([]byte(raw), &value)
	return value
}

func TestUIPreferenceSelectorsAndPublicDefaults(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	source := &uiDefaultsStub{}
	m.SetUIPreferenceSource(source)
	ctx := authenticatedContext(t, manager, m.sessions)
	for _, path := range []string{"/pub/opt?ui=unknown", "/pub/opt?ui=vben_pc&ui=vben_pc", "/info?f=ui_preferences", "/info?f=id&ui=vben_pc", "/info?ui=vben_pc"} {
		response := emailHTTP(t, m, ctx, "GET", path, nil)
		if response.Code != 400 {
			t.Fatal(path, response.Code, response.Body.String())
		}
	}
	response := emailHTTP(t, m, t.Context(), "GET", "/pub/opt?ui=vben_pc", nil)
	var public SystemProperties
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &public) != nil || public.UIPreferences["vben_pc"] == nil {
		t.Fatal(response.Code, response.Body.String())
	}
	dbtest.Exec(t, store, `UPDATE t_user SET metadata='{"ui_preferences":{"vben_pc":{"theme":{"mode":"light"}}}}'::jsonb WHERE id=3`)
	info, err := m.InfoSelected(ctx, "admin", []string{"ui_preferences"}, "vben_pc")
	if err != nil || info.UIPreferences["vben_pc"]["theme"].(map[string]any)["mode"] != "light" {
		t.Fatal(info, err)
	}
	if source.calls != 2 {
		t.Fatal(source.calls)
	}
	source.err = errors.New("offline")
	if response := emailHTTP(t, m, ctx, "GET", "/pub/opt?ui=vben_pc", nil); response.Code != 500 {
		t.Fatal(response.Code)
	}
	if _, err := preferenceClient(url.Values{"ui": {}}); err == nil {
		t.Fatal("empty selector")
	}
	m.SetUIPreferenceSource(nil)
	if _, err := m.uiDefaults(ctx, "vben_pc"); err == nil {
		t.Fatal("missing dependency")
	}
	if _, err := m.uiDefaults(ctx, "other"); err != ErrInvalid {
		t.Fatal(err)
	}
}

func TestUpdateUIPreferences(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	source := &uiDefaultsStub{}
	m.SetUIPreferenceSource(source)
	ctx := authenticatedContext(t, manager, m.sessions)
	for _, raw := range []string{`{}`, `{"other":{}}`, `{"vben_pc":{},"other":{}}`, `{"vben_pc":{"app":{"locale":"en-US"}}}`} {
		if _, err := m.UpdateUIPreferences(ctx, uiChanges(raw)); err != ErrInvalid {
			t.Fatal(raw, err)
		}
	}
	if _, err := m.UpdateUIPreferences(t.Context(), uiChanges(`{"vben_pc":{}}`)); err != ErrUnauthorized {
		t.Fatal(err)
	}
	identity, _ := authn.FromContext(ctx)
	identity.PasswordResetRequired = true
	if _, err := m.UpdateUIPreferences(verificationContextWithIdentity(t, ctx, identity), uiChanges(`{"vben_pc":{}}`)); err != authn.ErrPasswordResetRequired {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET metadata='{"ui_preferences":{"vben_pc":{"theme":{"mode":"light"}}}}'::jsonb WHERE id=3`)
	response := emailHTTP(t, m, ctx, "PATCH", "/info", map[string]any{"metadata": map[string]any{"ui_preferences": uiChanges(`{"vben_pc":{"theme":{"radius":"0.5"}}}`)}})
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var result UIPreferencesResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.UIPreferences["vben_pc"] == nil {
		t.Fatal(result, err)
	}
	theme := result.UIPreferences["vben_pc"]["theme"].(map[string]any)
	if theme["mode"] != "light" || theme["radius"] != "0.5" {
		t.Fatalf("unexpected merged theme: %#v", theme)
	}
	// Reset clears the overrides back to defaults.
	resetResult, err := m.UpdateUIPreferences(ctx, uiChanges(`{"vben_pc":null}`))
	if err != nil || resetResult.UIPreferences["vben_pc"]["theme"].(map[string]any)["mode"] != "dark" {
		t.Fatal(resetResult, err)
	}
	source.err = errors.New("defaults offline")
	if _, err := m.UpdateUIPreferences(ctx, uiChanges(`{"vben_pc":{}}`)); err == nil {
		t.Fatal("source failure ignored")
	}
	source.err = nil
	// Stale credential version returns ErrUnauthorized.
	dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
	if _, err := m.UpdateUIPreferences(ctx, uiChanges(`{"vben_pc":{}}`)); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestArtPreferenceIsolation(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	m.SetUIPreferenceSource(&uiDefaultsStub{})
	ctx := authenticatedContext(t, manager, m.sessions)
	for _, client := range []string{"art_pc", "vben_pc"} {
		res := emailHTTP(t, m, ctx, "GET", "/pub/opt?ui="+client, nil)
		var public SystemProperties
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &public) != nil || len(public.UIPreferences) != 1 || public.UIPreferences[client] == nil {
			t.Fatalf("wrong defaults for %s", client)
		}
		result, err := m.UpdateUIPreferences(ctx, uiChanges(`{"`+client+`":{"theme":{"radius":"0.5"}}}`))
		if err != nil || len(result.UIPreferences) != 1 || result.UIPreferences[client] == nil {
			t.Fatal(result, err)
		}
	}
	if _, err := m.UpdateUIPreferences(ctx, uiChanges(`{"art_pc":null,"vben_pc":null}`)); err != ErrInvalid {
		t.Fatal(err)
	}
}
