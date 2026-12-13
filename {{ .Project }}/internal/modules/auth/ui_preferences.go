package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

type UIPreferenceSource interface {
	UIPreferenceDefaults(context.Context, string) (dictionary.UIPreferences, error)
}

type UIPreferencesResult struct {
	UIPreferences map[string]dictionary.UIPreferences `json:"ui_preferences"`
}

func (m *Module) SetUIPreferenceSource(source UIPreferenceSource) { m.uiPreferenceSource = source }

func preferenceClient(query url.Values) (string, error) {
	clients, exists := query["ui"]
	if !exists {
		return "", nil
	}
	if len(clients) != 1 || !dictionary.SupportsPreferenceClient(clients[0]) {
		return "", ErrInvalid
	}
	return clients[0], nil
}

func (m *Module) uiDefaults(ctx context.Context, client string) (dictionary.UIPreferences, error) {
	if !dictionary.SupportsPreferenceClient(client) {
		return nil, ErrInvalid
	}
	if m.uiPreferenceSource == nil {
		return nil, errors.New("UI preference source is unavailable")
	}
	return m.uiPreferenceSource.UIPreferenceDefaults(ctx, client)
}

func changedPreferenceClient(changes map[string]dictionary.UIPreferences) string {
	if len(changes) == 1 {
		for client := range changes {
			if dictionary.SupportsPreferenceClient(client) {
				return client
			}
		}
	}
	return ""
}

func (m *Module) UpdateUIPreferences(ctx context.Context, changes map[string]dictionary.UIPreferences) (*UIPreferencesResult, error) {
	client := changedPreferenceClient(changes)
	if client == "" {
		return nil, ErrInvalid
	}
	patch := changes[client]
	if patch != nil {
		if err := dictionary.ValidateUIPreferencePatch(patch, client); err != nil {
			return nil, ErrInvalid
		}
	}
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	if identity.PasswordResetRequired {
		return nil, authn.ErrPasswordResetRequired
	}
	required, err := m.totpEnrollmentRequired(ctx, identity)
	if err != nil {
		return nil, err
	}
	if required {
		return nil, ErrTOTPEnrollmentRequired
	}
	var effective dictionary.UIPreferences
	err = m.store.Tx(ctx, func(txCtx context.Context) error {
		defaults, err := m.uiDefaults(txCtx, client)
		if err != nil {
			return err
		}
		var raw []byte
		err = m.store.SQL(txCtx).QueryRow(txCtx, `SELECT COALESCE(u.metadata->'ui_preferences'->($5::text), '{}'::jsonb)
            FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id=$1 AND u.code=$2 AND s.credential_version=$3 AND u.status=$4 FOR NO KEY UPDATE OF u`, identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive, client).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return err
		}
		var overrides dictionary.UIPreferences
		_ = json.Unmarshal(raw, &overrides)
		updated, resolved, err := dictionary.ApplyUIPreferences(defaults, overrides, patch, client)
		if err != nil {
			return ErrInvalid
		}
		effective = resolved
		parent := map[string]dictionary.UIPreferences{}
		if len(updated) != 0 {
			parent[client] = updated
		}
		encoded, err := json.Marshal(parent)
		if err != nil {
			return err
		}
		_, err = m.store.SQL(txCtx).Exec(txCtx, `UPDATE t_user SET metadata = jsonb_set(metadata, '{ui_preferences}',
            (CASE WHEN jsonb_typeof(metadata->'ui_preferences')='object' THEN metadata->'ui_preferences' ELSE '{}'::jsonb END - ($4::text)) || $1::jsonb), updated_at=`+db.NowMSExpr+`
            WHERE id=$2 AND code=$3`, string(encoded), identity.UserID, identity.Code, client)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &UIPreferencesResult{UIPreferences: map[string]dictionary.UIPreferences{client: effective}}, nil
}
