package action

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

// Runs under the catalog row lock and permission-mutation lock in Update's
// transaction. Assignment codes/IDs, UI bindings and transport paths stay stable.
func (m *Module) ReconcileResourcePermissions(ctx context.Context, before, after json.RawMessage, resources, featureRenames map[string]string) (bool, error) {
	catalog, err := localization.Parse(after)
	if err != nil {
		return false, nil
	}
	rc := catalog.ResourceCatalog
	var previous localization.Catalog
	if len(before) > 0 {
		if err := json.Unmarshal(before, &previous); err != nil {
			return false, nil
		}
	}
	if !validCatalogRenames(resources, previous.ResourceCatalog.Resources, rc.Resources) || !validCatalogRenames(featureRenames, previous.ResourceCatalog.Buttons, rc.Buttons) {
		return false, nil
	}
	if len(resources) == 0 && len(featureRenames) == 0 && previous.ResourceCatalog.Equal(rc) {
		return true, nil
	}
	type change struct {
		id          int64
		word, group string
		config      []byte
	}
	changes := []change{}
	rows, err := m.store.SQL(ctx).Query(ctx, `SELECT id, word, action_group, config FROM t_action ORDER BY id FOR UPDATE`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var current change
		if err := rows.Scan(&current.id, &current.word, &current.group, &current.config); err != nil {
			return false, err
		}
		config, changed, err := MigrateResourceConfig(previous.ResourceCatalog, *catalog, current.word, current.config, resources, featureRenames)
		if errors.Is(err, ErrInvalid) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		current.config = config
		if changed {
			changes = append(changes, current)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, current := range changes {
		if _, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_action SET word = $1, action_group = $2, config = $3::jsonb, updated_at = `+db.NowMSExpr+` WHERE id = $4`, current.word, current.group, string(current.config), current.id); err != nil {
			return false, mapWriteError(err)
		}
	}
	return true, nil
}

// MigrateResourceConfig transforms one definition without database access. ErrInvalid
// rejects the catalog update; malformed stored JSON remains an operational error.
func MigrateResourceConfig(before localization.ResourceCatalog, after localization.Catalog, word string, raw json.RawMessage, resources, featureRenames map[string]string) (json.RawMessage, bool, error) {
	converted, changed, err := MigrateConvertedResourceConfig(before, after.ResourceCatalog, raw, resources, featureRenames)
	if err != nil {
		return nil, false, err
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(converted, &config); err != nil {
		return nil, false, err
	}
	renamedBindings, err := renameResourceBindings(config, resources, featureRenames)
	if err != nil {
		return nil, false, err
	}
	renamedKeys, err := renameResourceSelectionKeys(config, resources, featureRenames)
	if err != nil {
		return nil, false, err
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		return nil, false, err
	}
	if !validStoredResourceSelection(after.ResourceCatalog, word, encoded) {
		return nil, false, ErrInvalid
	}
	var stored Config
	if err := json.Unmarshal(encoded, &stored); err != nil {
		return nil, false, err
	}
	refreshed, err := refreshResourceProjection(after, word, config, stored)
	if err != nil {
		return nil, false, err
	}
	if refreshed {
		encoded, err = json.Marshal(config)
	}
	return encoded, changed || renamedBindings || renamedKeys || refreshed, err
}

// Preserve unknown fields and the distinction between absent, null and empty selections.
func renameResourceBindings(config map[string]json.RawMessage, resources, featureRenames map[string]string) (bool, error) {
	var err error
	changed := false
	if raw, exists := config["bindings"]; exists {
		var bindings []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &bindings); err != nil {
			return false, err
		}
		bindingsChanged := false
		for _, binding := range bindings {
			var key string
			if err := json.Unmarshal(binding["resource_key"], &key); err != nil {
				return false, err
			}
			target := migratedKey(resources, key)
			if target != key {
				binding["resource_key"], err = json.Marshal(target)
				if err != nil {
					return false, err
				}
				bindingsChanged = true
			}
			var features []string
			if rawFeatures, exists := binding["feature_keys"]; exists {
				if err := json.Unmarshal(rawFeatures, &features); err != nil {
					return false, err
				}
				featuresChanged := false
				for i, feature := range features {
					canonical := migratedKey(featureRenames, feature)
					if canonical != feature {
						features[i] = canonical
						featuresChanged = true
					}
				}
				if featuresChanged {
					binding["feature_keys"], err = json.Marshal(features)
					if err != nil {
						return false, err
					}
					bindingsChanged = true
				}
			}
		}
		if bindingsChanged {
			config["bindings"], err = json.Marshal(bindings)
			if err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

func renameResourceSelectionKeys(config map[string]json.RawMessage, resources, featureRenames map[string]string) (bool, error) {
	changed := false
	for _, field := range []string{"resource_keys", "feature_keys"} {
		raw, exists := config[field]
		if !exists {
			continue
		}
		var keys []string
		if err := json.Unmarshal(raw, &keys); err != nil {
			return false, err
		}
		fieldChanged := false
		for i, key := range keys {
			target := migratedKey(resources, key)
			if field == "feature_keys" {
				target = migratedKey(featureRenames, key)
			}
			if target != key {
				keys[i] = target
				fieldChanged = true
			}
		}
		if fieldChanged {
			encoded, err := json.Marshal(keys)
			if err != nil {
				return false, err
			}
			config[field] = encoded
			changed = true
		}
	}
	return changed, nil
}

// Sync persisted wildcard markers after catalog changes.
func refreshResourceProjection(catalog localization.Catalog, word string, config map[string]json.RawMessage, stored Config) (bool, error) {
	projected := stored
	if err := resolveStoredConfig(catalog, word, &projected); err != nil {
		return false, ErrInvalid
	}
	if stored.PermissionScope == projected.PermissionScope {
		return false, nil
	}
	if projected.PermissionScope == "" {
		delete(config, "permission_scope")
	} else {
		encoded, err := json.Marshal(projected.PermissionScope)
		if err != nil {
			return false, err
		}
		config["permission_scope"] = encoded
	}
	return true, nil
}

func migratedKey(renames map[string]string, key string) string {
	if target := renames[key]; target != "" {
		return target
	}
	return key
}

func validCatalogRenames[T any](renames map[string]string, previous, current map[string]T) bool {
	targets := make(map[string]struct{}, len(renames))
	for from, to := range renames {
		_, existed := previous[from]
		_, oldStillExists := current[from]
		_, targetExisted := previous[to]
		_, targetExists := current[to]
		if !existed || oldStillExists || targetExisted || !targetExists || from == to || strings.Split(from, ":")[0] != strings.Split(to, ":")[0] {
			return false
		}
		if _, dup := targets[to]; dup {
			return false
		}
		targets[to] = struct{}{}
	}
	return true
}

// Validate the final references before committing a move or removing a resource.
// IDs, assignment codes and permission words remain unchanged.
func validStoredResourceSelection(catalog localization.ResourceCatalog, word string, raw json.RawMessage) bool {
	type binding struct {
		ResourceKey string   `json:"resource_key"`
		Operation   string   `json:"operation"`
		FeatureKeys []string `json:"feature_keys"`
	}
	var config struct {
		Bindings     *[]binding `json:"bindings"`
		Builtin      string     `json:"builtin"`
		FeatureKeys  []string   `json:"feature_keys"`
		ResourceKeys *[]string  `json:"resource_keys"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return false
	}
	scope := strings.Split(word, ":")[0]
	if config.Bindings != nil {
		for _, binding := range *config.Bindings {
			if _, err := catalog.ResolveBinding(scope, binding.ResourceKey, binding.Operation, binding.FeatureKeys); err != nil {
				return false
			}
		}
	}
	if config.Builtin == "default" && config.ResourceKeys != nil {
		if _, err := catalog.ResolveResources(scope, *config.ResourceKeys, config.FeatureKeys); err != nil {
			return false
		}
	}
	return true
}
