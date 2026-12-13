package action

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

const maxActionGroupResults = 20

type ListActionGroupsResult struct {
	Items []string `json:"items"`
}

func (m *Module) ListGroups(ctx context.Context, keyword string) (*ListActionGroupsResult, error) {
	keyword = strings.TrimSpace(keyword)
	if utf8.RuneCountInString(keyword) > 50 {
		return nil, ErrInvalid
	}
	if m.catalogSource == nil {
		return nil, errors.New("action localization catalog is unavailable")
	}
	catalog := m.catalogSource.Select([]string{"frontend_messages", "group_order", "default_locale"})
	registered := catalog.GroupKeys()
	if len(registered) == 0 {
		return &ListActionGroupsResult{Items: make([]string, 0)}, nil
	}
	ordered := make([]string, 0, len(registered))
	seen := make(map[string]bool, len(registered))
	for _, group := range catalog.GroupOrder {
		if registered[group] && !seen[group] {
			seen[group] = true
			ordered = append(ordered, group)
		}
	}
	remaining := make([]string, 0, len(registered)-len(ordered))
	for group := range registered {
		if !seen[group] {
			remaining = append(remaining, group)
		}
	}
	sort.Strings(remaining)
	ordered = append(ordered, remaining...)

	value := &ListActionGroupsResult{Items: make([]string, 0, min(len(ordered), maxActionGroupResults))}
	var matchedLabels map[string]bool
	lowerKeyword := strings.ToLower(keyword)
	if lowerKeyword != "" {
		matched := matchingLabelWords(catalog.Labels(i18n.Locale(ctx, ""), "groups"), keyword)
		matchedLabels = make(map[string]bool, len(matched))
		for _, group := range matched {
			matchedLabels[group] = true
		}
	}
	for _, group := range ordered {
		if lowerKeyword != "" && !strings.Contains(strings.ToLower(group), lowerKeyword) && !matchedLabels[group] {
			continue
		}
		value.Items = append(value.Items, group)
		if len(value.Items) >= maxActionGroupResults {
			break
		}
	}
	return value, nil
}

// Read the committed catalog under the shared permission mutation lock, rather
// than a process snapshot that may still contain a renamed group.
func (m *Module) requireRegisteredDefinition(ctx context.Context, word, group string, config Config) (localization.Catalog, error) {
	if m.definitions == nil {
		return localization.Catalog{}, errors.New("action definition catalog is unavailable")
	}
	catalog, err := m.definitions.ActionCatalog(ctx)
	if err != nil {
		return localization.Catalog{}, err
	}
	if !catalog.GroupKeys()[group] {
		return localization.Catalog{}, ErrInvalid
	}
	scope := strings.Split(word, ":")[0]
	if bindings, explicit := configBindings(config); explicit {
		for _, binding := range bindings {
			if _, err := catalog.ResourceCatalog.ResolveBinding(scope, binding.ResourceKey, binding.Operation, binding.FeatureKeys); err != nil {
				return localization.Catalog{}, ErrInvalid
			}
		}
	}
	if config.Builtin == "default" && config.ResourceKeys != nil {
		if _, err := catalog.ResourceCatalog.ResolveResources(scope, *config.ResourceKeys, config.FeatureKeys); err != nil {
			return localization.Catalog{}, ErrInvalid
		}
	}
	return catalog, nil
}

// ReconcilePermissionGroups runs under the caller's permission mutation lock.
// Labels, references and group membership commit or roll back together.
func (m *Module) ReconcilePermissionGroups(ctx context.Context, moves map[string]string, removed []string) (bool, error) {
	keys := make([]string, 0, len(moves))
	for key := range moves {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, from := range keys {
		if _, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_action SET action_group = $2, updated_at = `+db.NowMSExpr+` WHERE scope = SPLIT_PART($1, ':', 1) AND action_group = $1`, from, moves[from]); err != nil {
			return false, err
		}
	}
	if len(removed) == 0 {
		return true, nil
	}
	var used bool
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM UNNEST($1::text[]) AS target(action_group) JOIN t_action AS a ON a.scope = SPLIT_PART(target.action_group, ':', 1) AND a.action_group = target.action_group)`, removed).Scan(&used)
	return !used, err
}

// DefinitionCatalog reads the authoritative dictionary in the caller's transaction.
type DefinitionCatalog interface {
	ActionCatalog(context.Context) (localization.Catalog, error)
}

func (m *Module) SetDefinitionCatalog(catalog DefinitionCatalog) { m.definitions = catalog }
