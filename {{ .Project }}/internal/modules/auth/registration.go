package auth

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/code"
)

var (
	ErrInvalidRegistration = apperror.New("AUTH_INVALID_REGISTRATION", "invalid registration")
	ErrUsernameExists      = apperror.New("AUTH_USERNAME_EXISTS", "username already exists")
)

type RegisterInput struct {
	Username    string `json:"username" example:"operator"`
	Password    string `json:"password" example:"change-me"`
	SliderProof string `json:"slider_proof,omitempty"`
}

type UsernameAvailability struct {
	Available bool `json:"available"`
}

func (m *Module) SetRegistrationEnabled(enabled bool) {
	m.registrationEnabled = enabled
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func (m *Module) Register(ctx context.Context, input RegisterInput) error {
	username := normalizeUsername(input.Username)
	if username == "" || utf8.RuneCountInString(username) > 256 || strings.TrimSpace(input.Password) == "" {
		return ErrInvalidRegistration
	}
	input.Username = username
	passwordHash, err := HashPassword(input.Password)
	if err != nil {
		return fmt.Errorf("hash registration password: %w", err)
	}
	if m.defaultUserPermissions == nil {
		return errors.New("default user permission provider is unavailable")
	}
	var id int64
	err = m.store.Tx(ctx, func(ctx context.Context) error {
		codes, err := m.defaultUserPermissions.DefaultUserCodes(ctx, nil)
		if err != nil {
			return err
		}
		if codes == nil {
			codes = []string{}
		}
		if err := m.store.SQL(ctx).QueryRow(ctx, `SELECT nextval('t_user_id_seq')`).Scan(&id); err != nil {
			return fmt.Errorf("allocate registered user id: %w", err)
		}
		// Broadcast eligibility compares this timestamp with database publication time.
		for range 5 {
			userCode, err := code.Generate()
			if err != nil {
				return fmt.Errorf("create registered user code: %w", err)
			}
			result, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_user (id, created_at, updated_at, role_id, username, code, status) VALUES ($1, FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint, FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint, NULL, $2, $3, 0) ON CONFLICT ON CONSTRAINT uk_user_code DO NOTHING`,
				id, input.Username, userCode)
			if err != nil {
				var postgresError *pgconn.PgError
				if errors.As(err, &postgresError) && postgresError.Code == "23505" && (postgresError.ConstraintName == "uk_user_username" || postgresError.ConstraintName == "uk_user_login_alias") {
					return ErrUsernameExists
				}
				return fmt.Errorf("create registered user: %w", err)
			}
			inserted := result.RowsAffected()
			if inserted == 1 {
				if _, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_user_security (user_id, password_hash) VALUES ($1, $2)`, id, string(passwordHash)); err != nil {
					return fmt.Errorf("create registered user security: %w", err)
				}
				if len(codes) > 0 {
					if _, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_user_action_relation (user_id, action_id) SELECT $1, a.id FROM t_action AS a WHERE a.code = ANY($2) ORDER BY a.id ON CONFLICT (user_id, action_id) DO NOTHING`, id, codes); err != nil {
						return fmt.Errorf("assign registered user default actions: %w", err)
					}
				}
				return nil
			}
		}
		return errors.New("create registered user: generate unique code")
	})
	if err == nil {
		auditctx.ResourceOperation(ctx, "register", strconv.FormatInt(id, 10))
	}
	return err
}

func (m *Module) UsernameAvailability(ctx context.Context, username string) (*UsernameAvailability, error) {
	normalized := normalizeUsername(username)
	if normalized == "" || utf8.RuneCountInString(normalized) > 256 {
		return nil, ErrInvalidRegistration
	}
	username = normalized
	var exists bool
	if m.emailCodes != nil {
		query := `SELECT EXISTS(SELECT 1 FROM t_user WHERE username = $1 OR email = $1) OR EXISTS(SELECT 1 FROM t_auth_email_recovery WHERE old_email = $1 AND status = 1 AND expired_at > FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint)`
		if err := m.store.SQL(ctx).QueryRow(ctx, query, username).Scan(&exists); err != nil {
			return nil, fmt.Errorf("check username availability: %w", err)
		}
		return &UsernameAvailability{Available: !exists}, nil
	}
	query := `SELECT EXISTS(SELECT 1 FROM t_user WHERE username = $1)`
	if err := m.store.SQL(ctx).QueryRow(ctx, query, username).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check username availability: %w", err)
	}
	return &UsernameAvailability{Available: !exists}, nil
}
