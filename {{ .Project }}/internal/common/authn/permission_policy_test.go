package authn

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"
)

type deniedPermissionPolicy struct{}

func (deniedPermissionPolicy) RequireAllPermissions(context.Context) error {
	return ErrPermissionAdministrationRequired
}

func (deniedPermissionPolicy) LockPermissionMutation(context.Context) error {
	return ErrPermissionAdministrationRequired
}

type fullStubPolicy struct {
	err error
}

func (p fullStubPolicy) RequireAllPermissions(context.Context) error             { return p.err }
func (p fullStubPolicy) LockPermissionMutation(context.Context) error            { return p.err }
func (p fullStubPolicy) RequireCatalogAdministration(context.Context) error      { return p.err }
func (p fullStubPolicy) RequirePermissionEndpoint(context.Context, string, string) error {
	return p.err
}
func (p fullStubPolicy) RequirePermissionOperation(context.Context, string, string) error {
	return p.err
}
func (p fullStubPolicy) RequireUserGroupEditControl(context.Context, string) error { return p.err }
func (p fullStubPolicy) RequireScopeCatalogAdministration(context.Context, []string) error {
	return p.err
}
func (p fullStubPolicy) RequireActionCodesAllowed(context.Context, []string) error { return p.err }
func (p fullStubPolicy) RequireRoleAllowed(context.Context, int64) error       { return p.err }
func (p fullStubPolicy) RequireRolesAllowed(context.Context, []int64) error    { return p.err }
func (p fullStubPolicy) RequireUserAllowed(context.Context, int64) error       { return p.err }
func (p fullStubPolicy) RequireUsersAllowed(context.Context, []int64) error    { return p.err }
func (p fullStubPolicy) RequireUserGroupAllowed(context.Context, int64) error  { return p.err }
func (p fullStubPolicy) RequireUserGroupsAllowed(context.Context, []int64) error { return p.err }

type bearerResetValidator struct{ reset bool }

func (v bearerResetValidator) ValidateIdentity(context.Context, Identity) error { return nil }

func (v bearerResetValidator) ResolveIdentity(_ context.Context, identity Identity) (Identity, error) {
	identity.PasswordResetRequired = v.reset
	return identity, nil
}

func TestPermissionPoliciesFailClosedForHTTP(t *testing.T) {
	request, err := ScopeRequest(httptest.NewRequest("PATCH", "/user/1", nil))
	if err != nil {
		t.Fatal(err)
	}
	for name, check := range map[string]func(context.Context) error{
		"endpoint":        func(ctx context.Context) error { return RequirePermissionEndpoint(ctx, nil, "PATCH", "/user/{id}") },
		"operation":       func(ctx context.Context) error { return RequirePermissionOperation(ctx, nil, "user", "update") },
		"catalog":         func(ctx context.Context) error { return RequireCatalogAdministration(ctx, nil) },
		"user_group_edit": func(ctx context.Context) error { return RequireUserGroupEditControl(ctx, nil, "edit") },
		"scope_catalog":   func(ctx context.Context) error { return RequireScopeCatalogAdministration(ctx, nil, []string{"admin"}) },
		"action_codes":    func(ctx context.Context) error { return RequireActionCodesAllowed(ctx, nil, []string{"CODE0001"}) },
		"role":            func(ctx context.Context) error { return RequireRoleAllowed(ctx, nil, 1) },
		"roles":           func(ctx context.Context) error { return RequireRolesAllowed(ctx, nil, []int64{1}) },
		"user":            func(ctx context.Context) error { return RequireUserAllowed(ctx, nil, 1) },
		"users":           func(ctx context.Context) error { return RequireUsersAllowed(ctx, nil, []int64{1}) },
		"user_group":      func(ctx context.Context) error { return RequireUserGroupAllowed(ctx, nil, 1) },
		"user_groups":     func(ctx context.Context) error { return RequireUserGroupsAllowed(ctx, nil, []int64{1}) },
		"all":             func(ctx context.Context) error { return RequireAllPermissions(ctx, nil) },
		"lock":            func(ctx context.Context) error { return LockPermissionMutation(ctx, nil) },
	} {
		if err := check(request.Context()); err == nil {
			t.Fatalf("%s bypassed HTTP with unwired policy", name)
		}
		if err := check(t.Context()); err != nil {
			t.Fatalf("internal construction %s: %v", name, err)
		}
	}
	policy := deniedPermissionPolicy{}
	if !errors.Is(RequireAllPermissions(t.Context(), policy), ErrPermissionAdministrationRequired) || !errors.Is(LockPermissionMutation(t.Context(), policy), ErrPermissionAdministrationRequired) {
		t.Fatal("installed policy was bypassed for internal context")
	}
	if !errors.Is(RequireScopeCatalogAdministration(t.Context(), policy, []string{"admin"}), ErrPermissionAdministrationRequired) {
		t.Fatal("scope catalog fallback did not invoke RequireAllPermissions")
	}
	if !errors.Is(RequirePermissionOperation(t.Context(), policy, "user", "update"), ErrPermissionAdministrationRequired) {
		t.Fatal("unimplemented operation policy did not fall back to RequireAllPermissions")
	}
	for name, err := range map[string]error{
		"action_codes": RequireActionCodesAllowed(t.Context(), policy, []string{"CODE0001"}),
		"role":         RequireRoleAllowed(t.Context(), policy, 1),
		"roles":        RequireRolesAllowed(t.Context(), policy, []int64{1}),
		"user":         RequireUserAllowed(t.Context(), policy, 1),
		"users":        RequireUsersAllowed(t.Context(), policy, []int64{1}),
		"user_group":   RequireUserGroupAllowed(t.Context(), policy, 1),
		"user_groups":  RequireUserGroupsAllowed(t.Context(), policy, []int64{1}),
	} {
		if !errors.Is(err, ErrPermissionGrantRequired) {
			t.Fatalf("unimplemented domination policy %s returned %v, want ErrPermissionGrantRequired", name, err)
		}
	}
	stub := fullStubPolicy{err: ErrPermissionGrantRequired}
	for name, err := range map[string]error{
		"endpoint":        RequirePermissionEndpoint(t.Context(), stub, "PATCH", "/user/{id}"),
		"operation":       RequirePermissionOperation(t.Context(), stub, "user", "update"),
		"catalog":         RequireCatalogAdministration(t.Context(), stub),
		"user_group_edit": RequireUserGroupEditControl(t.Context(), stub, "edit"),
		"scope_catalog":   RequireScopeCatalogAdministration(t.Context(), stub, []string{"admin"}),
		"action_codes":    RequireActionCodesAllowed(t.Context(), stub, []string{"CODE0001"}),
		"role":            RequireRoleAllowed(t.Context(), stub, 1),
		"roles":           RequireRolesAllowed(t.Context(), stub, []int64{1}),
		"user":            RequireUserAllowed(t.Context(), stub, 1),
		"users":           RequireUsersAllowed(t.Context(), stub, []int64{1}),
		"user_group":      RequireUserGroupAllowed(t.Context(), stub, 1),
		"user_groups":     RequireUserGroupsAllowed(t.Context(), stub, []int64{1}),
	} {
		if !errors.Is(err, ErrPermissionGrantRequired) {
			t.Fatalf("%s returned %v, want ErrPermissionGrantRequired", name, err)
		}
	}
	if err := RequireActionCodesAllowed(t.Context(), stub, nil); err != nil {
		t.Fatalf("empty action codes should be a no-op: %v", err)
	}
	if err := RequireRolesAllowed(t.Context(), stub, nil); err != nil {
		t.Fatalf("empty roles should be a no-op: %v", err)
	}
	if err := RequireUsersAllowed(t.Context(), stub, nil); err != nil {
		t.Fatalf("empty users should be a no-op: %v", err)
	}
	if err := RequireUserGroupsAllowed(t.Context(), stub, nil); err != nil {
		t.Fatalf("empty user groups should be a no-op: %v", err)
	}
}

func TestAuthenticateBearer(t *testing.T) {
	manager, err := New("test", "0123456789abcdef0123456789abcdef", time.Hour, bearerResetValidator{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AuthenticateBearer(t.Context(), ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("missing bearer = %v", err)
	}
	token, _, err := manager.Issue(Identity{
		Methods:           Methods{Primary: Password},
		UserID:            9,
		Username:          "alice",
		Code:              "ALICE001",
		SessionID:         "sid-1",
		CredentialVersion: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := manager.AuthenticateBearer(t.Context(), "Bearer "+token)
	if err != nil {
		t.Fatalf("valid bearer failed: %v", err)
	}
	identity, ok := FromContext(ctx)
	if !ok || identity.UserID != 9 {
		t.Fatalf("identity = %+v ok=%v", identity, ok)
	}
	resetManager, err := New("test", "0123456789abcdef0123456789abcdef", time.Hour, bearerResetValidator{reset: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resetManager.AuthenticateBearer(t.Context(), "Bearer "+token); !errors.Is(err, ErrPasswordResetRequired) {
		t.Fatalf("reset-required bearer = %v, want ErrPasswordResetRequired", err)
	}
}
