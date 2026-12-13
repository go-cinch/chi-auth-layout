package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/modules"
)

func Unary(cfg *config.Config, authenticator *authn.Manager, authorizer modules.GRPCPermissionAuthorizer) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (response any, err error) {
		err = invoke(ctx, cfg, authenticator, authorizer, info.FullMethod, cfg.GRPC.Timeout, func(ctx context.Context) error {
			response, err = next(ctx, request)
			return err
		})
		return response, err
	}
}

func Stream(cfg *config.Config, authenticator *authn.Manager, authorizer modules.GRPCPermissionAuthorizer) grpc.StreamServerInterceptor {
	return func(service any, stream grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
		// Streams use the caller's deadline.
		return invoke(stream.Context(), cfg, authenticator, authorizer, info.FullMethod, 0, func(ctx context.Context) error {
			return next(service, &contextStream{ServerStream: stream, ctx: ctx})
		})
	}
}

type contextStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *contextStream) Context() context.Context { return s.ctx }

func invoke(ctx context.Context, cfg *config.Config, authenticator *authn.Manager, authorizer modules.GRPCPermissionAuthorizer, method string, timeout time.Duration, next func(context.Context) error) (err error) {
	started := time.Now()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
{{- if .Computed.enable_trace_final }}
	ctx, endTrace := startTrace(ctx, cfg.Server.Name, method)
	defer func() { endTrace(err) }()
{{- end }}
	defer func() {
		if recovered := recover(); recovered != nil {
			message := fmt.Sprint(recovered)
			slog.ErrorContext(ctx, "panic recovered: "+message, "operation", "recover_panic", "outcome", "failure", "method", method, "error", message, "stack", string(debug.Stack()))
			err = status.Error(codes.Internal, "internal server error")
		}
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			err = status.FromContextError(err).Err()
		}
		address := ""
		if remote, ok := peer.FromContext(ctx); ok && remote.Addr != nil {
			address = remote.Addr.String()
		}
		code := status.Code(err)
		duration := time.Since(started).Milliseconds()
		slog.InfoContext(ctx, fmt.Sprintf("%s %s %dms", method, code, duration),
			"method", method, "grpc_code", int(code), "grpc_status", code.String(), "duration_ms", duration, "remote_addr", address)
	}()
	ctx, err = authorizeCall(ctx, cfg, authenticator, authorizer, method)
	if err != nil {
		return err
	}
	return next(ctx)
}

func authorizeCall(ctx context.Context, cfg *config.Config, authenticator *authn.Manager, authorizer modules.GRPCPermissionAuthorizer, method string) (context.Context, error) {
	if isPublicRPCMethod(cfg, method) {
		return ctx, nil
	}
	if authenticator == nil {
		return ctx, status.Error(codes.Unauthenticated, "authentication required")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	authValues := md.Get("authorization")
	if len(authValues) != 1 {
		return ctx, status.Error(codes.Unauthenticated, "authentication required")
	}
	ctx, err := authenticator.AuthenticateBearer(ctx, authValues[0])
	if err != nil {
		return ctx, mapAuthError(ctx, method, err)
	}
	scopeValues := md.Get(strings.ToLower(authn.PermissionScopeHeader))
	ctx, err = authn.ScopeContext(ctx, scopeValues, len(scopeValues) > 0)
	if err != nil {
		return ctx, status.Error(codes.InvalidArgument, err.Error())
	}
	securityChecked := false
	if security, ok := authorizer.(modules.GRPCSecurityPolicy); ok {
		if err := security.CheckGRPCSecurity(ctx); err != nil {
			return ctx, mapAuthError(ctx, method, err)
		}
		securityChecked = true
	} else if grpcSecurityPolicyRequired(cfg) {
		return ctx, status.Error(codes.PermissionDenied, "security policy unavailable")
	}
	if cfg != nil && cfg.Auth.Authorization.Enabled {
		if authorizer == nil {
			return ctx, status.Error(codes.PermissionDenied, "authorization unavailable")
		}
		var allowed bool
		if securityChecked {
			if methodOnly, ok := authorizer.(interface {
				AuthorizeGRPCMethod(context.Context, string) (bool, error)
			}); ok {
				allowed, err = methodOnly.AuthorizeGRPCMethod(ctx, method)
			} else {
				allowed, err = authorizer.AuthorizeGRPC(ctx, method)
			}
		} else {
			allowed, err = authorizer.AuthorizeGRPC(ctx, method)
		}
		if err != nil {
			return ctx, mapAuthError(ctx, method, err)
		}
		if !allowed {
			return ctx, status.Error(codes.PermissionDenied, "permission denied")
		}
	}
	return ctx, nil
}

func isPublicRPCMethod(cfg *config.Config, method string) bool {
	if strings.HasPrefix(method, "/grpc.health.v1.Health/") {
		return true
	}
	if cfg != nil && cfg.GRPC.Reflection &&
		(strings.HasPrefix(method, "/grpc.reflection.v1.ServerReflection/") || strings.HasPrefix(method, "/grpc.reflection.v1alpha.ServerReflection/")) {
		return true
	}
	return false
}

func mapAuthError(ctx context.Context, method string, err error) error {
	switch {
	case errors.Is(err, authn.ErrUnauthorized), apperror.Code(err) == "AUTH_UNAUTHORIZED":
		return status.Error(codes.Unauthenticated, "authentication required")
	case errors.Is(err, authn.ErrPasswordResetRequired):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, authn.ErrPermissionScopeInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case apperror.Code(err) == "AUTH_EMAIL_BINDING_REQUIRED",
		apperror.Code(err) == "AUTH_STEP_UP_REQUIRED",
		apperror.Code(err) == "AUTH_TOTP_ENROLLMENT_REQUIRED":
		return status.Error(codes.PermissionDenied, err.Error())
	case apperror.Code(err) == "AUTH_VERIFICATION_RATE_LIMITED":
		return status.Error(codes.ResourceExhausted, err.Error())
	case apperror.Code(err) == "AUTH_VERIFICATION_UNAVAILABLE":
		return status.Error(codes.Unavailable, err.Error())
	default:
		slog.ErrorContext(ctx, "grpc auth check failed: "+err.Error(), "operation", "grpc_auth_check", "outcome", "failure", "method", method, "error", err)
		return status.Error(codes.Internal, "internal server error")
	}
}
