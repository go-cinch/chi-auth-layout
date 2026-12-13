package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
{{- if .Computed.enable_redis_final }}
	"{{ .Computed.module_name_final }}/internal/infra/rds"
{{- end }}
)

var (
	ErrFilter      = apperror.New("AUDIT_FILTER_INVALID", "invalid audit filter or time range; check the configured maximum window")
	ErrNotFound    = apperror.New("AUDIT_NOT_FOUND", "audit event not found")
	ErrExportLimit = apperror.New("AUDIT_EXPORT_LIMIT", "export exceeds the configured row limit; narrow the filters before exporting")
)

type Module struct {
{{- if .Computed.enable_redis_final }}
	stream       *rds.Stream
{{- end }}
	settings     config.AuditConfig
	authHTTPPath string
	store        *db.Store
	limits       pagination.Limits
}

func New(store *db.Store, limits pagination.Limits, settings config.AuditConfig) *Module {
	return &Module{store: store, limits: limits, settings: settings}
}

// MFA continuation is a recorded login step with no success or failure yet.
const (
	successSQL   = "status >= 200 AND status < 400"
	challengeSQL = "kind = 1 AND status = 403 AND error_code = 'AUTH_LOGIN_MFA_REQUIRED'"
	failureSQL   = "(status < 200 OR status >= 400) AND NOT (" + challengeSQL + ")"
	outcomeSQL   = "CASE WHEN " + challengeSQL + " THEN 'mfa_challenge' WHEN " + successSQL + " THEN 'success' ELSE 'failure' END"
)

type Event struct {
	Outcome string `json:"outcome"`
	StepUpFingerprint string `json:"step_up_fingerprint"`
	StepUpVerifiedAt  int64  `json:"step_up_verified_at"`
	selectedFields report.Fields
	Header         json.RawMessage `json:"header"`
	Operation      string          `json:"operation"`
	ResourceType   string          `json:"resource_type"`
	ResourceID     string          `json:"resource_id"`
	RequestParams  json.RawMessage `json:"request_params"`
	ResponseParams json.RawMessage `json:"response_params"`
	ID             int64           `json:"id"`

	Kind       string `json:"kind"`
	UserID     int64  `json:"user_id"`
	Username   string `json:"username"`
	Module     string `json:"module"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	IP         string `json:"ip"`
	UserAgent  string `json:"user_agent"`
	TraceID    string `json:"trace_id"`
	ErrorCode  string `json:"error_code"`
	Status     int    `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	OccurredAt int64  `json:"occurred_at"`
}
type Filter struct {
	UserID   *int64
	Fields   report.Fields
	Username string
	IP       string
	Path     string
	Sort     string
	Weekday  *int32
	Hour     *int32
	Kind     string
	Query    string
	Module   string
	Result   string
	From     *int64
	To       *int64
	Timezone string
	Page     *int32
	Size     *int32
}

type Page struct {
	Items []Event `json:"items"`
	Total int64   `json:"t"`
	Page  int32   `json:"p"`
	Size  int32   `json:"s"`
}

func clean(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

func (m *Module) RecordHTTP(ctx context.Context, event auditctx.Event) error {
	if (event.Kind != "login" && event.Kind != "operation") || event.UserID < 0 {
		return ErrFilter
	}
{{- if .Computed.enable_redis_final }}
	if m.stream != nil {
		return m.enqueue(ctx, event)
	}
{{- end }}
	if event.Kind == "login" && event.AdditionalUserOperation != "" {
		return m.store.Tx(ctx, func(tx context.Context) error { return m.writeEvents(tx, event, "") })
	}
	return m.insertEvent(ctx, event, "")
}

// writeEvents uses the caller's transaction, including for a paired login and operation.
func (m *Module) writeEvents(ctx context.Context, event auditctx.Event, deliveryID string) error {
	if err := m.insertEvent(ctx, event, deliveryID); err != nil {
		return err
	}
	if event.Kind == "login" && event.AdditionalUserOperation != "" {
		event.Kind, event.ResourceType, event.Operation = "operation", "user", event.AdditionalUserOperation
		return m.insertEvent(ctx, event, deliveryID)
	}
	return nil
}

func (m *Module) insertEvent(ctx context.Context, event auditctx.Event, deliveryID string) error {
	if event.ResourceID == "" && event.Kind == "operation" {
		if event.Module == "auth" && event.ResourceType == "user" && event.UserID > 0 {
			event.ResourceID = strconv.FormatInt(event.UserID, 10)
		}
	}
	kindCode, ok := auditKindCode(event.Kind)
	if !ok {
		return ErrFilter
	}
	const columns = "created_at,kind,user_id,username,module,method,path,ip,user_agent,trace_id,error_code,status,duration_ms,operation,resource_type,resource_id,request_params,response_params,header,step_up_fingerprint,step_up_verified_at"
	const values = "$1,$2,NULLIF($3,0),$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,NULLIF($21::bigint,0)"
	query := "INSERT INTO t_audit_event (" + columns + ") VALUES (" + values + ")"
	args := []any{
		event.OccurredAt, kindCode, event.UserID, clean(event.Username, 256), clean(event.Module, 64),
		auditMethodCode(event.Method), clean(event.Path, 1024), ipValue(event.IP), clean(event.UserAgent, 512),
		clean(event.TraceID, 128), clean(event.ErrorCode, 128), event.Status, min(max(int64(0), event.DurationMS), math.MaxInt32),
		clean(event.Operation, 32), clean(event.ResourceType, 64), clean(event.ResourceID, 1024),
		jsonValue(event.RequestParams), jsonValue(event.ResponseParams), jsonValue(event.Header),
		clean(event.StepUpFingerprint, 128), event.StepUpVerifiedAt,
	}
	if deliveryID != "" {
		query = "INSERT INTO t_audit_event (" + columns + ",delivery_id) VALUES (" + values + ",$22)" +
			" ON CONFLICT (delivery_id,kind,created_at) WHERE delivery_id IS NOT NULL DO NOTHING"
		args = append(args, deliveryID)
	}
	_, err := m.store.SQL(ctx).Exec(ctx, query, args...)
	return err
}

func normalize(f Filter, settings config.AuditConfig) (Filter, error) {
	if f.Kind != "login" && f.Kind != "operation" {
		return f, ErrFilter
	}
	const maxTimestamp int64 = 253402300799999
	if (f.From != nil && (*f.From < 0 || *f.From > maxTimestamp)) ||
		(f.To != nil && (*f.To < 0 || *f.To > maxTimestamp)) {
		return f, ErrFilter
	}
	// Apply the configured default window when neither bound is supplied, and bound
	// single-sided filters to MaxWindow so queries cannot scan unbounded history.
	maxWindowMs := settings.MaxWindow.Milliseconds()
	switch {
	case f.From == nil && f.To == nil:
		to := time.Now().UnixMilli()
		from := max(int64(0), to-settings.DefaultWindow.Milliseconds())
		f.From, f.To = &from, &to
	case f.From != nil && f.To == nil:
		to := min(maxTimestamp, *f.From+maxWindowMs)
		f.To = &to
	case f.From == nil && f.To != nil:
		from := max(int64(0), *f.To-maxWindowMs)
		f.From = &from
	}
	if *f.To <= *f.From || *f.To-*f.From > maxWindowMs {
		return f, ErrFilter
	}
	if f.UserID != nil && *f.UserID <= 0 {
		return f, ErrFilter
	}
	f.Query = strings.TrimSpace(f.Query)
	switch f.Result {
	case "", "success", "failure":
	case "mfa_challenge":
		if f.Kind != "login" {
			return f, ErrFilter
		}
	default:
		return f, ErrFilter
	}
	if strings.ContainsRune(f.Query, 0) || strings.ContainsRune(f.Module, 0) || strings.ContainsRune(f.Username, 0) || strings.ContainsRune(f.IP, 0) || strings.ContainsRune(f.Path, 0) || strings.ContainsRune(f.Timezone, 0) {
		return f, ErrFilter
	}
	if len([]rune(f.Query)) > 256 || len(f.Module) > 64 || len([]rune(f.Username)) > 256 || len(f.IP) > 128 || len([]rune(f.Path)) > 1024 {
		return f, ErrFilter
	}
	if f.IP != "" {
		normalized, ok := normalizeIP(f.IP)
		if !ok {
			return f, ErrFilter
		}
		f.IP = normalized
	}
	if f.Sort != "" && f.Sort != "newest" && f.Sort != "oldest" && f.Sort != "failure" && f.Sort != "duration" {
		return f, ErrFilter
	}
	if (f.Weekday == nil) != (f.Hour == nil) {
		return f, ErrFilter
	}
	if f.Weekday != nil && (*f.Weekday < 0 || *f.Weekday > 6 || *f.Hour < 0 || *f.Hour > 23) {
		return f, ErrFilter
	}
	if f.Timezone == "" {
		f.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(f.Timezone); err != nil || f.Timezone == "Local" {
		return f, ErrFilter
	}
	return f, nil
}

func kindWhere() string {
	return " WHERE kind=$1"
}

func where(f Filter) (string, []any) {
	kindCode, _ := auditKindCode(f.Kind)
	args := []any{kindCode}
	s := kindWhere()
	if f.From != nil {
		args = append(args, *f.From)
		s += fmt.Sprintf(" AND created_at >= $%d", len(args))
	}
	if f.To != nil {
		args = append(args, *f.To)
		s += fmt.Sprintf(" AND created_at < $%d", len(args))
	}
	if f.Query != "" {
		args = append(args, "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(f.Query)+"%")
		s += fmt.Sprintf(" AND (username ILIKE $%[1]d OR HOST(ip) ILIKE $%[1]d OR path ILIKE $%[1]d OR trace_id ILIKE $%[1]d)", len(args))
	}
	if f.Module != "" {
		args = append(args, f.Module)
		s += fmt.Sprintf(" AND module=$%d", len(args))
	}
	switch f.Result {
	case "success":
		s += " AND " + successSQL
	case "failure":
		s += " AND " + failureSQL
	case "mfa_challenge":
		s += " AND " + challengeSQL
	}

	for _, item := range []struct{ field, value string }{
		{"username", f.Username}, {"ip", f.IP}, {"path", f.Path},
	} {
		if item.value != "" {
			args = append(args, item.value)
			if item.field == "username" {
				// Keep the partial index predicate explicit so generic prepared plans match idx_audit_event_username_time.
				s += fmt.Sprintf(" AND username=$%d AND username <> ''", len(args))
			} else {
				s += fmt.Sprintf(" AND %s=$%d", item.field, len(args))
			}
		}
	}
	if f.UserID != nil {
		args = append(args, *f.UserID)
		s += fmt.Sprintf(" AND user_id=$%d", len(args))
	}
	if f.Weekday != nil {
		args = append(args, f.Timezone, *f.Weekday, *f.Hour)
		local := fmt.Sprintf("(to_timestamp(created_at / 1000.0) AT TIME ZONE $%d)", len(args)-2)
		s += fmt.Sprintf(" AND EXTRACT(ISODOW FROM %s)::int-1=$%d AND EXTRACT(HOUR FROM %s)::int=$%d", local, len(args)-1, local, len(args))
	}
	return s, args
}

func order(f Filter) string {
	switch f.Sort {
	case "oldest":
		return " ORDER BY created_at ASC,id ASC"
	case "failure":
		return " ORDER BY (" + failureSQL + ") DESC,created_at DESC,id DESC"
	case "duration":
		return " ORDER BY duration_ms DESC,created_at DESC,id DESC"
	default:
		return " ORDER BY created_at DESC,id DESC"
	}
}

func (m *Module) List(ctx context.Context, f Filter) (*Page, error) {
	if err := f.Fields.Validate(listFields...); err != nil {
		return nil, err
	}
	f, err := normalize(f, m.settings)
	if err != nil {
		return nil, err
	}
	p, s, valid := m.limits.Normalize(f.Page, f.Size)
	result := &Page{Items: []Event{}, Page: p, Size: s}
	if !valid {
		return result, nil
	}
	clause, args := where(f)
	if err := m.store.SQL(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM t_audit_event"+clause, args...).Scan(&result.Total); err != nil {
		return nil, err
	}
	offset := int64(p-1) * int64(s)
	if offset >= result.Total {
		return result, nil
	}
	args = append(args, s, offset)
	items, err := report.ReadRecords(ctx, m.store.SQL(ctx), f.Fields, listProjection, " FROM t_audit_event"+clause+order(f)+fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil && items == nil && f.Fields == nil {
		return nil, err
	}
	result.Items = items
	return result, err
}

func (m *Module) ListSelf(ctx context.Context, userID int64, f Filter) (*Page, error) {
	if userID <= 0 {
		return nil, ErrFilter
	}
	uid := userID
	f.UserID = &uid
	f.Username = ""
	return m.List(ctx, f)
}

func (m *Module) Options(ctx context.Context, f Filter) ([]string, error) {
	f, err := normalize(f, m.settings)
	if err != nil {
		return nil, err
	}
	clause, args := where(f)
	rows, err := m.store.SQL(ctx).Query(ctx, "SELECT DISTINCT username FROM t_audit_event"+clause+" AND username <> '' ORDER BY username LIMIT 10", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

func (m *Module) Export(ctx context.Context, f Filter) ([]Event, error) {
	f, err := normalize(f, m.settings)
	if err != nil {
		return nil, err
	}
	clause, args := where(f)
	args = append(args, m.settings.ExportMaxRows+1)
	var sample Event
	projection := listProjection(&sample, nil)
	rows, err := m.store.SQL(ctx).Query(ctx, projection.SQL("t_audit_event")+clause+order(f)+fmt.Sprintf(" LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Event{}
	for rows.Next() {
		var e Event
		projection := listProjection(&e, nil)
		if err := rows.Scan(projection.Targets...); err != nil {
			return nil, err
		}
		items = append(items, e)
		if len(items) > m.settings.ExportMaxRows {
			return nil, ErrExportLimit
		}
	}
	return items, rows.Err()
}

func jsonValue(value json.RawMessage) any {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || !json.Valid(trimmed) {
		return nil
	}
	if !bytes.Contains(trimmed, []byte(`\u`)) {
		return string(trimmed)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return nil
	}
	encoded, err := json.Marshal(stripJSONNulls(parsed))
	if err != nil {
		return nil
	}
	return string(encoded)
}

func stripJSONNulls(value any) any {
	switch value := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(value))
		for key, item := range value {
			result[strings.ReplaceAll(key, "\x00", "")] = stripJSONNulls(item)
		}
		return result
	case []any:
		result := make([]any, len(value))
		for i, item := range value {
			result[i] = stripJSONNulls(item)
		}
		return result
	case string:
		if !strings.ContainsRune(value, '\x00') {
			return value
		}
		return strings.ReplaceAll(value, "\x00", "")
	default:
		return value
	}
}

func normalizeIP(value string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil {
		return "", false
	}
	return addr.Unmap().WithZone("").String(), true
}

func ipValue(value string) any {
	if ip, ok := normalizeIP(value); ok {
		return ip
	}
	return nil
}
