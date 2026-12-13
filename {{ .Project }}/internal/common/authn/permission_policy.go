package authn

import (
	"context"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
)

var ErrPermissionAdministrationRequired = apperror.New("AUTH_PERMISSION_ADMIN_REQUIRED", "permission administration capability is required")

var ErrPermissionGrantRequired = apperror.New("AUTH_PERMISSION_GRANT_REQUIRED", "permission grant capability is required")

type AllPermissionsPolicy interface{ RequireAllPermissions(context.Context) error }
type PermissionMutationPolicy interface{ LockPermissionMutation(context.Context) error }

type CatalogAdministrationPolicy interface{ RequireCatalogAdministration(context.Context) error }

type ScopeCatalogAdministrationPolicy interface {
	RequireScopeCatalogAdministration(context.Context, []string) error
}

type GrantDominationPolicy interface {
	RequireActionCodesAllowed(context.Context, []string) error
	RequireRoleAllowed(context.Context, int64) error
	RequireRolesAllowed(context.Context, []int64) error
	RequireUserAllowed(context.Context, int64) error
	RequireUsersAllowed(context.Context, []int64) error
	RequireUserGroupAllowed(context.Context, int64) error
	RequireUserGroupsAllowed(context.Context, []int64) error
}

type UserGroupEditControlPolicy interface {
	RequireUserGroupEditControl(context.Context, string) error
}

type ManageabilityPolicy interface {
	ManageableUsers(context.Context, []int64) (map[int64]bool, error)
	ManageableRoles(context.Context, []int64) (map[int64]bool, error)
	ManageableUserGroups(context.Context, []int64) (map[int64]bool, error)
	ManageableActions(context.Context, []int64) (map[int64]bool, error)
}

type ScopeCatalogAccessPolicy interface {
	CatalogScopeAccess(context.Context, []string) (bool, []string, error)
}

func ManageableUsers(ctx context.Context, policy any, userIDs []int64) (map[int64]bool, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	if _, ok := FromContext(ctx); !ok {
		return nil, nil
	}
	if p, ok := policy.(ManageabilityPolicy); ok {
		return p.ManageableUsers(ctx, userIDs)
	}
	return nil, nil
}

func ManageableRoles(ctx context.Context, policy any, roleIDs []int64) (map[int64]bool, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	if _, ok := FromContext(ctx); !ok {
		return nil, nil
	}
	if p, ok := policy.(ManageabilityPolicy); ok {
		return p.ManageableRoles(ctx, roleIDs)
	}
	return nil, nil
}

func ManageableUserGroups(ctx context.Context, policy any, groupIDs []int64) (map[int64]bool, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	if _, ok := FromContext(ctx); !ok {
		return nil, nil
	}
	if p, ok := policy.(ManageabilityPolicy); ok {
		return p.ManageableUserGroups(ctx, groupIDs)
	}
	return nil, nil
}

func ManageableActions(ctx context.Context, policy any, actionIDs []int64) (map[int64]bool, error) {
	if len(actionIDs) == 0 {
		return nil, nil
	}
	if _, ok := FromContext(ctx); !ok {
		return nil, nil
	}
	if p, ok := policy.(ManageabilityPolicy); ok {
		return p.ManageableActions(ctx, actionIDs)
	}
	return nil, nil
}

func CatalogScopeAccess(ctx context.Context, policy any, scopes []string) (bool, []string, bool, error) {
	if _, ok := FromContext(ctx); !ok {
		return false, nil, false, nil
	}
	if p, ok := policy.(ScopeCatalogAccessPolicy); ok {
		all, allowed, err := p.CatalogScopeAccess(ctx, scopes)
		return all, allowed, err == nil, err
	}
	return false, nil, false, nil
}

func RequireCatalogAdministration(ctx context.Context, policy AllPermissionsPolicy) error {
	if catalog, ok := policy.(CatalogAdministrationPolicy); ok {
		return catalog.RequireCatalogAdministration(ctx)
	}
	return RequireAllPermissions(ctx, policy)
}

func RequireScopeCatalogAdministration(ctx context.Context, policy AllPermissionsPolicy, scopes []string) error {
	if scoped, ok := policy.(ScopeCatalogAdministrationPolicy); ok {
		return scoped.RequireScopeCatalogAdministration(ctx, scopes)
	}
	return RequireCatalogAdministration(ctx, policy)
}

func RequireActionCodesAllowed(ctx context.Context, policy any, codes []string) error {
	if len(codes) == 0 {
		return nil
	}
	if dominated, ok := policy.(GrantDominationPolicy); ok {
		return dominated.RequireActionCodesAllowed(ctx, codes)
	}
	return checkUnwiredPolicy(ctx, policy, ErrPermissionGrantRequired)
}

func RequireRoleAllowed(ctx context.Context, policy any, roleID int64) error {
	if roleID <= 0 {
		return nil
	}
	if dominated, ok := policy.(GrantDominationPolicy); ok {
		return dominated.RequireRoleAllowed(ctx, roleID)
	}
	return checkUnwiredPolicy(ctx, policy, ErrPermissionGrantRequired)
}

func RequireRolesAllowed(ctx context.Context, policy any, roleIDs []int64) error {
	if len(roleIDs) == 0 {
		return nil
	}
	if dominated, ok := policy.(GrantDominationPolicy); ok {
		return dominated.RequireRolesAllowed(ctx, roleIDs)
	}
	return checkUnwiredPolicy(ctx, policy, ErrPermissionGrantRequired)
}

func RequireUserAllowed(ctx context.Context, policy any, userID int64) error {
	if userID <= 0 {
		return nil
	}
	if dominated, ok := policy.(GrantDominationPolicy); ok {
		return dominated.RequireUserAllowed(ctx, userID)
	}
	return checkUnwiredPolicy(ctx, policy, ErrPermissionGrantRequired)
}

func RequireUsersAllowed(ctx context.Context, policy any, userIDs []int64) error {
	if len(userIDs) == 0 {
		return nil
	}
	if dominated, ok := policy.(GrantDominationPolicy); ok {
		return dominated.RequireUsersAllowed(ctx, userIDs)
	}
	return checkUnwiredPolicy(ctx, policy, ErrPermissionGrantRequired)
}

func RequireUserGroupAllowed(ctx context.Context, policy any, groupID int64) error {
	if groupID <= 0 {
		return nil
	}
	if dominated, ok := policy.(GrantDominationPolicy); ok {
		return dominated.RequireUserGroupAllowed(ctx, groupID)
	}
	return checkUnwiredPolicy(ctx, policy, ErrPermissionGrantRequired)
}

func RequireUserGroupsAllowed(ctx context.Context, policy any, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	if dominated, ok := policy.(GrantDominationPolicy); ok {
		return dominated.RequireUserGroupsAllowed(ctx, groupIDs)
	}
	return checkUnwiredPolicy(ctx, policy, ErrPermissionGrantRequired)
}

func RequireUserGroupEditControl(ctx context.Context, policy any, control string) error {
	if controlled, ok := policy.(UserGroupEditControlPolicy); ok {
		return controlled.RequireUserGroupEditControl(ctx, control)
	}
	return RequirePermissionOperation(ctx, policy, "user-group", "update")
}

func checkUnwiredPolicy(ctx context.Context, policy any, denied error) error {
	if policy == nil {
		if _, authenticated := FromContext(ctx); !authenticated && !IsHTTPPermissionRequest(ctx) {
			return nil
		}
	}
	return denied
}

// A missing policy is permitted only for identity-free internal construction.
// Every production HTTP mutation has a verified identity, so an unwired policy
// fails closed even when the ordinary route authorization switch is disabled.
func RequireAllPermissions(ctx context.Context, policy AllPermissionsPolicy) error {
	if policy != nil {
		return policy.RequireAllPermissions(ctx)
	}
	if _, authenticated := FromContext(ctx); authenticated {
		return ErrPermissionAdministrationRequired
	}
	if IsHTTPPermissionRequest(ctx) {
		return ErrPermissionAdministrationRequired
	}
	return nil
}

func LockPermissionMutation(ctx context.Context, policy PermissionMutationPolicy) error {
	if policy != nil {
		return policy.LockPermissionMutation(ctx)
	}
	if _, authenticated := FromContext(ctx); authenticated {
		return ErrPermissionAdministrationRequired
	}
	if IsHTTPPermissionRequest(ctx) {
		return ErrPermissionAdministrationRequired
	}
	return nil
}

// PermissionEndpointPolicy checks the concrete operation being performed. A
// named action is never itself an administration capability.
type PermissionEndpointPolicy interface {
	RequirePermissionEndpoint(context.Context, string, string) error
}

func RequirePermissionEndpoint(ctx context.Context, policy any, method, path string) error {
	if endpoint, ok := policy.(PermissionEndpointPolicy); ok {
		return endpoint.RequirePermissionEndpoint(ctx, method, path)
	}
	if all, ok := policy.(AllPermissionsPolicy); ok {
		return RequireAllPermissions(ctx, all)
	}
	if policy == nil {
		if _, authenticated := FromContext(ctx); !authenticated && !IsHTTPPermissionRequest(ctx) {
			return nil
		}
	}
	return ErrPermissionGrantRequired
}

type PermissionOperationPolicy interface {
	RequirePermissionOperation(context.Context, string, string) error
}

func RequirePermissionOperation(ctx context.Context, policy any, resource, operation string) error {
	if configured, ok := policy.(PermissionOperationPolicy); ok {
		return configured.RequirePermissionOperation(ctx, resource, operation)
	}
	if all, ok := policy.(AllPermissionsPolicy); ok {
		return RequireAllPermissions(ctx, all)
	}
	if policy == nil {
		if _, authenticated := FromContext(ctx); !authenticated && !IsHTTPPermissionRequest(ctx) {
			return nil
		}
	}
	return ErrPermissionGrantRequired
}
