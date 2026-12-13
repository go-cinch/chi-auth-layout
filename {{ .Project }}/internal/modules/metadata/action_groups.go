package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

// The action module holds the permission mutation lock and owns the transaction.
func (m *Module) editGroupDocument(ctx context.Context, renames map[string]string, change func(*localization.Catalog, *Document) error) (bool, error) {
	executor := m.store.SQL(ctx)
	before, err := loadState(ctx, executor, true)
	if errors.Is(err, ErrNotFound) {
		return false, action.ErrGroupConflict
	}
	if err != nil {
		return false, err
	}
	catalog, err := localization.Parse(before.combinedRaw)
	if err != nil {
		return false, err
	}
	next := cloneDocument(before.snapshot.Value)
	if err := change(catalog, &next); err != nil {
		return false, err
	}
	scopeKeys := make([]string, 0, len(next.Scopes))
	disabledScopes := make([]string, 0)
	for _, sc := range next.Scopes {
		scopeKeys = append(scopeKeys, sc.Key)
		if !sc.Enabled {
			disabledScopes = append(disabledScopes, sc.Key)
		}
	}
	nextRaw, err := buildCombinedCatalogJSON(next, scopeKeys, disabledScopes)
	if err != nil {
		return false, err
	}
	if _, err := localization.Parse(nextRaw); err != nil {
		return false, action.ErrInvalid
	}
	if err := m.reconcilePermissionGroups(ctx, before.combinedRaw, nextRaw, renames); err != nil {
		if errors.Is(err, ErrGroupNotEmpty) {
			return false, action.ErrGroupNotEmpty
		}
		return false, err
	}
	if err := persistDelta(ctx, executor, before, &next); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Module) RefreshActionGroups(ctx context.Context) {
	m.refreshAfterWrite(ctx)
}

func (m *Module) WriteActionGroup(ctx context.Context, change action.GroupChange) (bool, error) {
	source := change.Word
	var renames map[string]string
	if change.Operation == "update" {
		source = change.OriginalWord
		if source != change.Word {
			renames = map[string]string{source: change.Word}
		}
	}
	return m.editGroupDocument(ctx, renames, func(catalog *localization.Catalog, next *Document) error {
		keys := catalog.GroupKeys()
		if !slices.Contains(catalog.Scopes, strings.SplitN(change.Word, ":", 2)[0]) {
			return action.ErrInvalid
		}
		if change.Operation == "create" && keys[change.Word] || change.Operation != "create" && !keys[source] || source != change.Word && keys[change.Word] {
			return action.ErrGroupConflict
		}
		current := make(map[string]string, len(catalog.Locales))
		for _, locale := range catalog.Locales {
			labels, _ := catalog.Messages[locale.Tag].Frontend["groups"].(map[string]any)
			current[locale.Tag], _ = labels[source].(string)
		}
		if change.Operation != "create" && !maps.Equal(change.ExpectedNames, current) {
			return action.ErrGroupConflict
		}
		for tag, name := range change.Names {
			if _, registered := current[tag]; !registered {
				return action.ErrInvalid
			}
			current[tag] = strings.TrimSpace(name)
		}
		if change.Operation != "delete" && current[catalog.DefaultLocale] == "" {
			return action.ErrInvalid
		}
		for tag, name := range current {
			docMap := map[string]any{}
			if len(bytes.TrimSpace(next.Messages[tag])) > 0 {
				decoder := json.NewDecoder(bytes.NewReader(next.Messages[tag]))
				decoder.UseNumber()
				if err := decoder.Decode(&docMap); err != nil {
					return err
				}
			}
			labels := object(object(docMap, "frontend"), "groups")
			delete(labels, source)
			if change.Operation != "delete" && name != "" {
				labels[change.Word] = name
			}
			encoded, err := json.Marshal(docMap)
			if err != nil {
				return err
			}
			next.Messages[tag] = encoded
		}
		order := slices.Clone(catalog.GroupOrder)
		if change.Operation == "create" && len(order) > 0 {
			order = append(order, change.Word)
		}
		if index := slices.Index(order, source); index >= 0 {
			if change.Operation == "delete" {
				order = slices.Delete(order, index, index+1)
			} else {
				order[index] = change.Word
			}
		}
		if order != nil {
			next.GroupOrder = order
		}
		if next.GroupDefaults != nil && (source != change.Word || change.Operation == "delete") {
			flag, exists := next.GroupDefaults[source]
			delete(next.GroupDefaults, source)
			if exists && change.Operation == "update" {
				next.GroupDefaults[change.Word] = flag
			}
			if len(next.GroupDefaults) == 0 {
				next.GroupDefaults = nil
			}
		}
		return nil
	})
}

func (m *Module) WriteActionGroupOrder(ctx context.Context, input action.GroupOrder) (bool, error) {
	return m.editGroupDocument(ctx, nil, func(catalog *localization.Catalog, next *Document) error {
		if !slices.Equal(catalog.GroupOrder, input.ExpectedOrder) {
			return action.ErrGroupConflict
		}
		remaining := catalog.GroupKeys()
		for _, key := range input.Order {
			if !remaining[key] {
				return action.ErrInvalid
			}
			delete(remaining, key)
		}
		if len(remaining) != 0 {
			return action.ErrGroupConflict
		}
		next.GroupOrder = slices.Clone(input.Order)
		return nil
	})
}
