package auth

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"golang.org/x/text/language"
)

func testEmailTemplateIDs() EmailTemplateIDs {
	return EmailTemplateIDs{EmailLinked: "auth.email_linked", EmailChangedRecovery: "auth.email_changed_recovery", EmailUnlinkedRecovery: "auth.email_unlinked_recovery", EmailRecovered: "auth.email_recovered", SignInCode: "auth.sign_in_code", EmailBindingCode: "auth.email_binding_code", SensitiveOperationCode: "auth.sensitive_operation_code", AuthenticatorResetCode: "auth.totp_reset_code", ConfirmEmailUnlinking: "auth.confirm_email_unlinking", EmailUnlinked: "auth.email_unlinked", AuthenticatorLinked: "auth.totp_linked", AuthenticatorRelinked: "auth.totp_relinked", SensitiveOperationNotification: "auth.sensitive_operation_notification"}
}

type testEmailTemplates struct{}

func (testEmailTemplates) RenderPublished(_ context.Context, id, language string, values map[string]string) (string, string, string, error) {
	raw, _ := json.Marshal(values)
	return id, string(raw), "<p>rendered</p>", nil
}

type captureEmailTemplate struct {
	id       string
	language string
	values   map[string]string
	err      error
}

func (r *captureEmailTemplate) RenderPublished(_ context.Context, id, language string, values map[string]string) (string, string, string, error) {
	r.id, r.language, r.values = id, language, values
	return "subject", "plain", "<p>html</p>", r.err
}

func TestDeliveryTemplateContracts(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	e.config.UnlinkURL = "https://pc.example.test/#/auth/unbind-email"
	e.config.RecoveryURL = "https://pc.example.test/#/auth/recover-email"
	e.config.SensitiveLifetime = 10 * time.Minute
	rawRecoveryToken, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	sealedRecoveryDetail, err := e.sealRecoveryPayload("ticket", emailRecoveryDeliveryPayload{Version: 1, Token: rawRecoveryToken, NewEmail: "ne***@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		purpose, id string
		detail      string
		keys        []string
	}{
		{"login", "auth.sign_in_code", "", []string{"account", "code", "expires_at"}},
		{"bind", "auth.email_binding_code", "", []string{"account", "code", "expires_at"}},
		{"email_change", "auth.email_binding_code", "", []string{"account", "code", "expires_at"}},
		{"sensitive", "auth.sensitive_operation_code", "", []string{"account", "code", "expires_at", "authorization_duration"}},
		{"totp_reset", "auth.totp_reset_code", "", []string{"account", "code", "expires_at"}},
		{"unlink", "auth.confirm_email_unlinking", "", []string{"account", "action_url", "expires_at"}},
		{"unlink_notice", "auth.email_unlinked", "", []string{"account"}},
		{"email_linked", "auth.email_linked", "", []string{"account"}},
		{"totp_bound", "auth.totp_linked", "", []string{"account"}},
		{"totp_rebound", "auth.totp_relinked", "", []string{"account"}},
		{"sensitive_notice", "auth.sensitive_operation_notification", `{"version":2,"create_count":1,"delete_count":1,"update_count":1,"permission_count":1,"started_at":1700000000000,"ended_at":1700000300000}`, []string{"account", "activity_summary", "activity_started_at", "activity_ended_at"}},
		{"email_change_recovery", "auth.email_changed_recovery", sealedRecoveryDetail, []string{"account", "new_email", "recovery_url", "expires_at"}},
		{"email_unlink_recovery", "auth.email_unlinked_recovery", sealedRecoveryDetail, []string{"account", "recovery_url", "expires_at"}},
		{"email_recovered", "auth.email_recovered", `{"restored_email":"ol***@example.test"}`, []string{"account", "restored_email"}},
	} {
		t.Run(tc.purpose, func(t *testing.T) {
			renderer := &captureEmailTemplate{}
			e.SetEmailTemplates(renderer)
			job := emailAttempt{purpose: tc.purpose, language: "en-US", account: "owner+&测试", expires: 1900000000123, detail: tc.detail}
			subject, plain, html, err := e.deliveryMessage(t.Context(), "ticket", job)
			if err != nil || subject != "subject" || plain != "plain" || html != "<p>html</p>" || renderer.id != tc.id || renderer.language != job.language {
				t.Fatal("wrong rendering", err, renderer.id)
			}
			if len(renderer.values) != len(tc.keys) {
				t.Fatal(renderer.values)
			}
			for _, key := range tc.keys {
				if renderer.values[key] == "" {
					t.Fatal("missing parameter", key)
				}
			}
			if renderer.values["account"] != job.account {
				t.Fatal("account lost")
			}
			if code, ok := renderer.values["code"]; ok && code != e.verificationCode("ticket") {
				t.Fatal("wrong OTP")
			}
			if link, ok := renderer.values["action_url"]; ok && !strings.HasSuffix(link, "#token=ticket."+e.digest("unlink-link", "ticket")) {
				t.Fatal("wrong proof")
			}
			if link, ok := renderer.values["recovery_url"]; ok && !strings.HasSuffix(link, "#token="+rawRecoveryToken) {
				t.Fatal("wrong recovery link", link)
			}
		})
	}
	renderer := &captureEmailTemplate{}
	e.SetEmailTemplates(renderer)
	e.config.Templates.SignInCode = "custom.production.login"
	_, _, _, err = e.deliveryMessage(t.Context(), "ticket", emailAttempt{purpose: "login", account: "owner"})
	if err != nil || renderer.id != "custom.production.login" {
		t.Fatal("ignored configured ID")
	}
	renderer.err = errors.New("unpublished")
	if _, _, _, err = e.deliveryMessage(t.Context(), "ticket", emailAttempt{purpose: "login"}); err == nil {
		t.Fatal("ignored rendering error")
	}
	for _, purpose := range []string{"unknown", "unlink", "email_change_recovery", "email_unlink_recovery"} {
		e.config.UnlinkURL = ""
		e.config.RecoveryURL = ""
		if _, _, _, err = e.deliveryMessage(t.Context(), "ticket", emailAttempt{purpose: purpose, detail: sealedRecoveryDetail}); err == nil {
			t.Fatal("invalid delivery accepted")
		}
	}
	e.SetEmailTemplates(nil)
	if _, _, _, err = e.deliveryMessage(t.Context(), "ticket", emailAttempt{purpose: "login"}); err == nil {
		t.Fatal("missing renderer accepted")
	}
	e.SetEmailTemplates(renderer)
	e.config.Templates.SignInCode = ""
	if _, _, _, err = e.deliveryMessage(t.Context(), "ticket", emailAttempt{purpose: "login"}); err == nil {
		t.Fatal("empty ID accepted")
	}
}

func TestEmailAuthorizationDuration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		duration       time.Duration
		language, want string
	}{
		{10 * time.Minute, "zh-CN", "10 分钟"},
		{time.Hour, "zh-CN", "1 小时"},
		{time.Hour, "en-US", "1 hour"},
		{10 * time.Minute, "en-US", "10 minutes"},
		{90 * time.Second, "en-US", "1 minute 30 seconds"},
		{time.Minute, "fr-FR", "1 分钟"},
		{1500 * time.Millisecond, "en-US", "2 seconds"},
		{500 * time.Millisecond, "en-US", "500ms"},
	} {
		if got := emailAuthorizationDuration(tc.duration, tc.language); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
}

func TestTemplateFailureDoesNotSend(t *testing.T) {
	t.Parallel()
	e, _, smtp := newEmailCodeTest(t)
	e.SetEmailTemplates(&captureEmailTemplate{err: errors.New("unpublished")})
	if e.sendAttempt(t.Context(), "ticket", emailAttempt{purpose: "login", expires: time.Now().Add(time.Minute).UnixMilli()}) != emailSendFailed || smtp.body != "" {
		t.Fatal("failed template sent")
	}
}

type stubEmailLocales struct {
	defaultLocale string
	enabled       []string
}

func (s stubEmailLocales) DefaultLocale() string { return s.defaultLocale }

func (s stubEmailLocales) EnabledLocales() []string { return s.enabled }

func (s stubEmailLocales) MatchEnabled(accept string) (string, bool) {
	tags, _, err := language.ParseAcceptLanguage(accept)
	if err != nil || len(tags) == 0 || len(s.enabled) == 0 {
		return "", false
	}
	parsed := make([]language.Tag, len(s.enabled))
	for i, tag := range s.enabled {
		parsed[i] = language.MustParse(tag)
	}
	_, index, confidence := language.NewMatcher(parsed).Match(tags...)
	if confidence == language.No {
		return "", false
	}
	return s.enabled[index], true
}

func TestResolveDeliveryLanguagePriority(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	e.SetLocales(stubEmailLocales{defaultLocale: "ja-JP", enabled: []string{"ja-JP", "zh-CN", "en-US"}})
	for _, tc := range []struct {
		name     string
		userLang string
		accept   string
		want     string
	}{
		{"user preference beats header", "en-US", "zh-CN", "en-US"},
		{"user preference without header", "zh-CN", "", "zh-CN"},
		{"header fallback when user unset", "", "en-US,zh-CN;q=0.5", "en-US"},
		{"header fallback when user unsupported", "fr-FR", "zh-CN", "zh-CN"},
		{"default fallback when header missing", "", "", ""},
		{"default fallback when header unsupported", "", "fr-FR", ""},
		{"header matches custom enabled locale", "", "ja", "ja-JP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.accept != "" {
				ctx = i18n.WithAcceptLanguage(ctx, tc.accept)
			}
			if got := e.resolveDeliveryLanguage(ctx, tc.userLang); got != tc.want {
				t.Fatalf("resolveDeliveryLanguage(%q, accept=%q) = %q, want %q", tc.userLang, tc.accept, got, tc.want)
			}
		})
	}
	// Effective language for dynamic parameters uses configured default locale when job language is empty.
	e.SetLocales(stubEmailLocales{defaultLocale: "en-US", enabled: []string{"en-US", "zh-CN"}})
	renderer := &captureEmailTemplate{}
	e.SetEmailTemplates(renderer)
	e.config.SensitiveLifetime = 10 * time.Minute
	if _, _, _, err := e.deliveryMessage(t.Context(), "ticket", emailAttempt{purpose: "sensitive", account: "owner", expires: 1900000000123}); err != nil {
		t.Fatal(err)
	}
	if renderer.language != "" || renderer.values["authorization_duration"] != "10 minutes" {
		t.Fatalf("unexpected default-locale formatting: lang=%q values=%v", renderer.language, renderer.values)
	}
}

func TestEmailExpirationUsesRecipientTimezone(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	e.config.UnlinkURL = "https://pc.example.test/auth/unbind-email"
	expires := time.Date(2026, time.November, 13, 8, 30, 0, 0, time.UTC).UnixMilli()
	for _, tc := range []struct{ zone, want string }{
		{"Asia/Tokyo", "2026-11-13T17:30:00+09:00"},
		{"America/New_York", "2026-11-13T03:30:00-05:00"},
		{"UTC", "2026-11-13T08:30:00Z"},
		{"", "2026-11-13T16:30:00+08:00"},
		{"Invalid/Zone", "2026-11-13T16:30:00+08:00"},
		{"Local", "2026-11-13T16:30:00+08:00"},
	} {
		for _, purpose := range []string{"login", "bind", "email_change", "sensitive", "totp_reset", "unlink"} {
			renderer := &captureEmailTemplate{}
			e.SetEmailTemplates(renderer)
			_, _, _, err := e.deliveryMessage(t.Context(), "ticket", emailAttempt{purpose: purpose, expires: expires, timezone: tc.zone, language: "en-US", account: "owner"})
			if err != nil || renderer.values["expires_at"] != tc.want {
				t.Fatalf("%s/%s: %q %v", purpose, tc.zone, renderer.values["expires_at"], err)
			}
		}
	}
	summer := time.Date(2026, time.July, 13, 8, 30, 0, 0, time.UTC).In(emailTimeZone("America/New_York"))
	if summer.Format(time.RFC3339) != "2026-07-13T04:30:00-04:00" {
		t.Fatal("daylight saving offset lost", summer)
	}
}

func TestSensitiveNoticePeriodUsesStoredBoundsAndTimezone(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	start := time.Date(2026, time.November, 13, 7, 20, 0, 0, time.UTC).UnixMilli()
	end := time.Date(2026, time.November, 13, 7, 35, 0, 0, time.UTC).UnixMilli()
	raw, err := json.Marshal(sensitiveActivityCounts{Version: 2, StartedAt: start, EndedAt: end, Created: 3, Deleted: 2, Updated: 4, Permissions: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ zone, from, to string }{
		{"", "2026-11-13T15:20:00+08:00", "2026-11-13T15:35:00+08:00"},
		{"Asia/Tokyo", "2026-11-13T16:20:00+09:00", "2026-11-13T16:35:00+09:00"},
		{"America/New_York", "2026-11-13T02:20:00-05:00", "2026-11-13T02:35:00-05:00"},
	} {
		renderer := &captureEmailTemplate{}
		e.SetEmailTemplates(renderer)
		job := emailAttempt{purpose: "sensitive_notice", language: "en-US", timezone: tc.zone, account: "owner", detail: string(raw)}
		for range 2 {
			if _, _, _, err := e.deliveryMessage(t.Context(), "ticket", job); err != nil {
				t.Fatal(err)
			}
			if renderer.values["activity_started_at"] != tc.from || renderer.values["activity_ended_at"] != tc.to {
				t.Fatal(renderer.values)
			}
			if renderer.values["activity_summary"] != "Created: 3\nDeleted: 2\nUpdated: 4\nOf these, permission-related: 2" {
				t.Fatal(renderer.values)
			}
		}
	}
	// Include both offsets when a real window crosses a daylight-saving transition.
	start = time.Date(2026, time.November, 1, 5, 55, 0, 0, time.UTC).UnixMilli()
	end = time.Date(2026, time.November, 1, 6, 10, 0, 0, time.UTC).UnixMilli()
	raw, _ = json.Marshal(sensitiveActivityCounts{Version: 2, StartedAt: start, EndedAt: end})
	from, to := sensitiveActivityPeriod(string(raw), "en-US", "America/New_York")
	if from != "2026-11-01T01:55:00-04:00" || to != "2026-11-01T01:10:00-05:00" {
		t.Fatal(from, to)
	}
	for _, legacy := range []string{"old signed description", `{"version":1,"create_count":2}`, `{"version":2}`, `{"version":2,"started_at":3,"ended_at":2}`} {
		from, to = sensitiveActivityPeriod(legacy, "en-US", "")
		if from != "Not recorded" || to != "Not recorded" {
			t.Fatal("fabricated legacy times", from, to)
		}
		from, to = sensitiveActivityPeriod(legacy, "zh-CN", "")
		if from != "未记录" || to != "未记录" {
			t.Fatal(from, to)
		}
	}
}
