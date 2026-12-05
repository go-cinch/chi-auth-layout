package role

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/report"
)

func (m *Module) GetSelected(ctx context.Context, id int64, fields report.Fields) (*Role, error) {
	if err := fields.Validate(listFields...); err != nil {
		return nil, err
	}
	if fields == nil {
		return m.Get(ctx, id)
	}
	if id <= 0 {
		return nil, ErrInvalid
	}
	var value Role
	projection := listProjection(&value, fields)
	err := m.store.SQL(ctx).QueryRow(ctx, projection.SQL("t_role")+" WHERE id = $1", id).Scan(projection.Targets...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query role detail: %w", err)
	}
	items := []Role{value}
	if err := m.enrichSelected(ctx, items, fields); err != nil {
		return nil, err
	}
	return &items[0], nil
}
