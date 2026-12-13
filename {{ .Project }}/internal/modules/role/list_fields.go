package role

import (
	"context"
	"fmt"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
)

var listFields = []string{"id", "created_at", "updated_at", "name", "word", "action_codes", "actions", "action_summaries", "manageable"}

func listProjection(value *Role, fields report.Fields) report.Projection {
	value.selectedFields = fields
	p := report.Projection{Fields: fields}
	p.Add("id", "id", &value.ID)
	p.Add("created_at", "created_at", &value.CreatedAt)
	p.Add("updated_at", "updated_at", &value.UpdatedAt)
	p.Add("name", "name", &value.Name)
	p.Add("word", "word", &value.Word)
	if fields.Has("action_codes") || fields.Has("actions") || fields.Has("action_summaries") {
		p.Require(roleActionsSelectSQL, &value.selectedActions)
	}
	if !fields.Has("id") && fields.Has("manageable") {
		p.Require("id", &value.ID)
	}
	return p
}

func (value Role) MarshalJSON() ([]byte, error) {
	type plain Role
	return report.MarshalFields(plain(value), value.selectedFields)
}

func (m *Module) enrichSelected(ctx context.Context, items []Role, fields report.Fields) error {
	if fields.Has("action_codes") || fields.Has("actions") || fields.Has("action_summaries") {
		for i := range items {
			items[i].ActionCodes = actionmodule.NormalizeCodes(items[i].selectedActions)
		}
	}
	if fields.Has("actions") {
		if err := m.enrichList(ctx, items); err != nil {
			return err
		}
	}
	if fields.Has("action_summaries") {
		if err := m.enrichSummaries(ctx, items, fields.Has("actions")); err != nil {
			return err
		}
	}
	if fields.Has("manageable") {
		return m.enrichManageableSlice(ctx, items)
	}
	return nil
}

func (m *Module) enrichManageable(ctx context.Context, items []*Role) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	allowed, err := authn.ManageableRoles(ctx, m.administration, ids)
	if err != nil || allowed == nil {
		return err
	}
	for _, item := range items {
		v := allowed[item.ID]
		item.Manageable = &v
	}
	return nil
}

func (m *Module) enrichManageableSlice(ctx context.Context, items []Role) error {
	ptrs := make([]*Role, len(items))
	for i := range items {
		ptrs[i] = &items[i]
	}
	return m.enrichManageable(ctx, ptrs)
}

func (m *Module) enrichList(ctx context.Context, items []Role) error {
	codes := make([]string, 0)
	for _, item := range items {
		codes = append(codes, item.ActionCodes...)
	}
	actions, err := m.actions.Lookup(ctx, m.store.SQL(ctx), codes)
	if err != nil {
		return err
	}
	byCode := make(map[string]ActionView, len(actions))
	for _, item := range actions {
		byCode[item.Code] = actionView(item)
	}
	for i := range items {
		item := &items[i]
		item.Actions = orderedActions(item.ActionCodes, byCode)
	}
	return nil
}

// Summary identifies a role without loading its permission rules.
type Summary struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Word string `json:"word"`
}

func (m *Module) LookupSummaries(ctx context.Context, executor db.SQLExecutor, ids []int64) (map[int64]Summary, error) {
	result := map[int64]Summary{}
	unique := []int64{}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !seen[id] {
			unique = append(unique, id)
			seen[id] = true
		}
	}
	if len(unique) == 0 {
		return result, nil
	}
	rows, err := executor.Query(ctx, "SELECT id, name, word FROM t_role WHERE id = ANY($1)", unique)
	if err != nil {
		return nil, fmt.Errorf("lookup role summaries: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var value Summary
		if err := rows.Scan(&value.ID, &value.Name, &value.Word); err != nil {
			return nil, err
		}
		result[value.ID] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) != len(unique) {
		return result, ErrNotFound
	}
	return result, nil
}

func (m *Module) enrichSummaries(ctx context.Context, items []Role, actionsLoaded bool) error {
	byCode := map[string]actionmodule.Summary{}
	if actionsLoaded {
		for _, item := range items {
			for _, action := range item.Actions {
				byCode[action.Code] = actionmodule.Summary{Code: action.Code, Name: action.Name, Group: action.Group}
			}
		}
	} else {
		codes := []string{}
		for _, item := range items {
			codes = append(codes, item.ActionCodes...)
		}
		var err error
		byCode, err = m.actions.LookupSummaries(ctx, m.store.SQL(ctx), codes)
		if err != nil {
			return err
		}
	}
	for i := range items {
		summaries := actionmodule.OrderedSummaries(items[i].ActionCodes, byCode)
		items[i].ActionSummaries = &summaries
	}
	return nil
}
