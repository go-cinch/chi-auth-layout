package modules

import (
	"context"
	"net/http"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/infra/jobs"
{{- if .Computed.enable_grpc_final }}
	"google.golang.org/grpc"
{{- end }}
)

type HTTPModule interface {
	Name() string
	HTTP() http.Handler
}

// ConfigurableHTTPModule declares the YAML scalar used by a module mount.
// An explicitly configured empty mount serves module-relative routes at root.
type ConfigurableHTTPModule interface {
	HTTPModule
	HTTPPathConfig() string
}

// IdempotentHTTPModule opts a module's POST handlers into idempotency-key
// protection. Other HTTP methods pass through unchanged.
type IdempotentHTTPModule interface {
	HTTPModule
	Idempotent() bool
}

// TransactionalPOSTModule handles validated idempotency keys within the
// business transaction for these mounted POST paths.
type TransactionalPOSTModule interface {
	HTTPModule
	TransactionalPOSTPaths() []string
}

// PublicHTTPModule marks infrastructure modules that are public in their
// entirety. Business modules remain authenticated by default and expose any
// unauthenticated handlers below their module-local /pub prefix.
type PublicHTTPModule interface {
	HTTPModule
	Public() bool
}

// HTTPPermissionAuthorizer supplies resource authorization for every protected
// HTTP module. PermissionEndpoint is authenticated but skips authorization so
// gateways can call it without recursively authorizing the check itself.
type HTTPPermissionAuthorizer interface {
	HTTPModule
	AuthorizeHTTP(context.Context, string, string) (bool, error)
	PermissionEndpoint() string
}

// HTTPPermissionRouteCatalog receives registered routes before serving requests.
// Authorizers use this to distinguish static routes from sibling parameters.
type HTTPPermissionRoute struct {
	Method string
	Path   string
}
type HTTPPermissionRouteCatalog interface{ SetHTTPPermissionRoutes([]HTTPPermissionRoute) }

// AnonymousHTTPModule handles explicit exceptions at its HTTP boundary.
type AnonymousHTTPModule interface {
	HTTPModule
	AllowAnonymousHTTP(*http.Request) bool
}

{{ if .Computed.enable_grpc_final -}}
// GRPCModule exposes RPC services without requiring an HTTP route or Name.
type GRPCModule interface {
	GRPC(grpc.ServiceRegistrar)
}

// GRPCPermissionAuthorizer enforces permission and security checks for gRPC methods.
type GRPCPermissionAuthorizer interface {
	AuthorizeGRPC(context.Context, string) (bool, error)
}

// GRPCSecurityPolicy enforces mandatory account security guards (such as TOTP
// enrollment and email binding) on authenticated gRPC calls independently of RBAC.
type GRPCSecurityPolicy interface {
	CheckGRPCSecurity(context.Context) error
}
{{ end -}}

// HTTPAuditRecorder classifies business targets and persists sanitized audit events.
type HTTPAuditRecorder interface {
	AuditTarget(method, path string) auditctx.Target
	RecordHTTP(context.Context, auditctx.Event) error
}

// HTTPLocalizer supplies runtime translations without coupling HTTP to a business package.
type HTTPLocalizer interface {
	HTTPModule
	Translator() i18n.Translator
}

// HTTPAuthenticationPolicy describes requests allowed during account recovery.
// The capability owns its paths; shared authentication only enforces the policy.
type HTTPAuthenticationPolicy interface {
	HTTPModule
	AllowRestrictedHTTP(method, path string) bool
}

// HTTPSensitiveTargetPolicy reports routes that require sensitive step-up verification.
type HTTPSensitiveTargetPolicy interface {
	HTTPModule
	SensitiveHTTPTarget(method, target string) bool
}

// RiverModule registers PostgreSQL River workers, queues, and periodic jobs
// for background and scheduled tasks.
type RiverModule interface {
	River(*jobs.Registry)
}
