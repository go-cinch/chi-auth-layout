package action

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

// Summary aggregates the complete resource set in one database snapshot.
func (m *Module) Summary(ctx context.Context, fields ...string) (*report.ManagementSummary, error) {
	selection := report.Fields(fields)
	if err := selection.Validate("total", "counts", "groups"); err != nil {
		return nil, err
	}
	value := report.New("resource", "menu", "button")
	value.Fields = selection
	if !selection.Has("counts") {
		var groups []byte
		projection := report.Projection{Fields: selection}
		projection.Add("total", `COUNT(*)`, &value.Total)
		projection.Add("groups", `COALESCE((SELECT json_agg(g ORDER BY g.count DESC, g.name) FROM (
 SELECT action_group AS name, COUNT(*) AS count FROM t_action GROUP BY action_group
 ) g), '[]'::json)`, &groups)
		from := "t_action"
		if !selection.Has("total") {
			from = ""
		}
		if err := m.store.SQL(ctx).QueryRow(ctx, projection.SQL(from)).Scan(projection.Targets...); err != nil {
			return nil, fmt.Errorf("summarize action: %w", err)
		}
		if selection.Has("groups") {
			if err := json.Unmarshal(groups, &value.Groups); err != nil {
				return nil, fmt.Errorf("decode summary groups: %w", err)
			}
		}
		return value, nil
	}

	rows, err := m.store.SQL(ctx).Query(ctx, `SELECT word, action_group, config FROM t_action`)
	if err != nil {
		return nil, fmt.Errorf("summarize action: %w", err)
	}
	defer rows.Close()

	var catalog localization.Catalog
	hasCatalog := m.catalogSource != nil
	if hasCatalog {
		catalog = m.catalogSource.Select(report.Fields{"resource_catalog"})
	}
	groupCounts := map[string]int64{}
	var resources, menus, buttons int64
	for rows.Next() {
		var word, group string
		var config Config
		if err := rows.Scan(&word, &group, &config); err != nil {
			return nil, fmt.Errorf("summarize action: %w", err)
		}
		value.Total++
		if selection.Has("groups") {
			groupCounts[group]++
		}
		resolved := config
		if hasCatalog {
			if computed, resolveErr := ResolveConfig(catalog, word, config); resolveErr == nil {
				resolved = computed
			}
		}
		if len(resolved.Endpoints) > 0 {
			resources++
		}
		if len(resolved.UI) > 0 {
			menus++
			for _, item := range resolved.UI {
				if len(item.ButtonKeys) > 0 {
					buttons++
					break
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("summarize action: %w", err)
	}
	value.Counts["resource"] = resources
	value.Counts["menu"] = menus
	value.Counts["button"] = buttons
	if selection.Has("groups") {
		for name, count := range groupCounts {
			value.Groups = append(value.Groups, report.ManagementGroup{Name: name, Count: count})
		}
		sort.Slice(value.Groups, func(i, j int) bool {
			if value.Groups[i].Count != value.Groups[j].Count {
				return value.Groups[i].Count > value.Groups[j].Count
			}
			return value.Groups[i].Name < value.Groups[j].Name
		})
	}
	return value, nil
}
