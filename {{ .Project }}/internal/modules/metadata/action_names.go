package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

// WriteActionNames updates only the affected t_system_locale rows and advances
// t_system_metadata.revision within the caller's transaction without rewriting
// any metadata TOAST columns.
func (m *Module) WriteActionNames(ctx context.Context, oldWord, word string, names map[string]string) (bool, error) {
	executor := m.store.SQL(ctx)
	var coreID int64
	if err := executor.QueryRow(ctx, `SELECT id FROM t_system_metadata WHERE id = 1 FOR NO KEY UPDATE`).Scan(&coreID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, apperror.InvalidBody
		}
		return false, err
	}
	rows, err := executor.Query(ctx, `SELECT id, tag, messages FROM t_system_locale ORDER BY sort, tag FOR UPDATE`)
	if err != nil {
		return false, err
	}
	type locEntry struct {
		id  int64
		tag string
		raw []byte
	}
	entries := make([]locEntry, 0, 4)
	registered := make(map[string]bool)
	for rows.Next() {
		var entry locEntry
		var raw []byte
		if err := rows.Scan(&entry.id, &entry.tag, &raw); err != nil {
			rows.Close()
			return false, err
		}
		entry.raw = append([]byte(nil), raw...)
		entries = append(entries, entry)
		registered[entry.tag] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(entries) == 0 {
		return false, apperror.InvalidBody
	}
	for tag, name := range names {
		if !registered[tag] || strings.ContainsRune(name, 0) {
			return false, apperror.InvalidBody
		}
	}

	updated := false
	sort.Slice(entries, func(i, j int) bool { return entries[i].tag < entries[j].tag })
	for _, row := range entries {
		_, supplied := names[row.tag]
		if !supplied && (oldWord == "" || oldWord == word) {
			continue
		}
		var document map[string]any
		decoder := json.NewDecoder(bytes.NewReader(row.raw))
		decoder.UseNumber()
		if err := decoder.Decode(&document); err != nil {
			return false, err
		}
		frontend := object(document, "frontend")
		actions := object(frontend, "actions")
		if oldWord != "" && oldWord != word {
			if previous, exists := actions[oldWord]; exists {
				actions[word] = previous
				delete(actions, oldWord)
			}
		}
		if name, supplied := names[row.tag]; supplied {
			name = strings.TrimSpace(name)
			if name == "" {
				delete(actions, word)
			} else {
				actions[word] = name
			}
		}
		encoded, err := json.Marshal(document)
		if err != nil {
			return false, err
		}
		var check localization.Messages
		if err := json.Unmarshal(encoded, &check); err != nil {
			return false, err
		}
		if jsonEqual(row.raw, encoded) {
			continue
		}
		if _, err := executor.Exec(ctx, `UPDATE t_system_locale SET messages = $1::jsonb, revision = revision + 1, updated_at = `+db.NowMSExpr+` WHERE id = $2`, string(encoded), row.id); err != nil {
			return false, err
		}
		updated = true
	}
	return updated, nil
}

// DeleteActionNames removes localized action labels for deleted action words across
// every registered locale in the caller's transaction so deleted actions never leave
// orphaned keys in t_system_locale.messages.frontend.actions.
func (m *Module) DeleteActionNames(ctx context.Context, words []string) (bool, error) {
	targets := make(map[string]struct{}, len(words))
	for _, word := range words {
		if word = strings.TrimSpace(word); word != "" {
			targets[word] = struct{}{}
		}
	}
	if len(targets) == 0 {
		return false, nil
	}
	executor := m.store.SQL(ctx)
	var coreID int64
	if err := executor.QueryRow(ctx, `SELECT id FROM t_system_metadata WHERE id = 1 FOR NO KEY UPDATE`).Scan(&coreID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	rows, err := executor.Query(ctx, `SELECT id, tag, messages FROM t_system_locale ORDER BY sort, tag FOR UPDATE`)
	if err != nil {
		return false, err
	}
	type locEntry struct {
		id  int64
		tag string
		raw []byte
	}
	entries := make([]locEntry, 0, 4)
	for rows.Next() {
		var entry locEntry
		var raw []byte
		if err := rows.Scan(&entry.id, &entry.tag, &raw); err != nil {
			rows.Close()
			return false, err
		}
		entry.raw = append([]byte(nil), raw...)
		entries = append(entries, entry)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	updated := false
	sort.Slice(entries, func(i, j int) bool { return entries[i].tag < entries[j].tag })
	for _, row := range entries {
		var document map[string]any
		decoder := json.NewDecoder(bytes.NewReader(row.raw))
		decoder.UseNumber()
		if err := decoder.Decode(&document); err != nil {
			return false, err
		}
		frontend, ok := document["frontend"].(map[string]any)
		if !ok {
			continue
		}
		actions, ok := frontend["actions"].(map[string]any)
		if !ok || len(actions) == 0 {
			continue
		}
		removed := false
		for word := range targets {
			if _, exists := actions[word]; exists {
				delete(actions, word)
				removed = true
			}
		}
		if !removed {
			continue
		}
		encoded, err := json.Marshal(document)
		if err != nil {
			return false, err
		}
		if _, err := executor.Exec(ctx, `UPDATE t_system_locale SET messages = $1::jsonb, revision = revision + 1, updated_at = `+db.NowMSExpr+` WHERE id = $2`, string(encoded), row.id); err != nil {
			return false, err
		}
		updated = true
	}
	return updated, nil
}

func object(parent map[string]any, key string) map[string]any {
	value, ok := parent[key].(map[string]any)
	if !ok {
		value = map[string]any{}
		parent[key] = value
	}
	return value
}

func (m *Module) RefreshActionNames(ctx context.Context) {
	m.refreshAfterWrite(ctx)
}

// ActionCatalog participates in action writes through their transaction context.
func (m *Module) ActionCatalog(ctx context.Context) (localization.Catalog, error) {
	state, err := loadState(ctx, m.store.SQL(ctx), false)
	if errors.Is(err, ErrNotFound) {
		return localization.Catalog{}, apperror.InvalidBody
	}
	if err != nil {
		return localization.Catalog{}, err
	}
	catalog, err := localization.Parse(state.combinedRaw)
	if err != nil {
		return localization.Catalog{}, err
	}
	return *catalog, nil
}
