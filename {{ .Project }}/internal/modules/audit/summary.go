package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/report"
)

type Bucket struct {
	MFAChallenge int64 `json:"mfa_challenge,omitempty"`
	At           int64 `json:"at"`
	EndedAt      int64 `json:"ended_at"`
	Success      int64 `json:"success"`
	Failure      int64 `json:"failure"`
}

type HeatCell struct {
	MFAChallenge int64 `json:"mfa_challenge,omitempty"`
	StartedAt    int64 `json:"started_at"`
	EndedAt      int64 `json:"ended_at"`
	Weekday      int   `json:"weekday"`
	Hour         int   `json:"hour"`
	Count        int64 `json:"count"`
	Failed       int64 `json:"failed"`
}
type Breakdown struct {
	Name   string `json:"name"`
	Total  int64  `json:"total"`
	Failed int64  `json:"failed"`
}
type Summary struct {
	fields             report.Fields
	HeatmapGranularity string      `json:"heatmap_granularity,omitempty"`
	BucketMS           int64       `json:"bucket_ms,omitempty"`
	Accounts           []Breakdown `json:"accounts,omitempty"`
	Sources            []Breakdown `json:"sources,omitempty"`
	Total              int64       `json:"total,omitempty"`
	Success            int64       `json:"success,omitempty"`
	Failed             int64       `json:"failed,omitempty"`
	UniqueUsers        int64       `json:"unique_users,omitempty"`
	UniqueIPs          int64       `json:"unique_ips,omitempty"`
	AverageMS          float64     `json:"average_ms,omitempty"`
	P95MS              float64     `json:"p95_ms,omitempty"`
	SuccessRate        float64     `json:"success_rate,omitempty"`
	From               *int64      `json:"from"`
	To                 *int64      `json:"to"`
	Trend              []Bucket    `json:"trend,omitempty"`
	Heatmap            []HeatCell  `json:"heatmap,omitempty"`
	Modules            []Breakdown `json:"modules,omitempty"`
	RepeatedFailures   []Breakdown `json:"repeated_failures,omitempty"`
}

func (m *Module) Summary(ctx context.Context, f Filter, fields ...string) (*Summary, error) {
	selection := report.Fields(fields)
	if err := selection.Validate("metrics", "trend", "heatmap", "modules", "accounts", "sources", "repeated_failures"); err != nil {
		return nil, ErrFilter
	}
	f, err := normalize(f, m.settings)
	if err != nil {
		return nil, err
	}
	clause, args := where(f)
	result := &Summary{fields: selection, Accounts: []Breakdown{}, Sources: []Breakdown{}, From: f.From, To: f.To, Trend: []Bucket{}, Heatmap: []HeatCell{}, Modules: []Breakdown{}, RepeatedFailures: []Breakdown{}}
	run := func(queryCtx context.Context) error {
		if selection.Has("metrics") {
			if err := m.loadSummaryMetrics(queryCtx, clause, args, result); err != nil {
				return err
			}
		}
		if selection.Has("trend") {
			if err := m.loadSummaryTrend(queryCtx, f, clause, args, result); err != nil {
				return err
			}
		}
		if selection.Has("heatmap") {
			if err := m.loadSummaryHeatmap(queryCtx, f, clause, args, result); err != nil {
				return err
			}
		}
		if selection.Has("modules") {
			var err error
			result.Modules, err = m.breakdown(queryCtx, clause, args, "module", 0)
			if err != nil {
				return err
			}
		}
		if selection.Has("accounts") {
			var err error
			result.Accounts, err = m.breakdown(queryCtx, clause, args, "username", 0)
			if err != nil {
				return err
			}
			// Both rankings order by failed DESC, total DESC, username ASC LIMIT 10,
			// so accounts with failed >= 5 are an exact prefix of result.Accounts.
			if selection.Has("repeated_failures") {
				repeated := make([]Breakdown, 0, len(result.Accounts))
				for _, item := range result.Accounts {
					if item.Failed >= 5 {
						repeated = append(repeated, item)
					}
				}
				result.RepeatedFailures = repeated
			}
		} else if selection.Has("repeated_failures") {
			var err error
			result.RepeatedFailures, err = m.breakdown(queryCtx, clause, args, "username", 5)
			if err != nil {
				return err
			}
		}
		if selection.Has("sources") {
			var err error
			result.Sources, err = m.breakdown(queryCtx, clause, args, "ip", 0)
			if err != nil {
				return err
			}
		}
		return nil
	}
	if summaryQueryCount(selection) > 1 && !m.store.InTx(ctx) {
		err = m.store.Tx(ctx, func(txCtx context.Context) error {
			if _, err := m.store.SQL(txCtx).Exec(txCtx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY`); err != nil {
				return err
			}
			return run(txCtx)
		})
	} else {
		err = run(ctx)
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func summaryQueryCount(selection report.Fields) int {
	count := 0
	if selection.Has("metrics") {
		count++
	}
	if selection.Has("trend") {
		count++
	}
	if selection.Has("heatmap") {
		count++
	}
	if selection.Has("modules") {
		count++
	}
	if selection.Has("accounts") || selection.Has("repeated_failures") {
		count++
	}
	if selection.Has("sources") {
		count++
	}
	return count
}

func (m *Module) loadSummaryMetrics(ctx context.Context, clause string, args []any, result *Summary) error {
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT COUNT(*),COUNT(*) FILTER (WHERE `+successSQL+`),COUNT(*) FILTER (WHERE `+failureSQL+`),COUNT(DISTINCT NULLIF(username,'')),COUNT(DISTINCT ip),COALESCE(AVG(duration_ms),0),COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms),0) FROM t_audit_event`+clause, args...).Scan(&result.Total, &result.Success, &result.Failed, &result.UniqueUsers, &result.UniqueIPs, &result.AverageMS, &result.P95MS)
	if err != nil {
		return err
	}
	if completed := result.Success + result.Failed; completed > 0 {
		result.SuccessRate = float64(result.Success) * 100 / float64(completed)
	}
	return nil
}

func (m *Module) loadSummaryTrend(ctx context.Context, f Filter, clause string, args []any, result *Summary) error {
	// Keep hourly bins epoch-aligned. Longer ranges follow the same local
	// calendar boundaries as the heatmap, including 23- and 25-hour days.
	hour := time.Hour.Milliseconds()
	daily := *f.To-*f.From > 24*hour
	at := *f.From
	result.BucketMS = hour
	if daily {
		result.BucketMS = 24 * hour // nominal granularity, not the interval length
	} else {
		at = (at / hour) * hour
	}
	location, err := time.LoadLocation(f.Timezone)
	if err != nil {
		return err
	}
	var starts []int64
	for at < *f.To {
		end := at + hour
		if daily {
			end = nextCalendarDay(time.UnixMilli(at).In(location)).UnixMilli()
		}
		end = min(end, *f.To)
		starts = append(starts, at)
		result.Trend = append(result.Trend, Bucket{At: at, EndedAt: end})
		at = end
	}

	// A one-sided filter may gain newer rows after we read its matching extents.
	// Use the exclusive end as a sentinel so those rows cannot enter the last bin.
	starts = append(starts, *f.To)
	bucketArgs := append(append([]any{}, args...), starts)
	query := fmt.Sprintf(`SELECT width_bucket(created_at,$%d::bigint[]),COUNT(*) FILTER (WHERE `+successSQL+`),COUNT(*) FILTER (WHERE `+failureSQL+`),COUNT(*) FILTER (WHERE `+challengeSQL+`) FROM t_audit_event`, len(bucketArgs))
	rows, err := m.store.SQL(ctx).Query(ctx, query+clause+" GROUP BY 1", bucketArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var counts Bucket
		if err := rows.Scan(&index, &counts.Success, &counts.Failure, &counts.MFAChallenge); err != nil {
			return err
		}
		if index > 0 && index <= len(result.Trend) {
			bucket := &result.Trend[index-1]
			bucket.Success, bucket.Failure, bucket.MFAChallenge = counts.Success, counts.Failure, counts.MFAChallenge
		}
	}
	return rows.Err()
}

func (m *Module) loadSummaryHeatmap(ctx context.Context, f Filter, clause string, args []any, result *Summary) error {
	result.Heatmap, result.HeatmapGranularity = heatCells(f)
	thresholds := make([]int64, len(result.Heatmap), len(result.Heatmap)+1)
	for i, cell := range result.Heatmap {
		thresholds[i] = cell.StartedAt
	}
	// A one-sided filter may gain newer rows after we read its matching extents.
	// Use the exclusive end as a sentinel so those rows cannot enter the last cell.
	thresholds = append(thresholds, *f.To)
	heatArgs := append(append([]any{}, args...), thresholds)
	rows, err := m.store.SQL(ctx).Query(ctx, fmt.Sprintf("SELECT width_bucket(created_at,$%d::bigint[]),COUNT(*),COUNT(*) FILTER (WHERE "+failureSQL+"),COUNT(*) FILTER (WHERE "+challengeSQL+") FROM t_audit_event", len(heatArgs))+clause+" GROUP BY 1", heatArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var count, failed, challenges int64
		if err := rows.Scan(&index, &count, &failed, &challenges); err != nil {
			return err
		}
		if index > 0 && index <= len(result.Heatmap) {
			result.Heatmap[index-1].Count = count
			result.Heatmap[index-1].Failed = failed
			result.Heatmap[index-1].MFAChallenge = challenges
		}
	}
	return rows.Err()
}

func (m *Module) breakdown(ctx context.Context, clause string, args []any, field string, minimum int64) ([]Breakdown, error) {
	if field != "module" && field != "username" && field != "ip" {
		return nil, ErrFilter
	}
	selectExpr := field
	if field == "ip" {
		clause += " AND ip IS NOT NULL"
		selectExpr = "HOST(ip)"
	} else {
		clause += " AND " + field + " <> ''"
	}
	extra := ""
	if minimum > 0 {
		args = append(append([]any{}, args...), minimum)
		extra = fmt.Sprintf(" HAVING COUNT(*) FILTER (WHERE "+failureSQL+") >= $%d", len(args))
	}
	ranking := "2 DESC,3 DESC,1"
	if field == "username" {
		ranking = "3 DESC,2 DESC,1"
	}
	rows, err := m.store.SQL(ctx).Query(ctx, "SELECT "+selectExpr+",COUNT(*),COUNT(*) FILTER (WHERE "+failureSQL+") FROM t_audit_event"+clause+" GROUP BY "+field+extra+" ORDER BY "+ranking+" LIMIT 10", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Breakdown{}
	for rows.Next() {
		var b Breakdown
		if err := rows.Scan(&b.Name, &b.Total, &b.Failed); err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	return items, rows.Err()
}

// Range bounds describe every selected aggregate; chart metadata follows its chart.
func (s Summary) MarshalJSON() ([]byte, error) {
	value := map[string]any{"from": s.From, "to": s.To}
	if s.fields.Has("metrics") {
		value["total"], value["success"], value["failed"] = s.Total, s.Success, s.Failed
		value["unique_users"], value["unique_ips"] = s.UniqueUsers, s.UniqueIPs
		value["average_ms"], value["p95_ms"], value["success_rate"] = s.AverageMS, s.P95MS, s.SuccessRate
	}
	if s.fields.Has("trend") {
		value["trend"], value["bucket_ms"] = s.Trend, s.BucketMS
	}
	if s.fields.Has("heatmap") {
		value["heatmap"], value["heatmap_granularity"] = s.Heatmap, s.HeatmapGranularity
	}
	if s.fields.Has("modules") {
		value["modules"] = s.Modules
	}
	if s.fields.Has("accounts") {
		value["accounts"] = s.Accounts
	}
	if s.fields.Has("sources") {
		value["sources"] = s.Sources
	}
	if s.fields.Has("repeated_failures") {
		value["repeated_failures"] = s.RepeatedFailures
	}
	return json.Marshal(value)
}
