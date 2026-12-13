package metadata

import (
	"encoding/json"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestWriteAndDeleteActionNamesAndCatalog(t *testing.T) {
	t.Parallel()
	m, store, _ := openMinimalModule(t)
	ctx := t.Context()

	// Seed a third (disabled) locale and action labels across all three locales.
	dbtest.Exec(t, store, `UPDATE t_system_locale SET messages = '{"backend":{},"frontend":{"actions":{"admin:read:system:user":"查看用户","admin:read:system:keep":"保留"}}}'::jsonb WHERE tag = 'zh-CN'`)
	dbtest.Exec(t, store, `UPDATE t_system_locale SET messages = '{"backend":{},"frontend":{"actions":{"admin:read:system:user":"Read users"}}}'::jsonb WHERE tag = 'en-US'`)
	dbtest.Exec(t, store, `INSERT INTO t_system_locale (sort, enabled, tag, name, messages) VALUES (2, FALSE, 'ja-JP', '日本語', '{"backend":{},"frontend":{"actions":{"admin:read:system:user":"ユーザー閲覧","admin:read:system:keep":"保持"}}}'::jsonb)`)

	// Rename oldWord -> word and override zh-CN & en-US while migrating ja-JP label.
	updated, err := m.WriteActionNames(ctx, "admin:read:system:user", "admin:list:system:user", map[string]string{
		"zh-CN": "查询用户",
		"en-US": "List users",
	})
	if err != nil || !updated {
		t.Fatalf("WriteActionNames() = (%v, %v), want true, nil", updated, err)
	}

	// Verify DB messages after rename.
	checkActionLabel := func(tag, word, want string) {
		t.Helper()
		var raw []byte
		if err := store.DB.QueryRow(ctx, `SELECT messages FROM t_system_locale WHERE tag = $1`, tag).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Frontend struct {
				Actions map[string]string `json:"actions"`
			} `json:"frontend"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if got := doc.Frontend.Actions[word]; got != want {
			t.Fatalf("locale %s action %s = %q, want %q", tag, word, got, want)
		}
	}
	checkActionLabel("zh-CN", "admin:list:system:user", "查询用户")
	checkActionLabel("en-US", "admin:list:system:user", "List users")
	checkActionLabel("ja-JP", "admin:list:system:user", "ユーザー閲覧")
	checkActionLabel("ja-JP", "admin:read:system:user", "")

	// Writing unchanged label is a no-op; empty string deletes the label.
	if updated, err := m.WriteActionNames(ctx, "", "admin:list:system:user", map[string]string{"en-US": "List users"}); err != nil || updated {
		t.Fatalf("unchanged WriteActionNames() = (%v, %v), want false, nil", updated, err)
	}
	if updated, err := m.WriteActionNames(ctx, "", "admin:list:system:user", map[string]string{"en-US": "   "}); err != nil || !updated {
		t.Fatalf("clear label WriteActionNames() = (%v, %v), want true, nil", updated, err)
	}
	checkActionLabel("en-US", "admin:list:system:user", "")

	// Unknown locale or NUL rune rejected.
	if _, err := m.WriteActionNames(ctx, "", "admin:list:system:user", map[string]string{"fr-FR": "Lister"}); !errors.Is(err, apperror.InvalidBody) {
		t.Fatalf("unknown locale err = %v, want InvalidBody", err)
	}
	if _, err := m.WriteActionNames(ctx, "", "admin:list:system:user", map[string]string{"zh-CN": "bad\x00name"}); !errors.Is(err, apperror.InvalidBody) {
		t.Fatalf("NUL name err = %v, want InvalidBody", err)
	}

	// DeleteActionNames removes keys across enabled and disabled locales; blank list is no-op.
	if updated, err := m.DeleteActionNames(ctx, []string{"", "   "}); err != nil || updated {
		t.Fatalf("empty DeleteActionNames() = (%v, %v), want false, nil", updated, err)
	}
	if updated, err := m.DeleteActionNames(ctx, []string{"admin:list:system:user"}); err != nil || !updated {
		t.Fatalf("DeleteActionNames() = (%v, %v), want true, nil", updated, err)
	}
	checkActionLabel("zh-CN", "admin:list:system:user", "")
	checkActionLabel("ja-JP", "admin:list:system:user", "")
	checkActionLabel("zh-CN", "admin:read:system:keep", "保留")

	// ActionCatalog reads from DB.
	catalog, err := m.ActionCatalog(ctx)
	if err != nil {
		t.Fatalf("ActionCatalog failed: %v", err)
	}
	if catalog.DefaultLocale != "zh-CN" {
		t.Fatalf("DefaultLocale = %q, want zh-CN", catalog.DefaultLocale)
	}
	m.RefreshActionNames(ctx)

	// Missing metadata row handling.
	dbtest.Exec(t, store, `DELETE FROM t_system_metadata WHERE id = 1`)
	if _, err := m.WriteActionNames(ctx, "", "admin:list:system:user", map[string]string{"zh-CN": "x"}); !errors.Is(err, apperror.InvalidBody) {
		t.Fatalf("WriteActionNames missing metadata = %v, want InvalidBody", err)
	}
	if updated, err := m.DeleteActionNames(ctx, []string{"admin:read:system:keep"}); err != nil || updated {
		t.Fatalf("DeleteActionNames missing metadata = (%v, %v), want false, nil", updated, err)
	}
	if _, err := m.ActionCatalog(ctx); !errors.Is(err, apperror.InvalidBody) {
		t.Fatalf("ActionCatalog missing metadata = %v, want InvalidBody", err)
	}
}
