package dictionary

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func values(raw string) UIPreferences {
	var result UIPreferences
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		panic(err)
	}
	return result
}

func TestPreferenceContract(t *testing.T) {
	t.Parallel()
	base := seedUIPreferences(t)
	encoded, _ := json.Marshal(base)
	if _, err := ParseUIPreferenceDefaults(encoded); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`null`, `{}`, `[]`, `broken`, `{"extra":true}`} {
		if _, err := ParseUIPreferenceDefaults([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{
		`null`, `[]`, `broken`, `{"unknown":{}}`, `{"theme":true}`, `{"theme":{"unknown":true}}`, `{"theme":{"mode":null}}`, `{"theme":{"mode":"unknown"}}`,
	} {
		if _, err := ParseUIPreferenceOverride([]byte(raw)); err == nil {
			t.Fatalf("override accepted %s", raw)
		}
	}
	for _, raw := range []string{
		`{"theme":{"mode":"auto","radius":"0","font_size":15,"color_primary":"#abcdef","builtin_type":"custom"}}`,
		`{"theme":{"font_size":22},"sidebar":{"width":160},"tabbar":{"max_count":30},"custom":{"default_table_size":10}}`,
		`{"app":{"watermark_content":"","watermark":false},"sidebar":{"width":320},"tabbar":{"max_count":0}}`,
		`{"copyright":{"company_site_link":"https://example.com","icp_link":"/legal"},"custom":{"default_table_size":200,"report_title":"report","enable_form_fullscreen":false}}`,
		`{"theme":null}`, `{"theme":{"mode":null}}`, `{}`,
	} {
		if err := ValidateUIPreferencePatch(values(raw)); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{
		`null`, `{"app":{"locale":"en-US"}}`, `{"app":{"access_mode":"backend"}}`, `{"theme":true}`,
		`{"theme":{"mode":"unknown"}}`, `{"theme":{"radius":0.5}}`, `{"theme":{"font_size":23}}`, `{"theme":{"font_size":16.5}}`, `{"theme":{"font_size":"16"}}`,
		`{"theme":{"font_size":14}}`, `{"sidebar":{"width":159}}`, `{"sidebar":{"width":321}}`, `{"tabbar":{"max_count":-1}}`,
		`{"custom":{"default_table_size":9}}`, `{"custom":{"default_table_size":201}}`,
		`{"app":{"watermark":"false"}}`, `{"app":{"timezone":"wrong/timezone"}}`, `{"sidebar":{"width":0}}`, `{"tabbar":{"max_count":31}}`,
		`{"custom":{"default_table_size":25}}`, `{"copyright":{"company_site_link":"javascript:alert(1)"}}`, `{"copyright":{"icp_link":"https://user:pass@example.com"}}`,
		`{"theme":{"color_primary":"url(https://example.com)"}}`, `{"widget":{"order":[]}}`, `{"widget":{"fullscreen_button_position":"fixed"}}`,
		`{"theme":{"mode":42}}`,
	} {
		if err := ValidateUIPreferencePatch(values(raw)); err == nil {
			t.Fatal("accepted", raw)
		}
	}

	order := base["widget"].(map[string]any)["order"].([]any)
	reordered := append([]any(nil), order...)
	reordered[0], reordered[1] = reordered[1], reordered[0]
	if err := ValidateUIPreferencePatch(UIPreferences{"widget": map[string]any{"order": reordered}}); err != nil {
		t.Fatal(err)
	}
	reordered[0] = reordered[1]
	if err := ValidateUIPreferencePatch(UIPreferences{"widget": map[string]any{"order": reordered}}); err == nil {
		t.Fatal("duplicate order")
	}

	if !SupportsPreferenceClient(UIPreferenceClient) || !SupportsPreferenceClient(TailPreferenceClient) || !SupportsPreferenceClient(ArtPreferenceClient) || !SupportsPreferenceClient(ShadcnPreferenceClient) || SupportsPreferenceClient("other") {
		t.Fatal("unexpected SupportsPreferenceClient result")
	}
}

func dictionarySeed(t *testing.T, key string) []byte {
	t.Helper()
	files, err := filepath.Glob("../../infra/db/migrations/*-02-dictionary-default-data.sql")
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`'` + regexp.QuoteMeta(key) + `',\s*'[^']+',\s*\$json\$((?s:.*?))\$json\$::JSONB`)
	match := pattern.FindStringSubmatch(string(raw))
	if len(match) != 2 {
		t.Fatalf("missing %s seed", key)
	}
	return []byte(match[1])
}

func seedUIPreferences(t *testing.T) UIPreferences {
	t.Helper()
	value, err := ParseUIPreferenceDefaults(dictionarySeed(t, UIPreferencePCBaseKey))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestUIPreferenceDefaults(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	if _, err := m.UIPreferenceDefaults(ctx, "other"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	// All seeded PC clients resolve cleanly from migrated PostgreSQL.
	for _, client := range []string{UIPreferenceClient, TailPreferenceClient, ArtPreferenceClient, ShadcnPreferenceClient} {
		if _, err := m.UIPreferenceDefaults(ctx, client); err != nil {
			t.Fatalf("client %s: %v", client, err)
		}
	}

	// Verify shadcn override merges cleanly over the PC base.
	dbtest.Exec(t, store, `UPDATE t_dictionary SET value = $1::jsonb WHERE dictionary_key = $2`,
		`{"theme":{"mode":"auto","radius":"0.5","builtin_type":"vercel"},"footer":{"enable":true}}`, ShadcnPreferenceDictionaryKey)
	merged, err := m.UIPreferenceDefaults(ctx, ShadcnPreferenceClient)
	if err != nil {
		t.Fatal(err)
	}
	if merged["theme"].(map[string]any)["builtin_type"] != "vercel" || merged["footer"].(map[string]any)["enable"] != true {
		t.Fatalf("unexpected merged shadcn defaults: %+v", merged)
	}

	// Invalid client override JSON fails.
	dbtest.Exec(t, store, `UPDATE t_dictionary SET value = '{"theme":{"mode":"invalid"}}'::jsonb WHERE dictionary_key = $1`, UIPreferenceDictionaryKey)
	if _, err := m.UIPreferenceDefaults(ctx, UIPreferenceClient); err == nil {
		t.Fatal("invalid override accepted")
	}

	// Disabled client row fails with ErrRequiredDisabled.
	dbtest.Exec(t, store, `UPDATE t_dictionary SET enabled = FALSE, value = '{}'::jsonb WHERE dictionary_key = $1`, UIPreferenceDictionaryKey)
	if _, err := m.UIPreferenceDefaults(ctx, UIPreferenceClient); !errors.Is(err, ErrRequiredDisabled) {
		t.Fatalf("disabled client row: %v", err)
	}

	// Missing client row fails with ErrRequiredMissing.
	dbtest.Exec(t, store, `DELETE FROM t_dictionary WHERE dictionary_key = $1`, UIPreferenceDictionaryKey)
	if _, err := m.UIPreferenceDefaults(ctx, UIPreferenceClient); !errors.Is(err, ErrRequiredMissing) {
		t.Fatalf("missing client row: %v", err)
	}

	// Invalid base defaults fail.
	dbtest.Exec(t, store, `UPDATE t_dictionary SET value = '{}'::jsonb WHERE dictionary_key = $1`, UIPreferencePCBaseKey)
	if _, err := m.UIPreferenceDefaults(ctx, TailPreferenceClient); err == nil {
		t.Fatal("invalid base defaults accepted")
	}

	// Database error propagates.
	rawModule, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.UIPreferenceDefaults(ctx, UIPreferenceClient); err == nil {
		t.Fatal("missing database error")
	}
}

func TestShadcnPreferencePaletteIsClientSpecific(t *testing.T) {
	t.Parallel()
	patch := UIPreferences{"theme": map[string]any{"builtin_type": "discord"}}
	if ValidateUIPreferencePatch(patch, ShadcnPreferenceClient) != nil || ValidateUIPreferencePatch(patch, UIPreferenceClient) == nil {
		t.Fatal("palette validation lost client scope")
	}
	if preferenceDictionaryKey(ShadcnPreferenceClient) != ShadcnPreferenceDictionaryKey {
		t.Fatal("wrong dictionary")
	}
}
