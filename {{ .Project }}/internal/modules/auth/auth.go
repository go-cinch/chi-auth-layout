package auth

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

var (
	ErrInvalid              = apperror.New("AUTH_INVALID", "invalid login")
	ErrLoginFailed          = apperror.New("AUTH_LOGIN_FAILED", "invalid username or password")
	ErrPendingApproval      = apperror.New("AUTH_PENDING_APPROVAL", "user registration is pending approval")
	ErrLocked               = apperror.New("AUTH_LOCKED", "user is locked")
	ErrPointCaptchaRequired = apperror.New("AUTH_POINT_CAPTCHA_REQUIRED", "invalid captcha")
	ErrInfoScopeRequired    = apperror.New("AUTH_INFO_SCOPE_REQUIRED", "please specify a permission scope")
	ErrInfoScopeInvalid     = apperror.New("AUTH_INFO_SCOPE_INVALID", "invalid permission scope")
	ErrUnauthorized         = apperror.New("AUTH_UNAUTHORIZED", "unauthorized")
)

type LoginInput struct {
	Method           string         `json:"method,omitempty"`
	BrowserUUID      string         `json:"browser_uuid,omitempty"`
	VerificationID   string         `json:"verification_id,omitempty"`
	VerificationCode string         `json:"verification_code,omitempty"`
	Username         string         `json:"username" example:"super"`
	Password         string         `json:"password" example:"super"`
	RememberMe       bool           `json:"remember_me"`
	CaptchaID        string         `json:"captcha_id,omitempty"`
	CaptchaPoints    []CaptchaPoint `json:"captcha_points,omitempty"`
	SliderProof      string         `json:"slider_proof,omitempty"`
}

type LoginResult struct {
	MFARequired  bool   `json:"-"`
	MFATicket    string `json:"-"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiredAt    int64  `json:"expired_at"`
}

type LoginVerificationResult struct {
	CaptchaRequired bool                   `json:"captcha_required"`
	Captcha         *PointCaptchaChallenge `json:"captcha,omitempty"`
}

type PointCaptchaVerificationResult struct {
	Verified bool                   `json:"verified"`
	Captcha  *PointCaptchaChallenge `json:"captcha,omitempty"`
}

type UserRole struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Word string `json:"word"`
}

type SelfMetadata struct {
	Language              string `json:"language"`
	Timezone              string `json:"timezone"`
	EmailBindingSkipped   bool   `json:"email_binding_skipped"`
	TOTPEnrollmentSkipped bool   `json:"totp_enrollment_skipped"`
	PasswordResetSkipped  bool   `json:"password_reset_skipped"`
	SecurityFrozenUntil   int64  `json:"security_frozen_until,omitempty"`
}

type TOTPInfo struct {
	Bound bool `json:"bound"`
}

type UserInfo struct {
	UIPreferences        map[string]dictionary.UIPreferences `json:"ui_preferences,omitempty"`
	TOTP                 *TOTPInfo                           `json:"totp,omitempty"`
	Metadata             *SelfMetadata                       `json:"metadata,omitempty"`
	Email                string                              `json:"email"`
	EmailVerifiedAt      *int64                              `json:"email_verified_at"`
	EmailBindingRequired bool                                `json:"email_binding_required"`
	selectedFields       []string
	Scope                string     `json:"scope"`
	ID                   int64      `json:"id"`
	CreatedAt            int64      `json:"created_at,omitempty"`
	Username             string     `json:"username"`
	Code                 string     `json:"code"`
	Role                 *UserRole  `json:"role,omitempty"`
	Permission           Permission `json:"permission"`
}

type loginUser struct {
	identity     authn.Identity
	passwordHash string
	status       int16
	wrong        int64
}

const (
	userStatusPending int16 = iota
	userStatusActive
	userStatusLocked
)

type loginFailure struct {
	cause           error
	captchaRequired bool
}

func (e *loginFailure) Error() string { return e.cause.Error() }

func (e *loginFailure) Unwrap() error { return e.cause }

func requiresPointCaptcha(err error) bool {
	var failure *loginFailure
	return errors.As(err, &failure) && failure.captchaRequired
}

type CatalogSource interface {
	PublicCatalog(...string) localization.PublicCatalog
	Current() localization.Catalog
	Select([]string) localization.Catalog
}

type CatalogRefresher interface {
	RefreshLocalization(context.Context) error
	RefreshCoreCatalogIfStale(context.Context) error
}

type Module struct {
	registrationEnabled        bool
	msgBroadcastExpiryDays     int
	uiPreferenceSource         UIPreferenceSource
	timezoneSource             TimezoneSource
	passwordResetOptional      bool
	adminPasswordResetOptional bool
	onboardingVisibility       OnboardingVisibility
	emailCodes                 *EmailCodes
	verification               *Verification
	httpPath                   string
	defaultUserPermissions     DefaultUserPermissions
	catalogSource              CatalogSource
	catalogRefresher           CatalogRefresher
	permissionRoutes           []modules.HTTPPermissionRoute
	store                      *db.Store
	authenticator              *authn.Manager
	credentials                *Credentials
	sessions                   *Sessions
	captcha                    *PointCaptcha
	sliderCaptcha              *SliderCaptcha
	passwordGuard              *PasswordChangeGuard
	emailChangeMu              sync.Mutex
	emailChangeTickets         map[string]emailChangeTicket
	emailChangeSessions        map[string]string
	emailRecoveryRateMu        sync.Mutex
	emailRecoveryRateWindows   map[string]emailRecoveryRateWindow
	loginInFlightMu            sync.Mutex
	loginLocks                 map[string]*keyedLock
}

type keyedLock struct {
	ch   chan struct{}
	refs int
}

func New(store *db.Store, authenticator *authn.Manager, credentials *Credentials, sessions *Sessions, captcha *PointCaptcha, sliderCaptcha *SliderCaptcha, passwordGuard *PasswordChangeGuard, catalog CatalogSource, defaults DefaultUserPermissions, verification *Verification, paths ...string) *Module {
	if verification == nil {
		panic("auth: verification dependency is required; provide an explicitly disabled Verification when not enforcing it")
	}
	prefix := ""
	if len(paths) > 0 {
		prefix = paths[0]
	}
	if prefix == "/" {
		prefix = ""
	}
	return &Module{httpPath: prefix, defaultUserPermissions: defaults, catalogSource: catalog, store: store, authenticator: authenticator, credentials: credentials, sessions: sessions, captcha: captcha, sliderCaptcha: sliderCaptcha, passwordGuard: passwordGuard, verification: verification}
}

func (m *Module) SetCatalogRefresher(refresher CatalogRefresher) {
	m.catalogRefresher = refresher
}

const defaultMsgBroadcastExpiryDays = 90

func (m *Module) SetMsgBroadcastExpiryDays(days int) {
	if days < 1 {
		days = defaultMsgBroadcastExpiryDays
	}
	m.msgBroadcastExpiryDays = days
}

func (m *Module) broadcastExpiryDays() int {
	if m.msgBroadcastExpiryDays < 1 {
		return defaultMsgBroadcastExpiryDays
	}
	return m.msgBroadcastExpiryDays
}

func (m *Module) loginCaptchaRequired(ctx context.Context, username string) (bool, error) {
	username = normalizeUsername(username)
	if username == "" {
		return false, ErrInvalid
	}
	resolved, err := m.resolveLoginUsername(ctx, username)
	if errors.Is(err, ErrLoginFailed) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var userID, wrong, credentialVersion int64
	err = m.store.SQL(ctx).QueryRow(ctx, `SELECT u.id, s.password_fail_count, s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.username = $1`, resolved).Scan(&userID, &wrong, &credentialVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query login verification: %w", err)
	}
	if m.captcha.Required(wrong) {
		return true, nil
	}
	return m.passwordLoginBurstExceeded(ctx, userID, credentialVersion)
}

// LoginVerification reports whether login CAPTCHA is required for the account
// and issues an initial challenge when needed (used by POST /pub/captcha).
func (m *Module) LoginVerification(ctx context.Context, username string) (*LoginVerificationResult, error) {
	required, err := m.loginCaptchaRequired(ctx, username)
	if err != nil {
		return nil, err
	}
	result := &LoginVerificationResult{CaptchaRequired: required}
	if required {
		result.Captcha, err = m.captcha.NewChallenge(ctx, normalizeUsername(username))
		if err != nil {
			return nil, fmt.Errorf("create login verification captcha: %w", err)
		}
	}
	return result, nil
}

func (m *Module) VerifyLoginCaptcha(ctx context.Context, username, captchaID string, points []CaptchaPoint) (*PointCaptchaVerificationResult, error) {
	username = normalizeUsername(username)
	if username == "" {
		return nil, ErrInvalid
	}
	verified, err := m.captcha.Check(ctx, username, captchaID, points)
	if err != nil {
		return nil, err
	}
	if verified {
		return &PointCaptchaVerificationResult{Verified: true}, nil
	}
	captcha, err := m.captcha.NewChallenge(ctx, username)
	if err != nil {
		return nil, err
	}
	return &PointCaptchaVerificationResult{Captcha: captcha}, nil
}

func (m *Module) Login(ctx context.Context, input LoginInput) (*LoginResult, error) {
	input.Username = normalizeUsername(input.Username)
	if input.Method == "email_code" {
		return m.loginEmail(ctx, input)
	}
	if input.Method != "" && input.Method != "password" {
		return nil, ErrInvalid
	}
	if input.Username == "" || strings.TrimSpace(input.Password) == "" {
		return nil, ErrInvalid
	}
	unlockLogin, err := m.lockPasswordLogin(ctx, input.Username)
	if err != nil {
		return nil, err
	}
	defer unlockLogin()
	user, err := m.loginUser(ctx, input.Username)
	if err != nil {
		return nil, err
	}
	if user.status == userStatusPending {
		return nil, ErrPendingApproval
	}
	if user.status == userStatusLocked {
		unlocked, err := m.unlockExpiredUser(ctx, user.identity.UserID)
		if err != nil {
			return nil, err
		}
		if !unlocked {
			return nil, ErrLocked
		}
		user.status = userStatusActive
	}
	if user.status != userStatusActive {
		return nil, ErrLoginFailed
	}
	if m.captcha.Required(user.wrong) || strings.TrimSpace(input.CaptchaID) != "" {
		verified, err := m.captcha.Verify(ctx, input.Username, input.CaptchaID, input.CaptchaPoints)
		if err != nil {
			return nil, err
		}
		if !verified {
			return nil, &loginFailure{cause: ErrPointCaptchaRequired, captchaRequired: true}
		}
	} else {
		if m.sliderCaptcha == nil {
			return nil, errors.New("slider captcha is unavailable")
		}
		if err := m.sliderCaptcha.ConsumeProof(ctx, sliderCaptchaPurposeLogin, input.Username, input.SliderProof); err != nil {
			return nil, err
		}
		allowed, err := m.reservePasswordLoginBurst(ctx, user.identity.UserID, user.identity.CredentialVersion)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, &loginFailure{cause: ErrPointCaptchaRequired, captchaRequired: true}
		}
	}
	if !VerifyPassword(user.passwordHash, input.Password) {
		wrong, err := m.recordWrongPassword(ctx, user.identity.UserID)
		if err != nil {
			return nil, err
		}
		return nil, &loginFailure{cause: ErrLoginFailed, captchaRequired: m.captcha.Required(wrong)}
	}
	m.resetPasswordLoginBurst(ctx, user.identity.UserID, user.identity.CredentialVersion)
	return m.completeFirstFactorLogin(ctx, user.identity, input.RememberMe, authn.Password)
}

func (m *Module) lockPasswordLogin(ctx context.Context, username string) (func(), error) {
	m.loginInFlightMu.Lock()
	if m.loginLocks == nil {
		m.loginLocks = make(map[string]*keyedLock)
	}
	entry := m.loginLocks[username]
	if entry == nil {
		entry = &keyedLock{ch: make(chan struct{}, 1)}
		m.loginLocks[username] = entry
	}
	entry.refs++
	m.loginInFlightMu.Unlock()

	select {
	case entry.ch <- struct{}{}:
		released := false
		return func() {
			m.loginInFlightMu.Lock()
			if !released {
				released = true
				<-entry.ch
				entry.refs--
				if entry.refs == 0 {
					delete(m.loginLocks, username)
				}
			}
			m.loginInFlightMu.Unlock()
		}, nil
	case <-ctx.Done():
		m.loginInFlightMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(m.loginLocks, username)
		}
		m.loginInFlightMu.Unlock()
		return nil, ctx.Err()
	}
}

func passwordLoginBurstKey(userID, credentialVersion int64) string {
	return "login-burst:" + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(credentialVersion, 10)
}

func (m *Module) passwordLoginBurstExceeded(ctx context.Context, userID, credentialVersion int64) (bool, error) {
	if m.verification != nil && m.verification.state != nil && m.captcha != nil && m.captcha.threshold > 0 {
		count, err := m.verification.state.Attempts(ctx, passwordLoginBurstKey(userID, credentialVersion))
		if err != nil {
			return false, err
		}
		return count >= m.captcha.threshold, nil
	}
	return false, nil
}

func (m *Module) reservePasswordLoginBurst(ctx context.Context, userID, credentialVersion int64) (bool, error) {
	if m.verification != nil && m.verification.state != nil && m.captcha != nil && m.captcha.threshold > 0 {
		return m.verification.state.Attempt(ctx, passwordLoginBurstKey(userID, credentialVersion), m.captcha.ttl, m.captcha.threshold)
	}
	return true, nil
}

func (m *Module) resetPasswordLoginBurst(ctx context.Context, userID, credentialVersion int64) {
	if m.verification != nil && m.verification.state != nil {
		_ = m.verification.state.ResetAttempts(ctx, passwordLoginBurstKey(userID, credentialVersion))
	}
}

func (m *Module) completeFirstFactorLogin(ctx context.Context, identity authn.Identity, rememberMe bool, primary authn.Method) (*LoginResult, error) {
	identity.Methods = authn.Methods{Primary: primary}
	if !m.totpEnabled() {
		return m.finishLogin(ctx, identity, rememberMe, false)
	}
	bound, err := m.verification.hasTOTP(ctx, identity.UserID)
	if err != nil {
		return nil, err
	}
	if bound {
		return m.beginMFALogin(ctx, identity, rememberMe)
	}
	return m.finishLogin(ctx, identity, rememberMe, true)
}

// The primary-factor or MFA continuation flow has already established enrollment state.
// Session issuance does not query or overwrite that business decision.
func (m *Module) finishLogin(ctx context.Context, identity authn.Identity, rememberMe, enrollmentRequired bool) (*LoginResult, error) {
	result, sessionID, err := m.issueLoginResult(ctx, identity, rememberMe)
	if err != nil {
		return nil, err
	}
	var loginCount int64
	emailFilter := ""
	// An email login may be waiting for MFA while the owner unlinks the address.
	if identity.Methods.Primary == authn.EmailCode {
		emailFilter = " AND u.email IS NOT NULL AND u.email_verified_at IS NOT NULL"
	}
	query := `WITH updated_user AS (
		UPDATE t_user AS u
		SET last_logged_in_at = CASE WHEN s.login_count > 0 THEN ` + db.NowMSExpr + ` ELSE u.last_logged_in_at END, updated_at = ` + db.NowMSExpr + `
		FROM t_user_security AS s
		WHERE u.id = $1 AND s.user_id = u.id AND s.credential_version = $2 AND u.status = $3` + emailFilter + `
		RETURNING u.id
	)
	UPDATE t_user_security AS s
	SET login_count = CASE WHEN s.login_count > 0 THEN s.login_count + 1 ELSE 0 END, password_fail_count = 0, updated_at = ` + db.NowMSExpr + `
	FROM updated_user AS u
	WHERE s.user_id = u.id
	RETURNING s.login_count`
	err = m.store.SQL(ctx).QueryRow(ctx, query, identity.UserID, identity.CredentialVersion, userStatusActive).Scan(&loginCount)
	if err != nil {
		_ = m.sessions.Revoke(context.WithoutCancel(ctx), sessionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUnauthorized
		}
		return nil, fmt.Errorf("update user login: %w", err)
	}
	m.resetPasswordLoginBurst(ctx, identity.UserID, identity.CredentialVersion)
	auditctx.Identity(ctx, identity.UserID, identity.Username)
	if enrollmentRequired && identity.Methods.Primary == authn.Password {
		if err := m.grantTOTPEnrollment(ctx, identity, sessionID); err != nil {
			_ = m.sessions.Revoke(context.WithoutCancel(ctx), sessionID)
			return nil, err
		}
	}
	return result, nil
}

func (m *Module) Refresh(ctx context.Context, refreshToken string) (*LoginResult, error) {
	session, err := m.sessions.ReadRefresh(ctx, refreshToken)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	identity, err := m.refreshIdentity(ctx, session.identity())
	if err != nil {
		// Infrastructure failures must not destroy a valid, retryable session.
		if errors.Is(err, ErrUnauthorized) {
			if revokeErr := m.sessions.Revoke(ctx, session.SessionID); revokeErr != nil {
				return nil, revokeErr
			}
		}
		return nil, err
	}
	// Prepare the access token before committing the rotation. If signing fails,
	// the caller can still use its existing access and refresh credentials.
	token, expiredAt, err := m.authenticator.Issue(identity)
	if err != nil {
		return nil, fmt.Errorf("issue refreshed login token: %w", err)
	}
	refresh, err := m.sessions.Renew(ctx, session, identity)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, fmt.Errorf("renew login session: %w", err)
	}
	return &LoginResult{AccessToken: token, RefreshToken: refresh.RefreshToken, ExpiredAt: expiredAt.UnixMilli()}, nil
}

func (m *Module) refreshIdentity(ctx context.Context, identity authn.Identity) (authn.Identity, error) {
	current, status, err := currentCredentialIdentity(ctx, m.store, identity)
	if err != nil {
		return authn.Identity{}, err
	}
	if status == userStatusLocked {
		unlocked, unlockErr := m.unlockExpiredUser(ctx, identity.UserID)
		if unlockErr != nil {
			return authn.Identity{}, unlockErr
		}
		if unlocked {
			status = userStatusActive
		}
	}
	if status != userStatusActive {
		return authn.Identity{}, ErrUnauthorized
	}
	if m.totpEnabled() && current.Methods.SecondFactor != authn.TOTP {
		bound, err := m.verification.hasTOTP(ctx, current.UserID)
		if err != nil {
			return authn.Identity{}, err
		}
		if bound {
			return authn.Identity{}, ErrUnauthorized
		}
	}
	return current, nil
}

func (m *Module) loginUser(ctx context.Context, username string) (*loginUser, error) {
	username, resolveErr := m.resolveLoginUsername(ctx, username)
	if resolveErr != nil {
		return nil, resolveErr
	}
	const query = `SELECT u.id, u.username, u.code, s.password_hash, u.status, s.password_fail_count, s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.username = $1`
	var user loginUser
	err := m.store.SQL(ctx).QueryRow(ctx, query, username).Scan(
		&user.identity.UserID,
		&user.identity.Username,
		&user.identity.Code,
		&user.passwordHash,
		&user.status,
		&user.wrong,
		&user.identity.CredentialVersion,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrLoginFailed
	}
	if err != nil {
		return nil, fmt.Errorf("query login user: %w", err)
	}
	return &user, nil
}

func (m *Module) unlockExpiredUser(ctx context.Context, userID int64) (bool, error) {
	result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user SET status = $1, lock_expired_at = NULL, updated_at = `+db.NowMSExpr+` WHERE id = $2 AND status = $3 AND lock_expired_at BETWEEN 1 AND `+db.NowMSExpr,
		userStatusActive, userID, userStatusLocked)
	if err != nil {
		return false, fmt.Errorf("unlock expired user: %w", err)
	}
	count := result.RowsAffected()
	return count == 1, nil
}

func (m *Module) recordWrongPassword(ctx context.Context, userID int64) (int64, error) {
	const query = `UPDATE t_user_security SET password_fail_count = LEAST(password_fail_count + 1, 32767), updated_at = ` + db.NowMSExpr + ` WHERE user_id = $1 RETURNING password_fail_count`
	var wrong int64
	if err := m.store.SQL(ctx).QueryRow(ctx, query, userID).Scan(&wrong); err != nil {
		return 0, fmt.Errorf("record wrong password: %w", err)
	}
	return wrong, nil
}

func (m *Module) Logout(ctx context.Context, refreshToken string) error {
	// Authenticate the token itself, not the stored record: older generations and
	// repeated logout must still be able to finish a previously failed cleanup.
	sessionID, _, err := m.sessions.parseRefresh(refreshToken)
	if errors.Is(err, ErrSessionNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// Attribute the public endpoint from the signed session record before deletion.
	// A missing record on a repeated logout must not prevent cleanup.
	if record, readErr := m.sessions.read(ctx, sessionID); readErr == nil {
		auditctx.Identity(ctx, record.UserID, record.Username)
	}
	// Revoke first so no new request can use this grant. Attempt both operations
	// even when one fails; a retry with the same signed token can finish either.
	revokeErr := m.sessions.Revoke(ctx, sessionID)
	return errors.Join(revokeErr, m.clearSensitiveProof(ctx, sessionID))
}
