package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/idempotency"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	rolemodule "{{ .Computed.module_name_final }}/internal/modules/role"
)

type authHTTPRequester func(method, target, body, token string, want int) *httptest.ResponseRecorder

func newAuthHTTPTest(t *testing.T) (*Module, *authn.Manager, *db.Store, http.Handler, authHTTPRequester) {
	t.Helper()
	m, authenticator, store := newAuthTestModule(t)
	handler, err := server.NewRouter(&config.Config{}, authenticator, nil, m)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, target, body, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		handler.ServeHTTP(recorder, req)
		if recorder.Code != want {
			t.Fatalf("%s %s: got %d body %s", method, target, recorder.Code, recorder.Body.String())
		}
		return recorder
	}
	return m, authenticator, store, handler, request
}

func issueTestAccessToken(t *testing.T, m *Module, authenticator *authn.Manager) string {
	t.Helper()
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
	session, err := m.sessions.Issue(t.Context(), identity, false)
	if err != nil {
		t.Fatal(err)
	}
	identity.SessionID = session.SessionID
	token, _, err := authenticator.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestPermissionTargetFromRequest(t *testing.T) {
	t.Parallel()
	request := httptest.NewRequest("GET", "/permission", nil)
	request.Header.Set(permissionHeaderMethod, " patch ")
	request.Header.Set(permissionHeaderPath, " /user/7?verbose=true ")
	request.Header.Set(permissionHeaderResource, "auth.v1.Auth/Info")
	want := PermissionTarget{Method: "PATCH", Path: "/user/7", Resource: "/auth.v1.Auth/Info"}
	if target := PermissionTargetFromRequest(request); target != want {
		t.Fatalf("target = %#v, want %#v", target, want)
	}
	request.Header.Del(permissionHeaderPath)
	request.Header.Set("X-Original-URI", "/gateway/user/7?verbose=true")
	if target := PermissionTargetFromRequest(request); target.Path != "" {
		t.Fatalf("legacy X-Original-URI should be ignored, got %#v", target)
	}
}

func TestGatewayAnonymousTargets(t *testing.T) {
	t.Parallel()
	m, authenticator, _ := newAuthTestModule(t)
	for _, enabled := range []bool{false, true} {
		cfg := &config.Config{}
		cfg.Auth.Authorization.Enabled = enabled
		handler, err := server.NewRouter(cfg, authenticator, nil, m)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			endpoint, method, target string
			status                   int
		}{
			{"/permission", "GET", "/order/pub/item?x=1", 200},
			{"/permission", "GET", "/order/pub", 200},
			{"/permission", "HEAD", "/order/1", 401},
			{"/permission", "OPTIONS", "/order/1", 200},
			{"/permission", "DELETE", "/order/pub/item", 401},
			{"/permission", "GET", "/order/1", 401},
			{"/permission", "GET", "/order/public", 401},
			{"/permission", "GET", "/order/pub/../private", 401},
			{"/permission", "GET", "/order/pub/%2e%2e/private", 401},
			{"/permission", "GET", "/order/pub%2fprivate", 401},
			{"/permission", "GET", "/order/pub;x=1", 401},
			{"/permission", "GET", "/a/b/c/pub/item", 401},
			{"/permission", "GET", "/bad%zz/pub/item", 401},
			{"/permission", "HEAD", "", 401},
			{"/permission", "OPTIONS", "//host/path", 401},
			{"/permission", "", "/order/pub/item", 401},
			{"/info", "HEAD", "/order/1", 401},
			{"/info", "GET", "/order/pub/item", 401},
		} {
			r := httptest.NewRequest(http.MethodGet, tc.endpoint, nil)
			r.Header.Set(permissionHeaderMethod, tc.method)
			r.Header.Set(permissionHeaderPath, tc.target)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("authorization=%v %s %s %s: %d", enabled, tc.endpoint, tc.method, tc.target, w.Code)
			}
			if w.Header().Get("X-Code") != "" || w.Header().Get("X-Username") != "" {
				t.Fatal("anonymous response contains identity")
			}
		}
	}
}

func TestAuthHTTPOptionsGuardsAndPermission(t *testing.T) {
	t.Parallel()
	m, authenticator, store, handler, request := newAuthHTTPTest(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	if m.Name() != "" {
		t.Fatal(m.Name())
	}

	m.SetRegistrationEnabled(true)
	m.SetMsgBroadcastExpiryDays(45)
	options := request(http.MethodGet, "/pub/opt", "", "", http.StatusOK)
	var properties SystemProperties
	if err := json.Unmarshal(options.Body.Bytes(), &properties); err != nil || !properties.RegistrationEnabled || properties.MsgBroadcastExpiryDays != 45 {
		t.Fatalf("public options mismatch: %s", options.Body.String())
	}

	request(http.MethodGet, "/info", "", "", http.StatusUnauthorized)
	request(http.MethodGet, "/permission", "", "", http.StatusUnauthorized)
	request(http.MethodPost, "/challenge", `{"purpose":"password_change"}`, "", http.StatusUnauthorized)
	request(http.MethodPost, "/captcha", `{}`, "", http.StatusUnauthorized)
	request(http.MethodPost, "/captcha/verify", `{}`, "", http.StatusUnauthorized)
	request(http.MethodPatch, "/change/pwd", `{}`, "", http.StatusUnauthorized)

	token := issueTestAccessToken(t, m, authenticator)
	permissionRequest := func(targetMethod, targetPath string, want int) *httptest.ResponseRecorder {
		t.Helper()
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/permission", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(permissionHeaderMethod, targetMethod)
		req.Header.Set(permissionHeaderPath, targetPath)
		handler.ServeHTTP(recorder, req)
		if recorder.Code != want {
			t.Fatalf("permission %s %s: got %d body %s", targetMethod, targetPath, recorder.Code, recorder.Body.String())
		}
		return recorder
	}
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTINFO1", "admin:read:system:info", permissionConfig(localizer, "GET", "/info"))
	permissionRecorder := permissionRequest(http.MethodGet, "/info", http.StatusOK)
	if code := permissionRecorder.Header().Get(permissionResponseCode); code != "EXP78RGH" {
		t.Fatalf("permission code = %q", code)
	}
	if value := permissionRecorder.Header().Get("X-Username"); value != "" {
		t.Fatalf("permission response exposed username: %q", value)
	}
	permissionRequest(http.MethodGet, "/missing", http.StatusForbidden)
	request(http.MethodGet, "/codes", "", token, http.StatusNotFound)
}

func TestConfiguredAuthHTTPPath(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))
	raw, err := json.Marshal(m.catalogSource.Current())
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := localization.New(AuthHTTPPaths("")).CanonicalCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTPROF1", "admin:update:account:profile", `{"bindings":[{"resource_key":"admin:account:profile","operation":"update","feature_keys":["admin:account:profile:modify"]}]}`)
	token := issueTestAccessToken(t, m, manager)

	for _, prefix := range []string{"", "/auth", "/identity/v2"} {
		t.Run(prefix, func(t *testing.T) {
			catalog := localization.New(AuthHTTPPaths(prefix))
			if err := catalog.Install(canonical); err != nil {
				t.Fatal(err)
			}
			m.httpPath, m.catalogSource = prefix, catalog
			cfg := &config.Config{}
			cfg.Auth.Path = prefix
			cfg.Auth.Authorization.Enabled = true
			cfg.Idempotency.TTL = time.Minute
			actions := actionmodule.New(m.store, pagination.Limits{MaxP: 100, MaxS: 100}, catalog)
			roles := rolemodule.New(m.store, pagination.Limits{MaxP: 100, MaxS: 100}, actions)
			handler, err := server.NewRouter(cfg, manager, idempotency.NewMemoryStore(), roles, m)
			if err != nil {
				t.Fatal(err)
			}
			request := func(method, path, body, token string, want int) {
				t.Helper()
				r := httptest.NewRequest(method, path, strings.NewReader(body))
				if token != "" {
					r.Header.Set("Authorization", "Bearer "+token)
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, r)
				if response.Code != want {
					t.Fatalf("%s %s: got %d want %d: %s", method, path, response.Code, want, response.Body.String())
				}
			}
			request("GET", prefix+"/pub/i18n", "", "", 200)
			request("GET", "/dictionary/pub/i18n", "", "", 404)
			request("POST", prefix+"/pub/challenge", `{"purpose":"login"}`, "", 200)
			request("GET", prefix+"/info", "", "", 401)
			request("GET", "/role", "", "", 401)
			request("GET", "/missing", "", "", 404)
			if prefix == "" {
				request("GET", "/auth/info", "", "", 404)
			} else {
				request("GET", "/info", "", "", 404)
			}
			request("POST", prefix+"/challenge", `{"purpose":"password_change"}`, token, 200)
			r := httptest.NewRequest("GET", prefix+"/permission", nil)
			r.Header.Set(permissionHeaderMethod, "GET")
			r.Header.Set(permissionHeaderPath, "/order/pub/item")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, r)
			if response.Code != 200 {
				t.Fatal(response.Code, response.Body.String())
			}
		})
	}
}

func TestAuthHTTPPathMappingsCoverRegisteredRoutes(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	for _, prefix := range []string{"", "/auth", "/identity/v2"} {
		m.httpPath = prefix
		if _, err := server.NewRouter(&config.Config{}, manager, nil, m); err != nil {
			t.Fatal(err)
		}
		mapped := map[string]bool{}
		for _, actual := range AuthHTTPPaths(prefix) {
			mapped[actual] = true
		}
		registered := map[string]bool{}
		for _, route := range m.permissionRoutes {
			if !ownsAuthHTTPMethod(strings.TrimPrefix(route.Path, prefix), route.Method) {
				t.Fatalf("auth policy does not match registered route %s %s", route.Method, route.Path)
			}
			// The catalog normalizes route parameters to {name}.
			segments := strings.Split(route.Path, "/")
			for i, segment := range segments {
				if name, ok := strings.CutPrefix(segment, ":"); ok {
					segments[i] = "{" + name + "}"
				}
			}
			catalogPath := strings.Join(segments, "/")
			if !mapped[catalogPath] {
				t.Fatalf("registered auth route %s has no configured-path mapping", route.Path)
			}
			registered[catalogPath] = true
		}
		for path := range mapped {
			if !registered[path] {
				t.Fatalf("mapped path %s is not registered", path)
			}
		}
	}
}
