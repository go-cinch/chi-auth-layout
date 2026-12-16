package mailtemplate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

type testSender struct {
	ready                           bool
	calls                           int
	recipient, subject, plain, html string
	err                             error
}

func (s *testSender) TestReady() bool { return s.ready }

func (s *testSender) EnqueueHTML(_ context.Context, recipient, subject, plain, html string) error {
	s.calls++
	s.recipient = recipient
	s.subject = subject
	s.plain = plain
	s.html = html
	return s.err
}

func testInput() TestSendInput {
	return TestSendInput{Locale: "zh-CN", Content: sampleContent()["zh-CN"], Values: map[string]string{"code": "edited <value>"}}
}

func newEmptyPostRequest() *http.Request {
	return httptest.NewRequest(http.MethodPost, "/", nil)
}

func testRequest(t *testing.T, request *http.Request) *http.Request {
	t.Helper()
	return testRequestForUser(t, request, 7, 1)
}

func testRequestForUser(t *testing.T, request *http.Request, userID, credentialVersion int64) *http.Request {
	t.Helper()
	manager, err := authn.New("mail-test", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(authn.Identity{
		Methods:           authn.Methods{Primary: authn.Password},
		UserID:            userID,
		CredentialVersion: credentialVersion,
		Username:          "tester",
		Code:              "TEST0007",
	})
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request, err = manager.AuthenticateRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func setUserEmail(t *testing.T, store *db.Store, userID int64, email any) {
	t.Helper()
	if email == nil {
		dbtest.Exec(t, store, `UPDATE t_user SET email = NULL, email_verified_at = NULL WHERE id = $1`, userID)
		return
	}
	dbtest.Exec(t, store, `UPDATE t_user SET email = $2, email_verified_at = 1 WHERE id = $1`, userID, email)
}

func TestSendEditorSnapshot(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()
	setUserEmail(t, store, 7, "test@example.com")

	created, err := m.Create(ctx, CreateInput{TemplateID: "send.snapshot", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}
	sender := &testSender{ready: true}
	m.SetTestSender(sender)

	input := testInput()
	input.Content.Subject = "Unsaved"
	input.Content.Text = "Code: \x7b\x7bcode\x7d\x7d"
	if err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), created.ID, input); err != nil {
		t.Fatal(err)
	}
	if sender.calls != 1 || sender.subject != "Unsaved" || sender.recipient != "test@example.com" || sender.plain != "Code: edited <value>" || !strings.Contains(sender.html, "edited &lt;value&gt;") {
		t.Fatalf("snapshot or explicit parameters lost: %+v", sender)
	}
	// Sending must never save or publish the template.
	after, err := m.Get(ctx, created.ID)
	if err != nil || after.Revision != created.Revision || after.PublishedVersion != 0 || after.Content["zh-CN"].Subject != "验证码" {
		t.Fatalf("template mutated by TestSend: %+v %v", after, err)
	}
}

func TestSendValidationAndFailures(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()
	setUserEmail(t, store, 7, "test@example.com")

	created, err := m.Create(ctx, CreateInput{TemplateID: "send.validate", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}

	for _, change := range []func(*TestSendInput){
		func(i *TestSendInput) { i.Locale = "fr" },
		func(i *TestSendInput) { i.Values = nil },
		func(i *TestSendInput) { i.Values["code"] = " " },
		func(i *TestSendInput) { i.Content.Subject = "" },
		func(i *TestSendInput) { i.Content.HTML = "" },
		func(i *TestSendInput) {
			i.Content.Subject = "\x7b\x7bcode\x7d\x7d"
			i.Values["code"] = "x\r\nBcc: other@example.com"
		},
		func(i *TestSendInput) { i.Content.HTML = "\x7b\x7bbad()\x7d\x7d" },
	} {
		sender := &testSender{ready: true}
		m.SetTestSender(sender)
		input := testInput()
		change(&input)
		if err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), created.ID, input); !errors.Is(err, ErrInvalid) || sender.calls != 0 {
			t.Fatalf("invalid send accepted: %v", err)
		}
	}

	// Missing template returns ErrNotFound.
	m.SetTestSender(&testSender{ready: true})
	if err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), 999999, testInput()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing template = %v", err)
	}

	// Unauthenticated request returns ErrUnauthorized.
	if err := m.TestSend(ctx, created.ID, testInput()); !errors.Is(err, authn.ErrUnauthorized) {
		t.Fatalf("unauthenticated = %v", err)
	}

	// Sender nil, not ready, and relay error.
	for _, tc := range []struct {
		sender *testSender
		want   error
	}{
		{nil, ErrDeliveryUnavailable},
		{&testSender{ready: false}, ErrDeliveryUnavailable},
		{&testSender{ready: true, err: errors.New("relay rejected")}, nil},
	} {
		if tc.sender == nil {
			m.SetTestSender(nil)
		} else {
			m.SetTestSender(tc.sender)
		}
		err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), created.ID, testInput())
		if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Fatalf("sender %+v: got %v, want %v", tc.sender, err, tc.want)
		}
	}
}

func TestSendRequiresCurrentVerifiedAccountEmail(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateInput{TemplateID: "send.emailcheck", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}
	sender := &testSender{ready: true}
	m.SetTestSender(sender)

	for _, address := range []any{nil, "invalid", "other <other@example.com>"} {
		setUserEmail(t, store, 7, address)
		err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), created.ID, testInput())
		if !errors.Is(err, ErrEmailRequired) || sender.calls != 0 {
			t.Fatalf("address=%v: err=%v calls=%d", address, err, sender.calls)
		}
	}

	// Stale credential version returns ErrUnauthorized.
	setUserEmail(t, store, 7, "test@example.com")
	if err := m.TestSend(testRequestForUser(t, newEmptyPostRequest(), 7, 99).Context(), created.ID, testInput()); !errors.Is(err, authn.ErrUnauthorized) || sender.calls != 0 {
		t.Fatalf("stale credential version = %v", err)
	}
}

func TestSendUsesConfiguredDynamicLocales(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()
	setUserEmail(t, store, 7, "test@example.com")

	m.SetLocales(stubLocales{defaultLocale: "en-US", enabled: []string{"en-US", "ja-JP"}})
	created, err := m.Create(ctx, CreateInput{
		TemplateID: "send.ja",
		Names:      Names{"en-US": "EN", "ja-JP": "JA"},
		Category:   "notification",
		Content: Content{
			"en-US": {Subject: "Code", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "Code"},
			"ja-JP": {Subject: "コード", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "コード"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sender := &testSender{ready: true}
	m.SetTestSender(sender)

	input := testInput()
	input.Locale = "zh-CN"
	if err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), created.ID, input); !errors.Is(err, ErrInvalid) {
		t.Fatalf("disabled locale accepted: %v", err)
	}
	input.Locale = "ja-JP"
	if err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), created.ID, input); err != nil || sender.calls != 1 {
		t.Fatalf("configured locale rejected: %v (calls=%d)", err, sender.calls)
	}
}

func TestSendAppliesServerEnvSubjectPrefix(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()
	setUserEmail(t, store, 7, "test@example.com")

	created, err := m.Create(ctx, CreateInput{TemplateID: "send.env_prefix", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env, locale, subject, want string
	}{
		{"dev", "zh-CN", "测试主题", "【dev】测试主题"},
		{"dev", "en-US", "Test subject", "[dev] Test subject"},
		{"staging", "zh-CN", "测试主题", "【staging】测试主题"},
		{"staging", "en-US", "Test subject", "[staging] Test subject"},
		{"prod", "zh-CN", "测试主题", "测试主题"},
		{"prod", "en-US", "Test subject", "Test subject"},
	} {
		sender := &testSender{ready: true}
		m.SetTestSender(sender)
		m.SetServerEnv(tc.env)
		input := TestSendInput{
			Locale:  tc.locale,
			Content: Translation{Subject: tc.subject, HTML: "<p>body</p>", Text: "body"},
			Values:  map[string]string{},
		}
		if err := m.TestSend(testRequest(t, newEmptyPostRequest()).Context(), created.ID, input); err != nil {
			t.Fatalf("env=%q locale=%q: %v", tc.env, tc.locale, err)
		}
		if sender.calls != 1 || sender.subject != tc.want {
			t.Fatalf("env=%q locale=%q: got subject %q (calls=%d), want %q", tc.env, tc.locale, sender.subject, sender.calls, tc.want)
		}
	}
}
