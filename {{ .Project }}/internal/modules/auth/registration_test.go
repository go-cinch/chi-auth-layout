package auth

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
)

func TestRegister(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	ctx, state := auditctx.WithState(t.Context())
	for _, username := range []string{"", "   ", "\t\n", strings.Repeat("a", 257)} {
		if err := m.Register(ctx, RegisterInput{Username: username, Password: "secret1"}); !errors.Is(err, ErrInvalidRegistration) {
			t.Fatalf("invalid username %q: %v", username, err)
		}
		if _, err := m.UsernameAvailability(ctx, username); !errors.Is(err, ErrInvalidRegistration) {
			t.Fatalf("invalid username availability %q: %v", username, err)
		}
	}
	if err := m.Register(ctx, RegisterInput{Username: "new-user", Password: "   "}); !errors.Is(err, ErrInvalidRegistration) {
		t.Fatalf("blank password: %v", err)
	}

	if err := m.Register(canceledContext(t), RegisterInput{Username: "new-user", Password: "secret1"}); err == nil || errors.Is(err, ErrInvalidRegistration) {
		t.Fatalf("canceled register: %v", err)
	}

	// Duplicate against existing seeded username rolls back cleanly without audit resource id.
	if err := m.Register(ctx, RegisterInput{Username: "readonly", Password: "secret1"}); !errors.Is(err, ErrUsernameExists) {
		t.Fatalf("duplicate username: %v", err)
	}
	if got := state.Snapshot().ResourceID; got != "" {
		t.Fatalf("rolled-back registration recorded target %q", got)
	}

	if err := m.Register(ctx, RegisterInput{Username: " New-User ", Password: "x"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	var userID int64
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_user WHERE username='new-user'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if event := state.Snapshot(); event.Operation != "register" || event.ResourceID != strconv.FormatInt(userID, 10) || event.UserID != 0 {
		t.Fatalf("registration audit: operation=%q target=%q actor=%d", event.Operation, event.ResourceID, event.UserID)
	}
}

func TestUsernameAvailability(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	ctx := t.Context()
	for _, username := range []string{"", "   ", "\t\n"} {
		if _, err := m.UsernameAvailability(ctx, username); !errors.Is(err, ErrInvalidRegistration) {
			t.Fatalf("invalid username %q: %v", username, err)
		}
	}
	value, err := m.UsernameAvailability(ctx, "new-user")
	if err != nil || !value.Available {
		t.Fatalf("available username: %#v %v", value, err)
	}
	value, err = m.UsernameAvailability(ctx, "readonly")
	if err != nil || value.Available {
		t.Fatalf("existing username: %#v %v", value, err)
	}
	if _, err := m.UsernameAvailability(canceledContext(t), "broken-user"); err == nil {
		t.Fatal("database failure was ignored")
	}
	value, err = m.UsernameAvailability(ctx, "  用户 名称  ")
	if err != nil || !value.Available {
		t.Fatalf("trimmed username: %#v %v", value, err)
	}
	value, err = m.UsernameAvailability(ctx, "  ReadOnly  ")
	if err != nil || value.Available {
		t.Fatalf("lowercased username: %#v %v", value, err)
	}
}
