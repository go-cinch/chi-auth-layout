package auth

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

const emailLease = 30 * time.Second

// A random ticket and a domain-separated keyed PRF reproduce the same OTP on
// redelivery without storing the OTP in job arguments or logs.
func (e *EmailCodes) verificationCode(id string) string {
	if e.config.Debug {
		return "000000"
	}
	digest := e.mac("delivery-otp", id)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(digest[:8])%1_000_000)
}

func (e *EmailCodes) deliveryCode(id, purpose string) string {
	switch purpose {
	case "login", "bind", "email_change", "sensitive", "totp_reset":
		return e.verificationCode(id)
	default:
		return ""
	}
}

func (e *EmailCodes) deliveryActionURL(id string, job emailAttempt) string {
	switch job.purpose {
	case "unlink":
		if !validUnlinkURL(e.config.UnlinkURL) {
			return ""
		}
		return e.config.UnlinkURL + "#token=" + id + "." + e.digest("unlink-link", id)
	case "email_change_recovery", "email_unlink_recovery":
		if !validUnlinkURL(e.config.RecoveryURL) {
			return ""
		}
		payload, err := e.openRecoveryPayload(id, job.detail)
		if err != nil {
			return ""
		}
		return e.config.RecoveryURL + "#token=" + payload.Token
	default:
		return ""
	}
}

type emailAttempt struct {
	userID    int64
	signature []byte
	created   int64
	account   string
	language  string
	timezone  string
	detail    string
	purpose   string
	recipient string
	expires   int64
	number    int
	wait      time.Duration
	remaining time.Duration
}

func (e *EmailCodes) claimEmail(ctx context.Context, id string) (emailAttempt, error) {
	var job emailAttempt
	err := e.store.Tx(ctx, func(txCtx context.Context) error {
		conn := e.store.SQL(txCtx)
		var tries int
		var lease, now int64
		var userExists bool
		err := conn.QueryRow(txCtx, `SELECT o.recipient, o.expired_at, o.attempts, COALESCE(o.delivery_after, 0), o.purpose, o.created_at, COALESCE(o.notice_detail::text, ''),
            o.delivery_account, o.delivery_language, o.user_id, o.delivery_mac,
            COALESCE(u.metadata->>'timezone', ''), u.id IS NOT NULL,
            `+db.NowMSExpr+`
			FROM t_auth_email_outbox o LEFT JOIN t_user u ON u.id = o.user_id WHERE o.ticket_id = $1 AND o.status = 1 AND o.expired_at > `+db.NowMSExpr+` FOR UPDATE OF o`, id).Scan(&job.recipient, &job.expires, &tries, &lease, scanEmailPurpose(&job.purpose), &job.created, &job.detail, &job.account, &job.language, &job.userID, &job.signature, &job.timezone, &userExists, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !userExists {
			_, err = conn.Exec(txCtx, `UPDATE t_auth_email_outbox SET status = 3, updated_at = `+db.NowMSExpr+` WHERE ticket_id = $1`, id)
			return err
		}
		if !e.validDelivery(id, job) {
			warnEmailIntegrity(txCtx, id)
			_, err = conn.Exec(txCtx, `UPDATE t_auth_email_outbox SET status=3, updated_at=`+db.NowMSExpr+` WHERE ticket_id=$1`, id)
			return err
		}
		if lease > now {
			job.wait = time.Duration(min(lease, job.expires)-now) * time.Millisecond
			return nil
		}
		if tries >= e.config.SendLimit {
			_, err = conn.Exec(txCtx, `UPDATE t_auth_email_outbox SET status = 3, updated_at = `+db.NowMSExpr+` WHERE ticket_id = $1`, id)
			return err
		}
		job.number = tries + 1
		job.remaining = time.Duration(max(0, job.expires-now)) * time.Millisecond
		_, err = conn.Exec(txCtx, `UPDATE t_auth_email_outbox SET attempts = $2, delivery_after = `+db.NowMSExpr+` + $3, updated_at = `+db.NowMSExpr+` WHERE ticket_id = $1`,
			id, job.number, emailLease.Milliseconds())
		return err
	})
	return job, err
}

func waitEmail(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func emailRetryDelay(attempt int) time.Duration {
	if attempt <= 1 {
		return time.Second
	}
	return time.Second << min(attempt-1, 6)
}

func (e *EmailCodes) handleEmail(ctx context.Context, id, queue string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	job, err := e.claimEmail(ctx, id)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.ErrorContext(ctx, "could not claim OTP delivery", "operation", "otp_claim", "outcome", "failure", "error", err)
		return err
	}
	if job.wait > 0 {
		return river.JobSnooze(job.wait)
	}
	if job.number == 0 {
		return nil
	}
	outcome := e.sendAttempt(ctx, id, job)
	done, retryDelay := e.finishEmail(ctx, id, job.number, outcome)
	if done {
		if outcome == emailSendAccepted && e.sentQueue != nil {
			e.sentQueue.record(sentEmail{
				Queue:          queue,
				VerificationID: id,
				Recipient:      job.recipient,
				Purpose:        job.purpose,
				Code:           e.deliveryCode(id, job.purpose),
				ActionURL:      e.deliveryActionURL(id, job),
			})
		}
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return river.JobSnooze(max(retryDelay, 0))
}

type emailDeliverySkipError interface {
	SkipEmailDelivery() bool
}

type emailSendOutcome uint8

const (
	emailSendFailed emailSendOutcome = iota
	emailSendAccepted
	emailSendSkipped
)

func isSkippedEmailTemplate(err error) bool {
	var skip emailDeliverySkipError
	return errors.As(err, &skip) && skip.SkipEmailDelivery()
}

func classifyEmailSendError(err error) emailSendOutcome {
	if err == nil {
		return emailSendAccepted
	}
	if isSkippedEmailTemplate(err) {
		return emailSendSkipped
	}
	return emailSendFailed
}

// After SMTP acceptance, retry a failed database write without sending again.
// A reclaimed task can only finalize the attempt it actually reserved.
func (e *EmailCodes) finishEmail(ctx context.Context, id string, attempt int, outcome emailSendOutcome) (bool, time.Duration) {
	accepted := outcome == emailSendAccepted
	skipped := outcome == emailSendSkipped
	exhausted := !accepted && (skipped || attempt >= e.config.SendLimit)
	var retryDelay time.Duration
	if !accepted && !exhausted {
		retryDelay = emailRetryDelay(attempt)
	}
	for {
		nextStatus := emailOutboxStatusPending
		if accepted {
			nextStatus = emailOutboxStatusDelivered
		} else if exhausted {
			nextStatus = emailOutboxStatusCancelled
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		result, err := e.store.SQL(writeCtx).Exec(writeCtx, `UPDATE t_auth_email_outbox SET
			status = $3::smallint,
			delivery_after = CASE WHEN $4::bigint > 0 THEN `+db.NowMSExpr+` + $4::bigint ELSE NULL END,
			notice_detail = CASE WHEN $3::smallint IN (2, 3) AND purpose IN (12, 13) THEN NULL ELSE notice_detail END,
			updated_at = `+db.NowMSExpr+`
			WHERE ticket_id = $1 AND attempts = $2 AND status = 1`,
			id, attempt, nextStatus, retryDelay.Milliseconds())
		cancel()
		if err == nil {
			if result.RowsAffected() == 0 {
				return false, 0
			} // recheck the ticket before acknowledging
			if !accepted && !skipped {
				slog.WarnContext(ctx, "OTP delivery attempt failed", "operation", "otp_delivery", "outcome", "failure", "attempt", attempt, "exhausted", exhausted)
			}
			if accepted || exhausted {
				return true, 0
			}
			return false, retryDelay
		}
		slog.ErrorContext(ctx, "could not record OTP delivery", "operation", "otp_finalize", "outcome", "failure", "error", err)
		if !waitEmail(ctx, time.Second) {
			return false, 0
		}
	}
}

func (e *EmailCodes) sendAttempt(ctx context.Context, id string, job emailAttempt) emailSendOutcome {
	var (
		sendCtx context.Context
		cancel  context.CancelFunc
	)
	if job.remaining > 0 {
		sendCtx, cancel = context.WithTimeout(ctx, job.remaining)
	} else {
		sendCtx, cancel = context.WithDeadline(ctx, time.UnixMilli(job.expires))
	}
	defer cancel()
	if sendCtx.Err() != nil {
		return emailSendFailed
	}
	result := make(chan error, 1)
	go func() {
		subject, body, html, err := e.deliveryMessage(sendCtx, id, job)
		if err != nil {
			// Do not log values, rendered content, or database errors containing them.
			if isSkippedEmailTemplate(err) {
				templateID := e.deliveryTemplateID(job.purpose)
				defaultLocale := e.defaultLocale()
				slog.WarnContext(
					sendCtx,
					fmt.Sprintf("email delivery skipped for %s (%s): %s (language=%q default_locale=%q)", job.purpose, templateID, err.Error(), job.language, defaultLocale),
					"operation", "email_template_render",
					"outcome", "aborted",
					"purpose", job.purpose,
					"template_id", templateID,
					"language", job.language,
					"default_locale", defaultLocale,
				)
			} else {
				slog.WarnContext(sendCtx, "email template rendering failed", "operation", "email_template_render", "outcome", "failure", "purpose", job.purpose)
			}
			result <- err
			return
		}
		result <- e.sender.SendHTML(sendCtx, job.recipient, subject, body, html)
	}()
	heartbeat := time.NewTicker(emailLease / 3)
	defer heartbeat.Stop()
	for {
		select {
		case err := <-result:
			return classifyEmailSendError(err)
		case <-sendCtx.Done():
			// Join the SMTP call: an acknowledgement still wins over cancellation.
			return classifyEmailSendError(<-result)
		case <-heartbeat.C:
			writeCtx, stop := context.WithTimeout(sendCtx, 3*time.Second)
			res, err := e.store.SQL(writeCtx).Exec(writeCtx, `UPDATE t_auth_email_outbox SET delivery_after = `+db.NowMSExpr+` + $3, updated_at = `+db.NowMSExpr+`
				WHERE ticket_id = $1 AND attempts = $2 AND status = 1`, id, job.number, emailLease.Milliseconds())
			stop()
			if err == nil && res.RowsAffected() == 0 {
				cancel()
			}
		}
	}
}
