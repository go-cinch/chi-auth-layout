package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

// PermissionGroups owns action SQL and joins the metadata mutation transaction.
type PermissionGroups interface {
	ReconcilePermissionGroups(context.Context, map[string]string, []string) (bool, error)
}

func (m *Module) SetPermissionGroups(groups PermissionGroups) { m.permissionGroups = groups }

func (m *Module) reconcilePermissionGroups(ctx context.Context, before, after json.RawMessage, moves map[string]string) error {
	var previous localization.Catalog
	if err := json.Unmarshal(before, &previous); err != nil {
		return ErrInvalid
	}
	next, err := localization.Parse(after)
	if err != nil {
		return ErrInvalid
	}
	currentKeys := next.GroupKeys()
	previousKeys := previous.GroupKeys()
	for from, to := range moves {
		if !previousKeys[from] || currentKeys[from] || !currentKeys[to] || from == to || strings.Split(from, ":")[0] != strings.Split(to, ":")[0] {
			return ErrInvalid
		}
	}
	removed := []string{}
	for key := range previousKeys {
		if !currentKeys[key] && moves[key] == "" {
			removed = append(removed, key)
		}
	}
	if len(moves) == 0 && len(removed) == 0 {
		return nil
	}
	if m.permissionGroups == nil {
		return errors.New("permission group storage is unavailable")
	}
	empty, err := m.permissionGroups.ReconcilePermissionGroups(ctx, moves, removed)
	if err != nil {
		return err
	}
	if !empty {
		return ErrGroupNotEmpty
	}
	return nil
}
