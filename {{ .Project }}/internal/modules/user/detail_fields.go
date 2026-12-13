package user

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

var detailFields = append(append([]string{}, listFields...), "permission_sources")

// GetSelected preserves the legacy detail unless an explicit projection is supplied.
func (m *Module) GetSelected(ctx context.Context, id int64, fields report.Fields) (*User, error) {
	if err := fields.Validate(detailFields...); err != nil {
		return nil, err
	}
	if fields == nil {
		return m.Get(ctx, id)
	}
	if id <= 0 {
		return nil, ErrInvalid
	}
	var value User
	now := ""
	if fields.Has("status") || fields.Has("metadata") {
		now = db.NowMSExpr
	}
	projection := listProjection(&value, fields, now)
	if fields.Has("permission_sources") && !fields.Has("id") {
		projection.Require("u.id", &value.ID)
	}
	from := "t_user AS u"
	if needsUserSecurityJoin(fields) {
		from += " JOIN t_user_security AS s ON s.user_id = u.id"
	}
	err := m.store.SQL(ctx).QueryRow(ctx, projection.SQL(from)+" WHERE u.id = $1", id).Scan(projection.Targets...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query user detail: %w", err)
	}
	values, err := m.enrichSelected(ctx, []User{value}, fields)
	if err != nil {
		return nil, err
	}
	if fields.Has("permission_sources") {
		sources, err := m.permissionSources(ctx, id)
		if err != nil {
			return nil, err
		}
		values[0].PermissionSources = &sources
	}
	return &values[0], nil
}
