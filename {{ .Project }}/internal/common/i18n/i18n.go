// Package i18n localizes public responses. Catalogs are immutable after startup.
package i18n

import (
	"context"
	"embed"
	"encoding/json"
	"strings"

	"golang.org/x/text/language"
)

const English = "en-US"
const Chinese = "zh-CN"

//go:embed locales/*.json
var files embed.FS

var catalogs = loadCatalogs()
var matcher = language.NewMatcher([]language.Tag{language.AmericanEnglish, language.SimplifiedChinese})

type localeKey struct{}
type acceptLanguageKey struct{}

func loadCatalogs() map[string]map[string]string {
	result := make(map[string]map[string]string)
	for _, locale := range []string{English, Chinese} {
		data, err := files.ReadFile("locales/" + locale + ".json")
		if err != nil {
			panic(err)
		}
		var messages map[string]string
		if err := json.Unmarshal(data, &messages); err != nil {
			panic(err)
		}
		result[locale] = messages
	}
	return result
}

func Match(accept string) string {
	tags, _, err := language.ParseAcceptLanguage(accept)
	if err != nil {
		return English
	}
	_, index, _ := matcher.Match(tags...)
	if index == 1 {
		return Chinese
	}
	return English
}

// MatchSupported matches an Accept-Language header against built-in locales
// without falling back when the header is empty, invalid, or unsupported.
func MatchSupported(accept string) (string, bool) {
	tags, _, err := language.ParseAcceptLanguage(accept)
	if err != nil || len(tags) == 0 {
		return "", false
	}
	_, index, confidence := matcher.Match(tags...)
	if confidence == language.No {
		return "", false
	}
	if index == 1 {
		return Chinese, true
	}
	return English, true
}

func WithAcceptLanguage(ctx context.Context, accept string) context.Context {
	return context.WithValue(ctx, acceptLanguageKey{}, strings.TrimSpace(accept))
}

func AcceptLanguage(ctx context.Context) string {
	if accept, ok := ctx.Value(acceptLanguageKey{}).(string); ok {
		return accept
	}
	return ""
}

func WithLocale(ctx context.Context, locale string) context.Context {
	return context.WithValue(ctx, localeKey{}, locale)
}

func Locale(ctx context.Context, accept string) string {
	if locale, ok := ctx.Value(localeKey{}).(string); ok {
		return locale
	}
	if translator, ok := ctx.Value(translatorKey{}).(Translator); ok {
		return translator.Match(accept)
	}
	return Match(accept)
}

func Translate(locale, code, fallback string) string {
	if message := catalogs[locale][code]; message != "" {
		return message
	}
	if message := catalogs[English][code]; message != "" {
		return message
	}
	return fallback
}

// Translator supplies application-specific language registration and messages.
type Translator interface {
	Match(string) string
	Translate(string, string, string) string
}

type translatorKey struct{}

func WithTranslator(ctx context.Context, translator Translator) context.Context {
	if translator == nil {
		return ctx
	}
	return context.WithValue(ctx, translatorKey{}, translator)
}

func TranslateContext(ctx context.Context, locale, code, fallback string) string {
	if translator, ok := ctx.Value(translatorKey{}).(Translator); ok {
		return translator.Translate(locale, code, fallback)
	}
	return Translate(locale, code, fallback)
}
