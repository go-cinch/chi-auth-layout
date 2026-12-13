package auth

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

type outboxEnvelope struct {
	ticketID          string
	userID            int64
	challengeID       *int64
	purposeCode       int16
	recipient         string
	credentialVersion int64
	createdAt         int64
	expiredAt         int64
	ttl               time.Duration
	detail            string
	account           string
	language          string
}

// canonicalJSON normalizes JSONB notice payloads so HMAC signatures computed
// before insertion match PostgreSQL notice_detail::text on worker verification.
func canonicalJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return raw
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return string(canonical)
}

// Mutable retry/consumption state is deliberately excluded. All recipient and
// rendering inputs are signed; the account/language snapshot is taken at enqueue.
func (e *EmailCodes) deliveryMAC(id string, job emailAttempt) []byte {
	raw, _ := json.Marshal([]any{id, job.userID, job.recipient, job.purpose, job.created, job.expires, canonicalJSON(job.detail), job.account, job.language})
	return e.mac("delivery-v1", string(raw))
}

func (e *EmailCodes) validDelivery(id string, job emailAttempt) bool {
	return hmac.Equal(job.signature, e.deliveryMAC(id, job))
}

func (e *EmailCodes) loadDeliveryProfile(ctx context.Context, userID int64) (string, string, int64, error) {
	var account, language string
	var now int64
	err := e.store.SQL(ctx).QueryRow(ctx, `SELECT COALESCE(username, ''), COALESCE(metadata->>'language', ''), `+db.NowMSExpr+` FROM t_user WHERE id = $1`, userID).Scan(&account, &language, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		now, err = e.store.NowMS(ctx)
		return "", "", now, err
	}
	return account, language, now, err
}

func (e *EmailCodes) loadAndInsertSealedEmail(ctx context.Context, env outboxEnvelope) error {
	account, language, now, err := e.loadDeliveryProfile(ctx, env.userID)
	if err != nil {
		return err
	}
	env.account, env.language = account, language
	if env.createdAt == 0 {
		env.createdAt = now
		env.expiredAt = now + env.ttl.Milliseconds()
	}
	return e.insertSealedEmail(ctx, env)
}

// Caller holds the insertion transaction; outbox rows are inserted already
// sealed with NOT NULL delivery_mac and River admission commits atomically.
func (e *EmailCodes) insertSealedEmail(ctx context.Context, env outboxEnvelope) error {
	return e.insertSealedEmailRecord(ctx, env, false)
}

func (e *EmailCodes) insertSealedEmailIdempotent(ctx context.Context, env outboxEnvelope) error {
	return e.insertSealedEmailRecord(ctx, env, true)
}

func (e *EmailCodes) insertSealedEmailRecord(ctx context.Context, env outboxEnvelope, ignoreConflict bool) error {
	purposeName, err := emailPurposeName(env.purposeCode)
	if err != nil {
		return err
	}
	env.language = e.resolveDeliveryLanguage(ctx, env.language)
	mac := e.deliveryMAC(env.ticketID, emailAttempt{
		userID:    env.userID,
		recipient: env.recipient,
		purpose:   purposeName,
		created:   env.createdAt,
		expires:   env.expiredAt,
		detail:    env.detail,
		account:   env.account,
		language:  env.language,
	})
	var detailArg any
	if env.detail != "" {
		detailArg = env.detail
	}
	query := `INSERT INTO t_auth_email_outbox
		(ticket_id, created_at, updated_at, user_id, challenge_id, purpose, recipient, credential_version, expired_at, delivery_account, delivery_language, delivery_mac, notice_detail)
		VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb)`
	if ignoreConflict {
		query += ` ON CONFLICT (ticket_id) DO NOTHING`
	}
	result, err := e.store.SQL(ctx).Exec(ctx, query,
		env.ticketID, env.createdAt, env.userID, env.challengeID, env.purposeCode, env.recipient, env.credentialVersion, env.expiredAt, env.account, env.language, mac, detailArg)
	if err != nil {
		return err
	}
	if ignoreConflict && result.RowsAffected() == 0 {
		return nil
	}
	return e.enqueueEmail(ctx, env.ticketID, env.purposeCode)
}

func (e *EmailCodes) enqueueEmail(ctx context.Context, ticketID string, purpose int16) error {
	err := e.enqueueJob(ctx, emailDelivery{TicketID: ticketID}, &river.InsertOpts{
		Queue:       emailDeliveryQueue(purpose),
		MaxAttempts: river.MaxAttemptsDefault,
	})
	if err != nil {
		slog.ErrorContext(ctx, "could not enqueue email delivery", "operation", "email_enqueue", "outcome", "failure", "purpose", purpose, "error", err)
		return ErrEmailUnavailable
	}
	return nil
}

func warnEmailIntegrity(ctx context.Context, id any) {
	slog.WarnContext(ctx, "email delivery integrity check failed; skipped", "operation", "email_integrity", "outcome", "aborted", "job_id", id)
}
