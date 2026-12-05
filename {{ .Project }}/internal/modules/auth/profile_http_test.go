package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/common/authn"
)

func TestRegistrationHTTP(t *testing.T) {
	m, _, mock, _, request := newAuthHTTPTest(t)

	request(http.MethodGet, "/pub/register/username?username=new-user", "", "", http.StatusNotFound)
	request(http.MethodPost, "/pub/register", "{}", "", http.StatusNotFound)
	m.SetRegistrationEnabled(true)

	request(http.MethodGet, "/pub/register/username", "", "", http.StatusBadRequest)
	request(http.MethodGet, "/pub/register/username?username=one&username=two", "", "", http.StatusBadRequest)
	request(http.MethodGet, "/pub/register/username?broken=%zz", "", "", http.StatusBadRequest)

	mock.ExpectQuery("SELECT EXISTS").WithArgs("new-user").WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))
	availabilityResponse := request(http.MethodGet, "/pub/register/username?username=new-user", "", "", http.StatusOK)
	var availability UsernameAvailability
	if err := json.Unmarshal(availabilityResponse.Body.Bytes(), &availability); err != nil || !availability.Available {
		t.Fatalf("availability response: %s %v", availabilityResponse.Body.String(), err)
	}
	mock.ExpectQuery("SELECT EXISTS").WithArgs("existing-user").WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	availabilityResponse = request(http.MethodGet, "/pub/register/username?username=existing-user", "", "", http.StatusOK)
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

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT nextval").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"nextval"}).AddRow(int64(36)))
	mock.ExpectExec("INSERT INTO t_user").WithArgs(anySQLArgs{}).WillReturnError(&pgconn.PgError{Code: "23505", ConstraintName: "uk_user_username"})
	mock.ExpectRollback()
	request(http.MethodPost, "/pub/register", registerBody("new-user", "secret1"), "", http.StatusConflict)

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT nextval").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"nextval"}).AddRow(int64(37)))
	mock.ExpectExec("INSERT INTO t_user").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectCommit()
	request(http.MethodPost, "/pub/register", registerBody("new-user", "secret1"), "", http.StatusOK)
}

func TestInfoHTTP(t *testing.T) {
	m, authenticator, mock, _, request := newAuthHTTPTest(t)
	token := issueTestAccessToken(t, m, authenticator)

	mock.ExpectQuery("SELECT u.id, u.username, u.code").WithArgs(int64(3), "EXP78RGH").
		WillReturnRows(pgxmock.NewRows([]string{"id", "username", "code", "role_id", "role_name", "role_word"}).
			AddRow(3, "readonly", "EXP78RGH", int64(2), "Reader", "reader"))
	mock.ExpectQuery("WITH assigned AS").WithArgs(int64(3), "admin").WillReturnRows(
		permissionRows().AddRow("admin:read:system:user", userReadPermissionConfig),
	)
	infoRecorder := request(http.MethodGet, "/info", "", token, http.StatusOK)
	var info UserInfo
	if err := json.Unmarshal(infoRecorder.Body.Bytes(), &info); err != nil || info.Role == nil || info.Role.Name != "Reader" || info.Role.Word != "reader" {
		t.Fatalf("info response: %s %v", infoRecorder.Body.String(), err)
	}
}

func TestInfoUsesHeaderScopeAndIgnoresLegacyQuery(t *testing.T) {
	m, manager, mock := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)

	handler := m.HTTP()

	for _, test := range []struct {
		query, header, want string
		status              int
	}{
		{"", "", "admin", 200}, {"", "mini", "mini", 200},
		{"?scope=mini", "admin", "admin", 200}, {"?scope=admin", "mini", "mini", 200},
		{"?scope=", "", "admin", 200}, {"?scope=admin&scope=mini", "admin", "admin", 200},
		{"?scope=Admin", "admin", "admin", 200}, {"?scope=%zz", "admin", "", 400},
	} {
		request := httptest.NewRequest(http.MethodGet, "/info"+test.query, nil).WithContext(ctx)
		if test.header != "" {
			request.Header.Set(authn.PermissionScopeHeader, test.header)
		}
		scoped, err := authn.ScopeRequest(request)
		if err != nil {
			t.Fatal(err)
		}
		if test.status == 200 {
			mock.ExpectQuery("SELECT u.id, u.username, u.code").WithArgs(int64(3), "EXP78RGH").WillReturnRows(pgxmock.NewRows([]string{"id", "username", "code", "role_id", "role_name", "role_word"}).AddRow(3, "readonly", "EXP78RGH", nil, nil, nil))
			mock.ExpectQuery("WITH assigned AS").WithArgs(int64(3), test.want).WillReturnRows(permissionRows())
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
