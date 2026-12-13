package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func applyPublishPatch(before *loadedState, input PublishInput) (*Document, []byte, error) {
	next := cloneDocument(before.snapshot.Value)

	if input.DefaultLocale != nil {
		next.DefaultLocale = *input.DefaultLocale
	}
	if input.Scopes != nil {
		next.Scopes = slices.Clone(*input.Scopes)
	}
	if input.GroupOrder != nil {
		next.GroupOrder = slices.Clone(*input.GroupOrder)
	}
	if input.GroupDefaultsPatch != nil {
		if next.GroupDefaults == nil {
			next.GroupDefaults = make(map[string]bool)
		}
		for group, flag := range input.GroupDefaultsPatch {
			if flag == nil || !*flag {
				delete(next.GroupDefaults, group)
			} else {
				next.GroupDefaults[group] = true
			}
		}
	}
	if input.ResourceCatalogPatch != nil {
		mergedRC, err := mergeResourceCatalogPatch(before.core.resourceCatalog, input.ResourceCatalogPatch)
		if err != nil {
			return nil, nil, err
		}
		next.ResourceCatalog = mergedRC
	}
	if input.Locales != nil {
		next.Locales = slices.Clone(*input.Locales)
		keep := make(map[string]bool, len(next.Locales))
		for _, loc := range next.Locales {
			keep[loc.Tag] = true
			if _, exists := next.Messages[loc.Tag]; !exists {
				next.Messages[loc.Tag] = json.RawMessage(`{}`)
			}
		}
		for tag := range next.Messages {
			if !keep[tag] {
				delete(next.Messages, tag)
			}
		}
	}
	if input.MessagesPatch != nil {
		if next.Messages == nil {
			next.Messages = make(map[string]json.RawMessage)
		}
		for tag, rawPatch := range input.MessagesPatch {
			if isJSONNull(rawPatch) {
				delete(next.Messages, tag)
				continue
			}
			merged, err := mergeJSONObjectPatch(next.Messages[tag], rawPatch)
			if err != nil {
				return nil, nil, ErrInvalid
			}
			next.Messages[tag] = merged
		}
	}
	if len(bytes.TrimSpace(input.MetadataPatch)) > 0 {
		if isJSONNull(input.MetadataPatch) {
			next.Metadata = json.RawMessage(`{}`)
		} else {
			merged, err := mergeJSONObjectPatch(next.Metadata, input.MetadataPatch)
			if err != nil {
				return nil, nil, ErrInvalid
			}
			next.Metadata = merged
		}
	}

	scopeKeys := make([]string, 0, len(next.Scopes))
	disabledScopes := make([]string, 0)
	seenScope := make(map[string]bool, len(next.Scopes))
	for _, sc := range next.Scopes {
		if seenScope[sc.Key] {
			return nil, nil, ErrInvalid
		}
		seenScope[sc.Key] = true
		scopeKeys = append(scopeKeys, sc.Key)
		if !sc.Enabled {
			disabledScopes = append(disabledScopes, sc.Key)
		}
	}
	combinedRaw, err := buildCombinedCatalogJSON(next, scopeKeys, disabledScopes)
	if err != nil {
		return nil, nil, ErrInvalid
	}
	return &next, combinedRaw, nil
}

func cloneDocument(src Document) Document {
	dst := Document{
		SchemaVersion: src.SchemaVersion,
		DefaultLocale: src.DefaultLocale,
		Scopes:        slices.Clone(src.Scopes),
		Operations:    slices.Clone(src.Operations),
		GroupOrder:    slices.Clone(src.GroupOrder),
		GroupDefaults: maps.Clone(src.GroupDefaults),
		Locales:       slices.Clone(src.Locales),
		Messages:      make(map[string]json.RawMessage, len(src.Messages)),
		Metadata:      append(json.RawMessage(nil), src.Metadata...),
	}
	for tag, raw := range src.Messages {
		dst.Messages[tag] = append(json.RawMessage(nil), raw...)
	}
	rcRaw, _ := json.Marshal(src.ResourceCatalog)
	_ = json.Unmarshal(rcRaw, &dst.ResourceCatalog)
	return dst
}

func mergeResourceCatalogPatch(currentRaw json.RawMessage, patch *ResourceCatalogPatch) (localization.ResourceCatalog, error) {
	var current struct {
		Resources map[string]json.RawMessage `json:"resources"`
		Buttons   map[string]json.RawMessage `json:"buttons"`
	}
	if len(bytes.TrimSpace(currentRaw)) > 0 {
		if err := json.Unmarshal(currentRaw, &current); err != nil {
			return localization.ResourceCatalog{}, ErrInvalid
		}
	}
	if current.Resources == nil {
		current.Resources = make(map[string]json.RawMessage)
	}
	if current.Buttons == nil {
		current.Buttons = make(map[string]json.RawMessage)
	}
	for key, raw := range patch.Resources {
		if isJSONNull(raw) {
			delete(current.Resources, key)
			continue
		}
		if !isJSONObject(raw) {
			return localization.ResourceCatalog{}, ErrInvalid
		}
		current.Resources[key] = raw
	}
	for key, raw := range patch.Buttons {
		if isJSONNull(raw) {
			delete(current.Buttons, key)
			continue
		}
		if !isJSONObject(raw) {
			return localization.ResourceCatalog{}, ErrInvalid
		}
		current.Buttons[key] = raw
	}
	encoded, err := json.Marshal(current)
	if err != nil {
		return localization.ResourceCatalog{}, ErrInvalid
	}
	var merged localization.ResourceCatalog
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&merged); err != nil {
		return localization.ResourceCatalog{}, ErrInvalid
	}
	return merged, nil
}

func mergeJSONObjectPatch(baseRaw, patchRaw json.RawMessage) (json.RawMessage, error) {
	patchObj, err := decodeJSONObject(patchRaw)
	if err != nil {
		return nil, err
	}
	baseObj := map[string]any{}
	if len(bytes.TrimSpace(baseRaw)) > 0 {
		baseObj, err = decodeJSONObject(baseRaw)
		if err != nil {
			return nil, err
		}
	}
	applyMergePatch(baseObj, patchObj)
	encoded, err := json.Marshal(baseObj)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func applyMergePatch(target, patch map[string]any) {
	for key, value := range patch {
		if value == nil {
			delete(target, key)
			continue
		}
		patchChild, isPatchMap := value.(map[string]any)
		if isPatchMap {
			targetChild, isTargetMap := target[key].(map[string]any)
			if !isTargetMap || targetChild == nil {
				targetChild = map[string]any{}
				target[key] = targetChild
			}
			applyMergePatch(targetChild, patchChild)
			continue
		}
		target[key] = value
	}
}

func decodeJSONObject(raw json.RawMessage) (map[string]any, error) {
	var obj map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&obj); err != nil || obj == nil {
		return nil, ErrInvalid
	}
	return obj, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}'
}

func jsonEqual(a, b []byte) bool {
	decode := func(raw []byte) (any, error) {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		err := decoder.Decode(&value)
		return value, err
	}
	left, errA := decode(a)
	right, errB := decode(b)
	return errA == nil && errB == nil && reflect.DeepEqual(left, right)
}

func publishAffectedScopes(ctx context.Context, before *loadedState, input PublishInput) []string {
	scopes := map[string]struct{}{
		authn.PermissionScope(ctx): {},
	}
	addKeyScope := func(key string) {
		if scope, _, ok := strings.Cut(strings.TrimSpace(key), ":"); ok && scope != "" {
			scopes[scope] = struct{}{}
		}
	}
	// Global metadata fields (locales, scopes, messages, root metadata) require admin scope.
	if input.DefaultLocale != nil || input.Scopes != nil || input.Locales != nil || len(input.MessagesPatch) > 0 || len(bytes.TrimSpace(input.MetadataPatch)) > 0 {
		scopes[authn.DefaultPermissionScope] = struct{}{}
	}
	if input.Scopes != nil {
		type scopeState struct {
			enabled bool
			index   int
		}
		beforeByKey := make(map[string]scopeState, len(before.snapshot.Value.Scopes))
		for i, item := range before.snapshot.Value.Scopes {
			if key := strings.TrimSpace(item.Key); key != "" {
				beforeByKey[key] = scopeState{enabled: item.Enabled, index: i}
			}
		}
		afterByKey := make(map[string]struct{}, len(*input.Scopes))
		for i, item := range *input.Scopes {
			key := strings.TrimSpace(item.Key)
			if key == "" {
				continue
			}
			afterByKey[key] = struct{}{}
			prev, ok := beforeByKey[key]
			if !ok || prev.enabled != item.Enabled || prev.index != i {
				scopes[key] = struct{}{}
			}
		}
		for key := range beforeByKey {
			if _, ok := afterByKey[key]; !ok {
				scopes[key] = struct{}{}
			}
		}
	}
	if input.GroupOrder != nil && !slices.Equal(before.snapshot.Value.GroupOrder, *input.GroupOrder) {
		for _, word := range before.snapshot.Value.GroupOrder {
			addKeyScope(word)
		}
		for _, word := range *input.GroupOrder {
			addKeyScope(word)
		}
	}
	for group := range input.GroupDefaultsPatch {
		addKeyScope(group)
	}
	if input.ResourceCatalogPatch != nil {
		for key := range input.ResourceCatalogPatch.Resources {
			addKeyScope(key)
		}
		for key := range input.ResourceCatalogPatch.Buttons {
			addKeyScope(key)
		}
	}
	for oldKey, newKey := range input.ResourceRenames {
		addKeyScope(oldKey)
		addKeyScope(newKey)
	}
	for oldKey, newKey := range input.FeatureRenames {
		addKeyScope(oldKey)
		addKeyScope(newKey)
	}
	for oldKey, newKey := range input.GroupRenames {
		addKeyScope(oldKey)
		addKeyScope(newKey)
	}
	result := make([]string, 0, len(scopes))
	for scope := range scopes {
		result = append(result, scope)
	}
	slices.Sort(result)
	return result
}
