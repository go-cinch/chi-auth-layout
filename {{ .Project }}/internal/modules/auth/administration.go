package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func (m *Module) syncCatalog(ctx context.Context) error {
	if m.catalogRefresher == nil {
		return nil
	}
	return m.catalogRefresher.RefreshCoreCatalogIfStale(ctx)
}

// The transaction lock serializes changes which can affect a caller's current
// grants. Read committed checks happen after the lock, so a queued mutation
// cannot use a grant removed by the preceding transaction.
func (m *Module) LockPermissionMutation(ctx context.Context) error {
	identity, ok := authn.FromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return authn.ErrPermissionAdministrationRequired
	}
	if _, err := m.store.SQL(ctx).Exec(ctx, action.PermissionMutationLockSQL); err != nil {
		return fmt.Errorf("lock permission mutation: %w", err)
	}
	return nil
}

func (m *Module) RequireAllPermissions(ctx context.Context) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	if err := m.syncCatalog(ctx); err != nil {
		return err
	}
	identity, _ := authn.FromContext(ctx)
	permission, err := m.permissionsFor(ctx, identity.UserID, authn.PermissionScope(ctx), report.Fields{"http"})
	if err != nil {
		return err
	}
	if permission.PermissionScope != "*" {
		return authn.ErrPermissionAdministrationRequired
	}
	return nil
}

func (m *Module) RequirePermissionEndpoint(ctx context.Context, method, path string) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	if err := m.syncCatalog(ctx); err != nil {
		return err
	}
	_, allowed, err := m.CheckPermission(ctx, PermissionTarget{Method: method, Path: path})
	if err != nil {
		return err
	}
	if !allowed {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (m *Module) RequireCatalogAdministration(ctx context.Context) error {
	return m.RequireScopeCatalogAdministration(ctx, []string{authn.PermissionScope(ctx)})
}

func (m *Module) RequireScopeCatalogAdministration(ctx context.Context, scopes []string) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	if err := m.syncCatalog(ctx); err != nil {
		return err
	}
	identity, _ := authn.FromContext(ctx)
	targets := scopes
	if len(targets) == 0 {
		targets = []string{authn.PermissionScope(ctx)}
	}
	// An administrator with wildcard (*) in the admin scope is super and may
	// administer any scope, including newly created scopes. Wildcard grants in
	// non-admin scopes never confer administration over admin or other scopes.
	adminPerm, err := m.permissionsFor(ctx, identity.UserID, authn.DefaultPermissionScope, report.Fields{"btn"})
	if err != nil {
		return err
	}
	if adminPerm.PermissionScope == "*" {
		return nil
	}
	seen := make(map[string]struct{}, len(targets))
	for _, scope := range targets {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			scope = authn.DefaultPermissionScope
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		permission := adminPerm
		if scope != authn.DefaultPermissionScope {
			permission, err = m.permissionsFor(ctx, identity.UserID, scope, report.Fields{"btn"})
			if err != nil {
				return err
			}
		}
		if permission.PermissionScope != "*" && !permission.buttonGrants[scope+":btn:system:developer:publish"] {
			return authn.ErrPermissionAdministrationRequired
		}
	}
	return nil
}

// RequirePermissionOperation rechecks the selected CRUD binding and its concrete
// HTTP resource after taking the transaction lock. Directory references are
// expanded into those bindings when the action is saved, never on authorization.
func (m *Module) RequirePermissionOperation(ctx context.Context, resource, operation string) error {
	method, path, valid := permissionOperationTarget(resource, operation)
	if !valid {
		return authn.ErrPermissionGrantRequired
	}
	identity, ok := authn.FromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return authn.ErrPermissionAdministrationRequired
	}
	if operation != "read" {
		if err := m.LockPermissionMutation(ctx); err != nil {
			return err
		}
	}
	if err := m.syncCatalog(ctx); err != nil {
		return err
	}
	scope := authn.PermissionScope(ctx)
	catalog := m.catalogSource.Select([]string{"resource_catalog"})
	permission, err := m.permissionsFromCatalog(ctx, identity.UserID, scope, report.Fields{"http"}, catalog, operation)
	if err != nil {
		return err
	}
	if permission.PermissionScope == "*" {
		if m.allowsTarget(permission, PermissionTarget{Method: method, Path: path}, scope, catalog.ResourceCatalog) {
			return nil
		}
		return authn.ErrPermissionGrantRequired
	}
	for _, endpoint := range permission.endpoints {
		if endpoint.Protocol == "http" && endpoint.Method == method && canonicalRoute(endpoint.Path) == canonicalRoute(path) {
			return nil
		}
	}
	return authn.ErrPermissionGrantRequired
}

// Edit and registration review share a PATCH route. Check the selected control
// and its update endpoint together, under the same permission mutation lock.
func (m *Module) RequireUserEditControl(ctx context.Context, control string) error {
	return m.requirePatchControl(ctx, "user", "update", control, "/user/{id}")
}

// Edit, add-members and remove-members share PATCH /user-group/{id}.
func (m *Module) RequireUserGroupEditControl(ctx context.Context, control string) error {
	switch control {
	case "edit", "add-members", "remove-members":
		return m.requirePatchControl(ctx, "user-group", "update", control, "/user-group/{id}")
	default:
		return authn.ErrPermissionGrantRequired
	}
}

// Group creation, editing and deletion share a narrow endpoint. The selected
// feature must grant both the corresponding button and the concrete route.
func (m *Module) RequireActionGroupControlInScopes(ctx context.Context, control string, scopes []string) error {
	operation, path := "", "/action/group"
	switch control {
	case "create-group":
		operation = "create"
	case "edit-group":
		operation = "update"
	case "delete-group":
		operation = "delete"
	case "reorder-groups":
		operation, path = "update", "/action/group/order"
	default:
		return authn.ErrPermissionGrantRequired
	}
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	if err := m.syncCatalog(ctx); err != nil {
		return err
	}
	identity, _ := authn.FromContext(ctx)
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	adminPerm, err := m.permissionsFromCatalog(ctx, identity.UserID, authn.DefaultPermissionScope, report.Fields{"http", "btn"}, catalog, operation)
	if err != nil {
		return err
	}
	if adminPerm.PermissionScope == "*" && m.allowsTarget(adminPerm, PermissionTarget{Method: http.MethodPatch, Path: path}, authn.DefaultPermissionScope, catalog.ResourceCatalog) {
		return nil
	}
	if len(scopes) == 0 {
		scopes = []string{authn.PermissionScope(ctx)}
	}
	seen := make(map[string]struct{}, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			scope = authn.DefaultPermissionScope
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		permission := adminPerm
		if scope != authn.DefaultPermissionScope {
			permission, err = m.permissionsFromCatalog(ctx, identity.UserID, scope, report.Fields{"http", "btn"}, catalog, operation)
			if err != nil {
				return err
			}
		}
		if !m.allowsPatchControl(permission, "action", control, path, scope, catalog.ResourceCatalog) {
			return authn.ErrPermissionGrantRequired
		}
	}
	return nil
}

func (m *Module) requirePatchControl(ctx context.Context, resource, operation, control, path string) error {
	return m.requirePatchControlInScope(ctx, resource, operation, control, path, authn.PermissionScope(ctx))
}

func (m *Module) requirePatchControlInScope(ctx context.Context, resource, operation, control, path, scope string) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	if err := m.syncCatalog(ctx); err != nil {
		return err
	}
	identity, _ := authn.FromContext(ctx)
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	permission, err := m.permissionsFromCatalog(ctx, identity.UserID, scope, report.Fields{"http", "btn"}, catalog, operation)
	if err != nil {
		return err
	}
	if m.allowsPatchControl(permission, resource, control, path, scope, catalog.ResourceCatalog) {
		return nil
	}
	return authn.ErrPermissionGrantRequired
}

func (m *Module) allowsPatchControl(permission Permission, resource, control, path, scope string, catalog localization.ResourceCatalog) bool {
	if permission.PermissionScope == "*" {
		return m.allowsTarget(permission, PermissionTarget{Method: http.MethodPatch, Path: path}, scope, catalog)
	}
	if permission.buttonGrants[scope+":btn:system:"+resource+":"+control] {
		for _, endpoint := range permission.endpoints {
			if endpoint.Protocol == "http" && endpoint.Method == http.MethodPatch && canonicalRoute(endpoint.Path) == canonicalRoute(path) {
				return true
			}
		}
	}
	return false
}

type actionGrantRow struct {
	id     int64
	scope  string
	word   string
	config action.Config
}

type grantSet struct {
	scopes    map[string]struct{}
	wildcard  map[string]bool
	endpoints map[string]map[action.Endpoint]bool
	buttons   map[string]map[string]bool
	menus     map[string]map[string]bool
}

func newGrantSet() grantSet {
	return grantSet{
		scopes:    make(map[string]struct{}),
		wildcard:  make(map[string]bool),
		endpoints: make(map[string]map[action.Endpoint]bool),
		buttons:   make(map[string]map[string]bool),
		menus:     make(map[string]map[string]bool),
	}
}

func (g *grantSet) addResolved(scope string, cfg action.Config) {
	if scope == "" {
		return
	}
	g.scopes[scope] = struct{}{}
	if cfg.PermissionScope == "*" {
		g.wildcard[scope] = true
	}
	if len(cfg.Endpoints) > 0 {
		set := g.endpoints[scope]
		if set == nil {
			set = make(map[action.Endpoint]bool, len(cfg.Endpoints))
			g.endpoints[scope] = set
		}
		for _, ep := range cfg.Endpoints {
			set[ep] = true
		}
	}
	for _, ui := range cfg.UI {
		if ui.PageEntry && ui.MenuKey != "" {
			set := g.menus[scope]
			if set == nil {
				set = make(map[string]bool)
				g.menus[scope] = set
			}
			set[ui.MenuKey] = true
		}
		if len(ui.ButtonKeys) == 0 {
			continue
		}
		set := g.buttons[scope]
		if set == nil {
			set = make(map[string]bool, len(ui.ButtonKeys))
			g.buttons[scope] = set
		}
		for _, btn := range ui.ButtonKeys {
			set[btn] = true
		}
	}
}

// Holding wildcard (*) in the default admin scope grants super-admin
// administration across all scopes. Non-admin wildcards stay scope-local.
func (g grantSet) isSuper() bool {
	return g.wildcard[authn.DefaultPermissionScope]
}

func (g grantSet) hasCatalogAdmin(scope string) bool {
	return g.isSuper() || g.wildcard[scope] || g.buttons[scope][scope+":btn:system:developer:publish"]
}

func (g grantSet) dominates(required grantSet) bool {
	if g.isSuper() {
		return true
	}
	for scope := range required.scopes {
		if !g.dominatesScope(required, scope) {
			return false
		}
	}
	return true
}

func (g grantSet) dominatesScope(required grantSet, scope string) bool {
	if g.isSuper() || g.wildcard[scope] {
		return true
	}
	if required.wildcard[scope] {
		return false
	}
	callerEndpoints := g.endpoints[scope]
	for ep := range required.endpoints[scope] {
		if !callerEndpoints[ep] {
			return false
		}
	}
	callerButtons := g.buttons[scope]
	for btn := range required.buttons[scope] {
		if !callerButtons[btn] {
			return false
		}
	}
	callerMenus := g.menus[scope]
	for menu := range required.menus[scope] {
		if !callerMenus[menu] {
			return false
		}
	}
	return true
}

func isReservedCatalogAction(scope string, cfg action.Config) bool {
	if cfg.PermissionScope == "*" || cfg.Builtin == "default" {
		return true
	}
	for _, ui := range cfg.UI {
		for _, btn := range ui.ButtonKeys {
			if btn == scope+":btn:system:developer:publish" {
				return true
			}
		}
	}
	for _, ep := range cfg.Endpoints {
		if ep.Protocol == "http" && ep.Method == http.MethodPatch && canonicalRoute(ep.Path) == "/metadata" {
			return true
		}
	}
	return false
}

func buildGrantSet(catalog localization.Catalog, rows []actionGrantRow) (grantSet, error) {
	grants := newGrantSet()
	fields := report.Fields{"ui", "http", "grpc"}
	for _, row := range rows {
		if !action.ValidWord(row.word) {
			return grantSet{}, fmt.Errorf("invalid action catalog word")
		}
		scope := row.scope
		if scope == "" {
			scope, _, _ = strings.Cut(row.word, ":")
		}
		resolved, err := action.ResolveConfig(catalog, row.word, row.config, fields)
		if err != nil {
			return grantSet{}, fmt.Errorf("resolve action grant: %w", err)
		}
		grants.addResolved(scope, resolved)
	}
	return grants, nil
}

func (m *Module) loadUserActionRows(ctx context.Context, userID int64) ([]actionGrantRow, error) {
	const query = `WITH assigned AS (
	SELECT ua.action_id
	FROM t_user_action_relation AS ua
	WHERE ua.user_id = $1
	UNION
	SELECT ra.action_id
	FROM t_user AS u
	JOIN t_role_action_relation AS ra ON ra.role_id = u.role_id
	WHERE u.id = $1
	UNION
	SELECT ga.action_id
	FROM t_user_user_group_relation AS relation
	JOIN t_user_group_action_relation AS ga ON ga.user_group_id = relation.user_group_id
	WHERE relation.user_id = $1
)
SELECT catalog.id, catalog.scope, catalog.word, catalog.config
FROM t_action AS catalog
JOIN assigned ON assigned.action_id = catalog.id
ORDER BY catalog.id`
	return m.queryActionGrantRows(ctx, query, userID)
}

func (m *Module) loadUsersActionRows(ctx context.Context, userIDs []int64) ([]actionGrantRow, error) {
	const query = `WITH assigned AS (
	SELECT ua.action_id
	FROM t_user_action_relation AS ua
	WHERE ua.user_id = ANY($1)
	UNION
	SELECT ra.action_id
	FROM t_user AS u
	JOIN t_role_action_relation AS ra ON ra.role_id = u.role_id
	WHERE u.id = ANY($1)
	UNION
	SELECT ga.action_id
	FROM t_user_user_group_relation AS relation
	JOIN t_user_group_action_relation AS ga ON ga.user_group_id = relation.user_group_id
	WHERE relation.user_id = ANY($1)
)
SELECT catalog.id, catalog.scope, catalog.word, catalog.config
FROM t_action AS catalog
JOIN assigned ON assigned.action_id = catalog.id
ORDER BY catalog.id`
	return m.queryActionGrantRows(ctx, query, userIDs)
}

func (m *Module) loadActionRowsByCodes(ctx context.Context, codes []string) ([]actionGrantRow, error) {
	return m.queryActionGrantRows(ctx, `SELECT id, scope, word, config FROM t_action WHERE code = ANY($1) ORDER BY id`, codes)
}

func (m *Module) loadActionRowsByIDs(ctx context.Context, ids []int64) ([]actionGrantRow, error) {
	return m.queryActionGrantRows(ctx, `SELECT id, scope, word, config FROM t_action WHERE id = ANY($1) ORDER BY id`, ids)
}

func (m *Module) loadRoleActionRows(ctx context.Context, roleIDs []int64) ([]actionGrantRow, error) {
	const query = `SELECT DISTINCT catalog.id, catalog.scope, catalog.word, catalog.config
FROM t_role_action_relation AS ra
JOIN t_action AS catalog ON catalog.id = ra.action_id
WHERE ra.role_id = ANY($1)
ORDER BY catalog.id`
	return m.queryActionGrantRows(ctx, query, roleIDs)
}

func (m *Module) loadUserGroupActionRows(ctx context.Context, groupIDs []int64) ([]actionGrantRow, error) {
	const query = `SELECT DISTINCT catalog.id, catalog.scope, catalog.word, catalog.config
FROM t_user_group_action_relation AS ga
JOIN t_action AS catalog ON catalog.id = ga.action_id
WHERE ga.user_group_id = ANY($1)
ORDER BY catalog.id`
	return m.queryActionGrantRows(ctx, query, groupIDs)
}

func (m *Module) queryActionGrantRows(ctx context.Context, query string, args ...any) ([]actionGrantRow, error) {
	rows, err := m.store.SQL(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]actionGrantRow, 0)
	for rows.Next() {
		var row actionGrantRow
		if err := rows.Scan(&row.id, &row.scope, &row.word, &row.config); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (m *Module) callerGrants(ctx context.Context, catalog localization.Catalog) (authn.Identity, grantSet, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return authn.Identity{}, grantSet{}, authn.ErrPermissionAdministrationRequired
	}
	rows, err := m.loadUserActionRows(ctx, identity.UserID)
	if err != nil {
		return authn.Identity{}, grantSet{}, err
	}
	grants, err := buildGrantSet(catalog, rows)
	return identity, grants, err
}

func (m *Module) requireRowsDominated(ctx context.Context, load func(context.Context) ([]actionGrantRow, error)) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	if err := m.syncCatalog(ctx); err != nil {
		return err
	}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return err
	}
	rows, err := load(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	target, err := buildGrantSet(catalog, rows)
	if err != nil {
		return err
	}
	if !caller.dominates(target) {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (m *Module) RequireActionCodesAllowed(ctx context.Context, codes []string) error {
	codes = action.NormalizeCodes(codes)
	if len(codes) == 0 {
		return nil
	}
	return m.requireRowsDominated(ctx, func(ctx context.Context) ([]actionGrantRow, error) {
		return m.loadActionRowsByCodes(ctx, codes)
	})
}

func (m *Module) RequireRoleAllowed(ctx context.Context, roleID int64) error {
	return m.RequireRolesAllowed(ctx, []int64{roleID})
}

func (m *Module) RequireRolesAllowed(ctx context.Context, roleIDs []int64) error {
	if len(roleIDs) == 0 {
		return nil
	}
	return m.requireRowsDominated(ctx, func(ctx context.Context) ([]actionGrantRow, error) {
		return m.loadRoleActionRows(ctx, roleIDs)
	})
}

func (m *Module) RequireUserAllowed(ctx context.Context, targetUserID int64) error {
	return m.RequireUsersAllowed(ctx, []int64{targetUserID})
}

func (m *Module) RequireUsersAllowed(ctx context.Context, targetUserIDs []int64) error {
	identity, ok := authn.FromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return authn.ErrPermissionAdministrationRequired
	}
	others := make([]int64, 0, len(targetUserIDs))
	for _, id := range targetUserIDs {
		if id > 0 && id != identity.UserID {
			others = append(others, id)
		}
	}
	if len(others) == 0 {
		return nil
	}
	return m.requireRowsDominated(ctx, func(ctx context.Context) ([]actionGrantRow, error) {
		return m.loadUsersActionRows(ctx, others)
	})
}

func (m *Module) RequireUserGroupAllowed(ctx context.Context, groupID int64) error {
	return m.RequireUserGroupsAllowed(ctx, []int64{groupID})
}

func (m *Module) RequireUserGroupsAllowed(ctx context.Context, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	return m.requireRowsDominated(ctx, func(ctx context.Context) ([]actionGrantRow, error) {
		return m.loadUserGroupActionRows(ctx, groupIDs)
	})
}

func (m *Module) RequireActionAssignmentAllowed(ctx context.Context, bindings []action.ResourceBinding, catalog localization.Catalog) error {
	if len(bindings) == 0 {
		return nil
	}
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return err
	}
	required := newGrantSet()
	fields := report.Fields{"ui", "http", "grpc"}
	for _, binding := range bindings {
		scope, _, _ := strings.Cut(binding.ResourceKey, ":")
		single := []action.ResourceBinding{binding}
		resolved, err := action.ResolveConfig(catalog, scope+":read:assigned:check", action.Config{Bindings: &single}, fields)
		if err != nil {
			return err
		}
		required.addResolved(scope, resolved)
	}
	if !caller.dominates(required) {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (m *Module) RequireActionDefinitionAllowed(ctx context.Context, existingWord string, existingConfig *action.Config, nextWord string, nextConfig *action.Config, catalog localization.Catalog) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return err
	}
	return requireActionDefinitionWithCaller(caller, existingWord, existingConfig, nextWord, nextConfig, catalog)
}

func requireActionDefinitionWithCaller(caller grantSet, existingWord string, existingConfig *action.Config, nextWord string, nextConfig *action.Config, catalog localization.Catalog) error {
	fields := report.Fields{"ui", "http", "grpc"}
	before := newGrantSet()
	after := newGrantSet()
	reservedScopes := make(map[string]bool)
	touchedScopes := make(map[string]struct{})
	if existingConfig != nil {
		scope, _, _ := strings.Cut(existingWord, ":")
		touchedScopes[scope] = struct{}{}
		resolved, err := action.ResolveConfig(catalog, existingWord, *existingConfig, fields)
		if err != nil {
			return err
		}
		before.addResolved(scope, resolved)
		if isReservedCatalogAction(scope, resolved) {
			reservedScopes[scope] = true
		}
	}
	if nextConfig != nil {
		scope, _, _ := strings.Cut(nextWord, ":")
		touchedScopes[scope] = struct{}{}
		resolved, err := action.ResolveConfig(catalog, nextWord, *nextConfig, fields)
		if err != nil {
			return err
		}
		after.addResolved(scope, resolved)
		if isReservedCatalogAction(scope, resolved) {
			reservedScopes[scope] = true
		}
	}
	for scope := range touchedScopes {
		// Only super admin or a wildcard holder in the scope may create, modify,
		// strip, or delete a wildcard (*) action definition.
		if before.wildcard[scope] || after.wildcard[scope] {
			if !caller.isSuper() && !caller.wildcard[scope] {
				return authn.ErrPermissionAdministrationRequired
			}
			continue
		}
		if reservedScopes[scope] && !caller.hasCatalogAdmin(scope) {
			return authn.ErrPermissionAdministrationRequired
		}
		if !caller.isSuper() {
			if _, hasScope := caller.scopes[scope]; !hasScope {
				return authn.ErrPermissionGrantRequired
			}
		}
		if !caller.dominatesScope(before, scope) || !caller.dominatesScope(after, scope) {
			return authn.ErrPermissionGrantRequired
		}
	}
	return nil
}

// RequireMetadataPublishAllowed enforces privilege boundaries on PATCH /metadata:
//   - Newly enabled default permission groups (including actions moved into an
//     enabled default group via group_renames) must never include wildcard (*) or
//     reserved catalog-admin actions, and must be dominated by the caller.
//   - Non-super callers cannot alter wildcard (permission_scope="*") resources
//     without holding wildcard in that scope, cannot bind HTTP/gRPC endpoints
//     outside their own grants or belonging exclusively to another scope, and
//     non-wildcard callers cannot hijack existing unheld buttons/page entries.
func (m *Module) RequireMetadataPublishAllowed(ctx context.Context, beforeCatalog, afterCatalog localization.Catalog, groupRenames, resourceRenames, featureRenames map[string]string) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	groupsToCheckSet := make(map[string]struct{})
	for group, enabled := range afterCatalog.GroupDefaults {
		if enabled && !beforeCatalog.GroupDefaults[group] {
			groupsToCheckSet[group] = struct{}{}
		}
	}
	for from, to := range groupRenames {
		if afterCatalog.GroupDefaults[to] && !beforeCatalog.GroupDefaults[from] {
			groupsToCheckSet[from] = struct{}{}
		}
	}
	rcChanged := !beforeCatalog.ResourceCatalog.Equal(afterCatalog.ResourceCatalog) || len(resourceRenames) > 0 || len(featureRenames) > 0
	if len(groupsToCheckSet) == 0 && !rcChanged {
		return nil
	}
	_, caller, err := m.callerGrants(ctx, beforeCatalog)
	if err != nil {
		return err
	}
	if len(groupsToCheckSet) > 0 {
		groupsToCheck := make([]string, 0, len(groupsToCheckSet))
		for group := range groupsToCheckSet {
			groupsToCheck = append(groupsToCheck, group)
		}
		sort.Strings(groupsToCheck)
		rows, err := m.queryActionGrantRows(ctx, `SELECT id, scope, word, config FROM t_action WHERE action_group = ANY($1) ORDER BY id`, groupsToCheck)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			fields := report.Fields{"ui", "http", "grpc"}
			groupGrants := newGrantSet()
			for _, row := range rows {
				scope := row.scope
				if scope == "" {
					scope, _, _ = strings.Cut(row.word, ":")
				}
				rowConfig := row.config
				if rcChanged {
					rawConfig, err := json.Marshal(rowConfig)
					if err != nil {
						return err
					}
					migrated, _, err := action.MigrateResourceConfig(beforeCatalog.ResourceCatalog, afterCatalog, row.word, rawConfig, resourceRenames, featureRenames)
					if err != nil {
						return err
					}
					var migratedConfig action.Config
					if err := json.Unmarshal(migrated, &migratedConfig); err != nil {
						return err
					}
					rowConfig = migratedConfig
				}
				resolved, err := action.ResolveConfig(afterCatalog, row.word, rowConfig, fields)
				if err != nil {
					return err
				}
				if resolved.PermissionScope == "*" || isReservedCatalogAction(scope, resolved) {
					return authn.ErrPermissionAdministrationRequired
				}
				groupGrants.addResolved(scope, resolved)
			}
			if !caller.dominates(groupGrants) {
				return authn.ErrPermissionGrantRequired
			}
		}
	}
	if !rcChanged || caller.isSuper() {
		return nil
	}
	return requireResourceCatalogPatchWithCaller(caller, beforeCatalog.ResourceCatalog, afterCatalog.ResourceCatalog, resourceRenames, featureRenames)
}

func invertStrictRenames[T any](renames map[string]string, previous, current map[string]T) (map[string]string, bool) {
	if len(renames) == 0 {
		return nil, true
	}
	inverse := make(map[string]string, len(renames))
	for from, to := range renames {
		_, existed := previous[from]
		_, oldStillExists := current[from]
		_, targetExisted := previous[to]
		_, targetExists := current[to]
		if !existed || oldStillExists || targetExisted || !targetExists || from == to || strings.Split(from, ":")[0] != strings.Split(to, ":")[0] {
			return nil, false
		}
		if _, dup := inverse[to]; dup {
			return nil, false
		}
		inverse[to] = from
	}
	return inverse, true
}

func requireResourceCatalogPatchWithCaller(caller grantSet, before, after localization.ResourceCatalog, resourceRenames, featureRenames map[string]string) error {
	prevResourceByNew, validResRenames := invertStrictRenames(resourceRenames, before.Resources, after.Resources)
	if !validResRenames {
		return authn.ErrPermissionGrantRequired
	}
	prevFeatureByNew, validFeatRenames := invertStrictRenames(featureRenames, before.Buttons, after.Buttons)
	if !validFeatRenames {
		return authn.ErrPermissionGrantRequired
	}

	// 1. Protect wildcard (permission_scope="*") resources from non-wildcard callers.
	wildcardChecked := make(map[string]struct{})
	checkWildcardResource := func(key string) error {
		if _, seen := wildcardChecked[key]; seen {
			return nil
		}
		wildcardChecked[key] = struct{}{}
		beforeNode, hadBefore := before.Resources[key]
		afterNode, hasAfter := after.Resources[key]
		if beforeNode.PermissionScope != "*" && afterNode.PermissionScope != "*" {
			return nil
		}
		if hadBefore == hasAfter && reflect.DeepEqual(beforeNode, afterNode) {
			return nil
		}
		scope, _, _ := strings.Cut(key, ":")
		if !caller.wildcard[scope] {
			return authn.ErrPermissionAdministrationRequired
		}
		return nil
	}
	for key := range before.Resources {
		if err := checkWildcardResource(key); err != nil {
			return err
		}
	}
	for key := range after.Resources {
		if err := checkWildcardResource(key); err != nil {
			return err
		}
	}

	// Build sets of existing buttons and page-entry menus in the before catalog.
	existingButtons := make(map[string]bool)
	existingEntries := make(map[string]bool)
	for _, feat := range before.Buttons {
		for _, btn := range feat.Btn {
			existingButtons[btn] = true
		}
		for _, entry := range feat.EntryKeys {
			existingEntries[entry] = true
		}
	}
	for _, node := range before.Resources {
		for entry := range node.Entries {
			existingEntries[entry] = true
		}
	}

	// 2. Check newly added HTTP/gRPC endpoints, buttons, and page entries on features.
	for btnKey, afterFeat := range after.Buttons {
		scope, _, _ := strings.Cut(btnKey, ":")
		beforeFeat, existed := before.Buttons[btnKey]
		if !existed {
			if oldKey, renamed := prevFeatureByNew[btnKey]; renamed {
				beforeFeat, existed = before.Buttons[oldKey]
			}
		}
		beforeHTTP := make(map[action.Endpoint]bool, len(beforeFeat.HTTP))
		beforeGRPC := make(map[string]bool, len(beforeFeat.GRPC))
		beforeBtns := make(map[string]bool, len(beforeFeat.Btn))
		beforeEntries := make(map[string]bool, len(beforeFeat.EntryKeys))
		if existed {
			for _, ep := range beforeFeat.HTTP {
				beforeHTTP[action.Endpoint{
					Protocol: "http",
					Method:   strings.ToUpper(strings.TrimSpace(ep.Method)),
					Path:     canonicalRoute(ep.Path),
				}] = true
			}
			for _, rpcPath := range beforeFeat.GRPC {
				beforeGRPC[normalizeRPCResource(rpcPath)] = true
			}
			for _, btn := range beforeFeat.Btn {
				beforeBtns[btn] = true
			}
			for _, entry := range beforeFeat.EntryKeys {
				beforeEntries[entry] = true
			}
		}

		for _, ep := range afterFeat.HTTP {
			method := strings.ToUpper(strings.TrimSpace(ep.Method))
			grant := action.Endpoint{Protocol: "http", Method: method, Path: canonicalRoute(ep.Path)}
			if beforeHTTP[grant] {
				continue
			}
			if caller.wildcard[scope] {
				if httpRouteExclusiveToOtherScope(before, scope, method, ep.Path) {
					return authn.ErrPermissionGrantRequired
				}
				continue
			}
			if !callerHoldsHTTPEndpoint(caller, scope, method, grant.Path) {
				return authn.ErrPermissionGrantRequired
			}
		}
		for _, rpcPath := range afterFeat.GRPC {
			norm := normalizeRPCResource(rpcPath)
			if beforeGRPC[norm] {
				continue
			}
			if caller.wildcard[scope] {
				if grpcRouteExclusiveToOtherScope(before, scope, norm) {
					return authn.ErrPermissionGrantRequired
				}
				continue
			}
			if !callerHoldsGRPCEndpoint(caller, scope, norm) {
				return authn.ErrPermissionGrantRequired
			}
		}
		if !caller.wildcard[scope] {
			for _, btn := range afterFeat.Btn {
				if beforeBtns[btn] {
					continue
				}
				if !caller.buttons[scope][btn] && (btn == scope+":btn:system:developer:publish" || existingButtons[btn]) {
					return authn.ErrPermissionGrantRequired
				}
			}
			for _, entry := range afterFeat.EntryKeys {
				if beforeEntries[entry] {
					continue
				}
				if !caller.menus[scope][entry] && existingEntries[entry] {
					return authn.ErrPermissionGrantRequired
				}
			}
		}
	}

	// 3. Non-wildcard callers cannot bind existing unheld page entries into resource operations.
	for resKey, afterNode := range after.Resources {
		scope, _, _ := strings.Cut(resKey, ":")
		if caller.wildcard[scope] {
			continue
		}
		beforeNode, existed := before.Resources[resKey]
		if !existed {
			if oldKey, renamed := prevResourceByNew[resKey]; renamed {
				beforeNode = before.Resources[oldKey]
			}
		}
		for op, afterOp := range afterNode.Operations {
			beforeOp := beforeNode.Operations[op]
			beforeEntries := make(map[string]bool, len(beforeOp.EntryKeys))
			for _, entry := range beforeOp.EntryKeys {
				beforeEntries[entry] = true
			}
			for _, entry := range afterOp.EntryKeys {
				if beforeEntries[entry] {
					continue
				}
				if !caller.menus[scope][entry] && existingEntries[entry] {
					return authn.ErrPermissionGrantRequired
				}
			}
		}
	}
	return nil
}

func callerHoldsHTTPEndpoint(caller grantSet, scope, method, canonicalPath string) bool {
	for ep := range caller.endpoints[scope] {
		if ep.Protocol == "http" && strings.ToUpper(strings.TrimSpace(ep.Method)) == method && canonicalRoute(ep.Path) == canonicalPath {
			return true
		}
	}
	return false
}

func callerHoldsGRPCEndpoint(caller grantSet, scope, normRPC string) bool {
	for ep := range caller.endpoints[scope] {
		if ep.Protocol == "grpc" && normalizeRPCResource(ep.Path) == normRPC {
			return true
		}
	}
	return false
}

func httpRouteExclusiveToOtherScope(catalog localization.ResourceCatalog, scope, method, path string) bool {
	inOwnScope := false
	inOtherScope := false
	targetCanonical := canonicalRoute(path)
	for key, feature := range catalog.Buttons {
		own := strings.HasPrefix(key, scope+":")
		for _, ep := range feature.HTTP {
			if strings.ToUpper(strings.TrimSpace(ep.Method)) != method {
				continue
			}
			if own {
				if canonicalRoute(ep.Path) == targetCanonical {
					inOwnScope = true
				}
				continue
			}
			if matchRouteTemplate(ep.Path, path) || matchRouteTemplate(path, ep.Path) {
				inOtherScope = true
			}
		}
	}
	return inOtherScope && !inOwnScope
}

func grpcRouteExclusiveToOtherScope(catalog localization.ResourceCatalog, scope, rpcPath string) bool {
	inOtherScope := false
	for key, feature := range catalog.Buttons {
		matched := false
		for _, existing := range feature.GRPC {
			if normalizeRPCResource(existing) == rpcPath {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if strings.HasPrefix(key, scope+":") {
			return false
		}
		inOtherScope = true
	}
	return inOtherScope
}

func (m *Module) RequireActionDeleteAllowed(ctx context.Context, ids []int64, catalog localization.Catalog) error {
	if err := m.LockPermissionMutation(ctx); err != nil {
		return err
	}
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return err
	}
	rows, err := m.loadActionRowsByIDs(ctx, ids)
	if err != nil {
		return err
	}
	for _, row := range rows {
		cfg := row.config
		if err := requireActionDefinitionWithCaller(caller, row.word, &cfg, "", nil, catalog); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) GrantableCatalog(ctx context.Context, catalog localization.Catalog) (action.GrantableCatalog, error) {
	if err := m.syncCatalog(ctx); err != nil {
		return action.GrantableCatalog{}, err
	}
	if catalog.ResourceCatalog.Resources == nil {
		catalog = m.catalogSource.Select(report.Fields{"scopes", "resource_catalog"})
	}
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return action.GrantableCatalog{}, err
	}
	if caller.isSuper() {
		return action.GrantableCatalog{
			Super:    true,
			Bindings: []action.ResourceBinding{},
		}, nil
	}
	adminScopes := make([]string, 0)
	for _, scope := range catalog.Scopes {
		if caller.hasCatalogAdmin(scope) {
			adminScopes = append(adminScopes, scope)
		}
	}
	sort.Strings(adminScopes)

	resourceKeys := make([]string, 0, len(catalog.ResourceCatalog.Resources))
	for key, node := range catalog.ResourceCatalog.Resources {
		if node.Kind == "resource" {
			resourceKeys = append(resourceKeys, key)
		}
	}
	sort.Strings(resourceKeys)

	fields := report.Fields{"ui", "http", "grpc"}
	bindings := make([]action.ResourceBinding, 0)
	for _, key := range resourceKeys {
		node := catalog.ResourceCatalog.Resources[key]
		scope, _, _ := strings.Cut(key, ":")
		if _, hasScope := caller.scopes[scope]; !hasScope {
			continue
		}
		if node.PermissionScope == "*" && caller.wildcard[scope] {
			bindings = append(bindings, action.ResourceBinding{
				ResourceKey: key,
				Operation:   "*",
				FeatureKeys: []string{},
			})
		}
		for _, op := range localization.FixedOperations {
			opSpec, ok := node.Operations[op]
			if !ok {
				continue
			}
			baseBinding := []action.ResourceBinding{ {ResourceKey: key, Operation: op, FeatureKeys: []string{}}}
			resolvedBase, resolveErr := action.ResolveConfig(catalog, scope+":read:grantable:check", action.Config{Bindings: &baseBinding}, fields)
			if resolveErr != nil {
				continue
			}
			baseSet := newGrantSet()
			baseSet.addResolved(scope, resolvedBase)
			if !caller.dominatesScope(baseSet, scope) {
				continue
			}
			allowedFeatures := make([]string, 0, len(opSpec.ButtonKeys))
			for _, btnKey := range opSpec.ButtonKeys {
				featBinding := []action.ResourceBinding{ {ResourceKey: key, Operation: op, FeatureKeys: []string{btnKey}}}
				resolvedFeat, featErr := action.ResolveConfig(catalog, scope+":read:grantable:check", action.Config{Bindings: &featBinding}, fields)
				if featErr != nil {
					continue
				}
				featSet := newGrantSet()
				featSet.addResolved(scope, resolvedFeat)
				if caller.dominatesScope(featSet, scope) {
					allowedFeatures = append(allowedFeatures, btnKey)
				}
			}
			if len(opSpec.ButtonKeys) > 0 && len(allowedFeatures) == 0 {
				continue
			}
			sort.Strings(allowedFeatures)
			bindings = append(bindings, action.ResourceBinding{
				ResourceKey: key,
				Operation:   op,
				FeatureKeys: allowedFeatures,
			})
		}
	}
	return action.GrantableCatalog{
		CatalogAdminScopes: adminScopes,
		Bindings:           bindings,
	}, nil
}

func (m *Module) CatalogScopeAccess(ctx context.Context, scopes []string) (bool, []string, error) {
	if err := m.syncCatalog(ctx); err != nil {
		return false, nil, err
	}
	identity, ok := authn.FromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return false, nil, authn.ErrPermissionAdministrationRequired
	}
	adminPerm, err := m.permissionsFor(ctx, identity.UserID, authn.DefaultPermissionScope, report.Fields{"btn"})
	if err != nil {
		return false, nil, err
	}
	if adminPerm.PermissionScope == "*" {
		allowed := slices.Clone(scopes)
		if allowed == nil {
			allowed = []string{}
		}
		return true, allowed, nil
	}
	allowed := make([]string, 0, len(scopes))
	seen := make(map[string]struct{}, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			continue
		}
		if _, dup := seen[scope]; dup {
			continue
		}
		seen[scope] = struct{}{}
		permission := adminPerm
		if scope != authn.DefaultPermissionScope {
			permission, err = m.permissionsFor(ctx, identity.UserID, scope, report.Fields{"btn"})
			if err != nil {
				return false, nil, err
			}
		}
		if permission.PermissionScope == "*" || permission.buttonGrants[scope+":btn:system:developer:publish"] {
			allowed = append(allowed, scope)
		}
	}
	return false, allowed, nil
}

func (m *Module) queryGroupedActionGrantRows(ctx context.Context, query string, args ...any) (map[int64][]actionGrantRow, error) {
	rows, err := m.store.SQL(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64][]actionGrantRow)
	for rows.Next() {
		var ownerID int64
		var row actionGrantRow
		if err := rows.Scan(&ownerID, &row.id, &row.scope, &row.word, &row.config); err != nil {
			return nil, err
		}
		result[ownerID] = append(result[ownerID], row)
	}
	return result, rows.Err()
}

func (m *Module) ManageableUsers(ctx context.Context, userIDs []int64) (map[int64]bool, error) {
	result := make(map[int64]bool, len(userIDs))
	if len(userIDs) == 0 {
		return result, nil
	}
	identity, ok := authn.FromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return nil, authn.ErrPermissionAdministrationRequired
	}
	others := make([]int64, 0, len(userIDs))
	for _, id := range userIDs {
		if id == identity.UserID {
			result[id] = true
		} else if id > 0 {
			others = append(others, id)
		}
	}
	if len(others) == 0 {
		return result, nil
	}
	if err := m.syncCatalog(ctx); err != nil {
		return nil, err
	}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return nil, err
	}
	if caller.isSuper() {
		for _, id := range others {
			result[id] = true
		}
		return result, nil
	}
	const query = `WITH assigned AS (
	SELECT ua.user_id AS owner_id, ua.action_id
	FROM t_user_action_relation AS ua
	WHERE ua.user_id = ANY($1)
	UNION
	SELECT u.id AS owner_id, ra.action_id
	FROM t_user AS u
	JOIN t_role_action_relation AS ra ON ra.role_id = u.role_id
	WHERE u.id = ANY($1)
	UNION
	SELECT relation.user_id AS owner_id, ga.action_id
	FROM t_user_user_group_relation AS relation
	JOIN t_user_group_action_relation AS ga ON ga.user_group_id = relation.user_group_id
	WHERE relation.user_id = ANY($1)
)
SELECT assigned.owner_id, catalog.id, catalog.scope, catalog.word, catalog.config
FROM assigned
JOIN t_action AS catalog ON catalog.id = assigned.action_id
ORDER BY assigned.owner_id, catalog.id`
	grouped, err := m.queryGroupedActionGrantRows(ctx, query, others)
	if err != nil {
		return nil, err
	}
	for _, id := range others {
		rows := grouped[id]
		if len(rows) == 0 {
			result[id] = true
			continue
		}
		target, err := buildGrantSet(catalog, rows)
		if err != nil {
			return nil, err
		}
		result[id] = caller.dominates(target)
	}
	return result, nil
}

func (m *Module) ManageableRoles(ctx context.Context, roleIDs []int64) (map[int64]bool, error) {
	result := make(map[int64]bool, len(roleIDs))
	if len(roleIDs) == 0 {
		return result, nil
	}
	if err := m.syncCatalog(ctx); err != nil {
		return nil, err
	}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return nil, err
	}
	if caller.isSuper() {
		for _, id := range roleIDs {
			result[id] = true
		}
		return result, nil
	}
	const query = `SELECT ra.role_id, catalog.id, catalog.scope, catalog.word, catalog.config
FROM t_role_action_relation AS ra
JOIN t_action AS catalog ON catalog.id = ra.action_id
WHERE ra.role_id = ANY($1)
ORDER BY ra.role_id, catalog.id`
	grouped, err := m.queryGroupedActionGrantRows(ctx, query, roleIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range roleIDs {
		rows := grouped[id]
		if len(rows) == 0 {
			result[id] = true
			continue
		}
		target, err := buildGrantSet(catalog, rows)
		if err != nil {
			return nil, err
		}
		result[id] = caller.dominates(target)
	}
	return result, nil
}

func (m *Module) ManageableUserGroups(ctx context.Context, groupIDs []int64) (map[int64]bool, error) {
	result := make(map[int64]bool, len(groupIDs))
	if len(groupIDs) == 0 {
		return result, nil
	}
	if err := m.syncCatalog(ctx); err != nil {
		return nil, err
	}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return nil, err
	}
	if caller.isSuper() {
		for _, id := range groupIDs {
			result[id] = true
		}
		return result, nil
	}
	const query = `SELECT ga.user_group_id, catalog.id, catalog.scope, catalog.word, catalog.config
FROM t_user_group_action_relation AS ga
JOIN t_action AS catalog ON catalog.id = ga.action_id
WHERE ga.user_group_id = ANY($1)
ORDER BY ga.user_group_id, catalog.id`
	grouped, err := m.queryGroupedActionGrantRows(ctx, query, groupIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range groupIDs {
		rows := grouped[id]
		if len(rows) == 0 {
			result[id] = true
			continue
		}
		target, err := buildGrantSet(catalog, rows)
		if err != nil {
			return nil, err
		}
		result[id] = caller.dominates(target)
	}
	return result, nil
}

func (m *Module) ManageableActions(ctx context.Context, actionIDs []int64) (map[int64]bool, error) {
	result := make(map[int64]bool, len(actionIDs))
	if len(actionIDs) == 0 {
		return result, nil
	}
	if err := m.syncCatalog(ctx); err != nil {
		return nil, err
	}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	_, caller, err := m.callerGrants(ctx, catalog)
	if err != nil {
		return nil, err
	}
	if caller.isSuper() {
		for _, id := range actionIDs {
			result[id] = true
		}
		return result, nil
	}
	rows, err := m.loadActionRowsByIDs(ctx, actionIDs)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		cfg := row.config
		result[row.id] = requireActionDefinitionWithCaller(caller, row.word, &cfg, "", nil, catalog) == nil
	}
	return result, nil
}

func permissionOperationTarget(resource, operation string) (string, string, bool) {
	switch resource {
	case "user", "role", "action", "user-group":
	default:
		return "", "", false
	}
	path := "/" + resource
	switch operation {
	case "read":
		return http.MethodGet, path, true
	case "create":
		return http.MethodPost, path, true
	case "update":
		return http.MethodPatch, path + "/{id}", true
	case "delete":
		return http.MethodDelete, path + "/{id}", true
	default:
		return "", "", false
	}
}

func permissionOperationConfig(config action.Config, operation string) action.Config {
	if config.Builtin == "default" && operation == "read" {
		return config
	}
	selected := []action.ResourceBinding{}
	if config.Bindings != nil {
		for _, binding := range *config.Bindings {
			if binding.Operation == operation || binding.Operation == "*" {
				selected = append(selected, binding)
			}
		}
	}
	// ResolveConfig regenerates endpoints from the catalog, ignoring stored caches.
	return action.Config{Bindings: &selected, UI: []action.UIBinding{}, Endpoints: []action.Endpoint{}}
}
