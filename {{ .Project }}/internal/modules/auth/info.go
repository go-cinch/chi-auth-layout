package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

var infoFields = []string{"id", "username", "code", "created_at", "role", "scope", "permission", "email", "email_verified_at", "email_binding_required", "metadata", "totp", "ui_preferences"}

var defaultInfoFields = report.Fields{"id", "username", "code", "role", "scope", "permission"}

func (value UserInfo) MarshalJSON() ([]byte, error) {
	type plain UserInfo
	return report.MarshalFields(plain(value), value.selectedFields)
}

func (m *Module) InfoSelected(ctx context.Context, scope string, fields report.Fields, clients ...string) (*UserInfo, error) {
	if err := fields.Validate(infoFields...); err != nil {
		return nil, err
	}
	client := ""
	if len(clients) > 0 {
		client = clients[0]
	}
	if fields != nil && fields.Has("ui_preferences") && !dictionary.SupportsPreferenceClient(client) {
		return nil, ErrInvalid
	}
	if fields == nil {
		fields = defaultInfoFields
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return nil, ErrInfoScopeRequired
	}
	if !action.ValidScope(scope) {
		return nil, ErrInfoScopeInvalid
	}
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	value := &UserInfo{selectedFields: fields, Scope: scope}
	projection := report.Projection{Fields: fields}
	var uiOverrides []byte
	projection.Add("id", "u.id", &value.ID)
	projection.Add("username", "u.username", &value.Username)
	projection.Add("code", "u.code", &value.Code)
	projection.Add("created_at", "u.created_at", &value.CreatedAt)
	projection.Add("email_verified_at", "u.email_verified_at", &value.EmailVerifiedAt)
	if fields.Has("email") || fields.Has("email_binding_required") {
		projection.Require("COALESCE(u.email, '')", &value.Email)
	}
	// Always verify the record exists, even for a context-only scope projection.
	if !fields.Has("id") && !fields.Has("username") && !fields.Has("code") {
		projection.Require("u.id", &value.ID)
	}
	if fields.Has("metadata") {
		value.Metadata = &SelfMetadata{}
		projection.Require("COALESCE(u.metadata->>'language', '')", &value.Metadata.Language)
		projection.Require("COALESCE(u.metadata->>'timezone', '')", &value.Metadata.Timezone)
		projection.Require(`COALESCE(s.metadata @> '{"email_binding_skipped":true}'::jsonb, FALSE)`, &value.Metadata.EmailBindingSkipped)
		projection.Require(`COALESCE(s.metadata @> '{"totp_enrollment_skipped":true}'::jsonb, FALSE)`, &value.Metadata.TOTPEnrollmentSkipped)
		projection.Require(`COALESCE(s.metadata @> '{"password_reset_skipped":true}'::jsonb, FALSE)`, &value.Metadata.PasswordResetSkipped)
		projection.Require("COALESCE(s.frozen_until, 0)", &value.Metadata.SecurityFrozenUntil)
	}
	args := []any{identity.UserID, identity.Code}
	if fields.Has("ui_preferences") {
		args = append(args, client)
		projection.Require(`COALESCE(u.metadata->'ui_preferences'->($3::text), '{}'::jsonb)`, &uiOverrides)
	}
	if fields.Has("totp") {
		value.TOTP = &TOTPInfo{}
		projection.Require("EXISTS (SELECT 1 FROM t_user_totp f WHERE f.user_id = u.id)", &value.TOTP.Bound)
	}
	from := "t_user AS u"
	if fields.Has("metadata") {
		from += " JOIN t_user_security AS s ON s.user_id = u.id"
	}
	var roleID pgtype.Int8
	var roleName, roleWord pgtype.Text
	if fields.Has("role") {
		from += " LEFT JOIN t_role AS r ON r.id = u.role_id"
		projection.Require("r.id", &roleID)
		projection.Require("r.name", &roleName)
		projection.Require("r.word", &roleWord)
	}
	err := m.store.SQL(ctx).QueryRow(ctx, projection.SQL(from)+" WHERE u.id = $1 AND u.code = $2", args...).Scan(projection.Targets...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, fmt.Errorf("query current user: %w", err)
	}
	if fields.Has("ui_preferences") {
		defaults, err := m.uiDefaults(ctx, client)
		if err != nil {
			return nil, err
		}
		var overrides dictionary.UIPreferences
		_ = json.Unmarshal(uiOverrides, &overrides)
		value.UIPreferences = map[string]dictionary.UIPreferences{client: dictionary.MergeUIPreferences(defaults, overrides, client)}
	}
	if roleID.Valid {
		value.Role = &UserRole{ID: roleID.Int64, Name: roleName.String, Word: roleWord.String}
	}
	if fields.Has("permission") {
		permission, err := m.userInfoPermission(ctx, identity.UserID, scope)
		if err != nil {
			return nil, err
		}
		value.Permission = permission
	}
	if fields.Has("email_binding_required") {
		value.EmailBindingRequired = value.Email == "" && m.requiresEmailBinding()
	}
	return value, nil
}

// Project UI actions from the same scoped HTTP grants used when an action is submitted.
func (m *Module) userInfoPermission(ctx context.Context, id int64, scope string) (Permission, error) {
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	p, err := m.permissionsFromCatalog(ctx, id, scope, nil, catalog)
	if err != nil {
		return Permission{}, err
	}
	p.projectNavigation(catalog.ResourceCatalog, scope)
	if scope == "admin" || scope == "h5" {
		get := func(path string) bool {
			return m.allowsTarget(p, PermissionTarget{Method: "GET", Path: path}, scope, catalog.ResourceCatalog)
		}
		post := func(path string) bool {
			return m.allowsTarget(p, PermissionTarget{Method: "POST", Path: m.httpPath + path}, scope, catalog.ResourceCatalog)
		}
		add := func(action string, allowed bool) {
			if allowed {
				p.ProfileActions = append(p.ProfileActions, action)
			}
		}
		challenge := post("/challenge")
		add("change_password", challenge && m.allowsTarget(p, PermissionTarget{Method: "PATCH", Path: m.httpPath + "/change/pwd"}, scope, catalog.ResourceCatalog))
		add("bind_email", challenge && post("/email/code") && post("/email/bind"))
		add("change_email", challenge && post("/email/change/verify") && post("/email/change/code") && post("/email/change"))
		add("unlink_by_email", post("/email/unbind/request"))
		add("unlink_by_factor", post("/email/unbind"))
		add("unlink_by_password", challenge && post("/email/unbind"))
		enroll := challenge && post("/totp/setup") && post("/totp/confirm")
		add("enroll_totp", enroll)
		add("test_totp", post("/totp/test"))
		recover := enroll && post("/totp/recovery/confirm")
		add("recover_totp", recover)
		add("recover_totp_by_email", recover && post("/totp/recovery/email-code"))
		add("self_login_audit", get("/audit/self/login"))
		add("self_operation_audit", get("/audit/self/operation"))
	}
	return p, nil
}

func (m *Module) SkipEmailBinding(ctx context.Context) error {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return ErrUnauthorized
	}
	if m.requiresEmailBinding() {
		return ErrEmailBindingRequired
	}
	result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user_security AS s
		SET metadata = jsonb_set(COALESCE(s.metadata, '{}'::jsonb), '{email_binding_skipped}', 'true'::jsonb), updated_at = `+db.NowMSExpr+`
		FROM t_user AS u
		WHERE s.user_id = u.id AND u.id = $1 AND u.code = $2`, identity.UserID, identity.Code)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrUnauthorized
	}
	return nil
}

// UpdateLanguage changes only the current user's language, preserving other metadata.
func (m *Module) UpdateLanguage(ctx context.Context, language string) error {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return ErrUnauthorized
	}
	if identity.PasswordResetRequired {
		return authn.ErrPasswordResetRequired
	}
	required, err := m.totpEnrollmentRequired(ctx, identity)
	if err != nil {
		return err
	}
	if required {
		return ErrTOTPEnrollmentRequired
	}
	enabled := false
	for _, locale := range m.catalogSource.PublicCatalog("locales").Locales {
		if locale.Enabled && locale.Tag == language {
			enabled = true
			break
		}
	}
	if !enabled {
		return ErrInvalid
	}
	result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user AS u
        SET metadata = jsonb_set(u.metadata, '{language}', to_jsonb($1::text)), updated_at = `+db.NowMSExpr+`
        FROM t_user_security AS s
        WHERE u.id = $2 AND u.code = $3 AND s.user_id = u.id AND s.credential_version = $4 AND u.status = $5`,
		language, identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrUnauthorized
	}
	return nil
}

// UpdateTimezone stores an IANA timezone independently of client UI overrides.
func (m *Module) UpdateTimezone(ctx context.Context, timezone string) error {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return ErrUnauthorized
	}
	if identity.PasswordResetRequired {
		return authn.ErrPasswordResetRequired
	}
	required, err := m.totpEnrollmentRequired(ctx, identity)
	if err != nil {
		return err
	}
	if required {
		return ErrTOTPEnrollmentRequired
	}
	if timezone == "" || timezone == "Local" {
		return ErrInvalid
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return ErrInvalid
	}
	result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user AS u
        SET metadata = jsonb_set(u.metadata, '{timezone}', to_jsonb($1::text)), updated_at = `+db.NowMSExpr+`
        FROM t_user_security AS s
        WHERE u.id = $2 AND u.code = $3 AND s.user_id = u.id AND s.credential_version = $4 AND u.status = $5`,
		timezone, identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrUnauthorized
	}
	return nil
}
