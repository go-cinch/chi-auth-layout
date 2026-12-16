package mailtemplate

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
)

// RenderPublished reads one committed publication snapshot on every attempt.
// Drafts and editor preview values are never delivery inputs. Missing or
// unsupported account languages fall back to the configured default locale.
func (m *Module) RenderPublished(ctx context.Context, id, language string, values map[string]string) (string, string, string, error) {
	if !templateIDPattern.MatchString(id) {
		return "", "", "", ErrInvalid
	}
	var raw []byte
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT v.content
        FROM t_mail_template t JOIN t_mail_template_version v
          ON v.template_pk=t.id AND v.version=t.published_version
        WHERE t.template_id=$1 AND t.published_version IS NOT NULL`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", templateSkipError{err: ErrNotFound}
	}
	if err != nil {
		return "", "", "", err
	}
	var content Content
	if err = json.Unmarshal(raw, &content); err != nil {
		return "", "", "", err
	}
	locale := m.defaultLocale()
	if slices.Contains(m.enabledLocales(), language) {
		if _, exists := content[language]; exists {
			locale = language
		}
	}
	translation, exists := content[locale]
	if !exists {
		return "", "", "", ErrLocaleNotFound
	}
	subject, text, body, err := renderTranslation(translation, values)
	if err != nil {
		return "", "", "", err
	}
	if len(subject) > 500 {
		return "", "", "", ErrInvalid
	}
	return m.formatSubject(locale, subject), text, `<div lang="` + locale + `">` + body + `</div>`, nil
}
