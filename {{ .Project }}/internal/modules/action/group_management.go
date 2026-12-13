package action

import (
	"context"
	"errors"
	"strings"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
)

var (
	ErrGroupConflict = apperror.New("ACTION_GROUP_CONFLICT", "The permission groups have changed. Refresh and try again.")
	ErrGroupNotEmpty = apperror.New("ACTION_GROUP_NOT_EMPTY", "The permission group is not empty.")
)

type GroupChange struct {
	Operation     string            `json:"operation"`
	Word          string            `json:"word"`
	OriginalWord  string            `json:"original_word,omitempty"`
	Names         map[string]string `json:"names,omitempty"`
	ExpectedNames map[string]string `json:"expected_names,omitempty"`
}

type GroupOrder struct {
	Order         []string `json:"order"`
	ExpectedOrder []string `json:"expected_order"`
}

type GroupStorage interface {
	WriteActionGroup(context.Context, GroupChange) (bool, error)
	WriteActionGroupOrder(context.Context, GroupOrder) (bool, error)
	RefreshActionGroups(context.Context)
}

func (m *Module) SetGroupStorage(storage GroupStorage) { m.groupStorage = storage }

func validGroupWord(word string) bool {
	parts := strings.Split(word, ":")
	if len(word) > 128 || len(parts) < 3 {
		return false
	}
	for _, part := range parts {
		if !segmentPattern.MatchString(part) {
			return false
		}
	}
	return true
}

func (m *Module) UpdateGroup(ctx context.Context, change GroupChange) error {
	if !validGroupWord(change.Word) {
		return ErrInvalid
	}
	control := ""
	switch change.Operation {
	case "create":
		if change.OriginalWord != "" || change.ExpectedNames != nil || len(change.Names) == 0 {
			return ErrInvalid
		}
		control = "create-group"
	case "update":
		if !validGroupWord(change.OriginalWord) || change.ExpectedNames == nil ||
			strings.SplitN(change.OriginalWord, ":", 2)[0] != strings.SplitN(change.Word, ":", 2)[0] {
			return ErrInvalid
		}
		control = "edit-group"
	case "delete":
		if change.OriginalWord != "" || change.Names != nil || change.ExpectedNames == nil {
			return ErrInvalid
		}
		control = "delete-group"
	default:
		return ErrInvalid
	}
	scope, _, _ := strings.Cut(change.Word, ":")
	return m.mutateGroups(ctx, control, []string{scope}, func(tx context.Context) (bool, error) {
		return m.groupStorage.WriteActionGroup(tx, change)
	})
}

const maxGroupOrderEntries = 512

func validGroupOrderList(words []string) bool {
	if words == nil || len(words) > maxGroupOrderEntries {
		return false
	}
	seen := make(map[string]struct{}, len(words))
	for _, word := range words {
		if !validGroupWord(word) {
			return false
		}
		if _, exists := seen[word]; exists {
			return false
		}
		seen[word] = struct{}{}
	}
	return true
}

func (m *Module) ReorderGroups(ctx context.Context, order GroupOrder) error {
	if !validGroupOrderList(order.Order) || !validGroupOrderList(order.ExpectedOrder) {
		return ErrInvalid
	}
	scopes := reorderedGroupScopes(order.ExpectedOrder, order.Order)
	return m.mutateGroups(ctx, "reorder-groups", scopes, func(tx context.Context) (bool, error) {
		return m.groupStorage.WriteActionGroupOrder(tx, order)
	})
}

func reorderedGroupScopes(expected, next []string) []string {
	for len(expected) > 0 && len(next) > 0 && expected[0] == next[0] {
		expected = expected[1:]
		next = next[1:]
	}
	for len(expected) > 0 && len(next) > 0 && expected[len(expected)-1] == next[len(next)-1] {
		expected = expected[:len(expected)-1]
		next = next[:len(next)-1]
	}
	n, m := len(expected), len(next)
	if n == 0 && m == 0 {
		return nil
	}
	stride := m + 1
	dp := make([]int32, (n+1)*stride)
	for i := n - 1; i >= 0; i-- {
		row := i * stride
		nextRow := (i + 1) * stride
		for j := m - 1; j >= 0; j-- {
			if expected[i] == next[j] {
				dp[row+j] = dp[nextRow+j+1] + 1
			} else if dp[nextRow+j] >= dp[row+j+1] {
				dp[row+j] = dp[nextRow+j]
			} else {
				dp[row+j] = dp[row+j+1]
			}
		}
	}
	seen := make(map[string]struct{})
	var scopes []string
	addScope := func(word string) {
		if scope, _, ok := strings.Cut(word, ":"); ok && scope != "" {
			if _, exists := seen[scope]; !exists {
				seen[scope] = struct{}{}
				scopes = append(scopes, scope)
			}
		}
	}
	i, j := 0, 0
	for i < n && j < m {
		if expected[i] == next[j] {
			i++
			j++
		} else if dp[(i+1)*stride+j] >= dp[i*stride+j+1] {
			addScope(expected[i])
			i++
		} else {
			addScope(next[j])
			j++
		}
	}
	for ; i < n; i++ {
		addScope(expected[i])
	}
	for ; j < m; j++ {
		addScope(next[j])
	}
	return scopes
}

type scopedGroupControlPolicy interface {
	RequireActionGroupControlInScopes(context.Context, string, []string) error
}

func (m *Module) mutateGroups(ctx context.Context, control string, scopes []string, write func(context.Context) (bool, error)) error {
	scoped, ok := m.administration.(scopedGroupControlPolicy)
	if !ok {
		return authn.ErrPermissionGrantRequired
	}
	if m.groupStorage == nil {
		return errors.New("permission group storage is unavailable")
	}
	var updated bool
	err := m.store.MutationTx(ctx, func(tx context.Context) error {
		if err := scoped.RequireActionGroupControlInScopes(tx, control, scopes); err != nil {
			return err
		}
		var err error
		updated, err = write(tx)
		if err == nil && updated {
			MarkPermissionMutation(tx)
		}
		return err
	})
	if err == nil && updated {
		m.groupStorage.RefreshActionGroups(ctx)
	}
	return err
}
