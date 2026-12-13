// Package localization localizes public responses from an atomically replaced dictionary catalog.
package localization

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"
	"{{ .Computed.module_name_final }}/internal/common/i18n"

	"golang.org/x/text/language"
)

const English = "en-US"
const Chinese = "zh-CN"

var localeTagPattern = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`)

type Language struct {
	Tag     string `json:"tag"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type Scope struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}

type Messages struct {
	Backend  map[string]string `json:"backend,omitempty"`
	Frontend map[string]any    `json:"frontend,omitempty"`
}

// Catalog is the versioned localization and permission catalog protocol assembled
// from t_system_metadata, t_system_scope and t_system_locale.
type Catalog struct {
	SchemaVersion   int                 `json:"schema_version"`
	DefaultLocale   string              `json:"default_locale"`
	Scopes          []string            `json:"scopes,omitempty"`
	DisabledScopes  []string            `json:"disabled_scopes,omitempty"`
	GroupOrder      []string            `json:"group_order,omitempty"`
	GroupDefaults   map[string]bool     `json:"group_defaults,omitempty"`
	Operations      []string            `json:"operations"`
	ResourceCatalog ResourceCatalog     `json:"resource_catalog"`
	Locales         []Language          `json:"locales"`
	Messages        map[string]Messages `json:"messages"`
}

type snapshot struct {
	catalog Catalog
	matcher language.Matcher
	tags    []string
}

type Module struct {
	active             atomic.Pointer[snapshot]
	httpPaths          map[string]string
	canonicalHTTPPaths map[string]string
}

func New(mappings ...map[string]string) *Module {
	m := &Module{httpPaths: map[string]string{}, canonicalHTTPPaths: map[string]string{}}
	if len(mappings) > 0 {
		for canonical, actual := range mappings[0] {
			m.httpPaths[canonical] = actual
			m.canonicalHTTPPaths[actual] = canonical
		}
	}
	m.Reset()
	return m
}

// Parse validates language registration before a catalog can be committed.
func Parse(raw []byte) (*Catalog, error) {
	if jsonContainsNUL(raw) {
		return nil, errors.New("localization catalog contains NUL byte")
	}
	var value Catalog
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	if value.SchemaVersion != 2 || len(value.Locales) == 0 || len(value.Locales) > 128 {
		return nil, errors.New("invalid localization catalog version or languages")
	}
	seen := make(map[string]bool)
	enabledDefault := false
	for i, locale := range value.Locales {
		tag, err := language.Parse(locale.Tag)
		name := strings.TrimSpace(locale.Name)
		if err != nil || tag == language.Und || tag.String() != locale.Tag || len(locale.Tag) > 32 || !localeTagPattern.MatchString(locale.Tag) || name == "" || utf8.RuneCountInString(name) > 100 || seen[locale.Tag] {
			return nil, errors.New("invalid or duplicate locale")
		}
		value.Locales[i].Name = name
		seen[locale.Tag] = true
		if locale.Enabled {
			if _, ok := value.Messages[locale.Tag]; !ok {
				return nil, errors.New("enabled locale has no messages")
			}
			if locale.Tag == value.DefaultLocale {
				enabledDefault = true
			}
		}
	}
	if !enabledDefault {
		return nil, errors.New("default locale must be enabled")
	}
	for tag := range value.Messages {
		if !seen[tag] {
			return nil, errors.New("messages reference an unregistered locale")
		}
	}
	// Default-group switches are authorization policy, not translated labels.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if defaults, exists := fields["group_defaults"]; exists {
		var flags map[string]json.RawMessage
		if err := json.Unmarshal(defaults, &flags); err != nil || flags == nil {
			return nil, errors.New("invalid default permission groups")
		}
		groups := value.GroupKeys()
		for group, flag := range flags {
			if !groups[group] || !slices.Contains(value.Scopes, strings.Split(group, ":")[0]) || (string(flag) != "true" && string(flag) != "false") {
				return nil, errors.New("invalid default permission group")
			}
		}
	}
	orderedGroups := make(map[string]bool)
	for group := range value.GroupKeys() {
		if len(group) > 128 || !catalogKey(group, 3, 128) {
			return nil, errors.New("invalid permission group identifier")
		}
	}
	for _, group := range value.GroupOrder {
		if len(group) > 128 || !catalogKey(group, 3, 128) || orderedGroups[group] {
			return nil, errors.New("invalid or duplicate permission group order")
		}
		orderedGroups[group] = true
	}
	if value.Operations == nil {
		value.Operations = slices.Clone(FixedOperations)
	}
	if !slices.Equal(value.Operations, FixedOperations) {
		return nil, errors.New("invalid fixed operations")
	}
	seenScopes := make(map[string]bool, len(value.Scopes))
	for _, scope := range value.Scopes {
		if len(scope) > 32 || !catalogKey(scope, 1, 1) || seenScopes[scope] {
			return nil, errors.New("invalid or duplicate scope")
		}
		seenScopes[scope] = true
	}
	if len(value.DisabledScopes) > 0 {
		seenDisabled := make(map[string]bool, len(value.DisabledScopes))
		for _, scope := range value.DisabledScopes {
			if !slices.Contains(value.Scopes, scope) || seenDisabled[scope] {
				return nil, errors.New("invalid or duplicate disabled scope")
			}
			seenDisabled[scope] = true
		}
		if len(value.Scopes) > 0 && len(seenDisabled) >= len(value.Scopes) {
			return nil, errors.New("at least one scope must be enabled")
		}
	}
	if value.ResourceCatalog.Resources != nil {
		if err := value.ResourceCatalog.Validate(value.Scopes, value.Operations); err != nil {
			return nil, err
		}
	}
	return &value, nil
}

// EnabledScopes returns registered scopes that are enabled, preserving display order.
func (c Catalog) EnabledScopes() []string {
	if len(c.Scopes) == 0 {
		return []string{}
	}
	if len(c.DisabledScopes) == 0 {
		return slices.Clone(c.Scopes)
	}
	disabled := make(map[string]bool, len(c.DisabledScopes))
	for _, scope := range c.DisabledScopes {
		disabled[scope] = true
	}
	enabled := make([]string, 0, len(c.Scopes))
	for _, scope := range c.Scopes {
		if !disabled[scope] {
			enabled = append(enabled, scope)
		}
	}
	return enabled
}

// GroupKeys returns registered business-group identifiers across all languages.
func (c Catalog) GroupKeys() map[string]bool {
	groups := make(map[string]bool)
	for _, messages := range c.Messages {
		labels, _ := messages.Frontend["groups"].(map[string]any)
		for key := range labels {
			groups[key] = true
		}
	}
	return groups
}

// Install copies the validated catalog so readers never observe partial updates.
func (m *Module) Install(raw []byte) error {
	raw, err := m.CanonicalCatalog(raw)
	if err != nil {
		return err
	}
	value, err := Parse(raw)
	if err != nil {
		return err
	}
	tags := []string{value.DefaultLocale}
	parsed := []language.Tag{language.MustParse(value.DefaultLocale)}
	for _, locale := range value.Locales {
		if locale.Enabled && locale.Tag != value.DefaultLocale {
			tags = append(tags, locale.Tag)
			parsed = append(parsed, language.MustParse(locale.Tag))
		}
	}
	m.active.Store(&snapshot{catalog: *value, matcher: language.NewMatcher(parsed), tags: tags})
	return nil
}

// Reset restores safe bootstrap messages when the dictionary is absent or disabled.
func (m *Module) Reset() {
	value := Catalog{SchemaVersion: 2, Scopes: []string{"admin", "h5", "mini", "app"}, Operations: slices.Clone(FixedOperations), DefaultLocale: English, Locales: []Language{
		{English, "English", true}, {Chinese, "简体中文", true},
	}, Messages: map[string]Messages{English: {Backend: map[string]string{}}, Chinese: {Backend: map[string]string{}}}}
	m.active.Store(&snapshot{catalog: value, matcher: language.NewMatcher([]language.Tag{language.AmericanEnglish, language.SimplifiedChinese}), tags: []string{English, Chinese}})
}

// Current returns a detached copy suitable for a public localization response.
func (m *Module) Current() Catalog { return m.Select(nil) }

// Select copies only requested data from one immutable snapshot.
func (m *Module) Select(fields []string) Catalog {
	value := selectCatalog(m.active.Load().catalog, fields)
	rewriteHTTPPaths(&value.ResourceCatalog, m.httpPaths)
	return value
}

func selectCatalog(source Catalog, fields []string) Catalog {
	value := Catalog{SchemaVersion: source.SchemaVersion}
	if hasField(fields, "default_locale") {
		value.DefaultLocale = source.DefaultLocale
	}
	if hasField(fields, "locales") {
		value.Locales = source.Locales
	}
	if hasField(fields, "scopes") || hasField(fields, "enabled_scopes") || hasField(fields, "disabled_scopes") {
		value.Scopes = source.Scopes
		value.DisabledScopes = source.DisabledScopes
	}
	if hasField(fields, "operations") {
		value.Operations = source.Operations
	}
	if hasField(fields, "group_order") {
		value.GroupOrder = source.GroupOrder
	}
	if hasField(fields, "group_defaults") {
		value.GroupDefaults = source.GroupDefaults
	}
	if hasField(fields, "resource_catalog") {
		value.ResourceCatalog = source.ResourceCatalog
	}
	if hasField(fields, "messages") {
		value.Messages = source.Messages
	} else if hasField(fields, "frontend_messages") {
		value.Messages = make(map[string]Messages, len(source.Messages))
		for locale, messages := range source.Messages {
			value.Messages[locale] = Messages{Frontend: messages.Frontend}
		}
	}
	raw, _ := json.Marshal(value)
	var detached Catalog
	_ = json.Unmarshal(raw, &detached)
	return detached
}

func (m *Module) Match(accept string) string {
	current := m.active.Load()
	tags, _, err := language.ParseAcceptLanguage(accept)
	if err != nil {
		return current.catalog.DefaultLocale
	}
	_, index, _ := current.matcher.Match(tags...)
	return current.tags[index]
}

// MatchEnabled matches an Accept-Language header against enabled system locales
// without falling back to the default locale when no requested language matches.
func (m *Module) MatchEnabled(accept string) (string, bool) {
	current := m.active.Load()
	tags, _, err := language.ParseAcceptLanguage(accept)
	if err != nil || len(tags) == 0 {
		return "", false
	}
	_, index, confidence := current.matcher.Match(tags...)
	if confidence == language.No {
		return "", false
	}
	return current.tags[index], true
}

func (m *Module) DefaultLocale() string {
	return m.active.Load().catalog.DefaultLocale
}

func (m *Module) EnabledLocales() []string {
	return slices.Clone(m.active.Load().tags)
}

func (m *Module) Translate(locale, code, fallback string) string {
	current := m.active.Load()
	if message := current.catalog.Messages[locale].Backend[code]; message != "" {
		return message
	}
	if message := current.catalog.Messages[current.catalog.DefaultLocale].Backend[code]; message != "" {
		return message
	}
	return i18n.Translate(locale, code, fallback)
}

// Labels returns a detached namespace snapshot, using the configured default
// language for missing labels. A list operation can reuse this one snapshot for
// both its database filters and projected display names.
func (c Catalog) Labels(locale, namespace string) map[string]string {
	current := &snapshot{catalog: c}
	result := make(map[string]string)
	add := func(tag string) {
		values, _ := current.catalog.Messages[tag].Frontend[namespace].(map[string]any)
		for key, value := range values {
			if label, ok := value.(string); ok && label != "" {
				result[key] = label
			}
		}
	}
	add(current.catalog.DefaultLocale)
	if locale != current.catalog.DefaultLocale {
		add(locale)
	}
	return result
}

func hasField(fields []string, name string) bool {
	return fields == nil || slices.Contains(fields, name)
}

func jsonContainsNUL(raw []byte) bool {
	if bytes.IndexByte(raw, 0) >= 0 {
		return true
	}
	if !bytes.Contains(raw, []byte(`\u0000`)) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		if text, ok := token.(string); ok && strings.ContainsRune(text, 0) {
			return true
		}
	}
}
