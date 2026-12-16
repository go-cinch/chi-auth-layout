package mailtemplate

import (
	"errors"
	"strings"
	"testing"
)

func TestRenderPublishedReadsEachAttempt(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	contentV1 := sampleContent()
	for locale, value := range contentV1 {
		value.Subject = "v1"
		value.Text = "Code: \x7b\x7bcode\x7d\x7d"
		value.PreviewValues = map[string]string{"code": "sample-secret"}
		contentV1[locale] = value
	}
	created, err := m.Create(ctx, CreateInput{
		TemplateID: "custom.login",
		Names:      sampleNames(),
		Category:   "notification",
		Content:    contentV1,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Unpublished draft is not delivered and marks missing as skippable.
	type skipError interface{ SkipEmailDelivery() bool }
	if _, _, _, err := m.RenderPublished(ctx, "custom.login", "zh-CN", map[string]string{"code": "1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unpublished draft render = %v, want ErrNotFound", err)
	}

	pub1, err := m.Publish(ctx, created.ID, PublishInput{Revision: created.Revision})
	if err != nil {
		t.Fatal(err)
	}
	got, text, html, err := m.RenderPublished(ctx, "custom.login", "zh-CN", map[string]string{"code": "<actual>"})
	if err != nil || got != "v1" || !strings.Contains(text, "<actual>") || !strings.Contains(html, "&lt;actual&gt;") || strings.Contains(text, "sample-secret") {
		t.Fatalf("v1 render: %q %q %q %v", got, text, html, err)
	}

	// Saving a draft does not affect live delivery until published.
	contentV2 := sampleContent()
	for locale, value := range contentV2 {
		value.Subject = "v2"
		value.Text = "Code: \x7b\x7bcode\x7d\x7d"
		value.PreviewValues = map[string]string{"code": "sample-secret"}
		contentV2[locale] = value
	}
	draft2, err := m.Update(ctx, pub1.ID, UpdateInput{Revision: pub1.Revision, Content: &contentV2})
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _, err := m.RenderPublished(ctx, "custom.login", "zh-CN", map[string]string{"code": "123"}); err != nil || got != "v1" {
		t.Fatalf("draft leaked into delivery: %q %v", got, err)
	}

	if _, err := m.Publish(ctx, draft2.ID, PublishInput{Revision: draft2.Revision}); err != nil {
		t.Fatal(err)
	}
	got, text, html, err = m.RenderPublished(ctx, "custom.login", "zh-CN", map[string]string{"code": "<actual>"})
	if err != nil || got != "v2" || !strings.Contains(text, "<actual>") || !strings.Contains(html, "&lt;actual&gt;") || strings.Contains(text, "sample-secret") {
		t.Fatalf("v2 render: %q %q %q %v", got, text, html, err)
	}

	// Missing required placeholder fails closed.
	if _, _, _, err := m.RenderPublished(ctx, "custom.login", "zh-CN", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing placeholder err = %v, want ErrInvalid", err)
	}

	// Missing template returns skippable ErrNotFound.
	var skip skipError
	_, _, _, err = m.RenderPublished(ctx, "missing.template", "zh-CN", nil)
	if !errors.Is(err, ErrNotFound) || !errors.As(err, &skip) || !skip.SkipEmailDelivery() {
		t.Fatalf("missing template err = %v, want skippable ErrNotFound", err)
	}
	if err.Error() == "" {
		t.Fatal("empty error string")
	}
}

func TestRenderPublishedValidationAndDBFailure(t *testing.T) {
	t.Parallel()
	m := rawTestModule(t)
	for _, id := range []string{"", "INVALID", "../bad"} {
		if _, _, _, err := m.RenderPublished(t.Context(), id, "zh-CN", nil); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if _, _, _, err := m.RenderPublished(t.Context(), "custom.login", "zh-CN", nil); err == nil {
		t.Fatal("expected DB error on raw schema")
	}
}

func TestRenderPublishedSelectsOnlyAccountLanguage(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	content := sampleContent()
	for locale, translation := range content {
		translation.Subject = locale
		translation.Text = locale
		translation.HTML = "<p>" + locale + "</p>"
		content[locale] = translation
	}
	created, err := m.Create(ctx, CreateInput{TemplateID: "custom.lang", Names: sampleNames(), Category: "notification", Content: content})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Publish(ctx, created.ID, PublishInput{Revision: created.Revision}); err != nil {
		t.Fatal(err)
	}

	for _, language := range []string{"zh-CN", "en-US", "", "fr-FR"} {
		t.Run(language, func(t *testing.T) {
			subject, plain, html, err := m.RenderPublished(ctx, "custom.lang", language, nil)
			want := "zh-CN"
			if language == "en-US" {
				want = language
			}
			if err != nil || subject != want || plain != want || html != `<div lang="`+want+`"><p>`+want+`</p></div>` {
				t.Fatalf("wrong single-language rendering: %q %q %q %v", subject, plain, html, err)
			}
		})
	}
}

func TestRenderPublishedDynamicLocalesAndMissingDefaultLocale(t *testing.T) {
	t.Parallel()
	type skipError interface{ SkipEmailDelivery() bool }
	m, _ := testModule(t)
	ctx := t.Context()

	// Publish a zh-CN + en-US template first, then switch default locale to ja-JP to test ErrLocaleNotFound.
	bilingual, err := m.Create(ctx, CreateInput{TemplateID: "custom.bilingual", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Publish(ctx, bilingual.ID, PublishInput{Revision: bilingual.Revision}); err != nil {
		t.Fatal(err)
	}

	m.SetLocales(stubLocales{defaultLocale: "en-US", enabled: []string{"en-US", "ja-JP"}})
	jaTemplate, err := m.Create(ctx, CreateInput{
		TemplateID: "custom.ja",
		Names:      Names{"en-US": "EN", "ja-JP": "JA"},
		Category:   "notification",
		Content: Content{
			"en-US": {Subject: "EN", HTML: "<p>EN</p>", Text: "EN"},
			"ja-JP": {Subject: "JA", HTML: "<p>JA</p>", Text: "JA"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Publish(ctx, jaTemplate.ID, PublishInput{Revision: jaTemplate.Revision}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ lang, want string }{
		{"ja-JP", "ja-JP"},
		{"en-US", "en-US"},
		{"zh-CN", "en-US"},
		{"", "en-US"},
	} {
		subject, _, html, err := m.RenderPublished(ctx, "custom.ja", tc.lang, nil)
		wantSubject := map[string]string{"en-US": "EN", "ja-JP": "JA"}[tc.want]
		if err != nil || subject != wantSubject || html != `<div lang="`+tc.want+`"><p>`+wantSubject+`</p></div>` {
			t.Fatalf("lang=%q got %q %q %v", tc.lang, subject, html, err)
		}
	}

	m.SetLocales(stubLocales{defaultLocale: "ja-JP", enabled: []string{"ja-JP", "zh-CN", "en-US"}})
	_, _, _, err = m.RenderPublished(ctx, "custom.bilingual", "", nil)
	var skip skipError
	if !errors.Is(err, ErrLocaleNotFound) || !errors.As(err, &skip) || !skip.SkipEmailDelivery() {
		t.Fatalf("missing default locale err = %v, want skippable ErrLocaleNotFound", err)
	}
}

func TestRenderPublishedAppliesServerEnvSubjectPrefix(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	content := Content{
		"zh-CN": {Subject: "登录验证码", HTML: "<p>zh</p>", Text: "zh"},
		"en-US": {Subject: "Sign-in code", HTML: "<p>en</p>", Text: "en"},
	}
	created, err := m.Create(ctx, CreateInput{TemplateID: "custom.env_prefix", Names: sampleNames(), Category: "verification", Content: content})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Publish(ctx, created.ID, PublishInput{Revision: created.Revision}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		env, lang, want string
	}{
		{"dev", "zh-CN", "【dev】登录验证码"},
		{"dev", "en-US", "[dev] Sign-in code"},
		{"dev", "", "【dev】登录验证码"},
		{"staging", "zh-CN", "【staging】登录验证码"},
		{"staging", "en-US", "[staging] Sign-in code"},
		{"prod", "zh-CN", "登录验证码"},
		{"prod", "en-US", "Sign-in code"},
	} {
		m.SetServerEnv(tc.env)
		subject, _, _, err := m.RenderPublished(ctx, "custom.env_prefix", tc.lang, nil)
		if err != nil || subject != tc.want {
			t.Fatalf("env=%q lang=%q: subject=%q err=%v, want %q", tc.env, tc.lang, subject, err, tc.want)
		}
	}
}
