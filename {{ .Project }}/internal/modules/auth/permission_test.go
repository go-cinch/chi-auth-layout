package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/modules/localization"

{{- if .Computed.enable_grpc_final }}
	"{{ .Computed.module_name_final }}/internal/common/authn"
{{- end }}
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules"
	"{{ .Computed.module_name_final }}/internal/modules/action"

	"github.com/go-chi/chi/v5"
)

func installAuthCatalog(t *testing.T, localizer *localization.Module) {
	t.Helper()
	c := localization.Catalog{SchemaVersion: 2, DefaultLocale: "en-US", Scopes: []string{"admin"}, Operations: []string{"read", "create", "update", "delete"}, Locales: []localization.Language{ {Tag: "en-US", Name: "English", Enabled: true}}, Messages: map[string]localization.Messages{"en-US": {}}, ResourceCatalog: localization.ResourceCatalog{Resources: map[string]localization.Resource{}, Buttons: map[string]localization.Feature{}}}
	for _, key := range []string{"admin:system:user", "admin:system:info", "admin:account:profile"} {
		c.ResourceCatalog.Resources[key] = localization.Resource{Kind: "resource", Operations: map[string]localization.ResourceOperation{
			"read": {EntryKeys: []string{}, ButtonKeys: []string{key + ":transport"}}, "update": {EntryKeys: []string{}, ButtonKeys: []string{key + ":modify"}}}}
		c.ResourceCatalog.Buttons[key+":transport"] = localization.Feature{Btn: []string{}, HTTP: []localization.HTTPPath{}, GRPC: []string{}}
		c.ResourceCatalog.Buttons[key+":modify"] = localization.Feature{Btn: []string{}, HTTP: []localization.HTTPPath{ {Method: "POST", Path: "/challenge"}, {Method: "PATCH", Path: "/reset/pwd"}}, GRPC: []string{}}
	}
	r := c.ResourceCatalog.Resources["admin:system:user"]
	r.Entries = map[string]localization.ResourceEntry{"admin:menu:system:user": {Path: "/system/user", ParentMenuKey: "admin:menu:system"}}
	r.Operations["read"] = localization.ResourceOperation{EntryKeys: []string{"admin:menu:system:user"}, ButtonKeys: []string{"admin:system:user:query", "admin:system:user:transport"}}
	r.Operations["update"] = localization.ResourceOperation{EntryKeys: []string{}, ButtonKeys: []string{"admin:system:user:edit", "admin:system:user:reset-totp"}}
	c.ResourceCatalog.Resources["admin:system:user"] = r
	c.ResourceCatalog.Buttons["admin:system:user:query"] = localization.Feature{Btn: []string{"admin:btn:system:user:query"}, HTTP: []localization.HTTPPath{ {Method: "GET", Path: "/user"}}, GRPC: []string{}}
	c.ResourceCatalog.Buttons["admin:system:user:edit"] = localization.Feature{Btn: []string{"admin:btn:system:user:edit"}, HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/user/{id}"}}, GRPC: []string{}}
	c.ResourceCatalog.Buttons["admin:system:user:reset-totp"] = localization.Feature{
		Btn: []string{"admin:btn:system:user:reset-totp"}, HTTP: []localization.HTTPPath{ {Method: "POST", Path: "/totp/reset/{id}"}}, GRPC: []string{},
	}
	delete(c.ResourceCatalog.Buttons, "admin:system:user:modify")
	c.ResourceCatalog.Resources["admin:system:scope"] = localization.Resource{Kind: "resource", PermissionScope: "*"}
	current := localizer.Current()
	c.Messages = current.Messages
	c.Locales = current.Locales
	c.DefaultLocale = current.DefaultLocale
	raw, _ := json.Marshal(c)
	if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(localizer.Reset)
}

func permissionConfig(localizer *localization.Module, method, path string) string {
	c := localizer.Current()
	for _, key := range []string{"admin:system:user:transport", "admin:system:info:transport", "admin:account:profile:transport", "admin:account:profile:modify"} {
		f := c.ResourceCatalog.Buttons[key]
		f.HTTP = []localization.HTTPPath{ {Method: method, Path: path}}
		c.ResourceCatalog.Buttons[key] = f
	}
	f := c.ResourceCatalog.Buttons["admin:system:user:query"]
	f.HTTP = []localization.HTTPPath{}
	c.ResourceCatalog.Buttons["admin:system:user:query"] = f
	raw, _ := json.Marshal(c)
	if err := localizer.Install(raw); err != nil {
		panic(err)
	}
	return `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:transport"]}]}`
}

const userReadPermissionConfig = `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:query"]}]}`
const userEditPermissionConfig = `{"bindings":[{"resource_key":"admin:system:user","operation":"update","feature_keys":["admin:system:user:edit"]}]}`

func TestPermissions(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))

	t.Run("aggregate and keep transport private", func(t *testing.T) {
		clearUserPermissions(t, store, 3)
		grantCustomAction(t, store, 3, "TSTP0001", "admin:read:system:user", userReadPermissionConfig)
		grantCustomAction(t, store, 3, "TSTP0002", "admin:update:system:user", userEditPermissionConfig)
		value, err := m.permissionsFor(t.Context(), 3, "admin", nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(value.Words) != 2 || len(value.Menus) != 1 || len(value.Menus[0].Buttons) != 2 {
			t.Fatalf("permission=%+v", value)
		}
		encoded, _ := json.Marshal(value)
		if strings.Contains(string(encoded), "endpoints") || strings.Contains(string(encoded), "resources") || strings.Contains(string(encoded), "GET|") {
			t.Fatalf("transport leaked: %s", encoded)
		}
	})
	t.Run("edit alone cannot enter page", func(t *testing.T) {
		clearUserPermissions(t, store, 3)
		grantCustomAction(t, store, 3, "TSTP0002", "admin:update:system:user", userEditPermissionConfig)
		value, err := m.permissionsFor(t.Context(), 3, "admin", nil)
		if err != nil || len(value.Menus) != 0 || len(value.Words) != 1 {
			t.Fatalf("permission=%+v err=%v", value, err)
		}
	})
	t.Run("empty arrays", func(t *testing.T) {
		clearUserPermissions(t, store, 3)
		value, err := m.permissionsFor(t.Context(), 3, "admin", nil)
		if err != nil || value.Words == nil || value.Menus == nil {
			t.Fatalf("permission=%+v err=%v", value, err)
		}
	})
	t.Run("invalid feature binding rejected", func(t *testing.T) {
		clearUserPermissions(t, store, 3)
		grantCustomAction(t, store, 3, "TSTP0003", "admin:read:system:user", `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:missing"]}]}`)
		if _, err := m.permissionsFor(t.Context(), 3, "admin", nil); err == nil {
			t.Fatal("invalid feature config ignored")
		}
	})
	t.Run("canceled query fails", func(t *testing.T) {
		if _, err := m.permissionsFor(canceledContext(t), 3, "admin", nil); err == nil {
			t.Fatal("canceled query ignored")
		}
	})
}

func TestMatchEndpoint(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		template, path string
		want           bool
	}{
		{"/user/{id}", "/user/42", true}, {"/user/:id", "/user/42", false}, {"/user/{id}", "/user/42/member", false}, {"/msg/inbox/{id}", "/msg/sent", false}, {"/user/{id}", "/user/", false}, {"/user/{id}", "/user/..", false}, {"/user/{id}", "/user/%2fmsg", false}, {"/user", "/user", true}, {"/user", "/users", false}, {"/user/*", "/user/1", false},
	} {
		if got := matchRouteTemplate(test.template, test.path); got != test.want {
			t.Fatalf("%s %s=%v", test.template, test.path, got)
		}
	}
	endpoint := action.Endpoint{Protocol: "http", Method: "GET", Path: "/user/{id}"}
	if matchEndpoint(endpoint, PermissionTarget{Method: "DELETE", Path: "/user/1"}) {
		t.Fatal("method escalation")
	}
{{ if .Computed.enable_grpc_final }}
	endpoint = action.Endpoint{Protocol: "grpc", Method: "GRPC", Path: "/auth.v1.User/GetUser"}
	if !matchEndpoint(endpoint, normalizePermissionTarget(PermissionTarget{Resource: "auth.v1.User/GetUser"})) || matchEndpoint(endpoint, PermissionTarget{Resource: "/auth.v1.User/DeleteUser"}) {
		t.Fatal("RPC boundary")
	}
{{ end }}
}

func TestCheckPermission(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	ctx := authenticatedContext(t, authenticator, m.sessions)

	t.Run("configured permissions and current assignments", func(t *testing.T) {
		for _, target := range []PermissionTarget{
			{Method: "POST", Path: "/challenge"}, {Method: "PATCH", Path: "/reset/pwd"}, {Method: "GET", Path: "/user"},
		} {
			for _, granted := range []bool{true, false} {
				clearUserPermissions(t, store, 3)
				if granted {
					grantCustomAction(t, store, 3, "TSTP0010", "admin:read:system:user", permissionConfig(localizer, target.Method, target.Path))
				}
				_, allowed, err := m.CheckPermission(ctx, target)
				if err != nil || allowed != granted {
					t.Fatalf("target=%+v granted=%v allowed=%v err=%v", target, granted, allowed, err)
				}
			}
		}
	})
	t.Run("read does not grant write", func(t *testing.T) {
		installAuthCatalog(t, localizer)
		clearUserPermissions(t, store, 3)
		grantCustomAction(t, store, 3, "TSTP0010", "admin:read:system:user", userReadPermissionConfig)
		for _, method := range []string{"POST", "PATCH", "DELETE"} {
			if _, allowed, err := m.CheckPermission(ctx, PermissionTarget{Method: method, Path: "/user"}); err != nil || allowed {
				t.Fatalf("%s allowed=%v err=%v", method, allowed, err)
			}
		}
	})
	t.Run("invalid target", func(t *testing.T) {
		if _, allowed, err := m.CheckPermission(ctx, PermissionTarget{}); err != nil || allowed {
			t.Fatalf("allowed=%v err=%v", allowed, err)
		}
	})
	t.Run("missing identity", func(t *testing.T) {
		if _, _, err := m.CheckPermission(t.Context(), PermissionTarget{Method: "GET", Path: "/user"}); !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
	})
}

func TestRegisteredStaticRouteCannotBeGrantedByParameter(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	ctx := authenticatedContext(t, manager, m.sessions)
	m.SetHTTPPermissionRoutes([]modules.HTTPPermissionRoute{
		{Method: "GET", Path: "/user/{id}"}, {Method: "GET", Path: "/user/summary"}, {Method: "GET", Path: "/user/detail/{id}"}})
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTP0011", "admin:read:system:user", permissionConfig(localizer, "GET", "/user/{id}"))
	for _, test := range []struct {
		path    string
		allowed bool
	}{
		{"/user/42", true}, {"/user/summary", false}, {"/user/detail/42", false},
	} {
		_, allowed, err := m.CheckPermission(ctx, PermissionTarget{Method: "GET", Path: test.path})
		if err != nil || allowed != test.allowed {
			t.Fatalf("path=%s allowed=%v err=%v", test.path, allowed, err)
		}
	}
}

type permissionRouteTestModule struct{}

func (permissionRouteTestModule) Name() string { return "/user" }

func (permissionRouteTestModule) HTTP() http.Handler {
	r := chi.NewRouter()
	r.Get("/{id}", func(w http.ResponseWriter, _ *http.Request) { server.WriteOK(w) })
	r.Get("/summary", func(w http.ResponseWriter, _ *http.Request) { server.WriteOK(w) })
	return r
}

func TestGatewayRoutePrecedenceWithoutLocalAuthorization(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTP0012", "admin:read:system:user", permissionConfig(localizer, http.MethodGet, "/user/{id}"))
	ctx := authenticatedContext(t, manager, m.sessions)

	for _, enabled := range []bool{true, false} {
		name := "local_authorization_disabled"
		if enabled {
			name = "local_authorization_enabled"
		}
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Auth.Authorization.Enabled = enabled
			if _, err := server.NewRouter(cfg, manager, nil, m, permissionRouteTestModule{}); err != nil {
				t.Fatal(err)
			}
			for _, target := range []struct {
				path    string
				allowed bool
			}{ {"/user/42", true}, {"/user/summary", false}} {
				_, allowed, err := m.CheckPermission(ctx, PermissionTarget{Method: http.MethodGet, Path: target.path})
				if err != nil || allowed != target.allowed {
					t.Fatalf("gateway target=%s allowed=%v want=%v err=%v", target.path, allowed, target.allowed, err)
				}
			}
		})
	}
}

func TestPermissionPathsAndLiveCatalogReplacement(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTP0013", "admin:read:system:user", userReadPermissionConfig)
	ctx := authenticatedContext(t, manager, m.sessions)

	value, err := m.PermissionPaths(ctx, "admin", report.Fields{"btn", "http", "grpc"})
	if err != nil || len(value.Btn) != 1 || len(value.HTTP) != 1 || value.HTTP[0].Path != "/user" || value.GRPC == nil {
		t.Fatalf("%+v %v", value, err)
	}
	catalog := localizer.Current()
	feature := catalog.ResourceCatalog.Buttons["admin:system:user:query"]
	feature.HTTP = []localization.HTTPPath{ {Method: "GET", Path: "/user/new"}}
	catalog.ResourceCatalog.Buttons["admin:system:user:query"] = feature
	raw, _ := json.Marshal(catalog)
	if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		path    string
		allowed bool
	}{ {"/user", false}, {"/user/new", true}} {
		_, allowed, err := m.CheckPermission(ctx, PermissionTarget{Method: "GET", Path: test.path})
		if err != nil || allowed != test.allowed {
			t.Fatalf("%s %v %v", test.path, allowed, err)
		}
	}
}

type selectedPermissionCatalog struct{ catalog localization.Catalog }

func (s selectedPermissionCatalog) Current() localization.Catalog {
	panic("full language catalog requested")
}

func (s selectedPermissionCatalog) Select(fields []string) localization.Catalog {
	if len(fields) != 1 || fields[0] != "resource_catalog" {
		panic("unrelated catalog fields requested")
	}
	return s.catalog
}

func (s selectedPermissionCatalog) PublicCatalog(...string) localization.PublicCatalog {
	panic("public catalog requested during authenticated permission lookup")
}

func TestHTTPPermissionSelectionSkipsUIAndOtherProtocols(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	catalog := localization.Catalog{ResourceCatalog: localization.ResourceCatalog{
		Resources: map[string]localization.Resource{"admin:system:user": {Kind: "resource", Entries: map[string]localization.ResourceEntry{"invalid": {Path: "invalid"}}, Operations: map[string]localization.ResourceOperation{"read": {EntryKeys: []string{"invalid"}, ButtonKeys: []string{"admin:system:user:query"}}}}},
		Buttons:   map[string]localization.Feature{"admin:system:user:query": {Btn: []string{"invalid"}, HTTP: []localization.HTTPPath{ {Method: "GET", Path: "/user"}}, GRPC: []string{"invalid"}}},
	}}
	m.catalogSource = selectedPermissionCatalog{catalog}
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTP0014", "admin:default:system:default", `{"builtin":"default","resource_keys":["admin:system:user"],"feature_keys":null}`)
	permission, err := m.permissionsFor(t.Context(), 3, "admin", report.Fields{"http"})
	if err != nil {
		t.Fatal(err)
	}
	if len(permission.endpoints) != 1 || permission.endpoints[0].Path != "/user" || len(permission.Menus) != 0 || len(permission.Buttons) != 0 || len(permission.Words) != 0 {
		t.Fatalf("%+v", permission)
	}
}

type stubCatalogRefresher struct {
	staleCalls int
	staleErr   error
	fullCalls  int
	fullErr    error
	onFull     func()
}

func (s *stubCatalogRefresher) RefreshLocalization(context.Context) error {
	s.fullCalls++
	if s.onFull != nil {
		s.onFull()
	}
	return s.fullErr
}

func (s *stubCatalogRefresher) RefreshCoreCatalogIfStale(context.Context) error {
	s.staleCalls++
	return s.staleErr
}

func TestPermissionTargetValidation(t *testing.T) {
	t.Parallel()
	for _, target := range []PermissionTarget{
		{},
		{Method: "GET", Path: ""},
		{Method: "", Path: "/user"},
		{Method: "GET", Path: "user"},
		{Method: "GET", Path: "/user", Resource: "/auth.v1.Service/Do"},
		{Method: "GET", Resource: "/auth.v1.Service/Do"},
		{Path: "/user", Resource: "/auth.v1.Service/Do"},
		{Resource: "/bad"},
		{Resource: "/pkg.Service/"},
		{Resource: "/pkg.Service/Method/Extra"},
	} {
		if target.valid() {
			t.Fatalf("invalid target accepted: %+v", target)
		}
	}
	if !(PermissionTarget{Method: "GET", Path: "/user"}).valid() {
		t.Fatal("valid HTTP target rejected")
	}
{{- if .Computed.enable_grpc_final }}
	if !(PermissionTarget{Resource: "/auth.v1.Service/Do"}).valid() {
		t.Fatal("valid gRPC target rejected")
	}
{{- else }}
	if (PermissionTarget{Resource: "/auth.v1.Service/Do"}).valid() {
		t.Fatal("gRPC target accepted when gRPC is disabled")
	}
{{- end }}
}
{{- if .Computed.enable_grpc_final }}

func TestAuthorizeGRPC(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))
	installExtendedSecurityCatalog(t, m.catalogSource.(*localization.Module))
	if allowed, err := m.AuthorizeGRPC(t.Context(), "/auth.v1.Service/Do"); allowed || !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unauthenticated gRPC = %v, %v", allowed, err)
	}
	ctx := authenticatedContext(t, authenticator, m.sessions)
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTP0015", "admin:update:system:user", userEditPermissionConfig)
	if allowed, err := m.AuthorizeGRPC(ctx, "/auth.v1.Service/Do"); err != nil || allowed {
		t.Fatalf("unauthorized gRPC = %v, %v", allowed, err)
	}
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTP0016", "admin:read:system:user", userReadPermissionConfig)
	if allowed, err := m.AuthorizeGRPC(ctx, "/auth.v1.Service/Do"); err != nil || !allowed {
		t.Fatalf("authorized gRPC = %v, %v", allowed, err)
	}
	if err := m.CheckGRPCSecurity(t.Context()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unauthenticated CheckGRPCSecurity = %v, want ErrUnauthorized", err)
	}
	if err := m.CheckGRPCSecurity(ctx); err != nil {
		t.Fatalf("clean CheckGRPCSecurity = %v, want nil", err)
	}
	resetIdentity, _ := authn.FromContext(ctx)
	resetIdentity.PasswordResetRequired = true
	if err := m.CheckGRPCSecurity(verificationContextWithIdentity(t, ctx, resetIdentity)); !errors.Is(err, authn.ErrPasswordResetRequired) {
		t.Fatalf("password reset CheckGRPCSecurity = %v, want ErrPasswordResetRequired", err)
	}
	// CheckGRPCSecurity enforces mandatory TOTP enrollment and email binding.
	vMod, vStore, vCtx, _, _ := newVerificationTest(t)
	vMod.verification.config.TOTPEnrollmentOptional = false
	if err := vMod.CheckGRPCSecurity(vCtx); !errors.Is(err, ErrTOTPEnrollmentRequired) {
		t.Fatalf("TOTP required CheckGRPCSecurity = %v, want ErrTOTPEnrollmentRequired", err)
	}
	attachTestEmail(t, vMod)
	vMod.emailCodes.config.RequireBinding = true
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, vStore, vMod, 3, secret, true, -1)
	if err := vMod.CheckGRPCSecurity(vCtx); !errors.Is(err, ErrEmailBindingRequired) {
		t.Fatalf("email binding required CheckGRPCSecurity = %v, want ErrEmailBindingRequired", err)
	}
}
{{- end }}

func TestCatalogRefresherCalledAndRetriesOnError(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTP0017", "admin:read:system:user", userReadPermissionConfig)
	refresher := &stubCatalogRefresher{}
	m.SetCatalogRefresher(refresher)
	ctx := authenticatedContext(t, authenticator, m.sessions)

	if _, allowed, err := m.CheckPermission(ctx, PermissionTarget{Method: "GET", Path: "/user"}); err != nil || !allowed {
		t.Fatalf("CheckPermission = %v, %v", allowed, err)
	}
	if refresher.staleCalls != 1 {
		t.Fatalf("stale refresh calls = %d, want 1", refresher.staleCalls)
	}

	refresher.staleErr = errors.New("db hiccup")
	if _, _, err := m.CheckPermission(ctx, PermissionTarget{Method: "GET", Path: "/user"}); err == nil {
		t.Fatal("stale refresh error was ignored")
	}
}

func TestWildcardAllowsTargetUsesRegisteredRouteCanonicalization(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	m.SetHTTPPermissionRoutes([]modules.HTTPPermissionRoute{
		{Method: http.MethodGet, Path: "/role/{id}"},
		{Method: http.MethodGet, Path: "/role/summary"},
	})
	catalog := localization.ResourceCatalog{
		Buttons: map[string]localization.Feature{
			"h5:system:role:detail": {
				HTTP: []localization.HTTPPath{ {Method: http.MethodGet, Path: "/role/{id}"}},
			},
			"admin:system:role:summary": {
				HTTP: []localization.HTTPPath{ {Method: http.MethodGet, Path: "/role/summary"}},
			},
		},
	}
	wildcard := Permission{PermissionScope: "*"}
	if m.allowsTarget(wildcard, PermissionTarget{Method: http.MethodGet, Path: "/role/summary"}, "h5", catalog) {
		t.Fatal("h5 wildcard shadowed admin-exclusive static route /role/summary via /role/{id}")
	}
	if !m.allowsTarget(wildcard, PermissionTarget{Method: http.MethodGet, Path: "/role/42"}, "h5", catalog) {
		t.Fatal("h5 wildcard denied own parameterized route /role/42")
	}
	if !m.allowsTarget(wildcard, PermissionTarget{Method: http.MethodGet, Path: "/role/summary"}, "admin", catalog) {
		t.Fatal("admin wildcard denied own static route /role/summary")
	}
}
