package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestRegistrationHTTP(t *testing.T) {
	t.Parallel()
	m, _, _, _, request := newAuthHTTPTest(t)

	request(http.MethodGet, "/pub/register/username?username=new-user", "", "", http.StatusNotFound)
	request(http.MethodPost, "/pub/register", "{}", "", http.StatusNotFound)
	m.SetRegistrationEnabled(true)

	request(http.MethodGet, "/pub/register/username", "", "", http.StatusBadRequest)
	request(http.MethodGet, "/pub/register/username?username=one&username=two", "", "", http.StatusBadRequest)
	request(http.MethodGet, "/pub/register/username?broken=%zz", "", "", http.StatusBadRequest)

	availabilityResponse := request(http.MethodGet, "/pub/register/username?username=new-user", "", "", http.StatusOK)
	var availability UsernameAvailability
	if err := json.Unmarshal(availabilityResponse.Body.Bytes(), &availability); err != nil || !availability.Available {
		t.Fatalf("availability response: %s %v", availabilityResponse.Body.String(), err)
	}
	availabilityResponse = request(http.MethodGet, "/pub/register/username?username=readonly", "", "", http.StatusOK)
	if err := json.Unmarshal(availabilityResponse.Body.Bytes(), &availability); err != nil || availability.Available {
		t.Fatalf("existing username response: %s %v", availabilityResponse.Body.String(), err)
	}

	request(http.MethodPost, "/pub/register", `{`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/register", `{} {}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/register", `{"username":"new-user","password":"secret1","extra":true}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/register", `{}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/register", `{"challenge_id":"missing","credential":"invalid"}`, "", http.StatusBadRequest)

	registerBody := func(username, password string) string {
		t.Helper()
		input := encryptedRegisterInputWithProof(t, m.credentials, username, password, validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeRegister, username))
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	missingRegisterProof, err := json.Marshal(encryptedRegisterInput(t, m.credentials, "new-user", "secret1"))
	if err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/pub/register", string(missingRegisterProof), "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/register", registerBody("new-user", "   "), "", http.StatusBadRequest)

	request(http.MethodPost, "/pub/register", registerBody("readonly", "secret1"), "", http.StatusConflict)
	request(http.MethodPost, "/pub/register", registerBody("new-user", "secret1"), "", http.StatusOK)
	// Second registration with the same username conflicts.
	request(http.MethodPost, "/pub/register", registerBody("new-user", "secret1"), "", http.StatusConflict)
}

func TestInfoHTTP(t *testing.T) {
	t.Parallel()
	m, authenticator, store, _, request := newAuthHTTPTest(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))
	var roleID int64
	if err := store.DB.QueryRow(t.Context(), `INSERT INTO t_role (name, word) VALUES ('Reader', 'reader') ON CONFLICT (word) DO UPDATE SET name=EXCLUDED.name RETURNING id`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	clearUserPermissions(t, store, 3)
	dbtest.Exec(t, store, `UPDATE t_user SET role_id=$1 WHERE id=3`, roleID)
	grantCustomAction(t, store, 3, "TSTUSRRD", "admin:read:system:user", userReadPermissionConfig)

	token := issueTestAccessToken(t, m, authenticator)
	infoRecorder := request(http.MethodGet, "/info", "", token, http.StatusOK)
	var info UserInfo
	if err := json.Unmarshal(infoRecorder.Body.Bytes(), &info); err != nil || info.Role == nil || info.Role.Name != "Reader" || info.Role.Word != "reader" {
		t.Fatalf("info response: %s %v", infoRecorder.Body.String(), err)
	}
}

func TestInfoUsesHeaderScopeAndRejectsLegacyQuery(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)

	handler := m.HTTP()

	for _, test := range []struct {
		query, header, want string
		status              int
	}{
		{"", "", "admin", 200}, {"", "mini", "mini", 200},
		{"?scope=mini", "admin", "", 400}, {"?scope=admin", "mini", "", 400},
		{"?scope=", "", "", 400}, {"?scope=admin&scope=mini", "admin", "", 400},
		{"?scope=Admin", "admin", "", 400}, {"?scope=%zz", "admin", "", 400},
	} {
		request := httptest.NewRequest(http.MethodGet, "/info"+test.query, nil).WithContext(ctx)
		if test.header != "" {
			request.Header.Set(authn.PermissionScopeHeader, test.header)
		}
		scoped, err := authn.ScopeRequest(request)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, scoped)
		if response.Code != test.status {
			t.Fatalf("query=%s header=%s status=%d: %s", test.query, test.header, response.Code, response.Body.String())
		}
		if test.status == 200 {
			var value UserInfo
			if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
				t.Fatal(err)
			}
			if value.Scope != test.want {
				t.Fatalf("scope=%s want=%s", value.Scope, test.want)
			}
		}
	}
}
