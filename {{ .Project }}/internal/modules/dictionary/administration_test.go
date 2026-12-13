package dictionary

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestProtectedDictionaryMutations(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	protectedKeys := []string{
		UIPreferencePCBaseKey,
		UIPreferenceDictionaryKey,
		ArtPreferenceDictionaryKey,
		ShadcnPreferenceDictionaryKey,
		TailPreferenceDictionaryKey,
	}
	for _, key := range protectedKeys {
		if _, err := m.Create(ctx, CreateDictionaryInput{Key: key, Name: "Built-in", Value: json.RawMessage(`{}`)}); !errors.Is(err, ErrCatalogProtected) {
			t.Fatalf("create %s: want ErrCatalogProtected, got %v", key, err)
		}
	}

	ordinary, err := m.Create(ctx, CreateDictionaryInput{Key: "CUSTOM_TEST", Name: "Custom", Value: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}

	// Renaming an ordinary dictionary onto a protected preference key is rejected.
	targetPref := UIPreferenceDictionaryKey
	if _, err := m.Update(ctx, ordinary.ID, UpdateDictionaryInput{Key: &targetPref}); !errors.Is(err, ErrCatalogProtected) {
		t.Fatalf("rename onto preference key: want ErrCatalogProtected, got %v", err)
	}

	rename, disabled := "NEW_KEY", false
	raw := json.RawMessage(`{}`)
	for _, targetKey := range []string{UIPreferencePCBaseKey, UIPreferenceDictionaryKey} {
		id := lookupDictionaryID(t, store, targetKey)
		for _, input := range []UpdateDictionaryInput{
			{Key: &rename}, {Enabled: &disabled}, {Value: raw},
		} {
			if _, err := m.Update(ctx, id, input); !errors.Is(err, ErrCatalogProtected) {
				t.Fatalf("key=%s input=%+v err=%v", targetKey, input, err)
			}
		}
	}

	prefID := lookupDictionaryID(t, store, UIPreferenceDictionaryKey)
	for _, ids := range [][]int64{
		{prefID},
		{ordinary.ID, prefID},
	} {
		if err := m.Delete(ctx, ids...); !errors.Is(err, ErrCatalogProtected) {
			t.Fatalf("delete %v: want ErrCatalogProtected, got %v", ids, err)
		}
	}
	// Batch delete rollback left the ordinary dictionary intact.
	if _, _, err := m.getCached(ctx, ordinary.ID); err != nil {
		t.Fatalf("ordinary dictionary lost after rolled-back batch delete: %v", err)
	}

	// Editing description on a UI preference key is allowed.
	desc := "Updated description"
	updated, err := m.Update(ctx, prefID, UpdateDictionaryInput{Description: &desc})
	if err != nil || updated.Description != desc {
		t.Fatalf("preference metadata edit: updated=%+v err=%v", updated, err)
	}
}

func TestProtectedSystemDictionaryMutations(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	systemKeys := []string{
		TimezoneDictionaryKey,
		PointCaptchaEnglishDictionaryKey,
		PointCaptchaChineseDictionaryKey,
	}
	for _, key := range systemKeys {
		if _, err := m.Create(ctx, CreateDictionaryInput{Key: key, Name: "System", Value: json.RawMessage(`["A"]`)}); !errors.Is(err, ErrCatalogProtected) {
			t.Fatalf("create %s: want ErrCatalogProtected, got %v", key, err)
		}
	}

	ordinary, err := m.Create(ctx, CreateDictionaryInput{Key: "CUSTOM_KEY", Name: "Custom", Value: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}

	rename, disabled, enabled := "RENAMED_KEY", false, true
	for _, key := range systemKeys {
		sysID := lookupDictionaryID(t, store, key)
		// Renaming or disabling a system key is rejected.
		for _, input := range []UpdateDictionaryInput{
			{Key: &rename},
			{Enabled: &disabled},
		} {
			if _, err := m.Update(ctx, sysID, input); !errors.Is(err, ErrCatalogProtected) {
				t.Fatalf("key=%s input=%+v: want ErrCatalogProtected, got %v", key, input, err)
			}
		}
		// Renaming an ordinary dictionary onto a system key is rejected.
		target := key
		if _, err := m.Update(ctx, ordinary.ID, UpdateDictionaryInput{Key: &target}); !errors.Is(err, ErrCatalogProtected) {
			t.Fatalf("rename onto %s: want ErrCatalogProtected, got %v", key, err)
		}
		// Deleting a system key is rejected (both single and batch).
		if err := m.Delete(ctx, ordinary.ID, sysID); !errors.Is(err, ErrCatalogProtected) {
			t.Fatalf("delete %s: want ErrCatalogProtected, got %v", key, err)
		}
	}

	// Updating value (with enabled=true and unchanged key) on a system key is allowed.
	captchaID := lookupDictionaryID(t, store, PointCaptchaEnglishDictionaryKey)
	sameKey := PointCaptchaEnglishDictionaryKey
	nextValue := json.RawMessage(`["A","B","C"]`)
	updated, err := m.Update(ctx, captchaID, UpdateDictionaryInput{Key: &sameKey, Value: nextValue, Enabled: &enabled})
	if err != nil {
		t.Fatalf("system key value edit: %v", err)
	}
	var got []string
	if err := json.Unmarshal(updated.Value, &got); err != nil || len(got) != 3 || got[0] != "A" || got[2] != "C" {
		t.Fatalf("system key updated value = %s, err = %v", updated.Value, err)
	}

	// Invalid timezone catalog payload on TIMEZONE_OPTIONS is rejected and rolled back.
	tzID := lookupDictionaryID(t, store, TimezoneDictionaryKey)
	if _, err := m.Update(ctx, tzID, UpdateDictionaryInput{Value: json.RawMessage(`{}`)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid timezone update: want ErrInvalid, got %v", err)
	}
}

func TestDictionaryRuneLengthValidation(t *testing.T) {
	t.Parallel()
	m, _, _ := newTestModule(t)
	longChinese := "数据字典中文名称测试"                                                 // 10 runes, 30 bytes
	name50 := longChinese + longChinese + longChinese + longChinese + longChinese // 50 runes, 150 bytes (> 100 bytes, <= 100 runes)
	name101 := name50 + name50 + "超"                                              // 101 runes

	if _, err := m.Create(t.Context(), CreateDictionaryInput{Key: "RUNE_TEST", Name: name101, Value: json.RawMessage(`{}`)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("101-rune name: want ErrInvalid, got %v", err)
	}
	if err := (&UpdateDictionaryInput{Name: &name101}).validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("update 101-rune name: want ErrInvalid, got %v", err)
	}
	if err := (&UpdateDictionaryInput{Name: &name50}).validate(); err != nil {
		t.Fatalf("update 50-rune Chinese name rejected: %v", err)
	}
	created, err := m.Create(t.Context(), CreateDictionaryInput{Key: "RUNE_TEST", Name: name50, Value: json.RawMessage(`{}`)})
	if err != nil || created.Name != name50 {
		t.Fatalf("create 50-rune Chinese name: created=%+v err=%v", created, err)
	}
}
