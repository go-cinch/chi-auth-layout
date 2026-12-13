package dictionary

import (
	"context"
	"strings"
)

const (
	PointCaptchaEnglishDictionaryKey = "POINT_CAPTCHA_ENGLISH_CHARACTERS"
	PointCaptchaChineseDictionaryKey = "POINT_CAPTCHA_CHINESE_CHARACTERS"
)

func IsProtectedSystemKey(key string) bool {
	switch key {
	case TimezoneDictionaryKey, PointCaptchaEnglishDictionaryKey, PointCaptchaChineseDictionaryKey:
		return true
	default:
		return false
	}
}

// Built-in UI preference dictionaries need stable keys, values and enabled states.
// Built-in system dictionaries (timezone options and point-captcha character sets)
// allow value edits, but must not be created, deleted, renamed or disabled.
func (m *Module) guardDictionaryMutation(ctx context.Context, ids []int64, input *UpdateDictionaryInput) error {
	var targetKey string
	if input != nil && input.Key != nil {
		targetKey = strings.TrimSpace(*input.Key)
		if IsProtectedPreferenceKey(targetKey) {
			return ErrCatalogProtected
		}
	}
	protectedFields := input == nil || input.Key != nil || input.Value != nil || input.Enabled != nil
	if !protectedFields {
		return nil
	}
	rows, err := m.store.SQL(ctx).Query(ctx, `SELECT dictionary_key FROM t_dictionary WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return err
	}
	var blocked bool
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		if IsProtectedPreferenceKey(key) {
			blocked = true
			continue
		}
		if IsProtectedSystemKey(key) {
			if input == nil || (input.Key != nil && targetKey != key) || (input.Enabled != nil && !*input.Enabled) {
				blocked = true
			}
			continue
		}
		if input != nil && input.Key != nil && IsProtectedSystemKey(targetKey) {
			blocked = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if blocked {
		return ErrCatalogProtected
	}
	return nil
}
