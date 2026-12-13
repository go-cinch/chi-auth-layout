package user

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
	rolemodule "{{ .Computed.module_name_final }}/internal/modules/role"
)

var listFields = []string{"id", "created_at", "updated_at", "username", "email", "code", "role_id", "last_logged_in_at", "login_count", "status", "metadata", "wrong", "action_codes", "actions", "role", "role_summary", "manageable"}

func needsUserSecurityJoin(fields report.Fields) bool {
	return fields.Has("login_count") || fields.Has("wrong") || fields.Has("metadata")
}

func listProjection(value *User, fields report.Fields, now string) report.Projection {
	value.selectedFields = fields
	p := report.Projection{Fields: fields}
	p.Add("id", "u.id", &value.ID)
	p.Add("created_at", "u.created_at", &value.CreatedAt)
	p.Add("updated_at", "u.updated_at", &value.UpdatedAt)
	p.Add("username", "u.username", &value.Username)
	p.Add("email", "u.email", &value.Email)
	p.Add("code", "u.code", &value.Code)
	p.Add("role_id", "u.role_id", &value.RoleID)
	p.Add("last_logged_in_at", "u.last_logged_in_at", &value.LastLoggedInAt)
	p.Add("login_count", "s.login_count", &value.LoginCount)
	status, metadata := lockStatusColumns(now)
	p.Add("status", status, &value.Status)
	p.Add("metadata", metadata, &value.selectedMetadata)
	p.Add("wrong", "s.password_fail_count", &value.Wrong)
	if fields.Has("action_codes") || fields.Has("actions") {
		p.Require(userActionsSelectSQL, &value.selectedActions)
	}
	if !fields.Has("role_id") && (fields.Has("role") || fields.Has("role_summary")) {
		p.Require("u.role_id", &value.RoleID)
	}
	if !fields.Has("id") && fields.Has("manageable") {
		p.Require("u.id", &value.ID)
	}
	return p
}

func (value User) MarshalJSON() ([]byte, error) {
	type plain User
	return report.MarshalFields(plain(value), value.selectedFields)
}

func (m *Module) listSelected(ctx context.Context, fields report.Fields, where string, args []any, size int32, offset int64) ([]User, error) {
	now := ""
	if fields.Has("status") || fields.Has("metadata") {
		now = db.NowMSExpr
	}
	args = append(args, size, offset)
	build := func(value *User, fields report.Fields) report.Projection {
		return listProjection(value, fields, now)
	}
	from := " FROM t_user AS u"
	if needsUserSecurityJoin(fields) {
		from += " JOIN t_user_security AS s ON s.user_id = u.id"
	}
	items, err := report.ReadRecords(ctx, m.store.SQL(ctx), fields, build, from+where+" ORDER BY u.id DESC LIMIT $"+strconv.Itoa(len(args)-1)+" OFFSET $"+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	return m.enrichSelected(ctx, items, fields)
}

func (m *Module) enrichSelected(ctx context.Context, items []User, fields report.Fields) ([]User, error) {
	for i := range items {
		item := &items[i]
		if fields.Has("metadata") {
			if err := json.Unmarshal(item.selectedMetadata, &item.Metadata); err != nil {
				return nil, fmt.Errorf("decode user metadata: %w", err)
			}
			if err := validateMetadataKeys(item.Metadata); err != nil {
				return nil, err
			}
		}
		if fields.Has("action_codes") || fields.Has("actions") {
			item.ActionCodes = actionmodule.NormalizeCodes(item.selectedActions)
		}
	}
	if err := m.enrichList(ctx, items, fields); err != nil {
		return nil, err
	}
	if fields.Has("role_summary") && fields.Has("role") {
		for i := range items {
			if role := items[i].Role; role != nil {
				items[i].RoleSummary = &rolemodule.Summary{ID: role.ID, Name: role.Name, Word: role.Word}
			}
		}
	} else if fields.Has("role_summary") {
		ids := make([]int64, 0, len(items))
		for _, item := range items {
			if item.RoleID != nil {
				ids = append(ids, *item.RoleID)
			}
		}
		summaries, err := m.roles.LookupSummaries(ctx, m.store.SQL(ctx), ids)
		if err != nil && !errors.Is(err, rolemodule.ErrNotFound) {
			return nil, err
		}
		for i := range items {
			if items[i].RoleID != nil {
				if summary, ok := summaries[*items[i].RoleID]; ok {
					items[i].RoleSummary = &summary
				} else {
					items[i].RoleID = nil
				}
			}
		}
	}
	if fields.Has("manageable") {
		if err := m.enrichManageableSlice(ctx, items); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (m *Module) enrichManageable(ctx context.Context, items []*User) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	allowed, err := authn.ManageableUsers(ctx, m.administration, ids)
	if err != nil || allowed == nil {
		return err
	}
	for _, item := range items {
		v := allowed[item.ID]
		item.Manageable = &v
	}
	return nil
}

func (m *Module) enrichManageableSlice(ctx context.Context, items []User) error {
	ptrs := make([]*User, len(items))
	for i := range items {
		ptrs[i] = &items[i]
	}
	return m.enrichManageable(ctx, ptrs)
}

func (m *Module) enrichList(ctx context.Context, items []User, fields report.Fields) error {
	roleIDs := make([]int64, 0, len(items))
	codes := make([]string, 0)
	for _, item := range items {
		if fields.Has("role") && item.RoleID != nil {
			roleIDs = append(roleIDs, *item.RoleID)
		}
		if fields.Has("actions") {
			codes = append(codes, item.ActionCodes...)
		}
	}
	var roles map[int64]rolemodule.Role
	var err error
	if len(roleIDs) > 0 {
		roles, err = m.roles.LookupRecords(ctx, m.store.SQL(ctx), roleIDs)
	}
	if err != nil && !errors.Is(err, rolemodule.ErrNotFound) {
		return err
	}
	// Follow page order so the batch input is deterministic even with shared roles.
	seenRoles := make(map[int64]struct{}, len(roles))
	for _, id := range roleIDs {
		if _, seen := seenRoles[id]; seen {
			continue
		}
		seenRoles[id] = struct{}{}
		if record, ok := roles[id]; ok {
			codes = append(codes, record.ActionCodes...)
		}
	}
	var actions []actionmodule.Action
	if len(codes) > 0 {
		actions, err = m.actions.Lookup(ctx, m.store.SQL(ctx), codes)
	} else {
		err = nil
	}
	if err != nil {
		return err
	}
	byCode := make(map[string]ActionView, len(actions))
	for _, item := range actionViews(actions) {
		byCode[item.Code] = item
	}
	for i := range items {
		item := &items[i]
		if fields.Has("actions") {
			item.Actions = orderedActions(item.ActionCodes, byCode)
		}
		if fields.Has("role") && item.RoleID != nil {
			if record, ok := roles[*item.RoleID]; ok {
				item.Role = roleView(&record)
				item.Role.Actions = orderedActions(record.ActionCodes, byCode)
			} else {
				item.RoleID = nil
			}
		}
	}
	return nil
}
