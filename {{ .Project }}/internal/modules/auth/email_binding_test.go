package auth

import (
	"testing"
)

func TestDisabledEmailDoesNotRequireBinding(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	sender := attachTestEmail(t, m)
	sender.disabled = true
	m.emailCodes.config.RequireBinding = true
	ctx := authenticatedContext(t, manager, m.sessions)
	var info UserInfo
	if err := m.populateEmailInfo(ctx, &info); err != nil || info.EmailBindingRequired {
		t.Fatalf("unexpected binding policy: required=%t, err=%v", info.EmailBindingRequired, err)
	}
	if err := m.checkEmailTarget(ctx, "GET", "/user"); err != nil {
		t.Fatal(err)
	}
}
