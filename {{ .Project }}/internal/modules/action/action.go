package action

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/modules/localization"

	"{{ .Computed.module_name_final }}/internal/common/code"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

var (
	ErrNotFound           = apperror.New("ACTION_NOT_FOUND", "action not found")
	ErrIDs                = apperror.New("ACTION_INVALID_IDS", "provide 1-100 positive action ids")
	ErrInvalid            = apperror.New("ACTION_INVALID", "invalid action")
	ErrConflict           = apperror.New("ACTION_CONFLICT", "action code or word already exists")
	ErrPermissionConflict = apperror.New("ACTION_PERMISSION_CONFLICT", "an action with these permissions already exists")
)

type Action struct {
	selectedFields report.Fields
	ID             int64             `json:"id"`
	CreatedAt      int64             `json:"created_at"`
	UpdatedAt      int64             `json:"updated_at"`
	Code           string            `json:"code"`
	Name           string            `json:"name"`
	Names          map[string]string `json:"names,omitempty"`
	Group          string            `json:"group"`
	Word           string            `json:"word"`
	Scope          string            `json:"scope"`
	Config         Config            `json:"config"`
	Manageable     *bool             `json:"manageable,omitempty"`
}

type CreateActionInput struct {
	Names  map[string]string `json:"names,omitempty"`
	Group  string            `json:"group,omitempty"`
	Word   string            `json:"word" example:"admin:read:system:user"`
	Config Config            `json:"config"`
}

type UpdateActionInput struct {
	Names  map[string]string `json:"names,omitempty"`
	Group  *string           `json:"group,omitempty"`
	Word   *string           `json:"word,omitempty"`
	Config *Config           `json:"config,omitempty"`
}

type ListActionsInput struct {
	Fields      report.Fields
	Q           string
	Scope       string
	GroupsExact []string
	Code        string
	Name        string
	Group       string
	Word        string
	Page        *int32
	PageSize    *int32
}

type ListActionsResult struct {
	Items    []Action `json:"items"`
	Total    int64    `json:"t"`
	Page     int32    `json:"p"`
	PageSize int32    `json:"s"`
}

type CatalogSource interface {
	Current() localization.Catalog
	Select([]string) localization.Catalog
}

type Module struct {
	definitions      DefinitionCatalog
	catalogSource    CatalogSource
	nameLocalization NameLocalization
	groupStorage     GroupStorage
	administration   PermissionAdministration
	store            *db.Store
	limits           pagination.Limits
}

func New(store *db.Store, limits pagination.Limits, catalog CatalogSource) *Module {
	return &Module{catalogSource: catalog, store: store, limits: limits}
}

func (m *Module) Get(ctx context.Context, id int64) (*Action, error) {
	value, err := m.LookupByID(ctx, m.store.SQL(ctx), id)
	if err != nil {
		return nil, err
	}
	if err := m.enrichManageable(ctx, []*Action{value}); err != nil {
		return nil, err
	}
	return value, nil
}

func (m *Module) LookupByID(ctx context.Context, executor db.SQLExecutor, id int64) (*Action, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	return m.loadAction(ctx, executor, id)
}

const actionColumns = "id, created_at, updated_at, code, action_group, word, scope, config"

func (m *Module) loadAction(ctx context.Context, executor db.SQLExecutor, id int64) (*Action, error) {
	value, err := scan(executor.QueryRow(ctx, "SELECT "+actionColumns+" FROM t_action WHERE id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err == nil {
		catalog := m.catalogSource.Current()
		value.deriveDisplay(catalog)
		value.localizeName(catalog, i18n.Locale(ctx, ""))
		value.loadNames(catalog)
	}
	return value, err
}

func (m *Module) Create(ctx context.Context, input CreateActionInput) (*Action, error) {
	input.Word = strings.TrimSpace(input.Word)
	input.Group = strings.TrimSpace(input.Group)
	if input.Group == "" {
		input.Group = GroupForConfig(input.Word, input.Config)
	}
	if !validIdentity(input.Word, input.Group) || input.Config.Builtin != "" || len(input.Config.UI) > 0 || len(input.Config.Endpoints) > 0 {
		return nil, ErrInvalid
	}
	if err := input.Config.Validate(input.Word); err != nil {
		return nil, err
	}
	var value *Action
	var namesUpdated bool
	err := m.store.MutationTx(ctx, func(ctx context.Context) error {
		if err := authn.RequirePermissionOperation(ctx, m.administration, "action", "create"); err != nil {
			return err
		}
		if _, err := m.store.SQL(ctx).Exec(ctx, PermissionMutationLockSQL); err != nil {
			return err
		}
		catalog, err := m.requireRegisteredDefinition(ctx, input.Word, input.Group, input.Config)
		if err != nil {
			return err
		}
		if err := resolveStoredConfig(catalog, input.Word, &input.Config); err != nil {
			return err
		}
		if err := m.requireActionDefinitionAllowed(ctx, "", nil, input.Word, &input.Config, catalog); err != nil {
			return err
		}
		if err := m.guardEnabledDefaultGroupMutation(ctx, catalog, input.Group, input.Word, input.Config); err != nil {
			return err
		}
		if input.Config.PermissionScope == "*" {
			if err := authn.RequireCatalogAdministration(ctx, m.administration); err != nil {
				return err
			}
		}
		if err := m.checkNewDefinition(ctx, catalog, input.Word, input.Config); err != nil {
			return err
		}

		encoded, err := marshalStoredConfig(input.Config)
		if err != nil {
			return err
		}
		var id int64
		if err := m.store.SQL(ctx).QueryRow(ctx, `SELECT nextval('t_action_id_seq')`).Scan(&id); err != nil {
			return err
		}
		inserted := false
		for range 5 {
			actionCode, err := code.Generate()
			if err != nil {
				return err
			}
			result, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_action (id, code, action_group, word, config) VALUES ($1,$2,$3,$4,$5) ON CONFLICT ON CONSTRAINT uk_action_code DO NOTHING`, id, actionCode, input.Group, input.Word, string(encoded))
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
			return errors.New("generate unique action code")
		}
		namesUpdated, err = m.writeNames(ctx, "", input.Word, input.Names)
		if err != nil {
			return err
		}
		value, err = m.loadAction(ctx, m.store.SQL(ctx), id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("create action: %w", err)
	}
	m.refreshNames(ctx, namesUpdated, value)
	return value, nil
}

func (m *Module) Update(ctx context.Context, id int64, input UpdateActionInput) (*Action, error) {
	if id <= 0 || allNil(input) {
		return nil, ErrInvalid
	}
	if input.Word != nil && !ValidWord(strings.TrimSpace(*input.Word)) {
		return nil, ErrInvalid
	}
	var value *Action
	var namesUpdated bool
	err := m.store.MutationTx(ctx, func(ctx context.Context) error {
		if err := authn.RequirePermissionOperation(ctx, m.administration, "action", "update"); err != nil {
			return err
		}
		if m.administration == nil {
			if _, err := m.store.SQL(ctx).Exec(ctx, PermissionMutationLockSQL); err != nil {
				return err
			}
		}
		current, err := scan(m.store.SQL(ctx).QueryRow(ctx, "SELECT "+actionColumns+" FROM t_action WHERE id = $1 FOR UPDATE", id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current.Config.Builtin == "default" || current.Config.PermissionScope == "*" {
			if err := authn.RequireCatalogAdministration(ctx, m.administration); err != nil {
				return err
			}
		}
		word, group, config := current.Word, current.Group, current.Config
		if input.Word != nil {
			word = strings.TrimSpace(*input.Word)
		}
		if input.Config != nil {
			config = *input.Config
		}
		if input.Group != nil {
			group = strings.TrimSpace(*input.Group)
		}
		if !validIdentity(word, group) || config.Builtin != current.Config.Builtin {
			return ErrInvalid
		}
		catalog, err := m.requireRegisteredDefinition(ctx, word, group, config)
		if err != nil {
			return err
		}
		if err := config.Validate(word); err != nil {
			return err
		}
		if err := resolveStoredConfig(catalog, word, &config); err != nil {
			return err
		}
		if err := m.requireActionDefinitionAllowed(ctx, current.Word, &current.Config, word, &config, catalog); err != nil {
			return err
		}
		if group != current.Group || input.Config != nil {
			if err := m.guardEnabledDefaultGroupMutation(ctx, catalog, group, word, config); err != nil {
				return err
			}
		}
		if config.PermissionScope == "*" {
			if err := authn.RequireCatalogAdministration(ctx, m.administration); err != nil {
				return err
			}
		}
		if config.Builtin == "" {
			if err := m.checkUpdatedDefinition(ctx, catalog, id, word, config); err != nil {
				return err
			}
		}

		encoded, err := marshalStoredConfig(config)
		if err != nil {
			return err
		}
		if _, err = m.store.SQL(ctx).Exec(ctx, `UPDATE t_action SET action_group=$1, word=$2, config=$3, updated_at=`+db.NowMSExpr+` WHERE id=$4`, group, word, string(encoded), id); err != nil {
			return mapWriteError(err)
		}
		namesUpdated, err = m.writeNames(ctx, current.Word, word, input.Names)
		if err != nil {
			return err
		}
		value, err = m.loadAction(ctx, m.store.SQL(ctx), id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("update action: %w", err)
	}
	m.refreshNames(ctx, namesUpdated, value)
	return value, nil
}

const deleteActionsSQL = `WITH locked AS (SELECT id FROM t_action WHERE id = ANY($1) ORDER BY id FOR UPDATE) DELETE FROM t_action WHERE id IN (SELECT id FROM locked) RETURNING word`

func (m *Module) Delete(ctx context.Context, ids ...int64) error {
	ids, err := normalizeIDs(ids)
	if err != nil {
		return err
	}

	var namesUpdated bool
	operation := func(ctx context.Context) error {
		if err := authn.RequirePermissionOperation(ctx, m.administration, "action", "delete"); err != nil {
			return err
		}
		if m.administration == nil && m.nameLocalization != nil {
			if _, err := m.store.SQL(ctx).Exec(ctx, PermissionMutationLockSQL); err != nil {
				return fmt.Errorf("lock action deletion: %w", err)
			}
		}
		if m.administration != nil {
			delPolicy, ok := m.administration.(actionDeletePolicy)
			if !ok {
				return authn.ErrPermissionAdministrationRequired
			}
			var catalog localization.Catalog
			if m.definitions != nil {
				var catErr error
				catalog, catErr = m.definitions.ActionCatalog(ctx)
				if catErr != nil {
					return catErr
				}
			} else if m.catalogSource != nil {
				catalog = m.catalogSource.Current()
			}
			if err := delPolicy.RequireActionDeleteAllowed(ctx, ids, catalog); err != nil {
				return err
			}
		}
		rows, err := m.store.SQL(ctx).Query(ctx, deleteActionsSQL, ids)
		if err != nil {
			return fmt.Errorf("delete action: %w", err)
		}
		words := make([]string, 0, len(ids))
		for rows.Next() {
			var word string
			if err := rows.Scan(&word); err != nil {
				rows.Close()
				return fmt.Errorf("delete action: %w", err)
			}
			words = append(words, word)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("delete action: %w", err)
		}
		if len(words) == 0 {
			return ErrNotFound
		}
		namesUpdated, err = m.deleteNames(ctx, words)
		if err != nil {
			return fmt.Errorf("delete action names: %w", err)
		}
		return nil
	}
	if m.administration != nil || m.nameLocalization != nil || db.HasMutationRecorder(ctx) {
		err = m.store.MutationTx(ctx, operation)
	} else {
		err = operation(ctx)
	}
	if err != nil {
		return err
	}
	if namesUpdated {
		m.nameLocalization.RefreshActionNames(ctx)
	}
	return nil
}

func (m *Module) List(ctx context.Context, input ListActionsInput) (*ListActionsResult, error) {
	if err := input.Fields.Validate(listFields...); err != nil {
		return nil, err
	}
	for _, text := range []string{input.Q, input.Scope, input.Code, input.Name, input.Group, input.Word} {
		if strings.ContainsRune(text, 0) {
			return nil, ErrInvalid
		}
	}
	for _, group := range input.GroupsExact {
		if strings.ContainsRune(group, 0) {
			return nil, ErrInvalid
		}
	}
	page, size, inRange := m.limits.Normalize(input.Page, input.PageSize)
	value := &ListActionsResult{Items: make([]Action, 0), Page: page, PageSize: size}
	if !inRange {
		return value, nil
	}
	needsConfig := input.Fields.Has("config")
	needsNames := input.Fields.Has("name") || strings.TrimSpace(input.Q) != "" || strings.TrimSpace(input.Name) != ""
	needsGroups := strings.TrimSpace(input.Group) != ""
	var catalog localization.Catalog
	var labels actionNameLabels
	var filterLabels, groupLabels map[string]string
	if needsConfig || needsNames || needsGroups {
		selected := report.Fields{}
		if needsConfig {
			selected = append(selected, "resource_catalog")
		}
		if needsNames || needsGroups {
			selected = append(selected, "messages", "default_locale")
		}
		catalog = m.catalogSource.Select(selected)
	}
	if needsNames {
		labels = newActionNameLabels(catalog, i18n.Locale(ctx, ""))
	}
	if needsGroups {
		groupLabels = catalog.Labels(i18n.Locale(ctx, ""), "groups")
	}
	if strings.TrimSpace(input.Q) != "" || strings.TrimSpace(input.Name) != "" {
		var err error
		filterLabels, err = m.nameFilterLabels(ctx, m.store.SQL(ctx), input, labels, groupLabels)
		if err != nil {
			return nil, fmt.Errorf("load action filter names: %w", err)
		}
	}
	where, args := actionFilters(input, filterLabels, groupLabels)
	if err := m.store.SQL(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM t_action"+where, args...).Scan(&value.Total); err != nil {
		return nil, fmt.Errorf("count actions: %w", err)
	}
	offset := int64(page-1) * int64(size)
	if offset >= value.Total {
		return value, nil
	}
	if input.Fields != nil {
		selectedArgs := append(args, size, offset)
		items, err := report.ReadRecords(ctx, m.store.SQL(ctx), input.Fields, listProjection, " FROM t_action"+where+" ORDER BY id DESC LIMIT $"+strconv.Itoa(len(selectedArgs)-1)+" OFFSET $"+strconv.Itoa(len(selectedArgs)), selectedArgs...)
		if err == nil {
			for index := range items {
				if input.Fields.Has("config") {
					items[index].deriveDisplay(catalog)
				}
				if input.Fields.Has("name") {
					items[index].Name = labels.name(items[index].Word, items[index].Config)
				}
			}
			if input.Fields.Has("manageable") {
				err = m.enrichManageableSlice(ctx, items)
			}
		}
		value.Items = items
		return value, err
	}
	args = append(args, size, offset)
	query := "SELECT " + actionColumns + " FROM t_action" + where +
		" ORDER BY id DESC LIMIT $" + strconv.Itoa(len(args)-1) + " OFFSET $" + strconv.Itoa(len(args))
	rows, err := m.store.SQL(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list actions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		item.deriveDisplay(catalog)
		item.Name = labels.name(item.Word, item.Config)
		value.Items = append(value.Items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list actions: %w", err)
	}
	if err := m.enrichManageableSlice(ctx, value.Items); err != nil {
		return nil, err
	}
	return value, nil
}

type scanner interface{ Scan(...any) error }

func scan(row scanner) (*Action, error) {
	var value Action
	if err := row.Scan(&value.ID, &value.CreatedAt, &value.UpdatedAt, &value.Code, &value.Group, &value.Word, &value.Scope, &value.Config); err != nil {
		return nil, fmt.Errorf("scan action: %w", err)
	}
	return &value, nil
}

func (value *Action) deriveDisplay(catalog localization.Catalog) {
	resolved, err := ResolveConfig(catalog, value.Word, value.Config)
	if err != nil {
		resolved = value.Config
		resolved.UI, resolved.Endpoints = []UIBinding{}, []Endpoint{}
	}
	value.Config = resolved
	value.Name = value.Word
}

func (m *Module) Lookup(ctx context.Context, executor db.SQLExecutor, codes []string) ([]Action, error) {
	codes = NormalizeCodes(codes)
	result := make([]Action, 0, len(codes))
	if len(codes) == 0 {
		return result, nil
	}
	rows, err := executor.Query(ctx, "SELECT "+actionColumns+" FROM t_action WHERE code = ANY($1)", codes)
	if err != nil {
		return nil, fmt.Errorf("lookup actions: %w", err)
	}
	defer rows.Close()
	catalog := m.catalogSource.Current()
	labels := newActionNameLabels(catalog, i18n.Locale(ctx, ""))
	byCode := make(map[string]Action, len(codes))
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		item.deriveDisplay(catalog)
		item.Name = labels.name(item.Word, item.Config)
		byCode[item.Code] = *item
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lookup actions: %w", err)
	}
	for _, code := range codes {
		if item, ok := byCode[code]; ok {
			result = append(result, item)
		}
	}
	return result, nil
}

func (m *Module) ValidateCodes(ctx context.Context, executor db.SQLExecutor, codes []string) ([]string, error) {
	codes = NormalizeCodes(codes)
	if len(codes) == 0 {
		return codes, nil
	}
	var count int64
	if err := executor.QueryRow(ctx, `SELECT COUNT(*) FROM t_action WHERE code = ANY($1)`, codes).Scan(&count); err != nil {
		return nil, fmt.Errorf("validate action codes: %w", err)
	}
	if count != int64(len(codes)) {
		return nil, ErrNotFound
	}
	return codes, nil
}

func NormalizeCodes(codes []string) []string {
	result := make([]string, 0, len(codes))
	seen := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		result = append(result, code)
	}
	return result
}

func actionFilters(input ListActionsInput, labels, groupLabels map[string]string) (string, []any) {
	parts := make([]string, 0, 7)
	args := make([]any, 0, 7)
	if strings.TrimSpace(input.Q) != "" {
		args = append(args, like(input.Q))
		clause := "LOWER(word) LIKE LOWER($1) ESCAPE '!' OR LOWER(code) LIKE LOWER($1) ESCAPE '!'"
		if matched := matchingLabelWords(labels, input.Q); len(matched) > 0 {
			args = append(args, matched)
			clause += " OR word = ANY($" + strconv.Itoa(len(args)) + ")"
		}
		parts = append(parts, "("+clause+")")
	}
	code := strings.TrimSpace(input.Code)
	if code != "" {
		if strings.Contains(code, ",") {
			args = append(args, NormalizeCodes(strings.Split(code, ",")))
			parts = append(parts, "code = ANY($"+strconv.Itoa(len(args))+")")
		} else {
			args = append(args, like(code))
			parts = append(parts, "LOWER(code) LIKE LOWER($"+strconv.Itoa(len(args))+") ESCAPE '!'")
		}
	}
	if strings.TrimSpace(input.Name) != "" {
		args = append(args, like(input.Name))
		clause := "LOWER(word) LIKE LOWER($" + strconv.Itoa(len(args)) + ") ESCAPE '!'"
		known := make([]string, 0, len(labels))
		for word := range labels {
			known = append(known, word)
		}
		sort.Strings(known)
		if len(known) > 0 {
			args = append(args, known)
			clause = "(" + clause + " AND NOT (word = ANY($" + strconv.Itoa(len(args)) + ")))"
		}
		if matched := matchingLabelWords(labels, input.Name); len(matched) > 0 {
			args = append(args, matched)
			clause += " OR word = ANY($" + strconv.Itoa(len(args)) + ")"
		}
		parts = append(parts, "("+clause+")")
	}
	fields := []struct {
		column, value string
		multiple      bool
	}{
		{"action_group", input.Group, true}, {"word", input.Word, true},
	}
	for _, field := range fields {
		if strings.TrimSpace(field.value) == "" {
			continue
		}
		if field.multiple {
			addMultiLikeFilter(&parts, &args, field.column, field.value)
			if field.column == "action_group" {
				matched := []string{}
				for _, keyword := range splitFilterValues(field.value) {
					matched = append(matched, matchingLabelWords(groupLabels, keyword)...)
				}
				matched = NormalizeCodes(matched)
				if len(matched) > 0 {
					args = append(args, matched)
					parts[len(parts)-1] = "(" + parts[len(parts)-1] + " OR action_group = ANY($" + strconv.Itoa(len(args)) + "))"
				}
			}
			continue
		}
		args = append(args, like(field.value))
		parts = append(parts, "LOWER("+field.column+") LIKE LOWER($"+strconv.Itoa(len(args))+") ESCAPE '!'")
	}
	if input.Scope != "" {
		args = append(args, input.Scope)
		parts = append(parts, "scope = $"+strconv.Itoa(len(args)))
	}
	if len(input.GroupsExact) > 0 {
		args = append(args, input.GroupsExact)
		param := strconv.Itoa(len(args))
		if input.Scope == "" {
			parts = append(parts, "scope = ANY(ARRAY(SELECT DISTINCT SPLIT_PART(g, ':', 1) FROM UNNEST($"+param+"::text[]) AS g)) AND action_group = ANY($"+param+")")
		} else {
			parts = append(parts, "action_group = ANY($"+param+")")
		}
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

func allNil(input UpdateActionInput) bool {
	return input.Group == nil && input.Word == nil && input.Config == nil && input.Names == nil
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
		if target.Code == "23505" {
			return ErrConflict
		}
		if target.Code == "23514" || target.Code == "23503" {
			return ErrInvalid
		}
	}
	return err
}

func matchingLabelWords(labels map[string]string, keyword string) []string {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	matched := []string{}
	for word, label := range labels {
		if strings.Contains(strings.ToLower(label), keyword) {
			matched = append(matched, word)
		}
	}
	sort.Strings(matched)
	return matched
}

type PermissionAdministration interface {
	RequireAllPermissions(context.Context) error
}

func (m *Module) SetPermissionAdministration(policy PermissionAdministration) {
	m.administration = policy
}

type actionDefinitionPolicy interface {
	RequireActionDefinitionAllowed(context.Context, string, *Config, string, *Config, localization.Catalog) error
}

type actionDeletePolicy interface {
	RequireActionDeleteAllowed(context.Context, []int64, localization.Catalog) error
}

func (m *Module) requireActionDefinitionAllowed(ctx context.Context, existingWord string, existingConfig *Config, nextWord string, nextConfig *Config, catalog localization.Catalog) error {
	if m.administration == nil {
		return nil
	}
	policy, ok := m.administration.(actionDefinitionPolicy)
	if !ok {
		return authn.ErrPermissionAdministrationRequired
	}
	return policy.RequireActionDefinitionAllowed(ctx, existingWord, existingConfig, nextWord, nextConfig, catalog)
}

func (m *Module) guardEnabledDefaultGroupMutation(ctx context.Context, catalog localization.Catalog, group, word string, cfg Config) error {
	if !catalog.GroupDefaults[group] {
		return nil
	}
	scope, _, _ := strings.Cut(word, ":")
	resolved, err := ResolveConfig(catalog, word, cfg, report.Fields{"ui", "http"})
	if err != nil {
		return err
	}
	if resolved.PermissionScope == "*" {
		return ErrInvalid
	}
	for _, ui := range resolved.UI {
		for _, btn := range ui.ButtonKeys {
			if btn == scope+":btn:system:developer:publish" {
				return ErrInvalid
			}
		}
	}
	for _, ep := range resolved.Endpoints {
		if ep.Protocol == "http" && ep.Method == "PATCH" && strings.TrimSuffix(strings.TrimSpace(ep.Path), "/") == "/metadata" {
			return ErrInvalid
		}
	}
	if m.administration != nil {
		if err := authn.RequireScopeCatalogAdministration(ctx, m.administration, []string{scope}); err != nil {
			return err
		}
	}
	return nil
}
