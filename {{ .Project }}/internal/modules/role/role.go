package role

import (
	"context"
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
)

var (
	ErrNotFound       = apperror.New("ROLE_NOT_FOUND", "role not found")
	ErrActionNotFound = apperror.New("ROLE_ACTION_NOT_FOUND", "role action not found")
	ErrIDs            = apperror.New("ROLE_INVALID_IDS", "provide 1-100 positive role ids")
	ErrInvalid        = apperror.New("ROLE_INVALID", "invalid role")
	ErrConflict       = apperror.New("ROLE_CONFLICT", "role word already exists")
)

type Role struct {
	ActionSummaries *[]actionmodule.Summary `json:"action_summaries,omitempty"`
	selectedFields  report.Fields
	selectedActions []string
	ID              int64        `json:"id"`
	CreatedAt       int64        `json:"created_at"`
	UpdatedAt       int64        `json:"updated_at"`
	Name            string       `json:"name"`
	Word            string       `json:"word"`
	ActionCodes     []string     `json:"action_codes"`
	Actions         []ActionView `json:"actions"`
	Manageable      *bool        `json:"manageable,omitempty"`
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

type CreateRoleInput struct {
	ActionBindings *[]actionmodule.ResourceBinding `json:"action_bindings,omitempty"`
	Name           string                          `json:"name" example:"Operator"`
	Word           string                          `json:"word" example:"operator"`
	ActionCodes    []string                        `json:"action_codes,omitempty"`
}

type UpdateRoleInput struct {
	ActionBindings *[]actionmodule.ResourceBinding `json:"action_bindings,omitempty"`
	Name           *string                         `json:"name,omitempty"`
	Word           *string                         `json:"word,omitempty"`
	ActionCodes    *[]string                       `json:"action_codes,omitempty"`
}

type ListRolesInput struct {
	Fields         report.Fields
	Q              string
	HasPermissions *bool
	GroupsAll      []string
	Name           string
	Word           string
	ActionCode     string
	Page           *int32
	PageSize       *int32
}

type ListRolesResult struct {
	Items    []Role `json:"items"`
	Total    int64  `json:"t"`
	Page     int32  `json:"p"`
	PageSize int32  `json:"s"`
}

type Module struct {
	administration PermissionAdministration
	store          *db.Store
	limits         pagination.Limits
	actions        Actions
}

type Actions interface {
	LookupSummaries(context.Context, db.SQLExecutor, []string) (map[string]actionmodule.Summary, error)
	Lookup(context.Context, db.SQLExecutor, []string) ([]actionmodule.Action, error)
	ValidateCodes(context.Context, db.SQLExecutor, []string) ([]string, error)
}

func New(store *db.Store, limits pagination.Limits, actions Actions) *Module {
	return &Module{store: store, limits: limits, actions: actions}
}

func (m *Module) Get(ctx context.Context, id int64) (*Role, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	value, err := m.Lookup(ctx, m.store.SQL(ctx), id)
	if err != nil {
		return nil, err
	}
	if err := m.enrichManageable(ctx, []*Role{value}); err != nil {
		return nil, err
	}
	return value, nil
}

const roleActionsSelectSQL = `ARRAY(SELECT a.code FROM t_role_action_relation AS ra JOIN t_action AS a ON a.id = ra.action_id WHERE ra.role_id = t_role.id ORDER BY ra.action_id)`

func (m *Module) Lookup(ctx context.Context, executor db.SQLExecutor, id int64) (*Role, error) {
	const query = `SELECT id, created_at, updated_at, name, word, ` + roleActionsSelectSQL + ` FROM t_role WHERE id = $1`
	value, err := m.scan(executor.QueryRow(ctx, query, id))
	if err != nil {
		return nil, err
	}
	actions, err := m.actions.Lookup(ctx, executor, value.ActionCodes)
	if err != nil {
		return nil, err
	}
	value.Actions = make([]ActionView, 0, len(actions))
	for _, item := range actions {
		value.Actions = append(value.Actions, actionView(item))
	}
	return value, nil
}

func (m *Module) scan(row interface{ Scan(...any) error }) (*Role, error) {
	var value Role
	var createdAt, updatedAt int64
	var codes []string
	err := row.Scan(&value.ID, &createdAt, &updatedAt, &value.Name, &value.Word, &codes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query role: %w", err)
	}
	value.CreatedAt = createdAt
	value.UpdatedAt = updatedAt
	value.ActionCodes = actionmodule.NormalizeCodes(codes)
	return &value, nil
}

// LookupRecords loads roles without resolving actions so callers can share one action query.
func (m *Module) LookupRecords(ctx context.Context, executor db.SQLExecutor, ids []int64) (map[int64]Role, error) {
	result := make(map[int64]Role)
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return result, nil
	}
	rows, err := executor.Query(ctx, `SELECT id, created_at, updated_at, name, word, `+roleActionsSelectSQL+` FROM t_role WHERE id = ANY($1)`, unique)
	if err != nil {
		return nil, fmt.Errorf("lookup roles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		item, err := m.scan(rows)
		if err != nil {
			return nil, err
		}
		result[item.ID] = *item
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lookup roles: %w", err)
	}
	// Preserve the single-record lookup's missing-role behavior while returning surviving roles.
	if len(result) != len(unique) {
		return result, ErrNotFound
	}
	return result, nil
}

func (m *Module) Exists(ctx context.Context, executor db.SQLExecutor, id int64) (bool, error) {
	var exists bool
	if err := executor.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM t_role WHERE id = $1)`, id).Scan(&exists); err != nil {
		return false, fmt.Errorf("check role exists: %w", err)
	}
	return exists, nil
}

func (m *Module) Create(ctx context.Context, input CreateRoleInput) (*Role, error) {
	if input.ActionBindings != nil && len(input.ActionCodes) > 0 {
		return nil, ErrInvalid
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Word = strings.TrimSpace(input.Word)
	if !validName(input.Name) || !validName(input.Word) {
		return nil, ErrInvalid
	}
	var value *Role
	err := m.store.MutationTx(ctx, func(ctx context.Context) error {
		if len(input.ActionCodes) > 0 || input.ActionBindings != nil {
			if err := authn.RequirePermissionOperation(ctx, m.administration, "role", "create"); err != nil {
				return err
			}
		}
		if input.ActionBindings != nil {
			codes, err := actionmodule.ResolveAssignment(ctx, m.actions, "role", "create", *input.ActionBindings)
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
		var id int64
		err = m.store.SQL(ctx).QueryRow(ctx, `INSERT INTO t_role (name, word) VALUES ($1, $2) RETURNING id`, input.Name, input.Word).Scan(&id)
		if err != nil {
			return mapWriteError(err)
		}
		if err := insertRoleActions(ctx, m.store.SQL(ctx), id, codes); err != nil {
			return err
		}
		value, err = m.Lookup(ctx, m.store.SQL(ctx), id)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrActionNotFound) || errors.Is(err, ErrConflict) {
			return nil, err
		}
		return nil, fmt.Errorf("create role: %w", err)
	}
	return value, nil
}

func (m *Module) Update(ctx context.Context, id int64, input UpdateRoleInput) (*Role, error) {
	if input.ActionBindings != nil && input.ActionCodes != nil {
		return nil, ErrInvalid
	}
	if id <= 0 || (input.Name == nil && input.Word == nil && input.ActionCodes == nil && input.ActionBindings == nil) {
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
	var value *Role
	err := m.store.MutationTx(ctx, func(ctx context.Context) error {
		if err := authn.RequirePermissionOperation(ctx, m.administration, "role", "update"); err != nil {
			return err
		}
		if err := authn.RequireRoleAllowed(ctx, m.administration, id); err != nil {
			return err
		}
		if input.ActionBindings != nil {
			codes, err := actionmodule.ResolveAssignment(ctx, m.actions, "role", "update", *input.ActionBindings)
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
		sets = append(sets, "updated_at = "+db.NowMSExpr)
		args = append(args, id)
		query := "UPDATE t_role SET " + strings.Join(sets, ", ") + " WHERE id = $" + strconv.Itoa(len(args))
		result, err := m.store.SQL(ctx).Exec(ctx, query, args...)
		if err != nil {
			return mapWriteError(err)
		}
		count := result.RowsAffected()
		if count == 0 {
			return ErrNotFound
		}
		if input.ActionCodes != nil {
			if err := replaceRoleActions(ctx, m.store.SQL(ctx), id, validatedCodes); err != nil {
				return err
			}
		}
		value, err = m.Lookup(ctx, m.store.SQL(ctx), id)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrActionNotFound) || errors.Is(err, ErrConflict) {
			return nil, err
		}
		return nil, fmt.Errorf("update role: %w", err)
	}
	return value, nil
}

func (m *Module) Delete(ctx context.Context, ids ...int64) error {
	ids, err := normalizeIDs(ids)
	if err != nil {
		return err
	}

	operation := func(ctx context.Context) error {
		if err := authn.RequirePermissionOperation(ctx, m.administration, "role", "delete"); err != nil {
			return err
		}
		if err := authn.RequireRolesAllowed(ctx, m.administration, ids); err != nil {
			return err
		}
		// Lock parents before unlinking: concurrent assignments must not slip
		// between this update and the foreign-key action performed by DELETE.
		if _, err := m.store.SQL(ctx).Exec(ctx, `SELECT id FROM t_role WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids); err != nil {
			return fmt.Errorf("lock deleted roles: %w", err)
		}
		if _, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user SET role_id = NULL, updated_at = `+db.NowMSExpr+` WHERE id IN (SELECT id FROM t_user WHERE role_id = ANY($1) ORDER BY id FOR NO KEY UPDATE)`, ids); err != nil {
			return fmt.Errorf("detach deleted roles: %w", err)
		}
		result, err := m.store.SQL(ctx).Exec(ctx, `DELETE FROM t_role WHERE id = ANY($1)`, ids)
		if err != nil {
			return fmt.Errorf("delete role: %w", err)
		}
		count := result.RowsAffected()
		if count == 0 {
			return ErrNotFound
		}
		return nil
	}
	return m.store.MutationTx(ctx, operation)
}

func (m *Module) List(ctx context.Context, input ListRolesInput) (*ListRolesResult, error) {
	if err := input.Fields.Validate(listFields...); err != nil {
		return nil, err
	}
	if strings.ContainsRune(input.Q, 0) || strings.ContainsRune(input.Name, 0) || strings.ContainsRune(input.Word, 0) || strings.ContainsRune(input.ActionCode, 0) {
		return nil, ErrInvalid
	}
	page, size, inRange := m.limits.Normalize(input.Page, input.PageSize)
	value := &ListRolesResult{Items: make([]Role, 0), Page: page, PageSize: size}
	if !inRange {
		return value, nil
	}
	where, args := filters(input)
	if err := m.store.SQL(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM t_role"+where, args...).Scan(&value.Total); err != nil {
		return nil, fmt.Errorf("count roles: %w", err)
	}
	offset := int64(page-1) * int64(size)
	if offset >= value.Total {
		return value, nil
	}
	if input.Fields != nil {
		selectedArgs := append(args, size, offset)
		items, err := report.ReadRecords(ctx, m.store.SQL(ctx), input.Fields, listProjection, " FROM t_role"+where+" ORDER BY id DESC LIMIT $"+strconv.Itoa(len(selectedArgs)-1)+" OFFSET $"+strconv.Itoa(len(selectedArgs)), selectedArgs...)
		if err != nil {
			return nil, err
		}
		if err := m.enrichSelected(ctx, items, input.Fields); err != nil {
			return nil, err
		}
		value.Items = items
		return value, nil
	}
	args = append(args, size, offset)
	query := "SELECT id, created_at, updated_at, name, word, " + roleActionsSelectSQL + " FROM t_role" + where + " ORDER BY id DESC LIMIT $" + strconv.Itoa(len(args)-1) + " OFFSET $" + strconv.Itoa(len(args))
	rows, err := m.store.SQL(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		item, err := m.scan(rows)
		if err != nil {
			return nil, err
		}
		value.Items = append(value.Items, *item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	if err := m.enrichList(ctx, value.Items); err != nil {
		return nil, err
	}
	if err := m.enrichManageableSlice(ctx, value.Items); err != nil {
		return nil, err
	}
	return value, nil
}

const assignedPermissionsSQL = `EXISTS (SELECT 1 FROM t_role_action_relation ra WHERE ra.role_id = t_role.id)`

func filters(input ListRolesInput) (string, []any) {
	fields := []struct {
		column, value string
		multiple      bool
	}{
		{"name", input.Name, false}, {"word", input.Word, true},
	}
	parts := make([]string, 0, len(fields)+1)
	args := make([]any, 0, len(fields)+1)
	if strings.TrimSpace(input.Q) != "" {
		args = append(args, like(input.Q))
		parts = append(parts, "(LOWER(name) LIKE LOWER($1) ESCAPE '!' OR LOWER(word) LIKE LOWER($1) ESCAPE '!')")
	}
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
		addRoleActionLikeFilter(&parts, &args, input.ActionCode)
	}
	if input.HasPermissions != nil {
		args = append(args, *input.HasPermissions)
		parts = append(parts, "("+assignedPermissionsSQL+") = $"+strconv.Itoa(len(args)))
	}
	seenGroups := make(map[string]struct{}, len(input.GroupsAll))
	for _, group := range input.GroupsAll {
		if _, exists := seenGroups[group]; exists {
			continue
		}
		seenGroups[group] = struct{}{}
		args = append(args, group)
		param := strconv.Itoa(len(args))
		parts = append(parts, `EXISTS (SELECT 1 FROM t_role_action_relation ra JOIN t_action a ON a.id = ra.action_id WHERE ra.role_id = t_role.id AND a.scope = SPLIT_PART($`+param+`, ':', 1) AND a.action_group = $`+param+")")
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

func addRoleActionLikeFilter(parts *[]string, args *[]any, value string) {
	values := splitFilterValues(value)
	if len(values) == 0 {
		return
	}
	if len(values) == 1 {
		*args = append(*args, like(values[0]))
		*parts = append(*parts, "EXISTS (SELECT 1 FROM t_role_action_relation ra JOIN t_action a ON a.id = ra.action_id WHERE ra.role_id = t_role.id AND LOWER(a.code) LIKE LOWER($"+strconv.Itoa(len(*args))+") ESCAPE '!')")
		return
	}
	patterns := make([]string, 0, len(values))
	for _, item := range values {
		patterns = append(patterns, like(item))
	}
	*args = append(*args, patterns)
	*parts = append(*parts, "EXISTS (SELECT 1 FROM t_role_action_relation ra JOIN t_action a ON a.id = ra.action_id CROSS JOIN unnest($"+strconv.Itoa(len(*args))+"::text[]) AS candidate(value) WHERE ra.role_id = t_role.id AND LOWER(a.code) LIKE LOWER(candidate.value) ESCAPE '!')")
}

func insertRoleActions(ctx context.Context, executor db.SQLExecutor, roleID int64, codes []string) error {
	codes = actionmodule.NormalizeCodes(codes)
	if len(codes) == 0 {
		return nil
	}
	result, err := executor.Exec(ctx, `INSERT INTO t_role_action_relation (role_id, action_id) SELECT $1, a.id FROM t_action AS a WHERE a.code = ANY($2) ORDER BY a.id ON CONFLICT (role_id, action_id) DO NOTHING`, roleID, codes)
	if err != nil {
		return mapWriteError(err)
	}
	if result.RowsAffected() != int64(len(codes)) {
		return ErrActionNotFound
	}
	return nil
}

func replaceRoleActions(ctx context.Context, executor db.SQLExecutor, roleID int64, codes []string) error {
	codes = actionmodule.NormalizeCodes(codes)
	if len(codes) == 0 {
		_, err := executor.Exec(ctx, `DELETE FROM t_role_action_relation WHERE role_id = $1`, roleID)
		return err
	}
	if _, err := executor.Exec(ctx, `DELETE FROM t_role_action_relation WHERE role_id = $1 AND action_id NOT IN (SELECT id FROM t_action WHERE code = ANY($2))`, roleID, codes); err != nil {
		return err
	}
	if _, err := executor.Exec(ctx, `INSERT INTO t_role_action_relation (role_id, action_id) SELECT $1, a.id FROM t_action AS a WHERE a.code = ANY($2) ORDER BY a.id ON CONFLICT (role_id, action_id) DO NOTHING`, roleID, codes); err != nil {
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
			if target.ConstraintName == "fk_role_action_relation_action" {
				return ErrActionNotFound
			}
		}
	}
	return err
}

func actionView(value actionmodule.Action) ActionView {
	return ActionView{
		ID: value.ID, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
		Code: value.Code, Name: value.Name, Group: value.Group, Word: value.Word,
	}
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

type PermissionAdministration interface {
	RequirePermissionOperation(context.Context, string, string) error
	LockPermissionMutation(context.Context) error
}

func (m *Module) SetPermissionAdministration(policy PermissionAdministration) {
	m.administration = policy
}
