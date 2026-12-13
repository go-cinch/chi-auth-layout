package user

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgconn"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
)

// A profile edit replaces ordinary metadata. Security-owned keys live in t_user_security
// or dedicated columns and are rejected on profile metadata writes.
var userActionMetadataKeys = []string{
	"lock_expired_at",
	auth.PasswordChangeFailuresMetadataKey,
	auth.SecurityFrozenUntilMetadataKey,
	"password_reset_skipped",
	"totp_enrollment_skipped",
	"email_binding_skipped",
	"reject_register_reason",
}

func (m *Module) requireEditControl(ctx context.Context, control string) error {
	if m.administration == nil {
		return authn.RequirePermissionOperation(ctx, nil, "user", "update")
	}
	return m.administration.RequireUserEditControl(ctx, control)
}

func (m *Module) Lock(ctx context.Context, id, expiresAt int64) (*User, error) {
	if expiresAt < 0 {
		return nil, ErrInvalid
	}
	return m.accountAction(ctx, id, "lock", func(tx context.Context) (pgconn.CommandTag, error) {
		if expiresAt > 0 {
			now, err := m.store.NowMS(tx)
			if err != nil {
				return pgconn.CommandTag{}, err
			}
			if expiresAt <= now {
				return pgconn.CommandTag{}, ErrInvalid
			}
		}
		status, _ := lockStatusColumns(db.NowMSExpr)
		res, err := m.store.SQL(tx).Exec(tx, `UPDATE t_user AS u SET status = 2, lock_expired_at = $2, updated_at = `+db.NowMSExpr+` WHERE u.id = $1 AND `+status+" = 1", id, expiresAt)
		if err != nil || res.RowsAffected() == 0 {
			return res, err
		}
		if _, err := m.store.SQL(tx).Exec(tx, `UPDATE t_user_security SET credential_version = credential_version + 1, updated_at = `+db.NowMSExpr+` WHERE user_id = $1`, id); err != nil {
			return pgconn.CommandTag{}, err
		}
		return res, nil
	})
}

func (m *Module) Unlock(ctx context.Context, id int64) (*User, error) {
	return m.accountAction(ctx, id, "unlock", func(tx context.Context) (pgconn.CommandTag, error) {
		return m.store.SQL(tx).Exec(tx, `UPDATE t_user AS u SET status = 1, lock_expired_at = NULL, updated_at = `+db.NowMSExpr+` WHERE u.id = $1 AND u.status = 2 AND NOT `+expiredLockSQL(db.NowMSExpr), id)
	})
}

func (m *Module) Review(ctx context.Context, id int64, decision, reason string) (*User, error) {
	reason = strings.TrimSpace(reason)
	if (decision != "approve" && decision != "reject") || (decision == "reject") != (reason != "") || strings.ContainsRune(reason, 0) {
		return nil, ErrInvalid
	}
	return m.accountAction(ctx, id, "approve", func(tx context.Context) (pgconn.CommandTag, error) {
		if decision == "reject" {
			res, err := m.store.SQL(tx).Exec(tx, `UPDATE t_user SET updated_at = `+db.NowMSExpr+` WHERE id = $1 AND status = 0`, id)
			if err != nil || res.RowsAffected() == 0 {
				return res, err
			}
			return m.store.SQL(tx).Exec(tx, `UPDATE t_user_security SET metadata = jsonb_set(COALESCE(metadata, '{}'::jsonb), '{reject_register_reason}', to_jsonb($2::text)), updated_at = `+db.NowMSExpr+` WHERE user_id = $1`, id, reason)
		}
		res, err := m.store.SQL(tx).Exec(tx, `UPDATE t_user SET status = 1, updated_at = `+db.NowMSExpr+` WHERE id = $1 AND status = 0`, id)
		if err != nil || res.RowsAffected() == 0 {
			return res, err
		}
		return m.store.SQL(tx).Exec(tx, `UPDATE t_user_security SET metadata = NULLIF(COALESCE(metadata, '{}'::jsonb) - 'reject_register_reason', '{}'::jsonb), updated_at = `+db.NowMSExpr+` WHERE user_id = $1`, id)
	})
}

func (m *Module) ResetPassword(ctx context.Context, id int64, password string) (*User, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	password = strings.TrimSpace(password)
	if !validPassword(password) {
		return nil, ErrInvalid
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	user, err := m.accountAction(ctx, id, "reset-password", func(tx context.Context) (pgconn.CommandTag, error) {
		res, err := m.store.SQL(tx).Exec(tx, `UPDATE t_user SET updated_at = `+db.NowMSExpr+` WHERE id = $1`, id)
		if err != nil || res.RowsAffected() == 0 {
			return res, err
		}
		return m.store.SQL(tx).Exec(tx, `UPDATE t_user_security SET password_hash = $2, credential_version = credential_version + 1, login_count = 0, password_fail_count = 0, password_change_fail_count = 0, password_reset_by_admin = TRUE, metadata = NULLIF(COALESCE(metadata, '{}'::jsonb) - 'password_reset_skipped', '{}'::jsonb), updated_at = `+db.NowMSExpr+` WHERE user_id = $1`, id, string(hash))
	})
	if err == nil && m.passwordFailures != nil {
		if clearErr := m.passwordFailures.Clear(ctx, id); clearErr != nil {
			slog.WarnContext(ctx, "clear password failures after administrator reset: "+clearErr.Error(), "user_id", id, "error", clearErr)
		}
	}
	return user, err
}

func (m *Module) accountAction(ctx context.Context, id int64, control string, apply func(context.Context) (pgconn.CommandTag, error)) (*User, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	var user *User
	err := m.store.MutationTx(ctx, func(tx context.Context) error {
		if control == "approve" {
			if err := m.requireEditControl(tx, control); err != nil {
				return err
			}
		} else if err := authn.RequirePermissionEndpoint(tx, m.administration, http.MethodPost, "/user/"+strconv.FormatInt(id, 10)+"/"+control); err != nil {
			return err
		}
		if err := authn.RequireUserAllowed(tx, m.administration, id); err != nil {
			return err
		}
		if control != "reset-password" {
			action.MarkPermissionMutation(tx)
		}
		result, err := apply(tx)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			var exists bool
			if err := m.store.SQL(tx).QueryRow(tx, "SELECT EXISTS(SELECT 1 FROM t_user WHERE id = $1)", id).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return ErrInvalid
			}
			return ErrNotFound
		}
		user, err = m.lookup(tx, m.store.SQL(tx), id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("%s user: %w", control, err)
	}
	return user, nil
}
