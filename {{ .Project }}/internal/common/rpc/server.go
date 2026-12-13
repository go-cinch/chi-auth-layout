package rpc

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/modules"
)

func NewServer(cfg *config.Config, authenticator *authn.Manager, authorizer modules.GRPCPermissionAuthorizer, mounted ...modules.GRPCModule) (*grpc.Server, error) {
	if cfg == nil {
		return nil, errors.New("grpc config is required")
	}
	if len(mounted) > 0 {
		if authenticator == nil {
			return nil, errors.New("grpc authenticator is required")
		}
		if cfg.Auth.Authorization.Enabled && authorizer == nil {
			return nil, errors.New("grpc authorizer is required")
		}
		if grpcSecurityPolicyRequired(cfg) {
			if _, ok := authorizer.(modules.GRPCSecurityPolicy); !ok {
				return nil, errors.New("grpc security policy is required")
			}
		}
	}
	server := grpc.NewServer(
		grpc.ChainUnaryInterceptor(Unary(cfg, authenticator, authorizer)),
		grpc.ChainStreamInterceptor(Stream(cfg, authenticator, authorizer)),
	)
	for _, module := range mounted {
		if module == nil {
			return nil, errors.New("grpc module is required")
		}
		module.GRPC(server)
	}
	checks := health.NewServer()
	checks.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	for name := range server.GetServiceInfo() {
		checks.SetServingStatus(name, healthpb.HealthCheckResponse_SERVING)
	}
	healthpb.RegisterHealthServer(server, checks)
	if cfg.GRPC.Reflection {
		reflection.Register(server)
	}
	return server, nil
}

func grpcSecurityPolicyRequired(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	return cfg.Auth.TOTP.Enabled || (cfg.Email.Enabled && cfg.Auth.Email.RequireBinding)
}

func Shutdown(ctx context.Context, server *grpc.Server) error {
	done := make(chan struct{})
	go func() { server.GracefulStop(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		server.Stop()
		return ctx.Err()
	}
}
