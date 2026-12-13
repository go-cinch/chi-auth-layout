package auth

import (
	"encoding/json"
	"slices"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestSelfLanguagePreference(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	dbtest.Exec(t, store, `UPDATE t_user_security SET metadata='{"email_binding_skipped":true}'::jsonb WHERE user_id=3`)
	for _, language := range []string{"zh-CN", "en-US"} {
		response := emailHTTP(t, m, ctx, "PATCH", "/info", map[string]any{"metadata": map[string]string{"language": language}})
		if response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
		info, err := m.InfoSelected(ctx, "admin", []string{"metadata"})
		if err != nil || info.Metadata.Language != language || !info.Metadata.EmailBindingSkipped {
			t.Fatal(info, err)
		}
	}
	for _, metadata := range []any{
		map[string]any{"language": ""}, map[string]any{"language": "unregistered"},
		map[string]any{"language": 42}, map[string]any{"language": nil},
		map[string]any{"language": "en-US", "email_binding_skipped": true},
		map[string]any{"language": "en-US", "admin": true},
	} {
		response := emailHTTP(t, m, ctx, "PATCH", "/info", map[string]any{"metadata": metadata})
		if response.Code != 400 {
			t.Fatal(metadata, response.Code, response.Body.String())
		}
	}
	if response := emailHTTP(t, m, t.Context(), "PATCH", "/info", map[string]any{"metadata": map[string]string{"language": "en-US"}}); response.Code != 401 {
		t.Fatal(response.Code)
	}
	identity, _ := authn.FromContext(ctx)
	identity.PasswordResetRequired = true
	if err := m.UpdateLanguage(verificationContextWithIdentity(t, ctx, identity), "en-US"); err != authn.ErrPasswordResetRequired {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
	if err := m.UpdateLanguage(ctx, "en-US"); err != ErrUnauthorized {
		t.Fatal(err)
	}
}

func TestPublicOptionsUseConfiguredLanguages(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	catalog := localizer.Current()
	catalog.DefaultLocale = "fr-FR"
	catalog.Locales = []localization.Language{
		{Tag: "fr-FR", Name: "Français", Enabled: true}, {Tag: "en-US", Name: "English", Enabled: false}}
	delete(catalog.Messages, "zh-CN")
	catalog.Messages["fr-FR"] = localization.Messages{Frontend: map[string]any{}}
	raw, _ := json.Marshal(catalog)
	if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}
	response := emailHTTP(t, m, t.Context(), "GET", "/pub/opt", nil)
	var options SystemProperties
	if err := json.Unmarshal(response.Body.Bytes(), &options); err != nil {
		t.Fatal(err)
	}
	if options.DefaultLocale != catalog.DefaultLocale || len(options.Locales) != 1 || options.Locales[0].Name != "Français" {
		t.Fatal(options)
	}
	for _, locale := range options.Locales {
		if !locale.Enabled {
			t.Fatal("disabled option exposed")
		}
	}
}

func TestSelfTimezonePreference(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	if err := m.UpdateLanguage(ctx, "zh-CN"); err != nil {
		t.Fatal(err)
	}
	for _, timezone := range []string{"UTC", "Asia/Tokyo", "America/New_York", "Europe/London"} {
		response := emailHTTP(t, m, ctx, "PATCH", "/info", map[string]any{"metadata": map[string]string{"timezone": timezone}})
		if response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
		info, err := m.InfoSelected(ctx, "admin", []string{"metadata"})
		if err != nil || info.Metadata.Timezone != timezone || info.Metadata.Language != "zh-CN" {
			t.Fatal(info, err)
		}
	}
	for _, metadata := range []any{
		map[string]any{"timezone": ""}, map[string]any{"timezone": "Local"}, map[string]any{"timezone": "+08:00"},
		map[string]any{"timezone": "Invalid/Timezone"}, map[string]any{"timezone": "Asia/Tokyo "}, map[string]any{"timezone": 42}, map[string]any{"timezone": nil},
		map[string]any{"timezone": "Asia/Tokyo", "language": "zh-CN"}, map[string]any{"timezone": "Asia/Tokyo", "email_binding_skipped": true},
		map[string]any{"timezone": "Asia/Tokyo", "ui_preferences": map[string]any{"vben_pc": map[string]any{}}},
	} {
		if response := emailHTTP(t, m, ctx, "PATCH", "/info", map[string]any{"metadata": metadata}); response.Code != 400 {
			t.Fatal(metadata, response.Code, response.Body.String())
		}
	}
	if err := m.UpdateTimezone(t.Context(), "UTC"); err != ErrUnauthorized {
		t.Fatal(err)
	}
	identity, _ := authn.FromContext(ctx)
	identity.PasswordResetRequired = true
	if err := m.UpdateTimezone(verificationContextWithIdentity(t, ctx, identity), "UTC"); err != authn.ErrPasswordResetRequired {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
	if err := m.UpdateTimezone(ctx, "UTC"); err != ErrUnauthorized {
		t.Fatal(err)
	}
}

func TestProfileActionsFollowScopedTransportGrants(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	ctx := authenticatedContext(t, manager, m.sessions)
	cases := []struct {
		name   string
		method string
		path   string
		want   []string
	}{
		{name: "none"},
		{name: "test totp", method: "POST", path: "/totp/test", want: []string{"test_totp"}},
		{name: "self login audit", method: "GET", path: "/audit/self/login", want: []string{"self_login_audit"}},
		{name: "self operation audit", method: "GET", path: "/audit/self/operation", want: []string{"self_operation_audit"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearUserPermissions(t, store, 3)
			if tc.path != "" {
				cfg := permissionConfig(localizer, tc.method, tc.path)
				grantCustomAction(t, store, 3, "TSTPROF2", "admin:read:system:user", cfg)
			}
			p, err := m.userInfoPermission(ctx, 3, "admin")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(p.ProfileActions, tc.want) {
				t.Fatalf("got %v, want %v", p.ProfileActions, tc.want)
			}
		})
	}
}
