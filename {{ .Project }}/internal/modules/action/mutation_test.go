package action

import (
	"context"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestMutationPermissionMetadataIsTransactionScoped(t *testing.T) {
	t.Parallel()
	store := dbtest.Open(t)
	calls := 0
	want := true
	ctx := db.WithMutationRecorder(t.Context(), WithPermissionMutation, func(tx context.Context) error {
		calls++
		if IsPermissionMutation(tx) != want {
			t.Fatal("permission annotation lost or leaked")
		}
		return nil
	})
	if err := store.MutationTx(ctx, func(tx context.Context) error { MarkPermissionMutation(tx); return nil }); err != nil {
		t.Fatal(err)
	}
	want = false
	if err := store.MutationTx(ctx, func(tx context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("failed mutation")
	if err := store.MutationTx(ctx, func(tx context.Context) error { MarkPermissionMutation(tx); return failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if calls != 2 || IsPermissionMutation(ctx) {
		t.Fatal("failed operation recorded or metadata leaked")
	}
	MarkPermissionMutation(t.Context())
}
