package dictionary

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/modules/action"
)

const groupA = "admin:system:a"
const groupB = "admin:system:b"

func groupDocument(t *testing.T, en, zh map[string]string, order []string, flags map[string]bool) []byte {
	t.Helper()
	doc := map[string]any{
		"schema_version": 2, "default_locale": "en-US", "scopes": []string{"admin"},
		"locales": []map[string]any{
			{"tag": "en-US", "name": "English", "enabled": true},
			{"tag": "zh-CN", "name": "Chinese", "enabled": true},
		},
		"messages": map[string]any{
			"en-US": map[string]any{"frontend": map[string]any{"groups": en}},
			"zh-CN": map[string]any{"frontend": map[string]any{"groups": zh}},
		},
		"group_order": order, "extension": map[string]any{"revision": json.Number("9007199254740993")},
	}
	if len(flags) > 0 {
		doc["group_defaults"] = flags
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type groupReconciliation struct {
	moves   map[string]string
	removed []string
	empty   bool
}

func (g *groupReconciliation) ReconcilePermissionGroups(_ context.Context, moves map[string]string, removed []string) (bool, error) {
	g.moves = maps.Clone(moves)
	g.removed = slices.Clone(removed)
	return g.empty, nil
}

func TestGroupCatalogWritesPreserveTranslationsOrderAndExtensions(t *testing.T) {
	before := groupDocument(t, map[string]string{groupA: "Alpha"}, map[string]string{groupA: "甲"}, []string{groupA}, map[string]bool{groupA: true})
	created := groupDocument(t, map[string]string{groupA: "Alpha", groupB: "Beta"}, map[string]string{groupA: "甲"}, []string{groupA, groupB}, map[string]bool{groupA: true})
	renamed := groupDocument(t, map[string]string{groupB: "Beta"}, map[string]string{groupB: "甲"}, []string{groupB}, map[string]bool{groupB: true})
	removed := groupDocument(t, map[string]string{}, map[string]string{}, []string{}, nil)
	reordered := groupDocument(t, map[string]string{groupA: "Alpha", groupB: "Beta"}, map[string]string{groupA: "甲"}, []string{groupB, groupA}, map[string]bool{groupA: true})
	expected := map[string]string{"en-US": "Alpha", "zh-CN": "甲"}
	cases := []struct {
		name          string
		before, after []byte
		change        action.GroupChange
		order         *action.GroupOrder
		moves         map[string]string
		removed       []string
	}{
		{name: "create", before: before, after: created, change: action.GroupChange{Operation: "create", Word: groupB, Names: map[string]string{"en-US": " Beta "}}},
		{name: "rename", before: before, after: renamed, change: action.GroupChange{Operation: "update", Word: groupB, OriginalWord: groupA, ExpectedNames: expected, Names: map[string]string{"en-US": "Beta"}}, moves: map[string]string{groupA: groupB}},
		{name: "delete", before: before, after: removed, change: action.GroupChange{Operation: "delete", Word: groupA, ExpectedNames: expected}, removed: []string{groupA}},
		{name: "reorder", before: created, after: reordered, order: &action.GroupOrder{ExpectedOrder: []string{groupA, groupB}, Order: []string{groupB, groupA}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, cache, mock := newTestModule(t)
			groups := &groupReconciliation{empty: true}
			m.SetPermissionGroups(groups)
			mock.ExpectQuery("SELECT id, value FROM t_dictionary").WithArgs(LocalizationKey).WillReturnRows(pgxmock.NewRows([]string{"id", "value"}).AddRow(3, tc.before))
			mock.ExpectExec("UPDATE t_dictionary SET value").WithArgs(int64(3), jsonDocumentArg(tc.after), pgxmock.AnyArg()).WillReturnResult(pgxmock.NewResult("EXEC", 1))
			var id int64
			var err error
			if tc.order != nil {
				id, err = m.WriteActionGroupOrder(t.Context(), *tc.order)
			} else {
				id, err = m.WriteActionGroup(t.Context(), tc.change)
			}
			if err != nil || id != 3 || !maps.Equal(groups.moves, tc.moves) || !slices.Equal(groups.removed, tc.removed) {
				t.Fatalf("write returned id=%d moves=%v removed=%v error=%v", id, groups.moves, groups.removed, err)
			}
			m.RefreshActionGroups(t.Context(), id)
			if cache.invalidations != 1 {
				t.Fatalf("cache invalidations=%d", cache.invalidations)
			}
		})
	}
}

func TestGroupCatalogRejectsStaleWritesAndNonemptyDeletion(t *testing.T) {
	raw := groupDocument(t, map[string]string{groupA: "Alpha"}, map[string]string{groupA: "甲"}, []string{groupA}, nil)
	current := map[string]string{"en-US": "Alpha", "zh-CN": "甲"}
	tests := []struct {
		name   string
		change action.GroupChange
		order  *action.GroupOrder
		err    error
	}{
		{name: "scope", change: action.GroupChange{Operation: "create", Word: "missing:group"}, err: action.ErrInvalid},
		{name: "duplicate", change: action.GroupChange{Operation: "create", Word: groupA}, err: action.ErrGroupConflict},
		{name: "stale name", change: action.GroupChange{Operation: "update", OriginalWord: groupA, Word: groupB}, err: action.ErrGroupConflict},
		{name: "unregistered locale", change: action.GroupChange{Operation: "create", Word: groupB, Names: map[string]string{"ja-JP": "B"}}, err: action.ErrInvalid},
		{name: "missing default locale", change: action.GroupChange{Operation: "create", Word: groupB, Names: map[string]string{"zh-CN": "乙"}}, err: action.ErrInvalid},
		{name: "group in use", change: action.GroupChange{Operation: "delete", Word: groupA, ExpectedNames: current}, err: action.ErrGroupNotEmpty},
		{name: "stale order", order: &action.GroupOrder{ExpectedOrder: []string{groupB}}, err: action.ErrGroupConflict},
		{name: "unknown group", order: &action.GroupOrder{ExpectedOrder: []string{groupA}, Order: []string{groupB}}, err: action.ErrInvalid},
		{name: "incomplete order", order: &action.GroupOrder{ExpectedOrder: []string{groupA}}, err: action.ErrGroupConflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, _, mock := newTestModule(t)
			m.SetPermissionGroups(&groupReconciliation{})
			mock.ExpectQuery("SELECT id, value FROM t_dictionary").WithArgs(LocalizationKey).WillReturnRows(pgxmock.NewRows([]string{"id", "value"}).AddRow(3, raw))
			var err error
			if tc.order != nil {
				_, err = m.WriteActionGroupOrder(t.Context(), *tc.order)
			} else {
				_, err = m.WriteActionGroup(t.Context(), tc.change)
			}
			if !errors.Is(err, tc.err) {
				t.Fatalf("want %v, got %v", tc.err, err)
			}
		})
	}
}
