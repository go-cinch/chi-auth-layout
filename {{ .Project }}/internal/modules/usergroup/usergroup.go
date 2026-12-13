package usergroup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
	usermodule "{{ .Computed.module_name_final }}/internal/modules/user"
)

var (
	ErrNotFound       = apperror.New("USERGROUP_NOT_FOUND", "user group not found")
	ErrUserNotFound   = apperror.New("USERGROUP_USER_NOT_FOUND", "user group member not found")
	ErrActionNotFound = apperror.New("USERGROUP_ACTION_NOT_FOUND", "user group action not found")
	ErrIDs            = apperror.New("USERGROUP_INVALID_IDS", "provide 1-100 positive user group ids")
	ErrInvalid        = apperror.New("USERGROUP_INVALID", "invalid user group")
	ErrConflict       = apperror.New("USERGROUP_CONFLICT", "user group word already exists")
)

type UserGroup struct {
	ActionSummaries *[]actionmodule.Summary `json:"action_summaries,omitempty"`
	selectedFields  report.Fields
	selectedActions []string
	ID              int64          `json:"id"`
	CreatedAt       int64          `json:"created_at"`
	UpdatedAt       int64          `json:"updated_at"`
	Name            string         `json:"name"`
	Word            string         `json:"word"`
	ActionCodes     []string       `json:"action_codes"`
	Actions         []ActionView   `json:"actions,omitempty"`
	Users           []UserSummary  `json:"users,omitempty"`
	MemberCount     *int64         `json:"member_count,omitempty"`
	MemberPreview   *[]UserSummary `json:"member_preview,omitempty"`
	Manageable      *bool          `json:"manageable,omitempty"`
}

type ActionView struct {
	ID        int64  `json:"id"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	Code      string `json:"code"`
	Name      string `json:"name"`
	Group     string `json:"group"`
	Word      string `json:"word"`
}

type UserSummary struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Code     string `json:"code"`
}

type CreateUserGroupInput struct {
	ActionBindings *[]actionmodule.ResourceBinding `json:"action_bindings,omitempty"`
	Name           string                          `json:"name" example:"Auditors"`
	Word           string                          `json:"word" example:"auditor"`
	ActionCodes    []string                        `json:"action_codes,omitempty"`
	UserIDs        []int64                         `json:"user_ids,omitempty"`
}

type UpdateUserGroupInput struct {
	ActionBindings *[]actionmodule.ResourceBinding `json:"action_bindings,omitempty"`
	AddUserIDs     *[]int64                        `json:"add_user_ids,omitempty"`
	RemoveUserIDs  *[]int64                        `json:"remove_user_ids,omitempty"`
	Name           *string                         `json:"name,omitempty"`
	Word           *string                         `json:"word,omitempty"`
	ActionCodes    *[]string                       `json:"action_codes,omitempty"`
}

type ListUserGroupsInput struct {
	Fields         report.Fields
	HasPermissions *bool
	HasMembers     *bool
	Name           string
	Word           string
	ActionCode     string
	Page           *int32
	PageSize       *int32
}

type ListUserGroupsResult struct {
	Items    []UserGroup `json:"items"`
	Total    int64       `json:"t"`
	Page     int32       `json:"p"`
	PageSize int32       `json:"s"`
}

type Module struct {
	administration PermissionAdministration
	store          *db.Store
	limits         pagination.Limits
	actions        Actions
	users          Users
}

type Actions interface {
	LookupSummaries(context.Context, db.SQLExecutor, []string) (map[string]actionmodule.Summary, error)
	Lookup(context.Context, db.SQLExecutor, []string) ([]actionmodule.Action, error)
	ValidateCodes(context.Context, db.SQLExecutor, []string) ([]string, error)
}

type Users interface {
	SummariesByGroups(context.Context, db.SQLExecutor, []int64) (map[int64][]usermodule.Summary, error)
	SummariesByGroup(context.Context, db.SQLExecutor, int64) ([]usermodule.Summary, error)
	ValidateIDs(context.Context, db.SQLExecutor, []int64) ([]int64, error)
}

func New(store *db.Store, limits pagination.Limits, actions Actions, users Users) *Module {
	return &Module{store: store, limits: limits, actions: actions, users: users}
}

func (m *Module) Get(ctx context.Context, id int64, fields ...string) (*UserGroup, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	return m.lookup(ctx, m.store.SQL(ctx), id, fields...)
}

const groupActionsSelectSQL = `ARRAY(SELECT a.code FROM t_user_group_action_relation AS ga JOIN t_action AS a ON a.id = ga.action_id WHERE ga.user_group_id = t_user_group.id ORDER BY ga.action_id)`

func (m *Module) lookup(ctx context.Context, executor db.SQLExecutor, id int64, fields ...string) (*UserGroup, error) {
	selection, err := resolveGroupFields(report.Fields(fields))
	if err != nil {
		return nil, err
	}
	value := &UserGroup{ID: id}
	projection := listProjection(value, selection)
	err = executor.QueryRow(ctx, projection.SQL("t_user_group")+" WHERE id = $1", id).Scan(projection.Targets...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query user group: %w", err)
	}
	if selection.Has("actions") || selection.Has("action_codes") || selection.Has("action_summaries") {
		value.ActionCodes = actionmodule.NormalizeCodes(value.selectedActions)
	}
	withoutUsers := report.Fields{}
	for _, field := range selection {
		if field == "users" || (selection.Has("users") && (field == "member_count" || field == "member_preview")) {
			continue
		}
		withoutUsers = append(withoutUsers, field)
	}
	items := []UserGroup{*value}
	if err := m.enrich(ctx, executor, items, withoutUsers); err != nil {
		return nil, err
	}
	if selection.Has("action_summaries") {
		if err := m.enrichSummaries(ctx, executor, items, selection.Has("actions")); err != nil {
			return nil, err
		}
	}
	if selection.Has("manageable") {
		if err := m.enrichManageableSlice(ctx, items); err != nil {
			return nil, err
		}
	}
	*value = items[0]
	if selection.Has("users") {
		members, err := m.users.SummariesByGroup(ctx, executor, id)
		if err != nil {
			return nil, err
		}
		value.Users = userSummaries(members)
		previewFromUsers(value, selection)
	}
	return value, nil
}

func (m *Module) Create(ctx context.Context, input CreateUserGroupInput, fields ...string) (*UserGroup, error) {
	if input.ActionBindings != nil && len(input.ActionCodes) > 0 {
		return nil, ErrInvalid
	}
	if _, err := resolveGroupFields(report.Fields(fields)); err != nil {
		return nil, err
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Word = strings.TrimSpace(input.Word)
	if !validName(input.Name) || !validName(input.Word) {
		return nil, ErrInvalid
	}
	var value *UserGroup
	err := m.store.MutationTx(ctx, func(ctx context.Context) error {
		if len(input.ActionCodes) > 0 || input.ActionBindings != nil || len(input.UserIDs) > 0 {
			if err := authn.RequirePermissionOperation(ctx, m.administration, "user-group", "create"); err != nil {
				return err
			}
		}
		if err := authn.RequireUsersAllowed(ctx, m.administration, input.UserIDs); err != nil {
			return err
		}
		if input.ActionBindings != nil {
			codes, err := actionmodule.ResolveAssignment(ctx, m.actions, "user-group", "create", *input.ActionBindings)
			if errors.Is(err, actionmodule.ErrInvalid) {
				return ErrInvalid
			}
			if err != nil {
				return err
			}
			input.ActionCodes = codes
		}
		codes, err := m.actions.ValidateCodes(ctx, m.store.SQL(ctx), input.ActionCodes)
		if errors.Is(err, actionmodule.ErrNotFound) {
			return ErrActionNotFound
		}
		if err != nil {
			return err
		}
		if err := authn.RequireActionCodesAllowed(ctx, m.administration, codes); err != nil {
			return err
		}
		users, err := m.users.ValidateIDs(ctx, m.store.SQL(ctx), input.UserIDs)
		if errors.Is(err, usermodule.ErrNotFound) {
			return ErrUserNotFound
		}
		if errors.Is(err, usermodule.ErrInvalid) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		var id int64
		err = m.store.SQL(ctx).QueryRow(ctx, `INSERT INTO t_user_group (name, word) VALUES ($1, $2) RETURNING id`, input.Name, input.Word).Scan(&id)
		if err != nil {
			return mapWriteError(err)
		}
		if err := insertGroupActions(ctx, m.store.SQL(ctx), id, codes); err != nil {
			return err
		}
		if err := applyMemberDelta(ctx, m.store.SQL(ctx), id, users, nil); err != nil {
			return err
		}
		value, err = m.lookup(ctx, m.store.SQL(ctx), id, fields...)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrActionNotFound) || errors.Is(err, ErrUserNotFound) || errors.Is(err, ErrConflict) || errors.Is(err, ErrInvalid) {
			return nil, err
		}
		return nil, fmt.Errorf("create user group: %w", err)
	}
	return value, nil
}

func (m *Module) Update(ctx context.Context, id int64, input UpdateUserGroupInput, fields ...string) (*UserGroup, error) {
	if input.ActionBindings != nil && input.ActionCodes != nil {
		return nil, ErrInvalid
	}
	if _, err := resolveGroupFields(report.Fields(fields)); err != nil {
		return nil, err
	}
	if id <= 0 || allNil(input) {
		return nil, ErrInvalid
	}
	if input.Name != nil {
		value := strings.TrimSpace(*input.Name)
		if !validName(value) {
			return nil, ErrInvalid
		}
		input.Name = &value
	}
	if input.Word != nil {
		value := strings.TrimSpace(*input.Word)
		if !validName(value) {
			return nil, ErrInvalid
		}
		input.Word = &value
	}
	added, removed, err := memberDelta(input)
	if err != nil {
		return nil, err
	}
	var value *UserGroup
	err = m.store.MutationTx(ctx, func(ctx context.Context) error {
		if input.Name != nil || input.Word != nil || input.ActionCodes != nil || input.ActionBindings != nil {
			if err := authn.RequireUserGroupEditControl(ctx, m.administration, "edit"); err != nil {
				return err
			}
		}
		if input.AddUserIDs != nil {
			if err := authn.RequireUserGroupEditControl(ctx, m.administration, "add-members"); err != nil {
				return err
			}
		}
		if input.RemoveUserIDs != nil {
			if err := authn.RequireUserGroupEditControl(ctx, m.administration, "remove-members"); err != nil {
				return err
			}
		}
		if err := authn.RequireUserGroupAllowed(ctx, m.administration, id); err != nil {
			return err
		}
		if len(added) > 0 || len(removed) > 0 {
			affectedUsers := make([]int64, 0, len(added)+len(removed))
			affectedUsers = append(affectedUsers, added...)
			affectedUsers = append(affectedUsers, removed...)
			if err := authn.RequireUsersAllowed(ctx, m.administration, affectedUsers); err != nil {
				return err
			}
		}
		if input.ActionBindings != nil {
			codes, err := actionmodule.ResolveAssignment(ctx, m.actions, "user-group", "update", *input.ActionBindings)
			if errors.Is(err, actionmodule.ErrInvalid) {
				return ErrInvalid
			}
			if err != nil {
				return err
			}
			input.ActionCodes = &codes
		}
		sets := make([]string, 0, 3)
		args := make([]any, 0, 4)
		add := func(column string, field any) {
			args = append(args, field)
			sets = append(sets, column+" = $"+strconv.Itoa(len(args)))
		}
		if input.Name != nil {
			add("name", *input.Name)
		}
		if input.Word != nil {
			add("word", *input.Word)
		}
		var validatedCodes []string
		if input.ActionCodes != nil {
			var err error
			validatedCodes, err = m.actions.ValidateCodes(ctx, m.store.SQL(ctx), *input.ActionCodes)
			if errors.Is(err, actionmodule.ErrNotFound) {
				return ErrActionNotFound
			}
			if err != nil {
				return err
			}
			if err := authn.RequireActionCodesAllowed(ctx, m.administration, validatedCodes); err != nil {
				return err
			}
		}
		if len(added) > 0 {
			if _, err := m.users.ValidateIDs(ctx, m.store.SQL(ctx), added); err != nil {
				if errors.Is(err, usermodule.ErrNotFound) {
					return ErrUserNotFound
				}
				return err
			}
		}
		sets = append(sets, "updated_at = "+db.NowMSExpr)
		args = append(args, id)
		query := "UPDATE t_user_group SET " + strings.Join(sets, ", ") + " WHERE id = $" + strconv.Itoa(len(args))
		result, err := m.store.SQL(ctx).Exec(ctx, query, args...)
		if err != nil {
			return mapWriteError(err)
		}
		count := result.RowsAffected()
		if count == 0 {
			return ErrNotFound
		}
		if input.ActionCodes != nil {
			if err := replaceGroupActions(ctx, m.store.SQL(ctx), id, validatedCodes); err != nil {
				return err
			}
		}
		// UPDATE above holds the group row lock until commit.
		if err := applyMemberDelta(ctx, m.store.SQL(ctx), id, added, removed); err != nil {
			return err
		}
		value, err = m.lookup(ctx, m.store.SQL(ctx), id, fields...)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrActionNotFound) || errors.Is(err, ErrUserNotFound) || errors.Is(err, ErrConflict) || errors.Is(err, ErrInvalid) {
			return nil, err
		}
		return nil, fmt.Errorf("update user group: %w", err)
	}
	return value, nil
}

func (m *Module) Delete(ctx context.Context, ids ...int64) error {
	ids, err := normalizeIDs(ids)
	if err != nil {
		return err
	}

	operation := func(ctx context.Context) error {
		if err := authn.RequirePermissionOperation(ctx, m.administration, "user-group", "delete"); err != nil {
			return err
		}
		if err := authn.RequireUserGroupsAllowed(ctx, m.administration, ids); err != nil {
			return err
		}
		result, err := m.store.SQL(ctx).Exec(ctx, `WITH locked AS (
			SELECT id FROM t_user_group WHERE id = ANY($1) ORDER BY id FOR UPDATE
		) DELETE FROM t_user_group WHERE id IN (SELECT id FROM locked)`, ids)
		if err != nil {
			return fmt.Errorf("delete user group: %w", err)
		}
		count := result.RowsAffected()
		if count == 0 {
			return ErrNotFound
		}
		return nil
	}
	if m.administration != nil || db.HasMutationRecorder(ctx) {
		return m.store.MutationTx(ctx, operation)
	}
	return operation(ctx)
}

func (m *Module) List(ctx context.Context, input ListUserGroupsInput) (*ListUserGroupsResult, error) {
	selection, err := resolveGroupFields(input.Fields)
	if err != nil {
		return nil, err
	}
	if strings.ContainsRune(input.Name, 0) || strings.ContainsRune(input.Word, 0) || strings.ContainsRune(input.ActionCode, 0) {
		return nil, ErrInvalid
	}
	page, size, inRange := m.limits.Normalize(input.Page, input.PageSize)
	value := &ListUserGroupsResult{Items: make([]UserGroup, 0), Page: page, PageSize: size}
	if !inRange {
		return value, nil
	}
	where, args := filters(input)
	if err := m.store.SQL(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM t_user_group"+where, args...).Scan(&value.Total); err != nil {
		return nil, fmt.Errorf("count user groups: %w", err)
	}
	offset := int64(page-1) * int64(size)
	if offset >= value.Total {
		return value, nil
	}
	args = append(args, size, offset)
	items, err := report.ReadRecords(ctx, m.store.SQL(ctx), selection, listProjection, " FROM t_user_group"+where+" ORDER BY id DESC LIMIT $"+strconv.Itoa(len(args)-1)+" OFFSET $"+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	if selection.Has("actions") || selection.Has("action_codes") || selection.Has("action_summaries") {
		for i := range items {
			items[i].ActionCodes = actionmodule.NormalizeCodes(items[i].selectedActions)
		}
	}
	if err := m.enrich(ctx, m.store.SQL(ctx), items, selection); err != nil {
		return nil, err
	}
	if selection.Has("action_summaries") {
		if err := m.enrichSummaries(ctx, m.store.SQL(ctx), items, selection.Has("actions")); err != nil {
			return nil, err
		}
	}
	if selection.Has("manageable") {
		if err := m.enrichManageableSlice(ctx, items); err != nil {
			return nil, err
		}
	}
	value.Items = items
	return value, nil
}

const assignedPermissionsSQL = `EXISTS (SELECT 1 FROM t_user_group_action_relation ga WHERE ga.user_group_id = t_user_group.id)`

func filters(input ListUserGroupsInput) (string, []any) {
	fields := []struct {
		column, value string
		multiple      bool
	}{
		{"name", input.Name, false}, {"word", input.Word, true},
	}
	parts := make([]string, 0, len(fields)+1)
	args := make([]any, 0, len(fields)+1)
	for _, field := range fields {
		if strings.TrimSpace(field.value) == "" {
			continue
		}
		if field.multiple {
			addMultiLikeFilter(&parts, &args, field.column, field.value)
			continue
		}
		args = append(args, like(field.value))
		parts = append(parts, "LOWER("+field.column+") LIKE LOWER($"+strconv.Itoa(len(args))+") ESCAPE '!'")
	}
	if strings.TrimSpace(input.ActionCode) != "" {
		addGroupActionLikeFilter(&parts, &args, input.ActionCode)
	}
	if input.HasPermissions != nil {
		args = append(args, *input.HasPermissions)
		parts = append(parts, "("+assignedPermissionsSQL+") = $"+strconv.Itoa(len(args)))
	}
	if input.HasMembers != nil {
		args = append(args, *input.HasMembers)
		parts = append(parts, "EXISTS (SELECT 1 FROM t_user_user_group_relation r WHERE r.user_group_id=t_user_group.id) = $"+strconv.Itoa(len(args)))
	}
	if len(parts) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(parts, " AND "), args
}

func like(value string) string {
	return "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.TrimSpace(value)) + "%"
}

func addMultiLikeFilter(parts *[]string, args *[]any, column, value string) {
	values := splitFilterValues(value)
	if len(values) == 0 {
		return
	}
	if len(values) == 1 {
		*args = append(*args, like(values[0]))
		*parts = append(*parts, "LOWER("+column+") LIKE LOWER($"+strconv.Itoa(len(*args))+") ESCAPE '!'")
		return
	}
	patterns := make([]string, 0, len(values))
	for _, item := range values {
		patterns = append(patterns, like(item))
	}
	*args = append(*args, patterns)
	*parts = append(*parts, "EXISTS (SELECT 1 FROM unnest($"+strconv.Itoa(len(*args))+"::text[]) AS candidate(value) WHERE LOWER("+column+") LIKE LOWER(candidate.value) ESCAPE '!')")
}

func addGroupActionLikeFilter(parts *[]string, args *[]any, value string) {
	values := splitFilterValues(value)
	if len(values) == 0 {
		return
	}
	if len(values) == 1 {
		*args = append(*args, like(values[0]))
		*parts = append(*parts, "EXISTS (SELECT 1 FROM t_user_group_action_relation ga JOIN t_action a ON a.id = ga.action_id WHERE ga.user_group_id = t_user_group.id AND LOWER(a.code) LIKE LOWER($"+strconv.Itoa(len(*args))+") ESCAPE '!')")
		return
	}
	patterns := make([]string, 0, len(values))
	for _, item := range values {
		patterns = append(patterns, like(item))
	}
	*args = append(*args, patterns)
	*parts = append(*parts, "EXISTS (SELECT 1 FROM t_user_group_action_relation ga JOIN t_action a ON a.id = ga.action_id CROSS JOIN unnest($"+strconv.Itoa(len(*args))+"::text[]) AS candidate(value) WHERE ga.user_group_id = t_user_group.id AND LOWER(a.code) LIKE LOWER(candidate.value) ESCAPE '!')")
}

func insertGroupActions(ctx context.Context, executor db.SQLExecutor, groupID int64, codes []string) error {
	codes = actionmodule.NormalizeCodes(codes)
	if len(codes) == 0 {
		return nil
	}
	result, err := executor.Exec(ctx, `INSERT INTO t_user_group_action_relation (user_group_id, action_id) SELECT $1, a.id FROM t_action AS a WHERE a.code = ANY($2) ORDER BY a.id ON CONFLICT (user_group_id, action_id) DO NOTHING`, groupID, codes)
	if err != nil {
		return mapWriteError(err)
	}
	if result.RowsAffected() != int64(len(codes)) {
		return ErrActionNotFound
	}
	return nil
}

func replaceGroupActions(ctx context.Context, executor db.SQLExecutor, groupID int64, codes []string) error {
	codes = actionmodule.NormalizeCodes(codes)
	if len(codes) == 0 {
		_, err := executor.Exec(ctx, `DELETE FROM t_user_group_action_relation WHERE user_group_id = $1`, groupID)
		return err
	}
	if _, err := executor.Exec(ctx, `DELETE FROM t_user_group_action_relation WHERE user_group_id = $1 AND action_id NOT IN (SELECT id FROM t_action WHERE code = ANY($2))`, groupID, codes); err != nil {
		return err
	}
	if _, err := executor.Exec(ctx, `INSERT INTO t_user_group_action_relation (user_group_id, action_id) SELECT $1, a.id FROM t_action AS a WHERE a.code = ANY($2) ORDER BY a.id ON CONFLICT (user_group_id, action_id) DO NOTHING`, groupID, codes); err != nil {
		return mapWriteError(err)
	}
	return nil
}

func splitFilterValues(value string) []string {
	result := make([]string, 0)
	seen := make(map[string]struct{})
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, item)
	}
	return result
}

func validName(value string) bool {
	return value != "" && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= 50
}

func allNil(input UpdateUserGroupInput) bool {
	return input.AddUserIDs == nil && input.RemoveUserIDs == nil && input.Name == nil && input.Word == nil && input.ActionCodes == nil && input.ActionBindings == nil
}

func normalizeIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 || len(ids) > 100 {
		return nil, ErrIDs
	}
	result := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrIDs
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result, nil
}

func mapWriteError(err error) error {
	var target *pgconn.PgError
	if errors.As(err, &target) {
		switch target.Code {
		case "23505":
			return ErrConflict
		case "23503":
			if target.ConstraintName == "fk_user_group_action_relation_action" {
				return ErrActionNotFound
			}
		}
	}
	return err
}

func actionViews(values []actionmodule.Action) []ActionView {
	result := make([]ActionView, 0, len(values))
	for _, value := range values {
		result = append(result, ActionView{
			ID: value.ID, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
			Code: value.Code, Name: value.Name, Group: value.Group, Word: value.Word,
		})
	}
	return result
}

func userSummaries(values []usermodule.Summary) []UserSummary {
	result := make([]UserSummary, 0, len(values))
	for _, value := range values {
		result = append(result, UserSummary{ID: value.ID, Username: value.Username, Code: value.Code})
	}
	return result
}

func orderedActions(codes []string, byCode map[string]ActionView) []ActionView {
	result := make([]ActionView, 0, len(codes))
	for _, code := range codes {
		if item, ok := byCode[code]; ok {
			result = append(result, item)
		}
	}
	return result
}

// MarshalJSON preserves selected empty arrays and projects selected fields.
func (g UserGroup) MarshalJSON() ([]byte, error) {
	type plain UserGroup
	fields := g.selectedFields
	if fields == nil {
		return json.Marshal(plain(g))
	}
	g.selectedFields = nil
	var actions *[]ActionView
	var users *[]UserSummary
	if fields.Has("actions") {
		values := g.Actions
		if values == nil {
			values = []ActionView{}
		}
		actions = &values
	}
	if fields.Has("users") {
		values := g.Users
		if values == nil {
			values = []UserSummary{}
		}
		users = &values
	}
	encoded, err := json.Marshal(struct {
		plain
		Actions *[]ActionView  `json:"actions,omitempty"`
		Users   *[]UserSummary `json:"users,omitempty"`
	}{plain(g), actions, users})
	if err != nil {
		return nil, err
	}
	return report.MarshalFields(json.RawMessage(encoded), fields)
}

type PermissionAdministration interface {
	RequirePermissionOperation(context.Context, string, string) error
	LockPermissionMutation(context.Context) error
}

func (m *Module) SetPermissionAdministration(policy PermissionAdministration) {
	m.administration = policy
}
