package auth

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"{{ .Computed.module_name_final }}/internal/modules/localization"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/modules"
	"{{ .Computed.module_name_final }}/internal/modules/action"
)

type Permission struct {
	ProfileActions  []string               `json:"profile_actions,omitempty"`
	PermissionScope string                 `json:"permission_scope,omitempty"`
	Words           []string               `json:"words"`
	Menus           []PermissionMenu       `json:"menus"`
	Navigation      []PermissionNavigation `json:"navigation"`
	// Internal transport rules never cross the info boundary.
	Buttons      []string `json:"-"`
	buttonGrants map[string]bool
	endpoints    []action.Endpoint
}

type PermissionMenu struct {
	MenuKey       string   `json:"menu_key"`
	ParentMenuKey string   `json:"parent_menu_key,omitempty"`
	MenuPath      string   `json:"menu_path"`
	Buttons       []string `json:"btns"`
}

type PermissionTarget struct {
	Method   string
	Path     string
	Resource string
}

func (m *Module) AuthorizeHTTP(ctx context.Context, method, path string) (bool, error) {
	_, allowed, err := m.CheckPermission(ctx, PermissionTarget{Method: method, Path: path})
	return allowed, err
}
{{ if .Computed.enable_grpc_final }}

func (m *Module) CheckGRPCSecurity(ctx context.Context) error {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return ErrUnauthorized
	}
	if identity.PasswordResetRequired {
		return authn.ErrPasswordResetRequired
	}
	required, err := m.totpEnrollmentRequired(ctx, identity)
	if err != nil {
		return err
	}
	if required {
		return ErrTOTPEnrollmentRequired
	}
	return m.checkEmailBindingRequired(ctx)
}

func (m *Module) AuthorizeGRPC(ctx context.Context, fullMethod string) (bool, error) {
	if err := m.CheckGRPCSecurity(ctx); err != nil {
		return false, err
	}
	return m.AuthorizeGRPCMethod(ctx, fullMethod)
}

// AuthorizeGRPCMethod checks gRPC RBAC permission without re-running account
// security checks (TOTP enrollment and email binding) already enforced by CheckGRPCSecurity.
func (m *Module) AuthorizeGRPCMethod(ctx context.Context, fullMethod string) (bool, error) {
	_, allowed, err := m.checkPermissionTarget(ctx, PermissionTarget{Resource: fullMethod}, false)
	return allowed, err
}
{{ end }}

func (m *Module) CheckPermission(ctx context.Context, target PermissionTarget) (authn.Identity, bool, error) {
	return m.checkPermissionTarget(ctx, target, true)
}

func (m *Module) checkPermissionTarget(ctx context.Context, target PermissionTarget, checkGRPCSecurity bool) (authn.Identity, bool, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return authn.Identity{}, false, ErrUnauthorized
	}
	target = normalizePermissionTarget(target)
	if !target.valid() {
		return identity, false, nil
	}
	if identity.PasswordResetRequired && (target.Resource != "" || !PasswordResetAllowedHTTP(target.Method, target.Path, m.httpPath)) {
		return identity, false, authn.ErrPasswordResetRequired
	}
	protocol := "http"
	if target.Resource != "" {
		if checkGRPCSecurity {
			required, err := m.totpEnrollmentRequired(ctx, identity)
			if err != nil {
				return identity, false, err
			}
			if required {
				return identity, false, ErrTOTPEnrollmentRequired
			}
		}
		protocol = "grpc"
	}
	scope := authn.PermissionScope(ctx)
	if err := m.syncCatalog(ctx); err != nil {
		return authn.Identity{}, false, err
	}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	permission, err := m.permissionsFromCatalog(ctx, identity.UserID, scope, report.Fields{protocol}, catalog)
	if err != nil && m.catalogRefresher != nil {
		if refreshErr := m.catalogRefresher.RefreshLocalization(ctx); refreshErr == nil {
			catalog = m.catalogSource.Select(report.Fields{"resource_catalog"})
			permission, err = m.permissionsFromCatalog(ctx, identity.UserID, scope, report.Fields{protocol}, catalog)
		}
	}
	if err != nil {
		return authn.Identity{}, false, err
	}
	// Every authenticated account can read its own identity and update its onboarding preference,
	// including an account with no menus. This grants no business permissions.
	// The password-reset and Verification enrollment restrictions still apply.
	if target.Resource == "" && ((target.Path == m.httpPath+"/info" && ownsAuthHTTPMethod("/info", target.Method)) || (target.Path == m.httpPath+"/status" && target.Method == "GET")) {
		return identity, true, nil
	}
	return identity, m.allowsTarget(permission, target, scope, catalog.ResourceCatalog), nil
}

func (m *Module) allowsTarget(permission Permission, target PermissionTarget, scope string, catalog localization.ResourceCatalog) bool {
	resolved, registered := m.resolveHTTPRoute(target)
	resolvedCanonical := ""
	if registered {
		resolvedCanonical = canonicalRoute(resolved)
	}
	matchesTarget := func(endpoint action.Endpoint) bool {
		if registered {
			return endpoint.Protocol == "http" && endpoint.Method == target.Method && canonicalRoute(endpoint.Path) == resolvedCanonical
		}
		return matchEndpoint(endpoint, target)
	}
	for _, endpoint := range permission.endpoints {
		if matchesTarget(endpoint) {
			return true
		}
	}
	if permission.PermissionScope == "*" {
		// A wildcard covers routes in this scope and unregistered routes, but never
		// routes declared exclusively by another scope in the shared resource catalog.
		inOtherScope := false
		for key, feature := range catalog.Buttons {
			matched := false
			for _, endpoint := range feature.HTTP {
				if matchesTarget(action.Endpoint{Protocol: "http", Method: endpoint.Method, Path: endpoint.Path}) {
					matched = true
					break
				}
			}
			if !matched {
				for _, path := range feature.GRPC {
					if matchesTarget(action.Endpoint{Protocol: "grpc", Method: "GRPC", Path: path}) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
			if strings.HasPrefix(key, scope+":") {
				return true
			}
			inOtherScope = true
		}
		return !inOtherScope
	}
	return false
}

func normalizePermissionTarget(target PermissionTarget) PermissionTarget {
	target.Method = strings.ToUpper(strings.TrimSpace(target.Method))
	target.Path = strings.TrimSpace(target.Path)
	if index := strings.IndexByte(target.Path, '?'); index >= 0 {
		target.Path = target.Path[:index]
	}
	target.Resource = normalizeRPCResource(target.Resource)
	return target
}

func normalizeRPCResource(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	return value
}

func (target PermissionTarget) valid() bool {
	hasHTTP := target.Method != "" || target.Path != ""
	hasRPC := target.Resource != ""
	if hasHTTP && hasRPC {
		return false
	}
{{ if .Computed.enable_grpc_final -}}
	if hasRPC {
		parts := strings.Split(strings.TrimPrefix(target.Resource, "/"), "/")
		return strings.HasPrefix(target.Resource, "/") && len(parts) == 2 && parts[0] != "" && parts[1] != ""
	}
{{ else -}}
	if hasRPC {
		return false
	}
{{ end -}}
	return target.Method != "" && strings.HasPrefix(target.Path, "/")
}

func matchEndpoint(endpoint action.Endpoint, target PermissionTarget) bool {
	if target.Resource != "" {
{{ if .Computed.enable_grpc_final }}
		return endpoint.Protocol == "grpc" && endpoint.Path == target.Resource
{{ else }}
		return false
{{ end }}
	}
	return endpoint.Protocol == "http" && endpoint.Method == target.Method && matchRouteTemplate(endpoint.Path, target.Path)
}

// Router parameters match exactly one segment. Wildcards and path prefixes do
// not grant sibling routes or management APIs beneath personal endpoints.
func matchRouteTemplate(template, path string) bool {
	expected, actual := strings.Split(strings.TrimSuffix(template, "/"), "/"), strings.Split(strings.TrimSuffix(path, "/"), "/")
	if len(expected) != len(actual) {
		return false
	}
	for index, part := range expected {
		parameter := strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}")
		if parameter {
			if actual[index] == "" || actual[index] == "." || actual[index] == ".." || strings.ContainsAny(actual[index], "%\\") {
				return false
			}
			continue
		}
		if part != actual[index] {
			return false
		}
	}
	return true
}

func (m *Module) permissionsFor(ctx context.Context, userID int64, scope string, fields report.Fields) (Permission, error) {
	if err := m.syncCatalog(ctx); err != nil {
		return Permission{}, err
	}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	permission, err := m.permissionsFromCatalog(ctx, userID, scope, fields, catalog)
	if err != nil && m.catalogRefresher != nil {
		if refreshErr := m.catalogRefresher.RefreshLocalization(ctx); refreshErr == nil {
			catalog = m.catalogSource.Select(report.Fields{"resource_catalog"})
			permission, err = m.permissionsFromCatalog(ctx, userID, scope, fields, catalog)
		}
	}
	return permission, err
}

func (m *Module) permissionsFromCatalog(ctx context.Context, userID int64, scope string, fields report.Fields, catalog localization.Catalog, operations ...string) (Permission, error) {
	needUI := fields.Has("btn") || fields.Has("menus")
	needWords := fields.Has("words")
	grantFields := report.Fields{}
	if needUI {
		grantFields = append(grantFields, "ui")
	}
	if fields.Has("http") {
		grantFields = append(grantFields, "http")
	}
	if fields.Has("grpc") {
		grantFields = append(grantFields, "grpc")
	}
	permission := Permission{Words: []string{}, Menus: []PermissionMenu{}, Buttons: []string{}, endpoints: []action.Endpoint{}}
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
SELECT catalog.word, catalog.config AS config
FROM t_action AS catalog
JOIN assigned ON assigned.action_id = catalog.id
WHERE catalog.scope = $2
ORDER BY catalog.id`
	rows, err := m.store.SQL(ctx).Query(ctx, query, userID, scope)
	if err != nil {
		return Permission{}, fmt.Errorf("query current user permissions: %w", err)
	}
	defer rows.Close()
	type menuGrant struct {
		menu  PermissionMenu
		entry bool
		seen  map[string]bool
	}
	menus := map[string]*menuGrant{}
	order := []string{}
	seenEndpoints := map[action.Endpoint]bool{}
	for rows.Next() {
		var word string
		var config action.Config
		if err := rows.Scan(&word, &config); err != nil {
			return Permission{}, fmt.Errorf("scan current user permissions: %w", err)
		}
		if !action.ValidWord(word) {
			return Permission{}, fmt.Errorf("invalid action catalog word")
		}
		if scope != "" && strings.Split(word, ":")[0] != scope {
			continue
		}
		if len(operations) > 0 {
			config = permissionOperationConfig(config, operations[0])
		}
		resolved, resolveErr := action.ResolveConfig(catalog, word, config, grantFields)
		if resolveErr != nil {
			return Permission{}, fmt.Errorf("resolve current permission: %w", resolveErr)
		}
		config = resolved
		if err := config.Validate(word); err != nil {
			return Permission{}, fmt.Errorf("invalid action catalog config: %w", err)
		}
		if config.PermissionScope == "*" {
			permission.PermissionScope = "*"
		}
		if needWords {
			permission.Words = append(permission.Words, word)
		}
		for _, endpoint := range config.Endpoints {
			if !seenEndpoints[endpoint] {
				seenEndpoints[endpoint] = true
				permission.endpoints = append(permission.endpoints, endpoint)
			}
		}
		for _, binding := range config.UI {
			menu := menus[binding.MenuKey]
			if menu == nil {
				menu = &menuGrant{menu: PermissionMenu{MenuKey: binding.MenuKey, ParentMenuKey: binding.ParentMenuKey, MenuPath: binding.MenuPath, Buttons: []string{}}, seen: map[string]bool{}}
				menus[binding.MenuKey] = menu
				order = append(order, binding.MenuKey)
			}
			if menu.menu.MenuPath != binding.MenuPath || menu.menu.ParentMenuKey != binding.ParentMenuKey {
				return Permission{}, fmt.Errorf("conflicting action menu mapping")
			}
			menu.entry = menu.entry || binding.PageEntry
			for _, button := range binding.ButtonKeys {
				if permission.buttonGrants == nil {
					permission.buttonGrants = map[string]bool{}
				}
				permission.buttonGrants[button] = true
				if !menu.seen[button] {
					menu.seen[button] = true
					menu.menu.Buttons = append(menu.menu.Buttons, button)
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return Permission{}, fmt.Errorf("query current user permissions: %w", err)
	}
	for _, key := range order {
		menu := menus[key]
		if menu.entry {
			permission.Menus = append(permission.Menus, menu.menu)
			permission.Buttons = append(permission.Buttons, menu.menu.Buttons...)
		}
	}
	return permission, nil
}

func (m *Module) SetHTTPPermissionRoutes(routes []modules.HTTPPermissionRoute) {
	m.permissionRoutes = append([]modules.HTTPPermissionRoute{}, routes...)
}

func canonicalRoute(path string) string {
	parts := strings.Split(strings.TrimSuffix(path, "/"), "/")
	for index, part := range parts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			parts[index] = "{}"
		}
	}
	return strings.Join(parts, "/")
}

func (m *Module) resolveHTTPRoute(target PermissionTarget) (string, bool) {
	if target.Resource != "" {
		return "", false
	}
	best, bestPriority := "", ""
	for _, route := range m.permissionRoutes {
		if route.Method != target.Method || !matchRouteTemplate(route.Path, target.Path) {
			continue
		}
		priority := ""
		for _, part := range strings.Split(canonicalRoute(route.Path), "/") {
			if part == "{}" {
				priority += "0"
			} else {
				priority += "1"
			}
		}
		if best == "" || priority > bestPriority {
			best, bestPriority = route.Path, priority
		}
	}
	return best, best != ""
}

// PermissionPaths returns the same effective rules enforced by CheckPermission.
func (m *Module) PermissionPaths(ctx context.Context, scope string, fields report.Fields) (action.PermissionPaths, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return action.PermissionPaths{}, ErrUnauthorized
	}
	permission, err := m.permissionsFor(ctx, identity.UserID, scope, fields)
	if err != nil {
		return action.PermissionPaths{}, err
	}
	result := action.PermissionPaths{Btn: []string{}, HTTP: []localization.HTTPPath{}, GRPC: []string{}}
	seen := map[string]bool{}
	for _, button := range permission.Buttons {
		if fields.Has("btn") && !seen[button] {
			result.Btn = append(result.Btn, button)
			seen[button] = true
		}
	}
	for _, endpoint := range permission.endpoints {
		if endpoint.Protocol == "http" && fields.Has("http") {
			result.HTTP = append(result.HTTP, localization.HTTPPath{Method: endpoint.Method, Path: endpoint.Path})
		} else if endpoint.Protocol == "grpc" && fields.Has("grpc") {
			result.GRPC = append(result.GRPC, endpoint.Path)
		}
	}
	sort.Strings(result.Btn)
	sort.Strings(result.GRPC)
	sort.Slice(result.HTTP, func(i, j int) bool {
		return result.HTTP[i].Method+result.HTTP[i].Path < result.HTTP[j].Method+result.HTTP[j].Path
	})
	return result, nil
}
