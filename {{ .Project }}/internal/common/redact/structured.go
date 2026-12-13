package redact

import (
	"encoding/json"
	"strings"
)

// Structured hides complete sensitive values, including nested transport secrets,
// and strips NUL bytes so marshaled payloads remain safe for PostgreSQL JSONB storage.
// Unlike display masking, audit storage must not preserve any secret prefix/suffix.
func (p Policy) Structured(value any) any {
	switch value := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(value))
		var redacted map[string]struct{}
		for key, item := range value {
			cleanKey := stripNullBytes(key)
			if p.IsSensitive(key) || p.IsSensitive(cleanKey) {
				result[cleanKey] = "[redacted]"
				if redacted == nil {
					redacted = make(map[string]struct{})
				}
				redacted[cleanKey] = struct{}{}
				continue
			}
			if _, locked := redacted[cleanKey]; locked {
				continue
			}
			result[cleanKey] = p.Structured(item)
		}
		return result
	case []any:
		result := make([]any, len(value))
		for i, item := range value {
			result[i] = p.Structured(item)
		}
		return result
	case string:
		// JSON encoded inside a string still needs recursive secret filtering.
		decoder := json.NewDecoder(strings.NewReader(value))
		decoder.UseNumber()
		var nested any
		if decoder.Decode(&nested) == nil {
			switch nested.(type) {
			case map[string]any, []any:
				return p.Structured(nested)
			}
		}
		return stripNullBytes(value)
	}
	return value
}

func stripNullBytes(value string) string {
	if !strings.ContainsRune(value, '\x00') {
		return value
	}
	return strings.ReplaceAll(value, "\x00", "")
}
