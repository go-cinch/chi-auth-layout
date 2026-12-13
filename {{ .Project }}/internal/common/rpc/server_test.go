package rpc

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/test/bufconn"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
)

type testModule struct{}

func (testModule) GRPC(r grpc.ServiceRegistrar) {
	r.RegisterService(&grpc.ServiceDesc{ServiceName: "test.Service", HandlerType: (*interface{})(nil)}, struct{}{})
}

type stubGRPCAuthorizer struct {
	allow           bool
	err             error
	securityErr     error
	seen            string
	scope           string
	secChecked      bool
	methodOnlyCalls int
	authorizeCalls  int
}

func (s *stubGRPCAuthorizer) AuthorizeGRPC(ctx context.Context, method string) (bool, error) {
	s.authorizeCalls++
	s.seen = method
	s.scope = authn.PermissionScope(ctx)
	return s.allow, s.err
}

func (s *stubGRPCAuthorizer) CheckGRPCSecurity(context.Context) error {
	s.secChecked = true
	return s.securityErr
}

type stubSplitGRPCAuthorizer struct {
	stubGRPCAuthorizer
}

func (s *stubSplitGRPCAuthorizer) AuthorizeGRPCMethod(ctx context.Context, method string) (bool, error) {
	s.methodOnlyCalls++
	s.seen = method
	s.scope = authn.PermissionScope(ctx)
	return s.allow, s.err
}

type authzOnlyGRPCAuthorizer struct{}

func (authzOnlyGRPCAuthorizer) AuthorizeGRPC(context.Context, string) (bool, error) {
	return true, nil
}

func newTestAuthenticator(t *testing.T) *authn.Manager {
	t.Helper()
	manager, err := authn.New("test", "0123456789abcdef0123456789abcdef", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestNewServerAndShutdown(t *testing.T) {
	authenticator := newTestAuthenticator(t)
	cfg := &config.Config{}
	cfg.GRPC.Reflection = true
	server, err := NewServer(cfg, authenticator, nil, testModule{})
	if err != nil {
		t.Fatal(err)
	}
	services := server.GetServiceInfo()
	for _, name := range []string{"test.Service", "grpc.health.v1.Health", "grpc.reflection.v1.ServerReflection"} {
		if _, ok := services[name]; !ok {
			t.Fatalf("missing service %s", name)
		}
	}
	if err := Shutdown(t.Context(), server); err != nil {
		t.Fatal(err)
	}
	if _, err := NewServer(nil, authenticator, nil); err == nil {
		t.Fatal("nil config accepted")
	}
	if _, err := NewServer(cfg, authenticator, nil, nil); err == nil {
		t.Fatal("nil module accepted")
	}
	if _, err := NewServer(cfg, nil, nil, testModule{}); err == nil {
		t.Fatal("mounted grpc module without authenticator accepted")
	}
	authzCfg := &config.Config{}
	authzCfg.Auth.Authorization.Enabled = true
	if _, err := NewServer(authzCfg, authenticator, nil, testModule{}); err == nil {
		t.Fatal("mounted grpc module with authorization enabled and nil authorizer accepted")
	}
	if _, err := NewServer(authzCfg, authenticator, &stubGRPCAuthorizer{allow: true}, testModule{}); err != nil {
		t.Fatalf("valid authz server failed: %v", err)
	}
	// TOTP.Enabled=true requires security policy even when RequireBinding=false.
	totpEnabledCfg := &config.Config{}
	totpEnabledCfg.Auth.TOTP.Enabled = true
	if _, err := NewServer(totpEnabledCfg, authenticator, nil, testModule{}); err == nil {
		t.Fatal("mounted grpc module with TOTP enabled and nil security policy accepted")
	}
	if _, err := NewServer(totpEnabledCfg, authenticator, authzOnlyGRPCAuthorizer{}, testModule{}); err == nil {
		t.Fatal("mounted grpc module with TOTP enabled and non-security authorizer accepted")
	}
	if _, err := NewServer(totpEnabledCfg, authenticator, &stubGRPCAuthorizer{allow: true}, testModule{}); err != nil {
		t.Fatalf("valid TOTP enabled server failed: %v", err)
	}
	// Disabled TOTP/Email with RequireBinding=true should not falsely reject startup.
	disabledBindCfg := &config.Config{}
	disabledBindCfg.Auth.TOTP.Enabled = false
	disabledBindCfg.Auth.TOTP.RequireBinding = true
	disabledBindCfg.Email.Enabled = false
	disabledBindCfg.Auth.Email.RequireBinding = true
	if _, err := NewServer(disabledBindCfg, authenticator, nil, testModule{}); err != nil {
		t.Fatalf("disabled TOTP/Email with RequireBinding=true falsely rejected: %v", err)
	}
	// Enabled Email + RequireBinding=true requires security policy.
	emailReqCfg := &config.Config{}
	emailReqCfg.Email.Enabled = true
	emailReqCfg.Auth.Email.RequireBinding = true
	if _, err := NewServer(emailReqCfg, authenticator, nil, testModule{}); err == nil {
		t.Fatal("mounted grpc module with enabled email requireBinding and nil security policy accepted")
	}
}

func TestShutdownDeadline(t *testing.T) {
	server, err := NewServer(&config.Config{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	conn, err := grpc.NewClient("passthrough:///health", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	watch, err := healthpb.NewHealthClient(conn).Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := watch.Recv(); err != nil {
		t.Fatal(err)
	}
	stopping, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if err := Shutdown(stopping, server); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown: %v", err)
	}
	if _, err := watch.Recv(); err == nil {
		t.Fatal("stream remained open after forced shutdown")
	}
}
