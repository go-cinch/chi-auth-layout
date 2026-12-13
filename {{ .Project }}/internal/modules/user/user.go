package user

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"

	"{{ .Computed.module_name_final }}/internal/common/code"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
	authmodule "{{ .Computed.module_name_final }}/internal/modules/auth"
	rolemodule "{{ .Computed.module_name_final }}/internal/modules/role"
)

var (
	ErrNotFound       = apperror.New("USER_NOT_FOUND", "user not found")
	ErrRoleNotFound   = apperror.New("USER_ROLE_NOT_FOUND", "user role not found")
	ErrActionNotFound = apperror.New("USER_ACTION_NOT_FOUND", "user action not found")
	ErrIDs            = apperror.New("USER_INVALID_IDS", "provide 1-100 positive user ids")
	ErrInvalid        = apperror.New("USER_INVALID", "invalid user")
	ErrConflict       = apperror.New("USER_CONFLICT", "username already exists")
)

const (
	StatusPending int16 = iota
	StatusActive
	StatusLocked
)

type User struct {
	selectedFields    report.Fields
	selectedActions   []string
	selectedMetadata  []byte
	LoginCount        int64               `json:"login_count"`
	ID                int64               `json:"id"`
	CreatedAt         int64               `json:"created_at"`
	UpdatedAt         int64               `json:"updated_at"`
	Username          string              `json:"username"`
	Email             *string             `json:"email,omitempty"`
	Code              string              `json:"code"`
	Status            int16               `json:"status"`
	Metadata          map[string]any      `json:"metadata"`
	Wrong             int64               `json:"wrong"`
	LastLoggedInAt    *int64              `json:"last_logged_in_at,omitempty"`
	RoleID            *int64              `json:"role_id,omitempty"`
	RoleSummary       *rolemodule.Summary `json:"role_summary,omitempty"`
	Role              *RoleView           `json:"role,omitempty"`
	ActionCodes       []string            `json:"action_codes"`
	Actions           []ActionView        `json:"actions"`
	PermissionSources *[]PermissionSource `json:"permission_sources,omitempty"`
	Manageable        *bool               `json:"manageable,omitempty"`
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

type RoleView struct {
	ID          int64        `json:"id"`
	CreatedAt   int64        `json:"created_at"`
	UpdatedAt   int64        `json:"updated_at"`
	Name        string       `json:"name"`
	Word        string       `json:"word"`
	ActionCodes []string     `json:"action_codes"`
	Actions     []ActionView `json:"actions"`
}

type Summary struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Code     string `json:"code"`
}

type CreateUserInput struct {
	ActionBindings *[]actionmodule.ResourceBinding `json:"action_bindings,omitempty"`
	Username       string                          `json:"username" example:"operator"`
	Password       string                          `json:"password" example:"change-me"`
	RoleID         *int64                          `json:"role_id,omitempty"`
	ActionCodes    []string                        `json:"action_codes,omitempty"`
	Metadata       map[string]any                  `json:"metadata,omitempty"`
}

type UpdateUserInput struct {
	ActionBindings *[]actionmodule.ResourceBinding `json:"action_bindings,omitempty"`
	Username       *string                         `json:"username,omitempty"`
	RoleID         *int64                          `json:"role_id,omitempty"`
	ActionCodes    *[]string                       `json:"action_codes,omitempty"`
	Metadata       *map[string]any                 `json:"metadata,omitempty"`
}

type ListUsersInput struct {
	Fields             report.Fields
	ExcludeUserGroupID *int64
	Q                  string
	LastLoggedInFrom   *int64
	LastLoggedInTo     *int64
	CreatedFrom        *int64
	CreatedTo          *int64
	Username           string
	Code               string
	Statuses           []int16
	Page               *int32
	PageSize           *int32
}

type ListUsersResult struct {
	Items    []User `json:"items"`
	Total    int64  `json:"t"`
	Page     int32  `json:"p"`
	PageSize int32  `json:"s"`
}

type Module struct {
	administration          PermissionAdministration
	store                   *db.Store
	limits                  pagination.Limits
	registrationCredentials RegistrationCredentials
	passwordFailures        PasswordFailureClearer
	actions                 Actions
	roles                   Roles
}

type RegistrationCredentials interface {
	OpenRegistrationPassword(context.Context, authmodule.EncryptedRegisterInput) (string, error)
}

type PasswordFailureClearer interface {
	Clear(context.Context, int64) error
}

type Actions interface {
	DefaultUserCodes(context.Context, []string) ([]string, error)
	Lookup(context.Context, db.SQLExecutor, []string) ([]actionmodule.Action, error)
	ValidateCodes(context.Context, db.SQLExecutor, []string) ([]string, error)
}

type Roles interface {
	LookupSummaries(context.Context, db.SQLExecutor, []int64) (map[int64]rolemodule.Summary, error)
	LookupRecords(context.Context, db.SQLExecutor, []int64) (map[int64]rolemodule.Role, error)
	Lookup(context.Context, db.SQLExecutor, int64) (*rolemodule.Role, error)
	Exists(context.Context, db.SQLExecutor, int64) (bool, error)
}

func New(store *db.Store, limits pagination.Limits, credentials RegistrationCredentials, passwordFailures PasswordFailureClearer, actions Actions, roles Roles) *Module {
	module := &Module{store: store, limits: limits, registrationCredentials: credentials, actions: actions, roles: roles}
	if passwordFailures != nil {
		module.passwordFailures = passwordFailures
	}
	return module
}

func (m *Module) Get(ctx context.Context, id int64) (*User, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	value, err := m.lookup(ctx, m.store.SQL(ctx), id)
	if err != nil {
		return nil, err
	}
	if err := m.enrichManageable(ctx, []*User{value}); err != nil {
		return nil, err
	}
	return value, nil
}

func (m *Module) lookup(ctx context.Context, executor db.SQLExecutor, id int64) (*User, error) {
	query := "SELECT " + userReadColumns(db.NowMSExpr) + " FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id = $1"
	value, err := m.scan(executor.QueryRow(ctx, query, id))
	if err != nil {
		return nil, err
	}
	actions, err := m.actions.Lookup(ctx, executor, value.ActionCodes)
	if err != nil {
		return nil, err
	}
	value.Actions = actionViews(actions)
	if value.RoleID != nil {
		found, lookupErr := m.roles.Lookup(ctx, executor, *value.RoleID)
		if errors.Is(lookupErr, rolemodule.ErrNotFound) {
			value.RoleID = nil
		} else if lookupErr != nil {
			return nil, lookupErr
		} else {
			value.Role = roleView(found)
		}
	}
	return value, nil
}

func (m *Module) scan(row interface{ Scan(...any) error }) (*User, error) {
	var value User
	var createdAt, updatedAt int64
	var roleID pgtype.Int8
	var codes []string
	var email pgtype.Text
	var lastLoggedInAt pgtype.Int8
	var metadata []byte
	err := row.Scan(
		&value.ID, &createdAt, &updatedAt, &roleID, &codes, &value.Username, &email,
		&value.Code, &lastLoggedInAt, &value.Status, &metadata, &value.Wrong, &value.LoginCount,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query user: %w", err)
	}
	value.CreatedAt = createdAt
	value.UpdatedAt = updatedAt
	if email.Valid {
		addr := email.String
		value.Email = &addr
	}
	if err := json.Unmarshal(metadata, &value.Metadata); err != nil {
		return nil, fmt.Errorf("decode user metadata: %w", err)
	}
	if err := validateMetadataKeys(value.Metadata); err != nil {
		return nil, fmt.Errorf("decode user metadata keys: %w", err)
	}
	if lastLoggedInAt.Valid {
		milliseconds := lastLoggedInAt.Int64
		value.LastLoggedInAt = &milliseconds
	}
	value.ActionCodes = actionmodule.NormalizeCodes(codes)
	if roleID.Valid {
		value.RoleID = &roleID.Int64
	}
	return &value, nil
}

func (m *Module) Create(ctx context.Context, input CreateUserInput) (*User, error) {
	if input.ActionBindings != nil && len(input.ActionCodes) > 0 {
		return nil, ErrInvalid
	}
	username := strings.ToLower(strings.TrimSpace(input.Username))
	if !validUsername(username) || !validPassword(input.Password) {
		return nil, ErrInvalid
	}
	input.Username = username
	if hasReservedMetadataKey(input.Metadata) {
		return nil, ErrInvalid
	}
	metadata, err := encodeMetadata(input.Metadata)
	if err != nil {
		return nil, ErrInvalid
	}
	password, err := authmodule.HashPassword(input.Password)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	var value *User
	err = m.store.MutationTx(ctx, func(ctx context.Context) error {
		if input.RoleID != nil || len(input.ActionCodes) > 0 || input.ActionBindings != nil {
			if err := authn.RequirePermissionOperation(ctx, m.administration, "user", "create"); err != nil {
				return err
			}
		}
		if err := m.validateRole(ctx, m.store.SQL(ctx), input.RoleID); err != nil {
			return err
		}
		if input.RoleID != nil && *input.RoleID > 0 {
			if err := authn.RequireRoleAllowed(ctx, m.administration, *input.RoleID); err != nil {
				return err
			}
		}
		if input.ActionBindings != nil {
			codes, err := actionmodule.ResolveAssignment(ctx, m.actions, "user", "create", *input.ActionBindings)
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
		codes, err = m.actions.DefaultUserCodes(ctx, codes)
		if err != nil {
			return err
		}
		var id int64
		if err := m.store.SQL(ctx).QueryRow(ctx, `SELECT nextval('t_user_id_seq')`).Scan(&id); err != nil {
			return err
		}
		// Keep registration and message publication on the same database clock.
		inserted := false
		for range 5 {
			userCode, err := code.Generate()
			if err != nil {
				return err
			}
			result, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_user (id, created_at, updated_at, role_id, username, code, status, metadata) VALUES ($1, `+db.NowMSExpr+`, `+db.NowMSExpr+`, $2, $3, $4, $5, $6) ON CONFLICT ON CONSTRAINT uk_user_code DO NOTHING`,
				id, nullableRole(input.RoleID), input.Username, userCode, StatusActive, metadata)
			if err != nil {
				return mapWriteError(err)
			}
			count := result.RowsAffected()
			if count == 1 {
				inserted = true
				break
			}
		}
		if !inserted {
			return errors.New("generate unique user code")
		}
		if _, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_user_security (user_id, password_hash) VALUES ($1, $2)`, id, string(password)); err != nil {
			return err
		}
		if err := insertUserActions(ctx, m.store.SQL(ctx), id, codes); err != nil {
			return err
		}
		value, err = m.lookup(ctx, m.store.SQL(ctx), id)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrRoleNotFound) || errors.Is(err, ErrActionNotFound) || errors.Is(err, ErrConflict) || errors.Is(err, ErrInvalid) {
			return nil, err
		}
		return nil, fmt.Errorf("create user: %w", err)
	}
	return value, nil
}

func (m *Module) Update(ctx context.Context, id int64, input UpdateUserInput) (*User, error) {
	if input.ActionBindings != nil && input.ActionCodes != nil {
		return nil, ErrInvalid
	}
	if id <= 0 || allNil(input) {
		return nil, ErrInvalid
	}
	if input.Username != nil {
		value := strings.ToLower(strings.TrimSpace(*input.Username))
		if !validUsername(value) {
			return nil, ErrInvalid
		}
		input.Username = &value
	}
	var metadata string
	if input.Metadata != nil {
		if hasReservedMetadataKey(*input.Metadata) {
			return nil, ErrInvalid
		}
		var err error
		metadata, err = encodeMetadata(*input.Metadata)
		if err != nil {
			return nil, ErrInvalid
		}
	}
	var value *User
	err := m.store.MutationTx(ctx, func(ctx context.Context) error {
		if input.RoleID != nil || input.ActionCodes != nil || input.ActionBindings != nil {
			actionmodule.MarkPermissionMutation(ctx)
		}
		if err := m.requireEditControl(ctx, "edit"); err != nil {
			return err
		}
		if err := authn.RequireUserAllowed(ctx, m.administration, id); err != nil {
			return err
		}
		sets := make([]string, 0, 7)
		args := make([]any, 0, 8)
		add := func(column string, field any) {
			args = append(args, field)
			sets = append(sets, column+" = $"+strconv.Itoa(len(args)))
		}
		if input.Username != nil {
			add("username", *input.Username)
		}
		if input.RoleID != nil {
			if err := m.validateRole(ctx, m.store.SQL(ctx), input.RoleID); err != nil {
				return err
			}
			if *input.RoleID > 0 {
				if err := authn.RequireRoleAllowed(ctx, m.administration, *input.RoleID); err != nil {
					return err
				}
			}
			add("role_id", nullableRole(input.RoleID))
		}
		if input.ActionBindings != nil {
			codes, err := actionmodule.ResolveAssignment(ctx, m.actions, "user", "update", *input.ActionBindings)
			if errors.Is(err, actionmodule.ErrInvalid) {
				return ErrInvalid
			}
			if err != nil {
				return err
			}
			input.ActionCodes = &codes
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
		if input.Metadata != nil {
			args = append(args, metadata)
			sets = append(sets, fmt.Sprintf("metadata = $%d::jsonb", len(args)))
		}
		sets = append(sets, "updated_at = "+db.NowMSExpr)
		args = append(args, id)
		query := "UPDATE t_user SET " + strings.Join(sets, ", ") + " WHERE id = $" + strconv.Itoa(len(args))
		result, err := m.store.SQL(ctx).Exec(ctx, query, args...)
		if err != nil {
			return mapWriteError(err)
		}
		count := result.RowsAffected()
		if count == 0 {
			return ErrNotFound
		}
		if input.ActionCodes != nil {
			if err := replaceUserActions(ctx, m.store.SQL(ctx), id, validatedCodes); err != nil {
				return err
			}
		}
		value, err = m.lookup(ctx, m.store.SQL(ctx), id)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrRoleNotFound) || errors.Is(err, ErrActionNotFound) || errors.Is(err, ErrConflict) {
			return nil, err
		}
		return nil, fmt.Errorf("update user: %w", err)
	}
	return value, nil
}

func (m *Module) Delete(ctx context.Context, ids ...int64) error {
	ids, err := normalizeIDs(ids)
	if err != nil {
		return err
	}

	operation := func(ctx context.Context) error {
		if err := authn.RequirePermissionOperation(ctx, m.administration, "user", "delete"); err != nil {
			return err
		}
		if err := authn.RequireUsersAllowed(ctx, m.administration, ids); err != nil {
			return err
		}
		// Lock t_user FOR NO KEY UPDATE first (compatible with FOR KEY SHARE in msg.DeleteSent),
		// detach sent messages in ascending id order, then upgrade t_user to FOR UPDATE before
		// cleaning child tables with independent concurrent writers in their global lock orders.
		if _, err := m.store.SQL(ctx).Exec(ctx, `SELECT id FROM t_user WHERE id = ANY($1) ORDER BY id FOR NO KEY UPDATE`, ids); err != nil {
			return fmt.Errorf("lock deleted users: %w", err)
		}
		if _, err := m.store.SQL(ctx).Exec(ctx, `WITH doomed AS (
			SELECT id FROM t_msg WHERE sender_id = ANY($1) ORDER BY id FOR NO KEY UPDATE
		) UPDATE t_msg m SET sender_id = NULL, updated_at = `+db.NowMSExpr+` FROM doomed WHERE m.id = doomed.id`, ids); err != nil {
			return fmt.Errorf("detach deleted senders: %w", err)
		}
		if _, err := m.store.SQL(ctx).Exec(ctx, `SELECT id FROM t_user WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids); err != nil {
			return fmt.Errorf("upgrade deleted user locks: %w", err)
		}
		if _, err := m.store.SQL(ctx).Exec(ctx, `WITH doomed AS (
			SELECT msg_id, user_id FROM t_msg_recipient WHERE user_id = ANY($1) ORDER BY msg_id, user_id FOR UPDATE
		) DELETE FROM t_msg_recipient r USING doomed WHERE r.msg_id = doomed.msg_id AND r.user_id = doomed.user_id`, ids); err != nil {
			return fmt.Errorf("delete user message recipients: %w", err)
		}
		if _, err := m.store.SQL(ctx).Exec(ctx, `WITH doomed AS (
			SELECT id FROM t_mail_template_version WHERE published_by = ANY($1) ORDER BY id FOR NO KEY UPDATE
		) UPDATE t_mail_template_version v SET published_by = NULL FROM doomed WHERE v.id = doomed.id`, ids); err != nil {
			return fmt.Errorf("detach deleted mail template publishers: %w", err)
		}
		result, err := m.store.SQL(ctx).Exec(ctx, `DELETE FROM t_user WHERE id = ANY($1)`, ids)
		if err != nil {
			return fmt.Errorf("delete user: %w", err)
		}
		count := result.RowsAffected()
		if count == 0 {
			return ErrNotFound
		}
		return nil
	}
	return m.store.MutationTx(ctx, operation)
}

// Time filters preserve optional bounds and use JavaScript-safe Unix milliseconds.
func validTimeRange(from, to *int64) bool {
	const maxTimestamp int64 = 9007199254740991
	return (from == nil || (*from >= 0 && *from <= maxTimestamp)) &&
		(to == nil || (*to >= 0 && *to <= maxTimestamp)) &&
		(from == nil || to == nil || *from < *to)
}

func (m *Module) List(ctx context.Context, input ListUsersInput) (*ListUsersResult, error) {
	if err := input.Fields.Validate(listFields...); err != nil {
		return nil, err
	}
	if !validTimeRange(input.CreatedFrom, input.CreatedTo) || !validTimeRange(input.LastLoggedInFrom, input.LastLoggedInTo) {
		return nil, ErrInvalid
	}
	if strings.ContainsRune(input.Q, 0) || strings.ContainsRune(input.Username, 0) || strings.ContainsRune(input.Code, 0) {
		return nil, ErrInvalid
	}
	for _, status := range input.Statuses {
		if !validStatus(status) {
			return nil, ErrInvalid
		}
	}
	page, size, inRange := m.limits.Normalize(input.Page, input.PageSize)
	value := &ListUsersResult{Items: make([]User, 0), Page: page, PageSize: size}
	if !inRange {
		return value, nil
	}
	where, args := filters(input)
	if err := m.store.SQL(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM t_user AS u"+where, args...).Scan(&value.Total); err != nil {
		return nil, fmt.Errorf("count users: %w", err)
	}
	offset := int64(page-1) * int64(size)
	if offset >= value.Total {
		return value, nil
	}
	if input.Fields != nil {
		items, err := m.listSelected(ctx, input.Fields, where, args, size, offset)
		value.Items = items
		return value, err
	}
	columns := userReadColumns(db.NowMSExpr)
	args = append(args, size, offset)
	query := "SELECT " + columns + " FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id" + where + " ORDER BY u.id DESC LIMIT $" + strconv.Itoa(len(args)-1) + " OFFSET $" + strconv.Itoa(len(args))
	rows, err := m.store.SQL(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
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
		return nil, fmt.Errorf("list users: %w", err)
	}
	if err := m.enrichList(ctx, value.Items, nil); err != nil {
		return nil, err
	}
	if err := m.enrichManageableSlice(ctx, value.Items); err != nil {
		return nil, err
	}
	return value, nil
}

const userActionsSelectSQL = `ARRAY(SELECT a.code FROM t_user_action_relation AS ua JOIN t_action AS a ON a.id = ua.action_id WHERE ua.user_id = u.id ORDER BY ua.action_id)`

func userReadColumns(now string) string {
	status, metadata := lockStatusColumns(now)
	return "u.id, u.created_at, u.updated_at, u.role_id, " + userActionsSelectSQL + ", u.username, u.email, u.code, u.last_logged_in_at, " + status + ", " + metadata + ", s.password_fail_count, s.login_count"
}

func lockStatusColumns(now string) (string, string) {
	if now == "" {
		return "u.status", projectedMetadataSQL("")
	}
	expired := expiredLockSQL(now)
	return "CASE WHEN " + expired + " THEN 1 ELSE u.status END", projectedMetadataSQL(expired)
}

func projectedMetadataSQL(expired string) string {
	lockCond := "u.status = 2 AND u.lock_expired_at IS NOT NULL"
	if expired != "" {
		lockCond += " AND NOT " + expired
	}
	return "(u.metadata || COALESCE(s.metadata, '{}'::jsonb)" +
		" || CASE WHEN " + lockCond + " THEN jsonb_build_object('lock_expired_at', u.lock_expired_at) ELSE '{}'::jsonb END" +
		" || CASE WHEN s.password_change_fail_count > 0 THEN jsonb_build_object('password_change_failures', s.password_change_fail_count) ELSE '{}'::jsonb END" +
		" || CASE WHEN s.frozen_until IS NOT NULL THEN jsonb_build_object('security_frozen_until', s.frozen_until) ELSE '{}'::jsonb END)"
}

// User reads report effective status without writing. Authentication persists
// expiration for the relevant user through auth.unlockExpiredUser.
func expiredLockSQL(nowPlaceholder string) string {
	return "(u.status = 2 AND u.lock_expired_at BETWEEN 1 AND " + nowPlaceholder + ")"
}

func (m *Module) SummariesByGroup(ctx context.Context, executor db.SQLExecutor, groupID int64) ([]Summary, error) {
	rows, err := executor.Query(ctx, `SELECT u.id, u.username, u.code FROM t_user AS u JOIN t_user_user_group_relation AS relation ON relation.user_id = u.id WHERE relation.user_group_id = $1 ORDER BY u.id`, groupID)
	if err != nil {
		return nil, fmt.Errorf("list user group members: %w", err)
	}
	defer rows.Close()
	result := make([]Summary, 0)
	for rows.Next() {
		var value Summary
		if err := rows.Scan(&value.ID, &value.Username, &value.Code); err != nil {
			return nil, fmt.Errorf("scan user summary: %w", err)
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user group members: %w", err)
	}
	return result, nil
}

// SummariesByGroups loads all page members, retaining ascending user ID order per group.
func (m *Module) SummariesByGroups(ctx context.Context, executor db.SQLExecutor, groupIDs []int64) (map[int64][]Summary, error) {
	result := make(map[int64][]Summary, len(groupIDs))
	if len(groupIDs) == 0 {
		return result, nil
	}
	rows, err := executor.Query(ctx, `SELECT relation.user_group_id, u.id, u.username, u.code FROM t_user AS u JOIN t_user_user_group_relation AS relation ON relation.user_id = u.id WHERE relation.user_group_id = ANY($1) ORDER BY relation.user_group_id, u.id`, groupIDs)
	if err != nil {
		return nil, fmt.Errorf("list user group members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var groupID int64
		var value Summary
		if err := rows.Scan(&groupID, &value.ID, &value.Username, &value.Code); err != nil {
			return nil, fmt.Errorf("scan user summary: %w", err)
		}
		result[groupID] = append(result[groupID], value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user group members: %w", err)
	}
	return result, nil
}

func (m *Module) ValidateIDs(ctx context.Context, executor db.SQLExecutor, ids []int64) ([]int64, error) {
	ids, err := normalizeReferenceIDs(ids)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return ids, nil
	}
	var count int64
	if err := executor.QueryRow(ctx, `SELECT COUNT(*) FROM t_user WHERE id = ANY($1)`, ids).Scan(&count); err != nil {
		return nil, fmt.Errorf("validate users: %w", err)
	}
	if count != int64(len(ids)) {
		return nil, ErrNotFound
	}
	return ids, nil
}

func (m *Module) validateRole(ctx context.Context, executor db.SQLExecutor, roleID *int64) error {
	if roleID == nil || *roleID == 0 {
		return nil
	}
	if *roleID < 0 {
		return ErrInvalid
	}
	exists, err := m.roles.Exists(ctx, executor, *roleID)
	if err != nil {
		return err
	}
	if !exists {
		return ErrRoleNotFound
	}
	return nil
}

func nullableRole(roleID *int64) any {
	if roleID == nil || *roleID == 0 {
		return nil
	}
	return *roleID
}

func filters(input ListUsersInput) (string, []any) {
	parts := make([]string, 0, 3)
	args := make([]any, 0, 3)
	if strings.TrimSpace(input.Q) != "" {
		args = append(args, like(input.Q))
		parts = append(parts, "(LOWER(u.username) LIKE LOWER($1) ESCAPE '!' OR LOWER(u.code) LIKE LOWER($1) ESCAPE '!')")
	}
	for _, field := range []struct {
		column, value string
		multiple      bool
	}{
		{"u.username", input.Username, false}, {"u.code", input.Code, true},
	} {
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
	if clause := statusFilterSQL(input.Statuses); clause != "" {
		parts = append(parts, clause)
	}
	if input.CreatedFrom != nil {
		args = append(args, *input.CreatedFrom)
		parts = append(parts, "u.created_at >= $"+strconv.Itoa(len(args)))
	}
	if input.CreatedTo != nil {
		args = append(args, *input.CreatedTo)
		parts = append(parts, "u.created_at < $"+strconv.Itoa(len(args)))
	}
	// Missing and zero timestamps mean the account has never completed a login.
	if input.LastLoggedInFrom != nil || input.LastLoggedInTo != nil {
		parts = append(parts, "u.last_logged_in_at > 0")
	}
	if input.LastLoggedInFrom != nil {
		args = append(args, *input.LastLoggedInFrom)
		parts = append(parts, "u.last_logged_in_at >= $"+strconv.Itoa(len(args)))
	}
	if input.LastLoggedInTo != nil {
		args = append(args, *input.LastLoggedInTo)
		parts = append(parts, "u.last_logged_in_at < $"+strconv.Itoa(len(args)))
	}
	if input.ExcludeUserGroupID != nil {
		args = append(args, *input.ExcludeUserGroupID)
		parts = append(parts, "NOT EXISTS (SELECT 1 FROM t_user_user_group_relation r WHERE r.user_id = u.id AND r.user_group_id = $"+strconv.Itoa(len(args))+")")
	}
	if len(parts) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(parts, " AND "), args
}

// statusFilterSQL rewrites effective-status filtering into sargable predicates on
// u.status so PostgreSQL can use idx_user_status instead of evaluating a CASE expression per row.
func statusFilterSQL(statuses []int16) string {
	var hasPending, hasActive, hasLocked bool
	for _, status := range statuses {
		switch status {
		case StatusPending:
			hasPending = true
		case StatusActive:
			hasActive = true
		case StatusLocked:
			hasLocked = true
		}
	}
	switch {
	case !hasPending && !hasActive && !hasLocked:
		return ""
	case hasPending && hasActive && hasLocked:
		return "u.status IN (0, 1, 2)"
	case hasPending && !hasActive && !hasLocked:
		return "u.status = 0"
	case !hasPending && hasActive && hasLocked:
		return "u.status IN (1, 2)"
	}
	expiredLock := expiredLockSQL(db.NowMSExpr)
	activeLock := "(u.status = 2 AND (u.lock_expired_at IS NULL OR u.lock_expired_at = 0 OR u.lock_expired_at > " + db.NowMSExpr + "))"
	switch {
	case hasPending && hasActive:
		return "(u.status IN (0, 1) OR " + expiredLock + ")"
	case hasPending && hasLocked:
		return "(u.status = 0 OR " + activeLock + ")"
	case hasActive:
		return "(u.status = 1 OR " + expiredLock + ")"
	default:
		return activeLock
	}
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

func validUsername(value string) bool {
	trimmed := strings.TrimSpace(value)
	return trimmed != "" && !strings.ContainsRune(trimmed, 0) && utf8.RuneCountInString(trimmed) <= 256
}

func validPassword(value string) bool { return strings.TrimSpace(value) != "" }

func validStatus(value int16) bool { return value >= StatusPending && value <= StatusLocked }

func allNil(input UpdateUserInput) bool {
	return input.Username == nil && input.RoleID == nil && input.ActionCodes == nil && input.ActionBindings == nil && input.Metadata == nil
}

func hasReservedMetadataKey(value map[string]any) bool {
	for _, key := range userActionMetadataKeys {
		if _, present := value[key]; present {
			return true
		}
	}
	return false
}

func encodeMetadata(value map[string]any) (string, error) {
	if value == nil {
		value = map[string]any{}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if server.JSONContainsNUL(encoded) {
		return "", errors.New("metadata contains NUL byte")
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return "", err
	}
	if err := validateMetadataKeys(decoded); err != nil {
		return "", err
	}
	return string(encoded), nil
}

var (
	snakeMetadataKey = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)
)

func validateMetadataKeys(value any) error {
	switch current := value.(type) {
	case map[string]any:
		for key, item := range current {
			if !snakeMetadataKey.MatchString(key) {
				return fmt.Errorf("metadata key %q must use snake_case", key)
			}
			if err := validateMetadataKeys(item); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range current {
			if err := validateMetadataKeys(item); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 || len(ids) > 100 {
		return nil, ErrIDs
	}
	result, err := normalizeReferenceIDs(ids)
	if err != nil {
		return nil, ErrIDs
	}
	return result, nil
}

func normalizeReferenceIDs(ids []int64) ([]int64, error) {
	result := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrInvalid
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result, nil
}

func insertUserActions(ctx context.Context, executor db.SQLExecutor, userID int64, codes []string) error {
	codes = actionmodule.NormalizeCodes(codes)
	if len(codes) == 0 {
		return nil
	}
	result, err := executor.Exec(ctx, `INSERT INTO t_user_action_relation (user_id, action_id) SELECT $1, a.id FROM t_action AS a WHERE a.code = ANY($2) ORDER BY a.id ON CONFLICT (user_id, action_id) DO NOTHING`, userID, codes)
	if err != nil {
		return mapWriteError(err)
	}
	if result.RowsAffected() != int64(len(codes)) {
		return ErrActionNotFound
	}
	return nil
}

func replaceUserActions(ctx context.Context, executor db.SQLExecutor, userID int64, codes []string) error {
	codes = actionmodule.NormalizeCodes(codes)
	if len(codes) == 0 {
		_, err := executor.Exec(ctx, `DELETE FROM t_user_action_relation WHERE user_id = $1`, userID)
		return err
	}
	if _, err := executor.Exec(ctx, `DELETE FROM t_user_action_relation WHERE user_id = $1 AND action_id NOT IN (SELECT id FROM t_action WHERE code = ANY($2))`, userID, codes); err != nil {
		return err
	}
	if _, err := executor.Exec(ctx, `INSERT INTO t_user_action_relation (user_id, action_id) SELECT $1, a.id FROM t_action AS a WHERE a.code = ANY($2) ORDER BY a.id ON CONFLICT (user_id, action_id) DO NOTHING`, userID, codes); err != nil {
		return mapWriteError(err)
	}
	return nil
}

func mapWriteError(err error) error {
	var target *pgconn.PgError
	if errors.As(err, &target) {
		switch target.Code {
		case "23505":
			return ErrConflict
		case "23503":
			switch target.ConstraintName {
			case "fk_user_role":
				return ErrRoleNotFound
			case "fk_user_action_relation_action":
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

func roleView(value *rolemodule.Role) *RoleView {
	return &RoleView{
		ID: value.ID, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
		Name: value.Name, Word: value.Word, ActionCodes: value.ActionCodes,
		Actions: actionViewsFromRole(value.Actions),
	}
}

func actionViewsFromRole(values []rolemodule.ActionView) []ActionView {
	result := make([]ActionView, 0, len(values))
	for _, value := range values {
		result = append(result, ActionView{
			ID: value.ID, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
			Code: value.Code, Name: value.Name, Group: value.Group, Word: value.Word,
		})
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

type PermissionAdministration interface {
	RequireUserEditControl(context.Context, string) error
	RequirePermissionEndpoint(context.Context, string, string) error
	RequirePermissionOperation(context.Context, string, string) error
	LockPermissionMutation(context.Context) error
}

func (m *Module) SetPermissionAdministration(policy PermissionAdministration) {
	m.administration = policy
}
