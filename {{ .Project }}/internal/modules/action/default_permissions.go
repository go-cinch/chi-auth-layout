package action

import (
	"context"
	"fmt"
)

// DefaultUserCodes joins the account creation transaction. Read the committed
// system metadata and membership after taking a shared lock compatible with
// concurrent account creations while still serializing against exclusive
// metadata/action mutations. Explicit selections are checked by the caller
// before these policy grants are merged, so ordinary account creators do not
// need permission-grant authority.
func (m *Module) DefaultUserCodes(ctx context.Context, selected []string) ([]string, error) {
	executor := m.store.SQL(ctx)
	if _, err := executor.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended(COALESCE(current_schema(), ''), 73482301991337))`); err != nil {
		return nil, fmt.Errorf("lock default permission assignment: %w", err)
	}
	const query = `SELECT a.code
	FROM t_system_metadata AS m
	CROSS JOIN LATERAL JSONB_EACH(m.group_defaults) AS d(action_group, enabled)
	JOIN t_action AS a ON a.scope = SPLIT_PART(d.action_group, ':', 1) AND a.action_group = d.action_group
	JOIN t_system_scope AS s ON s.scope_key = a.scope AND s.enabled
	WHERE m.id = 1 AND d.enabled = 'true'::JSONB
	  AND COALESCE(a.config->>'permission_scope', '') <> '*'
	ORDER BY a.id`
	rows, err := executor.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query default permission codes: %w", err)
	}
	defer rows.Close()
	codes := append([]string{}, selected...)
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return NormalizeCodes(codes), nil
}
