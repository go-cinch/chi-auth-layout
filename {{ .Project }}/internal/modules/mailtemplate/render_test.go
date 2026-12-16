package mailtemplate

import (
	"strings"
	"testing"
)

func TestRenderTranslationEscapesContextsAndDoesNotRecurse(t *testing.T) {
	t.Parallel()
	input := testInput()
	input.Content.HTML = "<a href=\"\x7b\x7burl\x7d\x7d\">\x7b\x7bcode\x7d\x7d</a>"
	input.Values["url"] = "javascript:alert(1)"
	input.Values["code"] = "\x7b\x7burl\x7d\x7d"
	_, _, html, err := renderTranslation(input.Content, input.Values)
	if err != nil || strings.Contains(html, "javascript:") || !strings.Contains(html, "\x7b\x7burl\x7d\x7d") {
		t.Fatal("unsafe or recursive substitution", err)
	}
}

func TestRenderedAccountMasking(t *testing.T) {
	t.Parallel()
	token := "\x7b\x7baccount\x7d\x7d"
	for _, tc := range []struct{ input, want string }{
		{"example-user", "ex***"}, {"用户张三", "用户***"}, {"a", "a***"}, {"ab", "ab***"}, {"👩界用户", "👩界***"},
	} {
		values := map[string]string{"account": tc.input}
		subject, plain, body, err := renderTranslation(Translation{Subject: token, HTML: "<p>" + token + "</p>", Text: token}, values)
		if err != nil || subject != tc.want || plain != tc.want || body != "<p>"+tc.want+"</p>" {
			t.Fatalf("account masking: %q %q %q %v", subject, plain, body, err)
		}
		if values["account"] != tc.input {
			t.Fatal("renderer mutated caller input")
		}
	}
}

func TestFormatSubjectByServerEnv(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		env     string
		locale  string
		subject string
		want    string
	}{
		{"prod zh-CN no prefix", "prod", "zh-CN", "登录验证码", "登录验证码"},
		{"prod en-US no prefix", "prod", "en-US", "Sign-in code", "Sign-in code"},
		{"empty env no prefix", "", "zh-CN", "登录验证码", "登录验证码"},
		{"dev zh-CN", "dev", "zh-CN", "登录验证码", "【dev】登录验证码"},
		{"dev zh-CN tagged", "dev", "zh-CN", "【安全验证】敏感操作验证码", "【dev】【安全验证】敏感操作验证码"},
		{"dev zh-TW", "dev", "zh-TW", "登入驗證碼", "【dev】登入驗證碼"},
		{"dev zh-Hans", "dev", "zh-Hans", "登录验证码", "【dev】登录验证码"},
		{"dev en-US", "dev", "en-US", "Sign-in code", "[dev] Sign-in code"},
		{"dev en-US tagged", "dev", "en-US", "[Security verification] Sensitive operation code", "[dev] [Security verification] Sensitive operation code"},
		{"staging zh-CN", "staging", "zh-CN", "登录验证码", "【staging】登录验证码"},
		{"staging en-US", "staging", "en-US", "Sign-in code", "[staging] Sign-in code"},
		{"custom uppercase env", "UAT", "en-US", "Notice", "[UAT] Notice"},
		{"non-prod Prod case sensitive", "Prod", "zh-CN", "通知", "【Prod】通知"},
		{"other locale uses ascii brackets", "test", "ja-JP", "コード", "[test] コード"},
		{"trimmed env", " qa ", "zh-CN", "通知", "【qa】通知"},
		{"crlf env ignored", "dev\r\nBcc:evil", "en-US", "Notice", "Notice"},
		{"empty subject unchanged", "dev", "en-US", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := &Module{}
			m.SetServerEnv(tc.env)
			if got := m.formatSubject(tc.locale, tc.subject); got != tc.want {
				t.Fatalf("formatSubject(%q, %q) with env=%q = %q, want %q", tc.locale, tc.subject, tc.env, got, tc.want)
			}
		})
	}
}
