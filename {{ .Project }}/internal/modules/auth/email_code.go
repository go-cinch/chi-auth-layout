package auth

import (
	"context"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

var (
	ErrEmailUnavailable             = apperror.New("AUTH_EMAIL_UNAVAILABLE", "email delivery is unavailable; use password login or try again later")
	ErrEmailInvalid                 = apperror.New("AUTH_EMAIL_CODE_INVALID", "verification code is invalid or expired")
	ErrEmailAddress                 = apperror.New("AUTH_EMAIL_ADDRESS_INVALID", "enter a valid email address")
	ErrEmailOccupied                = apperror.New("AUTH_EMAIL_OCCUPIED", "this email cannot be used for binding")
	ErrEmailCooldown                = apperror.New("AUTH_EMAIL_COOLDOWN", "wait before requesting another verification code")
	ErrEmailBindingRequired         = apperror.New("AUTH_EMAIL_BINDING_REQUIRED", "bind an email before continuing")
	ErrPasswordVerificationRequired = apperror.New("AUTH_PASSWORD_VERIFICATION_REQUIRED", "confirm your current password before recovering the authenticator")
	browserUUIDPattern              = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
)

type EmailSender interface {
	Ready() bool
	SendHTML(context.Context, string, string, string, string) error
}

const (
	defaultTicketRetentionDays   = 7
	defaultRecoveryRetentionDays = 30
)

type EmailConfig struct {
	TicketRetentionDays    int
	RecoveryRetentionDays  int
	Templates            EmailTemplateIDs
	Debug                bool
	TestingQueueEndpoint bool
	TestingQueueToken    string
	UnlinkURL              string
	RecoveryURL            string
	RecoveryTTL            time.Duration
	RecoveryFreezeDuration time.Duration
	RequireBinding         bool
	CodeTTL              time.Duration
	ResendInterval       time.Duration
	MaxAttempts          int
	SendLimit            int
	SensitiveLifetime    time.Duration
	AlertTiers           []AlertTier
}

type EmailCodes struct {
	store                  *db.Store
	sender                 EmailSender
	templates              EmailTemplateRenderer
	locales                EmailLocaleCatalog
	config                 EmailConfig
	key                    []byte
	recoveryCipher         cipher.AEAD
	sentQueue              *sentEmailQueue
	enqueueJob             func(context.Context, river.JobArgs, *river.InsertOpts) error
	auditHistoryCleanup    func(context.Context) error
	msgHistoryCleanup      func(context.Context) error
	sensitiveScanBatchSize int
}

func (e *EmailCodes) SetAuditHistoryCleanup(fn func(context.Context) error) {
	e.auditHistoryCleanup = fn
}

func (e *EmailCodes) SetMsgHistoryCleanup(fn func(context.Context) error) {
	e.msgHistoryCleanup = fn
}

type EmailCodeStatus struct {
	ServerTime     int64  `json:"server_time"`
	RetryAt        int64  `json:"retry_at"`
	VerificationID string `json:"verification_id,omitempty"`
	ExpiredAt      int64  `json:"expired_at,omitempty"`
}

func NewEmailCodes(store *db.Store, sender EmailSender, cfg EmailConfig, key string) (*EmailCodes, error) {
	if cfg.TicketRetentionDays == 0 {
		cfg.TicketRetentionDays = defaultTicketRetentionDays
	}
	// Bound conversion to time.Duration before multiplying by a day.
	if cfg.TicketRetentionDays < 1 || cfg.TicketRetentionDays > 106751 {
		return nil, errors.New("auth.history.ticketRetentionDays must be between 1 and 106751")
	}
	if cfg.RecoveryRetentionDays == 0 {
		cfg.RecoveryRetentionDays = defaultRecoveryRetentionDays
	}
	if cfg.RecoveryRetentionDays < 1 || cfg.RecoveryRetentionDays > 106751 {
		return nil, errors.New("auth.history.recoveryRetentionDays must be between 1 and 106751")
	}
	if store == nil || sender == nil || len(key) < 32 || cfg.CodeTTL < time.Millisecond || cfg.CodeTTL > 30*time.Minute || cfg.ResendInterval < time.Second || cfg.MaxAttempts < 1 || cfg.MaxAttempts > 20 || cfg.SendLimit < 1 {
		return nil, errors.New("invalid email verification configuration")
	}
	if cfg.UnlinkURL != "" && !validUnlinkURL(cfg.UnlinkURL) {
		return nil, errors.New("invalid auth.email.unlinkURL")
	}
	if cfg.RecoveryURL != "" && !validUnlinkURL(cfg.RecoveryURL) {
		return nil, errors.New("invalid auth.email.recoveryURL")
	}
	if cfg.RecoveryTTL == 0 {
		cfg.RecoveryTTL = defaultEmailRecoveryTTL
	}
	if cfg.RecoveryTTL < time.Minute {
		return nil, errors.New("auth.email.recoveryTTL must be at least 1m")
	}
	if cfg.RecoveryFreezeDuration == 0 {
		cfg.RecoveryFreezeDuration = defaultEmailRecoveryFreeze
	}
	if cfg.RecoveryFreezeDuration < 0 {
		return nil, errors.New("auth.email.recoveryFreezeDuration must not be negative")
	}
	if err := validateAlertTiers(cfg.AlertTiers); err != nil {
		return nil, err
	}
	var sentQueue *sentEmailQueue
	if cfg.TestingQueueEndpoint && sender.Ready() {
		sentQueue = newSentEmailQueue(cfg.TestingQueueToken)
	}
	riverClient, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		return nil, err
	}
	cfg.TestingQueueToken = ""
	result := &EmailCodes{
		store: store, sender: sender, config: cfg, key: []byte(key), sentQueue: sentQueue,
		enqueueJob: func(ctx context.Context, args river.JobArgs, opts *river.InsertOpts) error {
			tx, ok := store.SQL(ctx).(pgx.Tx)
			if !ok {
				return errors.New("email delivery enqueue requires an active transaction")
			}
			_, err := riverClient.InsertTx(ctx, tx, args, opts)
			return err
		},
	}
	return result, nil
}

func (m *Module) SetEmailCodes(codes *EmailCodes) { m.emailCodes = codes }

func normalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	address, err := mail.ParseAddress(value)
	_, domain, _ := strings.Cut(value, "@")
	dot := strings.LastIndexByte(domain, '.')
	if err != nil || address.Address != value || address.Name != "" || len(value) > 254 || dot <= 0 || dot == len(domain)-1 {
		return "", ErrEmailAddress
	}
	return value, nil
}

func validEmailContext(uuid, purpose, identifier string) bool {
	return browserUUIDPattern.MatchString(uuid) && (purpose == "login" || purpose == "bind" || purpose == "email_change" || purpose == "unlink" || purpose == "sensitive" || purpose == "totp_reset") && strings.TrimSpace(identifier) != ""
}

func (e *EmailCodes) clientIP(r *http.Request) string { return server.RequestClientIP(r) }

func (e *EmailCodes) mac(values ...string) []byte {
	mac := hmac.New(sha256.New, e.key)
	_, _ = mac.Write([]byte("auth-email\x00" + strings.Join(values, "\x00")))
	return mac.Sum(nil)
}

func (e *EmailCodes) digest(values ...string) string {
	return hex.EncodeToString(e.mac(values...))
}

func (e *EmailCodes) cooldownKeys(uuid, ip, recipient string) []string {
	keys := []string{"uuid:" + uuid, "ip:" + ip}
	if recipient != "" {
		keys = append(keys, "recipient:"+e.digest(recipient))
	}
	sort.Strings(keys)
	return keys
}

func (e *EmailCodes) retryAt(ctx context.Context, keys []string) (int64, int64, error) {
	var deadline, now int64
	err := e.store.SQL(ctx).QueryRow(ctx, `SELECT COALESCE(MAX(retry_at), 0), `+db.NowMSExpr+` FROM t_auth_email_cooldown WHERE cooldown_key = ANY($1)`, keys).Scan(&deadline, &now)
	return deadline, now, err
}

func (e *EmailCodes) Status(ctx context.Context, uuid, ip, purpose, identifier string, userID int64) (*EmailCodeStatus, error) {
	if !validEmailContext(uuid, purpose, identifier) {
		return nil, ErrInvalid
	}
	purposeCode, _ := emailPurposeCode(purpose)
	retryAt, now, err := e.retryAt(ctx, e.cooldownKeys(uuid, ip, ""))
	if err != nil {
		return nil, err
	}
	result := &EmailCodeStatus{ServerTime: now, RetryAt: retryAt}
	// UUID restores only the pending UI context, never proves identity or code possession.
	err = e.store.SQL(ctx).QueryRow(ctx, `SELECT verification_id, expired_at FROM t_auth_email_challenge WHERE browser_uuid = $1 AND purpose = $2 AND identifier = $3 AND ($4 = 0 OR user_id = $4) AND NOT consumed AND expired_at > $5 ORDER BY created_at DESC, id DESC LIMIT 1`, uuid, purposeCode, identifier, userID, result.ServerTime).Scan(&result.VerificationID, &result.ExpiredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, nil
	}
	return result, err
}

func (e *EmailCodes) Send(ctx context.Context, uuid, ip, purpose, identifier, recipient string, userID, version int64) (*EmailCodeStatus, error) {
	if !validEmailContext(uuid, purpose, identifier) {
		return nil, ErrInvalid
	}
	if !e.sender.Ready() {
		return nil, ErrEmailUnavailable
	}
	token, err := randomSessionValue()
	if err != nil {
		return nil, err
	}
	result := &EmailCodeStatus{}
	keys := e.cooldownKeys(uuid, ip, recipient)
	err = e.store.Tx(ctx, func(txCtx context.Context) error {
		// Serialize link issuance with confirmation, fallback and address changes.
		if purpose == "unlink" || purpose == "sensitive" || purpose == "totp_reset" {
			var current string
			err := e.store.SQL(txCtx).QueryRow(txCtx, `SELECT u.email FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id=$1 AND s.credential_version=$2 AND u.email=$3 AND u.email_verified_at IS NOT NULL AND u.status=$4 FOR NO KEY UPDATE OF u`, userID, version, recipient, userStatusActive).Scan(&current)
			if errors.Is(err, pgx.ErrNoRows) {
				if purpose == "sensitive" {
					return ErrVerificationInvalid
				}
				return ErrUnlinkInvalid
			}
			if err != nil {
				return err
			}
		} else if userID > 0 {
			// Lock t_user FOR NO KEY UPDATE before updating t_auth_email_challenge to serialize
			// per-user issuance with email changes, unlinks, recovery and user deletion while
			// staying compatible with FOR KEY SHARE in msg flows.
			var lockedID int64
			err := e.store.SQL(txCtx).QueryRow(txCtx, `SELECT id FROM t_user WHERE id = $1 FOR NO KEY UPDATE`, userID).Scan(&lockedID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrEmailInvalid
			}
			if err != nil {
				return err
			}
		}
		// All instances and endpoints share the same locks and budgets.
		for _, key := range keys {
			if _, err := e.store.SQL(txCtx).Exec(txCtx, `SELECT pg_advisory_xact_lock(hashtextextended(COALESCE(current_schema(), '') || ':' || $1, 39183))`, key); err != nil {
				return err
			}
		}
		deadline, now, err := e.retryAt(txCtx, keys)
		if err != nil {
			return err
		}
		result.ServerTime = now
		result.RetryAt = deadline
		if deadline > now {
			return ErrEmailCooldown
		}
		result.RetryAt = now + e.config.ResendInterval.Milliseconds()
		result.ExpiredAt = now + e.config.CodeTTL.Milliseconds()
		for _, key := range keys {
			if _, err := e.store.SQL(txCtx).Exec(txCtx, `INSERT INTO t_auth_email_cooldown (cooldown_key, created_at, updated_at, retry_at) VALUES ($1, $2, $2, $3) ON CONFLICT (cooldown_key) DO UPDATE SET updated_at = EXCLUDED.updated_at, retry_at = EXCLUDED.retry_at`, key, now, result.RetryAt); err != nil {
				return err
			}
		}
		purposeCode, _ := emailPurposeCode(purpose)
		// A sensitive ticket belongs to its issuing session. Sending from a
		// second session (or browser sharing the UUID) must not cancel it.
		_, err = e.store.SQL(txCtx).Exec(txCtx, `WITH doomed_challenges AS (
			SELECT id FROM t_auth_email_challenge
			WHERE purpose = $2 AND NOT consumed AND (
				($2 = 4 AND user_id = $4 AND identifier = $5)
				OR ($2 <> 4 AND (($2 <> 5 AND browser_uuid = $3) OR (user_id = $4 AND $4 <> 0)))
			)
			ORDER BY id FOR UPDATE
		), superseded AS (
			UPDATE t_auth_email_challenge c SET consumed = TRUE, updated_at = $1
			FROM doomed_challenges dc
			WHERE c.id = dc.id
			RETURNING c.id
		), doomed_outbox AS (
			SELECT id FROM t_auth_email_outbox
			WHERE challenge_id IN (SELECT id FROM superseded) AND status = 1
			ORDER BY id FOR UPDATE
		)
		UPDATE t_auth_email_outbox o SET status = 3, updated_at = $1
		FROM doomed_outbox dox
		WHERE o.id = dox.id`, now, purposeCode, uuid, userID, identifier)
		if err != nil {
			return err
		}
		var challengeID int64
		err = e.store.SQL(txCtx).QueryRow(txCtx, `INSERT INTO t_auth_email_challenge (verification_id, created_at, updated_at, browser_uuid, purpose, identifier, user_id, recipient, credential_version, code_hash, expired_at) VALUES ($1, $2, $2, $3, $4, $5, NULLIF($6, 0), $7, $8, $9, $10) RETURNING id`, token, now, uuid, purposeCode, identifier, userID, recipient, version, e.mac(token, e.verificationCode(token)), result.ExpiredAt).Scan(&challengeID)
		if err != nil {
			return err
		}
		// Anti-enumeration decoy login challenges carry no user or recipient and enqueue no delivery.
		if userID == 0 || recipient == "" {
			return nil
		}
		return e.loadAndInsertSealedEmail(txCtx, outboxEnvelope{
			ticketID:          token,
			userID:            userID,
			challengeID:       &challengeID,
			purposeCode:       purposeCode,
			recipient:         recipient,
			credentialVersion: version,
			createdAt:         now,
			expiredAt:         result.ExpiredAt,
		})
	})
	if errors.Is(err, ErrEmailCooldown) {
		return result, err
	}
	if err != nil {
		return nil, err
	}
	result.VerificationID = token
	return result, nil
}

// Consume joins the caller's transaction. Invalid attempts must be committed,
// so valid=false is a business outcome, not a rollback-producing error.
func (e *EmailCodes) Consume(ctx context.Context, id, uuid, purpose, identifier, recipient, code string, userID, version int64) (bool, error) {
	if !validEmailContext(uuid, purpose, identifier) || len(code) != 6 || len(id) > 128 {
		return false, nil
	}
	purposeCode, _ := emailPurposeCode(purpose)
	var hash []byte
	var attempts int
	var expired, delivered, consumed bool
	err := e.store.SQL(ctx).QueryRow(ctx, `SELECT c.code_hash, c.attempts, (c.expired_at <= `+db.NowMSExpr+`), (o.status = 2), c.consumed FROM t_auth_email_challenge c JOIN t_auth_email_outbox o ON o.challenge_id = c.id WHERE c.verification_id = $1 AND c.browser_uuid = $2 AND c.purpose = $3 AND c.identifier = $4 AND c.recipient = $5 AND c.user_id = $6 AND c.credential_version = $7 FOR UPDATE OF c`, id, uuid, purposeCode, identifier, recipient, userID, version).Scan(&hash, &attempts, &expired, &delivered, &consumed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if consumed || !delivered || expired || attempts >= e.config.MaxAttempts {
		return false, nil
	}
	valid := hmac.Equal(hash, e.mac(id, code))
	_, err = e.store.SQL(ctx).Exec(ctx, `UPDATE t_auth_email_challenge SET attempts = attempts + 1, consumed = $1, updated_at = `+db.NowMSExpr+` WHERE verification_id = $2`, valid || attempts+1 >= e.config.MaxAttempts, id)
	return valid, err
}
