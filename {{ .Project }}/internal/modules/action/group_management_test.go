package action

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

type recordingGroupControlPolicy struct {
	actionPolicy
	scopes []string
}

func (p *recordingGroupControlPolicy) RequireActionGroupControlInScopes(_ context.Context, _ string, scopes []string) error {
	p.scopes = append([]string(nil), scopes...)
	return nil
}

func TestReorderGroupsRejectsOversizedDuplicateAndMalformedInputs(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	policy := &recordingGroupControlPolicy{actionPolicy: actionPolicy{allowed: true}}
	storage := &groupStorageStub{}
	m.SetPermissionAdministration(policy)
	m.SetGroupStorage(storage)
	ctx := t.Context()

	oversized := make([]string, maxGroupOrderEntries+1)
	for i := range oversized {
		oversized[i] = fmt.Sprintf("admin:system:g%04d", i)
	}

	for _, tc := range []struct {
		name  string
		order GroupOrder
	}{
		{
			name:  "oversized_order",
			order: GroupOrder{Order: oversized, ExpectedOrder: []string{}},
		},
		{
			name:  "oversized_expected_order",
			order: GroupOrder{Order: []string{}, ExpectedOrder: oversized},
		},
		{
			name:  "malformed_order_word",
			order: GroupOrder{Order: []string{"bad"}, ExpectedOrder: []string{}},
		},
		{
			name:  "malformed_expected_word",
			order: GroupOrder{Order: []string{}, ExpectedOrder: []string{"admin:onlytwo"}},
		},
		{
			name:  "duplicate_order_word",
			order: GroupOrder{Order: []string{"admin:system:user", "admin:system:user"}, ExpectedOrder: []string{}},
		},
		{
			name:  "duplicate_expected_word",
			order: GroupOrder{Order: []string{}, ExpectedOrder: []string{"admin:system:user", "admin:system:user"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := m.ReorderGroups(ctx, tc.order); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ReorderGroups(%s) = %v, want ErrInvalid", tc.name, err)
			}
		})
	}

	// Simulate a large HTTP JSON payload within the 1 MiB business body limit.
	manyA := make([]string, 30000)
	manyB := make([]string, 30000)
	for i := range manyA {
		manyA[i] = "a"
		manyB[i] = "b"
	}
	raw, err := json.Marshal(GroupOrder{Order: manyA, ExpectedOrder: manyB})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	m.HTTP().ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/group/order", bytes.NewReader(raw)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("oversized HTTP PATCH /group/order status = %d, want 400: %s", w.Code, w.Body.String())
	}
	if storage.refreshed != 0 {
		t.Fatalf("unexpected storage refresh count = %d", storage.refreshed)
	}
}

func TestReorderedGroupScopesDiffAndTrimming(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		expected []string
		next     []string
		want     []string
	}{
		{
			name:     "identical_lists",
			expected: []string{"admin:system:user", "mini:shop:order"},
			next:     []string{"admin:system:user", "mini:shop:order"},
			want:     nil,
		},
		{
			name:     "scoped_middle_swap_with_shared_prefix_and_suffix",
			expected: []string{"admin:system:user", "mini:shop:order", "mini:shop:refund", "partner:portal:home"},
			next:     []string{"admin:system:user", "mini:shop:refund", "mini:shop:order", "partner:portal:home"},
			want:     []string{"mini"},
		},
		{
			name:     "cross_scope_insertion_and_removal",
			expected: []string{"admin:system:user", "h5:mall:cart"},
			next:     []string{"admin:system:user", "app:feed:post"},
			want:     []string{"h5", "app"},
		},
		{
			name:     "multi_element_reorder_across_scopes",
			expected: []string{"admin:a:one", "mini:b:one", "partner:c:one", "h5:d:one"},
			next:     []string{"partner:c:one", "admin:a:one", "h5:d:one", "mini:b:one"},
			want:     []string{"admin", "mini"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := reorderedGroupScopes(tc.expected, tc.next)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("reorderedGroupScopes(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	m, _ := newTestModule(t)
	policy := &recordingGroupControlPolicy{actionPolicy: actionPolicy{allowed: true}}
	storage := &groupStorageStub{}
	m.SetPermissionAdministration(policy)
	m.SetGroupStorage(storage)
	err := m.ReorderGroups(t.Context(), GroupOrder{
		ExpectedOrder: []string{"admin:system:user", "mini:shop:order", "mini:shop:refund"},
		Order:         []string{"admin:system:user", "mini:shop:refund", "mini:shop:order"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(policy.scopes, []string{"mini"}) {
		t.Fatalf("recorded scopes = %v, want [mini]", policy.scopes)
	}
	if err := m.ReorderGroups(t.Context(), GroupOrder{
		ExpectedOrder: []string{strings.Repeat("a", 125) + ":b:c"},
		Order:         []string{},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("overlong group word = %v, want ErrInvalid", err)
	}
}
