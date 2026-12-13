package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
)

type resetValidator struct{ reset bool }

func (v resetValidator) ValidateIdentity(context.Context, authn.Identity) error { return nil }

func (v resetValidator) ResolveIdentity(_ context.Context, identity authn.Identity) (authn.Identity, error) {
	identity.PasswordResetRequired = v.reset
	return identity, nil
}

func authedRPCContext(t *testing.T, base context.Context, authenticator *authn.Manager, identity authn.Identity, extra ...string) context.Context {
	t.Helper()
	if !identity.Methods.Valid() {
		identity.Methods = authn.Methods{Primary: authn.Password}
	}
	if identity.Username == "" {
		identity.Username = "alice"
	}
	if identity.CredentialVersion <= 0 {
		identity.CredentialVersion = 1
	}
	token, _, err := authenticator.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	pairs := append([]string{"authorization", "Bearer " + token}, extra...)
	return metadata.NewIncomingContext(base, metadata.Pairs(pairs...))
}

func TestUnary(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	authenticator := newTestAuthenticator(t)
	cfg := &config.Config{}
	cfg.GRPC.Timeout = time.Millisecond
	ctx := peer.NewContext(t.Context(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}})
	ctx = authedRPCContext(t, ctx, authenticator, authn.Identity{UserID: 7, Code: "alice"})
	method := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Call"}
	for _, test := range []struct {
		name    string
		code    codes.Code
		handler grpc.UnaryHandler
	}{
		{"ok", codes.OK, func(context.Context, any) (any, error) { return "ok", nil }},
		{"timeout", codes.DeadlineExceeded, func(ctx context.Context, _ any) (any, error) { <-ctx.Done(); return nil, nil }},
		{"canceled", codes.Canceled, func(context.Context, any) (any, error) { return nil, context.Canceled }},
		{"panic", codes.Internal, func(context.Context, any) (any, error) { panic("boom") }},
		{"application error", codes.NotFound, func(context.Context, any) (any, error) { return nil, status.Error(codes.NotFound, "missing") }},
	} {
		output.Reset()
		_, err := Unary(cfg, authenticator, nil)(ctx, "secret-request", method, test.handler)
		if status.Code(err) != test.code {
			t.Fatalf("%s: %v", test.name, err)
		}
		if !strings.Contains(output.String(), method.FullMethod+" "+test.code.String()) || strings.Contains(output.String(), "secret-request") || !strings.Contains(output.String(), "127.0.0.1:1234") {
			t.Fatalf("log: %s", output.String())
		}
		entries := readRPCLogs(t, &output)
		entry := entries[len(entries)-1]
		duration := assertRPCLogFields(t, entry, method.FullMethod, test.code)
		if entry["msg"] != fmt.Sprintf("%s %s %dms", method.FullMethod, test.code, duration) || entry["remote_addr"] != "127.0.0.1:1234" {
			t.Fatalf("access log: %#v", entry)
		}
		if test.name == "panic" {
			if len(entries) != 2 || entries[0]["error"] != "boom" || entries[0]["msg"] != "panic recovered: boom" || entries[0]["method"] != method.FullMethod || entries[0]["operation"] != "recover_panic" || entries[0]["outcome"] != "failure" {
				t.Fatalf("panic log: %#v", entries)
			}
			if stack, ok := entries[0]["stack"].(string); !ok || stack == "" {
				t.Fatalf("panic stack: %#v", entries[0])
			}
		} else if len(entries) != 1 {
			t.Fatalf("unexpected logs: %#v", entries)
		}
	}
}

func TestUnaryAuthAndAuthorization(t *testing.T) {
	authenticator := newTestAuthenticator(t)
	cfg := &config.Config{}
	cfg.Auth.Authorization.Enabled = true
	method := &grpc.UnaryServerInfo{FullMethod: "/auth.v1.Service/DoAction"}
	noop := func(ctx context.Context, _ any) (any, error) {
		identity, ok := authn.FromContext(ctx)
		if !ok {
			t.Fatal("missing identity in handler context")
		}
		return identity.UserID, nil
	}

	if _, err := Unary(cfg, authenticator, &stubGRPCAuthorizer{allow: true})(t.Context(), nil, method, noop); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated call = %v, want Unauthenticated", err)
	}
	if _, err := Unary(cfg, nil, &stubGRPCAuthorizer{allow: true})(t.Context(), nil, method, noop); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("nil authenticator call = %v, want Unauthenticated", err)
	}
	if _, err := Unary(cfg, authenticator, nil)(t.Context(), nil, &grpc.UnaryServerInfo{FullMethod: "/grpc.health.v1.Health/Check"}, func(context.Context, any) (any, error) { return "ok", nil }); err != nil {
		t.Fatalf("health check failed: %v", err)
	}
	if _, err := Unary(cfg, authenticator, nil)(t.Context(), nil, &grpc.UnaryServerInfo{FullMethod: "/grpc.reflection.v1.ServerReflection/ServerReflectionInfo"}, func(context.Context, any) (any, error) { return "ok", nil }); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("disabled reflection = %v, want Unauthenticated", err)
	}
	reflectionCfg := &config.Config{}
	reflectionCfg.GRPC.Reflection = true
	if _, err := Unary(reflectionCfg, authenticator, nil)(t.Context(), nil, &grpc.UnaryServerInfo{FullMethod: "/grpc.reflection.v1.ServerReflection/ServerReflectionInfo"}, func(context.Context, any) (any, error) { return "ok", nil }); err != nil {
		t.Fatalf("enabled reflection = %v", err)
	}

	resetAuth, err := authn.New("test", "0123456789abcdef0123456789abcdef", time.Hour, resetValidator{reset: true})
	if err != nil {
		t.Fatal(err)
	}
	resetCtx := authedRPCContext(t, t.Context(), resetAuth, authn.Identity{UserID: 7, Code: "alice", SessionID: "sid-1"})
	if _, err := Unary(cfg, resetAuth, &stubGRPCAuthorizer{allow: true})(resetCtx, nil, method, noop); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("password reset identity = %v, want PermissionDenied", err)
	}

	badScopeCtx := authedRPCContext(t, t.Context(), authenticator, authn.Identity{UserID: 7, Code: "alice"}, "x-auth-scope", "INVALID SCOPE")
	if _, err := Unary(cfg, authenticator, &stubGRPCAuthorizer{allow: true})(badScopeCtx, nil, method, noop); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid scope = %v, want InvalidArgument", err)
	}

	validCtx := authedRPCContext(t, t.Context(), authenticator, authn.Identity{UserID: 7, Code: "alice"}, "x-auth-scope", "h5")
	if _, err := Unary(cfg, authenticator, nil)(validCtx, nil, method, noop); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("missing authorizer = %v, want PermissionDenied", err)
	}
	if _, err := Unary(cfg, authenticator, &stubGRPCAuthorizer{allow: false})(validCtx, nil, method, noop); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("denied call = %v, want PermissionDenied", err)
	}
	if _, err := Unary(cfg, authenticator, &stubGRPCAuthorizer{err: apperror.New("AUTH_EMAIL_BINDING_REQUIRED", "bind email")})(validCtx, nil, method, noop); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("email binding required = %v, want PermissionDenied", err)
	}
	if _, err := Unary(cfg, authenticator, &stubGRPCAuthorizer{err: errors.New("db down")})(validCtx, nil, method, noop); status.Code(err) != codes.Internal {
		t.Fatalf("authorizer internal error = %v, want Internal", err)
	}

	authorizer := &stubGRPCAuthorizer{allow: true}
	resp, err := Unary(cfg, authenticator, authorizer)(validCtx, nil, method, noop)
	if err != nil || resp != int64(7) {
		t.Fatalf("authorized call = resp=%v err=%v", resp, err)
	}
	if authorizer.seen != method.FullMethod || authorizer.scope != "h5" || !authorizer.secChecked {
		t.Fatalf("authorizer received method=%q scope=%q secChecked=%v", authorizer.seen, authorizer.scope, authorizer.secChecked)
	}

	// Mandatory security policies (TOTP enrollment & email binding) must still
	// be enforced when RBAC (auth.authorization.enabled) is disabled.
	noRBACCfg := &config.Config{}
	noRBACCfg.Auth.Authorization.Enabled = false
	totpBlocked := &stubGRPCAuthorizer{allow: true, securityErr: apperror.New("AUTH_TOTP_ENROLLMENT_REQUIRED", "enroll totp")}
	if _, err := Unary(noRBACCfg, authenticator, totpBlocked)(validCtx, nil, method, noop); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("no-RBAC TOTP enrollment required = %v, want PermissionDenied", err)
	}
	if !totpBlocked.secChecked || totpBlocked.seen != "" {
		t.Fatalf("unexpected no-RBAC TOTP check state: secChecked=%v seen=%q", totpBlocked.secChecked, totpBlocked.seen)
	}
	emailBlocked := &stubGRPCAuthorizer{allow: true, securityErr: apperror.New("AUTH_EMAIL_BINDING_REQUIRED", "bind email")}
	if err := Stream(noRBACCfg, authenticator, emailBlocked)(nil, &fakeStream{ctx: validCtx}, &grpc.StreamServerInfo{FullMethod: method.FullMethod}, func(any, grpc.ServerStream) error {
		return nil
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("no-RBAC stream email binding required = %v, want PermissionDenied", err)
	}
	reqBindCfg := &config.Config{}
	reqBindCfg.Email.Enabled = true
	reqBindCfg.Auth.Email.RequireBinding = true
	if _, err := Unary(reqBindCfg, authenticator, nil)(validCtx, nil, method, noop); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("missing security policy when email requireBinding enabled = %v, want PermissionDenied", err)
	}
	totpOnCfg := &config.Config{}
	totpOnCfg.Auth.TOTP.Enabled = true
	if _, err := Unary(totpOnCfg, authenticator, nil)(validCtx, nil, method, noop); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("missing security policy when TOTP enabled = %v, want PermissionDenied", err)
	}
	// When authorizer supports AuthorizeGRPCMethod, RBAC avoids re-running security checks.
	split := &stubSplitGRPCAuthorizer{stubGRPCAuthorizer: stubGRPCAuthorizer{allow: true}}
	if _, err := Unary(cfg, authenticator, split)(validCtx, nil, method, noop); err != nil {
		t.Fatalf("split authorizer failed: %v", err)
	}
	if !split.secChecked || split.methodOnlyCalls != 1 || split.authorizeCalls != 0 {
		t.Fatalf("unexpected split authorizer counts: sec=%v methodOnly=%d fullAuthz=%d", split.secChecked, split.methodOnlyCalls, split.authorizeCalls)
	}
}

type fakeStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *fakeStream) Context() context.Context { return s.ctx }

func TestStream(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	authenticator := newTestAuthenticator(t)
	cfg := &config.Config{}
	cfg.GRPC.Timeout = time.Millisecond
	expected := errors.New("handler error")
	ctx := authedRPCContext(t, t.Context(), authenticator, authn.Identity{UserID: 7, Code: "alice"})
	err := Stream(cfg, authenticator, nil)(nil, &fakeStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: "/test.Service/Stream"}, func(_ any, stream grpc.ServerStream) error {
		if _, ok := stream.Context().Deadline(); ok { // t.Context normally has no deadline, compare instead of assuming.
			original, originalOK := t.Context().Deadline()
			actual, _ := stream.Context().Deadline()
			if !originalOK || !actual.Equal(original) {
				t.Error("unary deadline applied to stream")
			}
		}
		return expected
	})
	if !errors.Is(err, expected) {
		t.Fatal(err)
	}
	entries := readRPCLogs(t, &output)
	if len(entries) != 1 {
		t.Fatalf("logs: %#v", entries)
	}
	duration := assertRPCLogFields(t, entries[0], "/test.Service/Stream", codes.Unknown)
	if entries[0]["msg"] != fmt.Sprintf("/test.Service/Stream Unknown %dms", duration) || entries[0]["remote_addr"] != "" {
		t.Fatalf("stream log: %#v", entries[0])
	}
}

func readRPCLogs(t *testing.T, output *bytes.Buffer) []map[string]any {
	t.Helper()
	decoder := json.NewDecoder(output)
	decoder.UseNumber()
	var entries []map[string]any
	for {
		var entry map[string]any
		if err := decoder.Decode(&entry); err == io.EOF {
			return entries
		} else if err != nil {
			t.Fatalf("invalid JSON log: %v", err)
		}
		entries = append(entries, entry)
	}
}

func assertRPCLogFields(t *testing.T, entry map[string]any, method string, code codes.Code) int64 {
	t.Helper()
	if entry["method"] != method || entry["grpc_code"] != json.Number(fmt.Sprint(int(code))) || entry["grpc_status"] != code.String() {
		t.Fatalf("rpc fields: %#v", entry)
	}
	duration, ok := entry["duration_ms"].(json.Number)
	if !ok {
		t.Fatalf("duration is not a number: %#v", entry)
	}
	milliseconds, err := duration.Int64()
	if err != nil || milliseconds < 0 {
		t.Fatalf("invalid duration: %#v", entry)
	}
	return milliseconds
}
