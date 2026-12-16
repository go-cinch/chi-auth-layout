package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/idempotency"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules"
	authmodule "{{ .Computed.module_name_final }}/internal/modules/auth"
	dictionarymodule "{{ .Computed.module_name_final }}/internal/modules/dictionary"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	metadatamodule "{{ .Computed.module_name_final }}/internal/modules/metadata"
)

func TestGeneratedModulesReuseBusinessInstances(t *testing.T) {
	store := dbtest.OpenRaw(t)
	limits, err := pagination.New(10000, 200)
	if err != nil {
		t.Fatal(err)
	}
	a := &Application{localization: localization.New(), db: store, pagination: limits, authenticator: testAuthenticator(t), verification: &authmodule.Verification{}}
	a.dictionaryModule, err = dictionarymodule.New(a.db, dictionarymodule.NewMemoryValueCache(), 10*time.Minute, limits)
	if err != nil {
		t.Fatal(err)
	}
	a.metadataModule, err = metadatamodule.New(a.db, a.localization)
	if err != nil {
		t.Fatal(err)
	}
	a.auditSettings = config.DefaultAudit()
	a.wireBusinessModules()
	want := map[string]modules.HTTPModule{
		"/audit":         a.auditModule,
		"/action":        a.actionModule,
		"/msg":           a.msgModule,
		"/mail-template": a.mailTemplateModule,
		"":               a.authModule,
		"/dictionary":    a.dictionaryModule,
		"/metadata":      a.metadataModule,
		"/role":          a.roleModule,
		"/user":          a.userModule,
		"/user-group":    a.groupModule,
	}
	wantRiver := map[modules.RiverModule]bool{
		a.auditModule: true,
		a.authModule:  true,
		a.msgModule:   true,
	}
	// Rebuilding the transport registry must never rebuild a business module.
	for range 2 {
		registered{{ if .Computed.enable_grpc_final }}, _{{ end }}, riverRegistered := a.generatedModules()
		if len(registered) != len(want) {
			t.Fatalf("registered %d modules, want %d", len(registered), len(want))
		}
		if len(riverRegistered) != len(wantRiver) {
			t.Fatalf("registered %d river modules, want %d", len(riverRegistered), len(wantRiver))
		}
		seen := make(map[string]bool)
		for _, module := range registered {
			name := module.Name()
			if seen[name] {
				t.Fatalf("duplicate module %s", name)
			}
			seen[name] = true
			if module != want[name] {
				t.Errorf("%s registered a different instance: got %p, want %p", name, module, want[name])
			}
		}
		seenRiver := make(map[modules.RiverModule]bool)
		for _, module := range riverRegistered {
			if seenRiver[module] {
				t.Fatalf("duplicate river module %T", module)
			}
			seenRiver[module] = true
			if !wantRiver[module] {
				t.Errorf("unexpected river module instance: %T (%p)", module, module)
			}
		}
	}
}

func TestBusinessModuleWiring(t *testing.T) {
	store := dbtest.Open(t)
	dbtest.SeedParticipants(t, store)
	dbtest.Exec(t, store, `DELETE FROM t_user_action_relation WHERE user_id=7`)
	a := &Application{localization: localization.New(), db: store, authenticator: testAuthenticator(t), idempotencyKeys: idempotency.NewMemoryStore(), verification: &authmodule.Verification{}}
	a.auditSettings = config.DefaultAudit()
	a.wireBusinessModules()
	cfg := &config.Config{}
	cfg.Idempotency.TTL = time.Minute
	mounted{{ if .Computed.enable_grpc_final }}, _{{ end }}, _ := a.generatedModules()
	router, err := a.newRouter(cfg, mounted)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := a.authenticator.Issue(authn.Identity{Methods: authn.Methods{Primary: authn.Password}, CredentialVersion: 1, UserID: 7, Username: "operator", Code: "TESTUSR7"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/user/7", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"actions":[]`) {
		t.Fatalf("injected user route: %d %s", w.Code, w.Body.String())
	}
}

func TestBusinessModuleWiringPropagatesServerEnvToMailTemplates(t *testing.T) {
	t.Parallel()
	store := dbtest.Open(t)
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"account": "owner", "code": "123456", "expires_at": "2030-01-01T00:00:00+08:00"}
	for _, tc := range []struct {
		env, lang, want string
	}{
		{"dev", "zh-CN", "【dev】登录验证码"},
		{"dev", "en-US", "[dev] Sign-in code"},
		{"prod", "zh-CN", "登录验证码"},
		{"prod", "en-US", "Sign-in code"},
	} {
		a := &Application{
			serverEnv:     tc.env,
			localization:  localization.New(),
			db:            store,
			pagination:    limits,
			authenticator: testAuthenticator(t),
			verification:  &authmodule.Verification{},
			auditSettings: config.DefaultAudit(),
		}
		a.wireBusinessModules()
		subject, _, _, err := a.mailTemplateModule.RenderPublished(t.Context(), "auth.sign_in_code", tc.lang, values)
		if err != nil || subject != tc.want {
			t.Fatalf("env=%q lang=%q: subject=%q err=%v, want %q", tc.env, tc.lang, subject, err, tc.want)
		}
	}
}

func TestInitializeDictionaryLoadsLocalizationBeforeWiring(t *testing.T) {
	store := dbtest.Open(t)
	limits, err := pagination.New(10000, 200)
	if err != nil {
		t.Fatal(err)
	}
	a := &Application{db: store, pagination: limits}
	cfg := &config.Config{}
	cache := dictionarymodule.NewMemoryValueCache()
	if err := a.initializeDictionary(t.Context(), cfg, cache); err == nil || !strings.Contains(err.Error(), "initialize dictionary module") {
		t.Fatalf("invalid dictionary configuration = %v", err)
	}
	cfg.Dictionary.CacheTTL = 10 * time.Minute
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.initializeDictionary(canceled, cfg, cache); err == nil || !strings.Contains(err.Error(), "initialize localization") {
		t.Fatalf("localization error = %v", err)
	}
	if a.dictionaryModule != nil || a.metadataModule != nil || a.localization != nil {
		t.Fatal("failed localization initialization published a dictionary module")
	}
	// Neither required dictionary may be disabled or missing when the server starts.
	for _, key := range []string{dictionarymodule.TimezoneDictionaryKey, dictionarymodule.UIPreferenceDictionaryKey} {
		dbtest.Exec(t, store, `UPDATE t_dictionary SET enabled=FALSE WHERE dictionary_key=$1`, key)
		if err := a.initializeDictionary(t.Context(), cfg, cache); !errors.Is(err, dictionarymodule.ErrRequiredDisabled) {
			t.Fatalf("%s disabled: got %v", key, err)
		}
		if a.dictionaryModule != nil || a.metadataModule != nil || a.localization != nil {
			t.Fatal("invalid dictionaries published")
		}
		dbtest.Exec(t, store, `UPDATE t_dictionary SET enabled=TRUE WHERE dictionary_key=$1`, key)
	}
	if err := a.initializeDictionary(t.Context(), cfg, cache); err != nil {
		t.Fatal(err)
	}
	if a.dictionaryModule == nil || a.metadataModule == nil || a.localization == nil {
		t.Fatal("successful initialization did not publish dictionary, metadata and localization")
	}
}

func TestRecordAllRegisteredRoutes(t *testing.T) {
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	application := &Application{
		pagination:       limits,
		verification:     &authmodule.Verification{},
		dictionaryModule: &dictionarymodule.Module{},
		metadataModule:   &metadatamodule.Module{},
	}
	application.wireBusinessModules()

	mounted{{ if .Computed.enable_grpc_final }}, _{{ end }}, _ := application.generatedModules()
{{- if .Computed.enable_health_check_final }}
	mounted = append([]modules.HTTPModule{server.NewHealth()}, mounted...)
{{- end }}
	server.RecordModuleCatalog(mounted...)
}
