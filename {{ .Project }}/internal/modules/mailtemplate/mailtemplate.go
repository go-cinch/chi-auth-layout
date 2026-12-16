package mailtemplate

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

var (
	ErrInvalid        = apperror.New("MAIL_TEMPLATE_INVALID", "invalid email template")
	ErrNotFound       = apperror.New("MAIL_TEMPLATE_NOT_FOUND", "email template not found")
	ErrLocaleNotFound = templateSkipError{err: errors.New("email template translation not found")}
	ErrDuplicate      = apperror.New("MAIL_TEMPLATE_DUPLICATE", "template ID already exists")
	ErrConflict       = apperror.New("MAIL_TEMPLATE_CONFLICT", "template changed; reload before saving")
)

type templateSkipError struct{ err error }

func (e templateSkipError) Error() string { return e.err.Error() }

func (e templateSkipError) Unwrap() error { return e.err }

func (e templateSkipError) SkipEmailDelivery() bool { return true }

var templateIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,99}$`)
var parameterPattern = regexp.MustCompile(`\{\{\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*\}\}`)
var parameterNamePattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

type Names map[string]string

type Translation struct {
	Subject       string            `json:"subject"`
	HTML          string            `json:"html"`
	Text          string            `json:"text"`
	PreviewValues map[string]string `json:"preview_values"`
}

type Content map[string]Translation

type Record struct {
	ID               int64   `json:"id"`
	CreatedAt        int64   `json:"created_at"`
	UpdatedAt        int64   `json:"updated_at"`
	TemplateID       string  `json:"template_id"`
	Name             string  `json:"name"`
	Names            Names   `json:"names"`
	Category         string  `json:"category"`
	Revision         int64   `json:"revision"`
	PublishedVersion int64   `json:"published_version"`
	HasDraft         bool    `json:"has_draft"`
	Content          Content `json:"content,omitempty"`
}

type Version struct {
	ID          int64   `json:"id"`
	CreatedAt   int64   `json:"created_at"`
	Version     int64   `json:"version"`
	Name        string  `json:"name"`
	Names       Names   `json:"names"`
	Category    string  `json:"category"`
	PublishedBy int64   `json:"published_by"`
	Content     Content `json:"content,omitempty"`
}

type CreateInput struct {
	TemplateID string  `json:"template_id"`
	Names      Names   `json:"names"`
	Category   string  `json:"category"`
	Content    Content `json:"content"`
}

type UpdateInput struct {
	DiscardDraft *bool    `json:"discard_draft"`
	TemplateID   *string  `json:"template_id"`
	Revision     int64    `json:"revision"`
	Names        *Names   `json:"names"`
	Category     *string  `json:"category"`
	Content      *Content `json:"content"`
}

type PublishInput struct {
	Revision int64 `json:"revision"`
}

type ListInput struct {
	P        *int32
	S        *int32
	Q        string
	Category string
}

type Page struct {
	Items []Record `json:"items"`
	T     int64    `json:"t"`
	P     int32    `json:"p"`
	S     int32    `json:"s"`
}

type LocaleCatalog interface {
	DefaultLocale() string
	EnabledLocales() []string
}

type PublishedTemplateGuard interface {
	RequirePermissionEndpoint(context.Context, string, string) error
	CheckSensitiveTarget(context.Context, string, string) error
	VerifySensitiveTarget(context.Context, string, string, []string, []string, []string) error
}

type stepUpHeadersKey struct{}

type stepUpHeaders struct {
	totp        []string
	challenges  []string
	credentials []string
}

func withStepUpHeaders(ctx context.Context, totp, challenges, credentials []string) context.Context {
	return context.WithValue(ctx, stepUpHeadersKey{}, stepUpHeaders{totp: totp, challenges: challenges, credentials: credentials})
}

type Module struct {
	store        *db.Store
	limits       pagination.Limits
	sender       TestSender
	locales      LocaleCatalog
	publishGuard PublishedTemplateGuard
	serverEnv    string
}

func New(store *db.Store, limits pagination.Limits) *Module {
	return &Module{store: store, limits: limits}
}

func (m *Module) SetLocales(locales LocaleCatalog) { m.locales = locales }

func (m *Module) SetPublishGuard(guard PublishedTemplateGuard) { m.publishGuard = guard }

func (m *Module) SetServerEnv(env string) { m.serverEnv = strings.TrimSpace(env) }

func (m *Module) defaultLocale() string {
	if m.locales != nil {
		if locale := strings.TrimSpace(m.locales.DefaultLocale()); locale != "" {
			return locale
		}
	}
	return "zh-CN"
}

func (m *Module) enabledLocales() []string {
	if m.locales != nil {
		if locales := m.locales.EnabledLocales(); len(locales) > 0 {
			return locales
		}
	}
	return []string{"zh-CN", "en-US"}
}

func (m *Module) requestLocale(ctx context.Context) string {
	locale := i18n.Locale(ctx, "")
	if slices.Contains(m.enabledLocales(), locale) {
		return locale
	}
	return m.defaultLocale()
}

func resolveName(names Names, locale, defaultLocale string, enabled []string) string {
	if value := strings.TrimSpace(names[locale]); value != "" {
		return value
	}
	if value := strings.TrimSpace(names[defaultLocale]); value != "" {
		return value
	}
	for _, tag := range enabled {
		if value := strings.TrimSpace(names[tag]); value != "" {
			return value
		}
	}
	keys := make([]string, 0, len(names))
	for key := range names {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if value := strings.TrimSpace(names[key]); value != "" {
			return value
		}
	}
	return ""
}

func (m *Module) resolveName(ctx context.Context, names Names) string {
	return resolveName(names, m.requestLocale(ctx), m.defaultLocale(), m.enabledLocales())
}

// Parameters are data placeholders, never executable template expressions.
func Parameters(source string) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, match := range parameterPattern.FindAllStringSubmatch(source, -1) {
		if !seen[match[1]] {
			result = append(result, match[1])
			seen[match[1]] = true
		}
	}
	return result
}

func normalizePreviewValues(content Content) {
	for locale, value := range content {
		if value.PreviewValues == nil {
			value.PreviewValues = map[string]string{}
			content[locale] = value
		}
	}
}

func normalizeNamesForLocales(names Names, locales []string) (Names, error) {
	if len(locales) == 0 || len(names) == 0 {
		return nil, ErrInvalid
	}
	allowed := make(map[string]bool, len(locales))
	for _, locale := range locales {
		allowed[locale] = true
	}
	result := make(Names, len(locales))
	for _, locale := range locales {
		result[locale] = ""
	}
	for locale, value := range names {
		if !allowed[locale] {
			return nil, ErrInvalid
		}
		trimmed := strings.TrimSpace(value)
		if len([]rune(trimmed)) > 100 || strings.ContainsAny(trimmed, "\r\n") {
			return nil, ErrInvalid
		}
		result[locale] = trimmed
	}
	return result, nil
}

func alignNamesToLocales(names Names, locales []string) Names {
	result := make(Names, len(locales))
	for _, locale := range locales {
		result[locale] = strings.TrimSpace(names[locale])
	}
	return result
}

func alignContentToLocales(content Content, locales []string) Content {
	result := make(Content, len(locales))
	for _, locale := range locales {
		value, ok := content[locale]
		if !ok {
			value = Translation{PreviewValues: map[string]string{}}
		}
		result[locale] = value
	}
	return result
}

func validCategory(value string) bool {
	_, ok := categoryCode(value)
	return ok
}

func validateTranslation(value Translation, publishing bool) error {
	if len(value.Subject) > 500 || strings.ContainsAny(value.Subject, "\r\n") || len(value.HTML) > 200000 || len(value.Text) > 100000 || len(value.PreviewValues) > 100 {
		return ErrInvalid
	}
	if publishing && (strings.TrimSpace(value.Subject) == "" || strings.TrimSpace(value.HTML) == "") {
		return ErrInvalid
	}
	for _, source := range []string{value.Subject, value.HTML, value.Text} {
		rest := parameterPattern.ReplaceAllString(source, "")
		if strings.Contains(rest, "{"+"{") {
			return ErrInvalid
		}
	}
	for key, example := range value.PreviewValues {
		if !parameterNamePattern.MatchString(key) || len(key) > 100 || len(example) > 10000 {
			return ErrInvalid
		}
	}
	return nil
}

func validateNames(names Names, locales []string, publishing bool) error {
	normalized, err := normalizeNamesForLocales(names, locales)
	if err != nil {
		return err
	}
	nonEmpty := 0
	for _, locale := range locales {
		if normalized[locale] != "" {
			nonEmpty++
		} else if publishing {
			return ErrInvalid
		}
	}
	if nonEmpty == 0 {
		return ErrInvalid
	}
	return nil
}

func validate(names Names, category string, content Content, locales []string, publishing bool) error {
	if err := validateNames(names, locales, publishing); err != nil {
		return err
	}
	if !validCategory(category) || len(locales) == 0 || len(content) != len(locales) {
		return ErrInvalid
	}
	for _, locale := range locales {
		value, ok := content[locale]
		if !ok {
			return ErrInvalid
		}
		if err := validateTranslation(value, publishing); err != nil {
			return err
		}
	}
	return nil
}

const recordColumns = "id, created_at, updated_at, template_id, names, category, revision, COALESCE(published_version, 0) AS published_version, (draft_content IS NOT NULL) AS has_draft"

const selectRecordWithContent = "SELECT t.id, t.created_at, t.updated_at, t.template_id, t.names, t.category, t.revision, COALESCE(t.published_version, 0) AS published_version, (t.draft_content IS NOT NULL) AS has_draft, COALESCE(t.draft_content, v.content) AS content FROM t_mail_template t LEFT JOIN t_mail_template_version v ON t.draft_content IS NULL AND v.template_pk=t.id AND v.version=t.published_version WHERE t.id=$1"

type scanner interface{ Scan(...any) error }

func (m *Module) readRecord(ctx context.Context, row scanner, content bool) (Record, error) {
	var result Record
	var namesRaw []byte
	var raw []byte
	targets := []any{&result.ID, &result.CreatedAt, &result.UpdatedAt, &result.TemplateID, &namesRaw, scanCategory(&result.Category), &result.Revision, &result.PublishedVersion, &result.HasDraft}
	if content {
		targets = append(targets, &raw)
	}
	err := row.Scan(targets...)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrNotFound
	}
	if err == nil {
		if err = json.Unmarshal(namesRaw, &result.Names); err != nil {
			return result, err
		}
		if result.Names == nil {
			result.Names = Names{}
		}
		result.Name = m.resolveName(ctx, result.Names)
	}
	if err == nil && content {
		err = json.Unmarshal(raw, &result.Content)
		normalizePreviewValues(result.Content)
	}
	return result, err
}

func (m *Module) Get(ctx context.Context, id int64) (Record, error) {
	if id <= 0 {
		return Record{}, ErrInvalid
	}
	return m.readRecord(ctx, m.store.SQL(ctx).QueryRow(ctx, selectRecordWithContent, id), true)
}

func (m *Module) List(ctx context.Context, input ListInput) (Page, error) {
	p, s, valid := m.limits.Normalize(input.P, input.S)
	result := Page{Items: []Record{}, P: p, S: s}
	if !valid {
		return result, nil
	}
	var filterCategory int16
	if input.Category != "" {
		var ok bool
		filterCategory, ok = categoryCode(input.Category)
		if !ok {
			return result, ErrInvalid
		}
	}
	q := strings.TrimSpace(input.Q)
	q = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q)
	locale := m.requestLocale(ctx)
	defaultLocale := m.defaultLocale()
	resolvedNameExpr := `COALESCE(NULLIF(TRIM(names->>$3), ''), NULLIF(TRIM(names->>$4), ''), (SELECT NULLIF(TRIM(v), '') FROM jsonb_each_text(names) AS kv(k, v) WHERE TRIM(v) <> '' ORDER BY k LIMIT 1), '')`
	where := ` FROM t_mail_template WHERE ($1='' OR ` + resolvedNameExpr + ` ILIKE '%'||$1||'%' OR template_id ILIKE '%'||$1||'%') AND ($2=0 OR category=$2)`
	if err := m.store.SQL(ctx).QueryRow(ctx, "SELECT count(*)"+where, q, filterCategory, locale, defaultLocale).Scan(&result.T); err != nil {
		return result, err
	}
	rows, err := m.store.SQL(ctx).Query(ctx, "SELECT "+recordColumns+where+" ORDER BY id DESC LIMIT $5 OFFSET $6", q, filterCategory, locale, defaultLocale, s, int64(p-1)*int64(s))
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		record, err := m.readRecord(ctx, rows, false)
		if err != nil {
			return result, err
		}
		result.Items = append(result.Items, record)
	}
	return result, rows.Err()
}

func (m *Module) Create(ctx context.Context, input CreateInput) (Record, error) {
	input.TemplateID = strings.TrimSpace(input.TemplateID)
	if !templateIDPattern.MatchString(input.TemplateID) {
		return Record{}, ErrInvalid
	}
	locales := m.enabledLocales()
	normalizedNames, err := normalizeNamesForLocales(input.Names, locales)
	if err != nil {
		return Record{}, err
	}
	if err := validate(normalizedNames, input.Category, input.Content, locales, false); err != nil {
		return Record{}, err
	}
	normalizePreviewValues(input.Content)
	namesRaw, err := json.Marshal(normalizedNames)
	if err != nil {
		return Record{}, err
	}
	raw, err := json.Marshal(input.Content)
	if err != nil {
		return Record{}, err
	}
	catCode, _ := categoryCode(input.Category)
	var result Record
	err = m.store.MutationTx(ctx, func(tx context.Context) error {
		var insertErr error
		result, insertErr = m.readRecord(ctx, m.store.SQL(tx).QueryRow(tx, "INSERT INTO t_mail_template(template_id,names,category,draft_content) VALUES($1,$2::jsonb,$3,$4::jsonb) RETURNING "+recordColumns+", draft_content", input.TemplateID, string(namesRaw), catCode, string(raw)), true)
		return insertErr
	})
	var duplicate *pgconn.PgError
	if errors.As(err, &duplicate) && duplicate.Code == "23505" {
		return Record{}, ErrDuplicate
	}
	return result, err
}

func (m *Module) Update(ctx context.Context, id int64, input UpdateInput) (Record, error) {
	hasFields := input.TemplateID != nil || input.Names != nil || input.Category != nil || input.Content != nil
	if id <= 0 || input.Revision <= 0 || (!hasFields && input.DiscardDraft == nil) {
		return Record{}, ErrInvalid
	}
	if input.DiscardDraft != nil && (!*input.DiscardDraft || hasFields) {
		return Record{}, ErrInvalid
	}
	if input.TemplateID != nil {
		value := strings.TrimSpace(*input.TemplateID)
		if !templateIDPattern.MatchString(value) {
			return Record{}, ErrInvalid
		}
		input.TemplateID = &value
	}
	publishPath := "/mail-template/" + strconv.FormatInt(id, 10) + "/publish"
	// Renaming a published template's template_id immediately redirects live mail
	// delivery, so verify step-up credentials outside the write transaction first.
	if input.TemplateID != nil && m.publishGuard != nil {
		var existingID string
		var publishedVersion, existingRevision int64
		if err := m.store.SQL(ctx).QueryRow(ctx, `SELECT template_id, COALESCE(published_version, 0), revision FROM t_mail_template WHERE id = $1`, id).Scan(&existingID, &publishedVersion, &existingRevision); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Record{}, err
		} else if err == nil && publishedVersion > 0 && existingID != *input.TemplateID {
			if existingRevision != input.Revision {
				return Record{}, ErrConflict
			}
			if err := m.publishGuard.RequirePermissionEndpoint(ctx, http.MethodPost, publishPath); err != nil {
				return Record{}, err
			}
			headers, _ := ctx.Value(stepUpHeadersKey{}).(stepUpHeaders)
			if err := m.publishGuard.VerifySensitiveTarget(ctx, http.MethodPost, publishPath, headers.totp, headers.challenges, headers.credentials); err != nil {
				return Record{}, err
			}
		}
	}
	locales := m.enabledLocales()
	var result Record
	err := m.store.MutationTx(ctx, func(tx context.Context) error {
		current, err := m.readRecord(ctx, m.store.SQL(tx).QueryRow(tx, selectRecordWithContent+" FOR UPDATE OF t", id), true)
		if err != nil {
			return err
		}
		if current.Revision != input.Revision {
			return ErrConflict
		}
		if input.TemplateID != nil && *input.TemplateID != current.TemplateID && current.PublishedVersion > 0 {
			if m.publishGuard != nil {
				if err := m.publishGuard.RequirePermissionEndpoint(tx, http.MethodPost, publishPath); err != nil {
					return err
				}
				if err := m.publishGuard.CheckSensitiveTarget(tx, http.MethodPost, publishPath); err != nil {
					return err
				}
			} else if _, authenticated := authn.FromContext(tx); authenticated || authn.IsHTTPPermissionRequest(tx) {
				return authn.ErrPermissionGrantRequired
			}
		}
		if input.DiscardDraft != nil {
			if current.PublishedVersion == 0 {
				return ErrInvalid
			}
			published, err := m.GetVersion(tx, id, current.PublishedVersion)
			if err != nil {
				return err
			}
			publishedNamesRaw, err := json.Marshal(published.Names)
			if err != nil {
				return err
			}
			publishedCategory, _ := categoryCode(published.Category)
			// Keep the current template identity and immutable publication history.
			result, err = m.readRecord(ctx, m.store.SQL(tx).QueryRow(tx, "UPDATE t_mail_template SET names=$2::jsonb,category=$3,draft_content=NULL,revision=revision+1,updated_at=FLOOR(EXTRACT(EPOCH FROM statement_timestamp())*1000)::bigint WHERE id=$1 RETURNING "+recordColumns, id, string(publishedNamesRaw), publishedCategory), false)
			if err == nil {
				result.Content = published.Content
			}
			return err
		}
		if input.TemplateID != nil {
			current.TemplateID = *input.TemplateID
		}
		if input.Names != nil {
			normalizedNames, err := normalizeNamesForLocales(*input.Names, locales)
			if err != nil {
				return err
			}
			current.Names = normalizedNames
		} else {
			current.Names = alignNamesToLocales(current.Names, locales)
		}
		if input.Category != nil {
			current.Category = *input.Category
		}
		if input.Content != nil {
			current.Content = *input.Content
		} else {
			current.Content = alignContentToLocales(current.Content, locales)
		}
		if err := validate(current.Names, current.Category, current.Content, locales, false); err != nil {
			return err
		}
		normalizePreviewValues(current.Content)
		namesRaw, err := json.Marshal(current.Names)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(current.Content)
		if err != nil {
			return err
		}
		currentCategory, _ := categoryCode(current.Category)
		result, err = m.readRecord(ctx, m.store.SQL(tx).QueryRow(tx, "UPDATE t_mail_template SET names=$2::jsonb,category=$3,draft_content=$4::jsonb,template_id=$5,revision=revision+1,updated_at=FLOOR(EXTRACT(EPOCH FROM statement_timestamp())*1000)::bigint WHERE id=$1 RETURNING "+recordColumns+", draft_content", id, string(namesRaw), currentCategory, string(raw), current.TemplateID), true)
		return err
	})
	var duplicate *pgconn.PgError
	if errors.As(err, &duplicate) && duplicate.Code == "23505" {
		return Record{}, ErrDuplicate
	}
	return result, err
}

// Publish only creates an immutable content version. It never sends or queues mail.
func (m *Module) Publish(ctx context.Context, id int64, input PublishInput) (Record, error) {
	if id <= 0 || input.Revision <= 0 {
		return Record{}, ErrInvalid
	}
	identity, _ := authn.FromContext(ctx)
	locales := m.enabledLocales()
	var result Record
	err := m.store.MutationTx(ctx, func(tx context.Context) error {
		current, err := m.readRecord(ctx, m.store.SQL(tx).QueryRow(tx, selectRecordWithContent+" FOR UPDATE OF t", id), true)
		if err != nil {
			return err
		}
		if current.Revision != input.Revision {
			return ErrConflict
		}
		if !current.HasDraft {
			return ErrConflict
		}
		if err := validate(current.Names, current.Category, current.Content, locales, true); err != nil {
			return err
		}
		normalizedNames, err := normalizeNamesForLocales(current.Names, locales)
		if err != nil {
			return err
		}
		normalizePreviewValues(current.Content)
		namesRaw, err := json.Marshal(normalizedNames)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(current.Content)
		if err != nil {
			return err
		}
		publishCategory, _ := categoryCode(current.Category)
		if _, err = m.store.SQL(tx).Exec(tx, "INSERT INTO t_mail_template_version(template_pk,version,names,category,content,published_by) VALUES($1,$2,$3::jsonb,$4,$5::jsonb,NULLIF($6::bigint,0))", id, current.PublishedVersion+1, string(namesRaw), publishCategory, string(raw), identity.UserID); err != nil {
			return err
		}
		result, err = m.readRecord(ctx, m.store.SQL(tx).QueryRow(tx, "UPDATE t_mail_template SET published_version=COALESCE(published_version,0)+1,revision=revision+1,draft_content=NULL,updated_at=FLOOR(EXTRACT(EPOCH FROM statement_timestamp())*1000)::bigint WHERE id=$1 RETURNING "+recordColumns, id), false)
		if err == nil {
			result.Content = current.Content
		}
		return err
	})
	return result, err
}

func (m *Module) Delete(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrInvalid
	}
	return m.store.MutationTx(ctx, func(tx context.Context) error {
		conn := m.store.SQL(tx)
		var lockedID int64
		err := conn.QueryRow(tx, "SELECT id FROM t_mail_template WHERE id=$1 FOR UPDATE", id).Scan(&lockedID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// Lock versions in ascending id order to match user.Delete detaching published_by.
		versionRows, err := conn.Query(tx, "SELECT id FROM t_mail_template_version WHERE template_pk=$1 ORDER BY id FOR UPDATE", id)
		if err != nil {
			return err
		}
		for versionRows.Next() {
		}
		versionRows.Close()
		if err := versionRows.Err(); err != nil {
			return err
		}
		result, err := conn.Exec(tx, "DELETE FROM t_mail_template WHERE id=$1", id)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (m *Module) Versions(ctx context.Context, id int64) ([]Version, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	var exists bool
	if err := m.store.SQL(ctx).QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM t_mail_template WHERE id=$1)", id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := m.store.SQL(ctx).Query(ctx, "SELECT id,created_at,version,names,category,COALESCE(published_by,0) FROM t_mail_template_version WHERE template_pk=$1 ORDER BY version DESC", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Version{}
	for rows.Next() {
		var v Version
		var namesRaw []byte
		if err := rows.Scan(&v.ID, &v.CreatedAt, &v.Version, &namesRaw, scanCategory(&v.Category), &v.PublishedBy); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(namesRaw, &v.Names); err != nil {
			return nil, err
		}
		if v.Names == nil {
			v.Names = Names{}
		}
		v.Name = m.resolveName(ctx, v.Names)
		result = append(result, v)
	}
	return result, rows.Err()
}

func (m *Module) GetVersion(ctx context.Context, id, version int64) (Version, error) {
	if id <= 0 || version <= 0 || version > math.MaxInt32 {
		return Version{}, ErrInvalid
	}
	var result Version
	var namesRaw []byte
	var raw []byte
	err := m.store.SQL(ctx).QueryRow(ctx, "SELECT id,created_at,version,names,category,COALESCE(published_by,0),content FROM t_mail_template_version WHERE template_pk=$1 AND version=$2", id, version).Scan(&result.ID, &result.CreatedAt, &result.Version, &namesRaw, scanCategory(&result.Category), &result.PublishedBy, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrNotFound
	}
	if err == nil {
		if err = json.Unmarshal(namesRaw, &result.Names); err != nil {
			return result, err
		}
		if result.Names == nil {
			result.Names = Names{}
		}
		result.Name = m.resolveName(ctx, result.Names)
		err = json.Unmarshal(raw, &result.Content)
		normalizePreviewValues(result.Content)
	}
	return result, err
}
