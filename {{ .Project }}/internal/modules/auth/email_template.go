package auth

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"{{ .Computed.module_name_final }}/internal/common/i18n"
)

type EmailTemplateRenderer interface {
	RenderPublished(context.Context, string, string, map[string]string) (string, string, string, error)
}

type EmailLocaleCatalog interface {
	DefaultLocale() string
	EnabledLocales() []string
	MatchEnabled(string) (string, bool)
}

type EmailTemplateIDs struct {
	EmailLinked, EmailChangedRecovery, EmailUnlinkedRecovery, EmailRecovered                                                                                                                       string
	SignInCode, EmailBindingCode, SensitiveOperationCode, AuthenticatorResetCode, ConfirmEmailUnlinking, EmailUnlinked, AuthenticatorLinked, AuthenticatorRelinked, SensitiveOperationNotification string
}

func (e *EmailCodes) SetEmailTemplates(renderer EmailTemplateRenderer) { e.templates = renderer }

func (e *EmailCodes) SetLocales(locales EmailLocaleCatalog) { e.locales = locales }

func (e *EmailCodes) defaultLocale() string {
	if e.locales != nil {
		if locale := strings.TrimSpace(e.locales.DefaultLocale()); locale != "" {
			return locale
		}
	}
	return i18n.Chinese
}

func (e *EmailCodes) enabledLocales() []string {
	if e.locales != nil {
		if locales := e.locales.EnabledLocales(); len(locales) > 0 {
			return locales
		}
	}
	return []string{i18n.Chinese, i18n.English}
}

func (e *EmailCodes) isEnabledLocale(locale string) bool {
	return locale != "" && slices.Contains(e.enabledLocales(), locale)
}

func (e *EmailCodes) matchAcceptLanguage(accept string) (string, bool) {
	if strings.TrimSpace(accept) == "" {
		return "", false
	}
	if e.locales != nil {
		return e.locales.MatchEnabled(accept)
	}
	return i18n.MatchSupported(accept)
}

// Resolve delivery language in priority order: persisted account preference,
// request Accept-Language header matching an enabled locale, otherwise empty
// so template rendering falls back to the live system default locale.
func (e *EmailCodes) resolveDeliveryLanguage(ctx context.Context, userLanguage string) string {
	userLanguage = strings.TrimSpace(userLanguage)
	if e.isEnabledLocale(userLanguage) {
		return userLanguage
	}
	if matched, ok := e.matchAcceptLanguage(i18n.AcceptLanguage(ctx)); ok {
		return matched
	}
	return ""
}

func (e *EmailCodes) effectiveDeliveryLanguage(language string) string {
	language = strings.TrimSpace(language)
	if e.isEnabledLocale(language) {
		return language
	}
	return e.defaultLocale()
}

func (e *EmailCodes) deliveryTemplateID(purpose string) string {
	ids := e.config.Templates
	switch purpose {
	case "login":
		return ids.SignInCode
	case "bind", "email_change":
		return ids.EmailBindingCode
	case "sensitive":
		return ids.SensitiveOperationCode
	case "totp_reset":
		return ids.AuthenticatorResetCode
	case "unlink":
		return ids.ConfirmEmailUnlinking
	case "unlink_notice":
		return ids.EmailUnlinked
	case "email_linked":
		return ids.EmailLinked
	case "totp_bound":
		return ids.AuthenticatorLinked
	case "totp_rebound":
		return ids.AuthenticatorRelinked
	case "sensitive_notice":
		return ids.SensitiveOperationNotification
	case "email_change_recovery":
		return ids.EmailChangedRecovery
	case "email_unlink_recovery":
		return ids.EmailUnlinkedRecovery
	case "email_recovered":
		return ids.EmailRecovered
	default:
		return ""
	}
}

// The purpose-to-parameter contract is owned by Auth, never by editor samples or
// client-supplied maps. Only the template identifiers are deployment configuration.
func (e *EmailCodes) deliveryMessage(ctx context.Context, id string, job emailAttempt) (string, string, string, error) {
	templateID := e.deliveryTemplateID(job.purpose)
	values := map[string]string{"account": job.account}
	effectiveLang := e.effectiveDeliveryLanguage(job.language)
	switch job.purpose {
	case "login", "bind", "email_change", "totp_reset", "unlink_notice", "email_linked", "totp_bound", "totp_rebound":
	case "sensitive":
		values["authorization_duration"] = emailAuthorizationDuration(e.config.SensitiveLifetime, effectiveLang)
	case "unlink":
		if !validUnlinkURL(e.config.UnlinkURL) {
			return "", "", "", ErrEmailUnavailable
		}
		values["action_url"] = e.config.UnlinkURL + "#token=" + id + "." + e.digest("unlink-link", id)
		values["expires_at"] = time.UnixMilli(job.expires).In(emailTimeZone(job.timezone)).Format(time.RFC3339)
	case "sensitive_notice":
		values["activity_summary"] = sensitiveActivitySummary(job.detail, effectiveLang)
		values["activity_started_at"], values["activity_ended_at"] = sensitiveActivityPeriod(job.detail, effectiveLang, job.timezone)
	case "email_change_recovery":
		if !validUnlinkURL(e.config.RecoveryURL) {
			return "", "", "", ErrEmailUnavailable
		}
		payload, err := e.openRecoveryPayload(id, job.detail)
		if err != nil {
			return "", "", "", err
		}
		values["new_email"] = payload.NewEmail
		values["recovery_url"] = e.config.RecoveryURL + "#token=" + payload.Token
		values["expires_at"] = time.UnixMilli(job.expires).In(emailTimeZone(job.timezone)).Format(time.RFC3339)
	case "email_unlink_recovery":
		if !validUnlinkURL(e.config.RecoveryURL) {
			return "", "", "", ErrEmailUnavailable
		}
		payload, err := e.openRecoveryPayload(id, job.detail)
		if err != nil {
			return "", "", "", err
		}
		values["recovery_url"] = e.config.RecoveryURL + "#token=" + payload.Token
		values["expires_at"] = time.UnixMilli(job.expires).In(emailTimeZone(job.timezone)).Format(time.RFC3339)
	case "email_recovered":
		values["restored_email"] = decodeEmailRecoveredDetail(job.detail)
	default:
		return "", "", "", errors.New("unsupported email delivery purpose")
	}
	if code := e.deliveryCode(id, job.purpose); code != "" {
		values["code"] = code
		values["expires_at"] = time.UnixMilli(job.expires).In(emailTimeZone(job.timezone)).Format(time.RFC3339)
	}
	if e.templates == nil || strings.TrimSpace(templateID) == "" {
		return "", "", "", ErrEmailUnavailable
	}
	return e.templates.RenderPublished(ctx, templateID, job.language, values)
}

// Use recipient-facing units rather than Go's duration notation in email copy.
func emailAuthorizationDuration(duration time.Duration, language string) string {
	if duration < time.Second {
		return duration.String()
	}
	seconds := int64((duration + time.Second - 1) / time.Second)
	units := []struct {
		seconds int64
		zh, en  string
	}{
		{3600, "小时", "hour"}, {60, "分钟", "minute"}, {1, "秒", "second"},
	}
	parts := make([]string, 0, 3)
	for _, unit := range units {
		count := seconds / unit.seconds
		seconds %= unit.seconds
		if count == 0 {
			continue
		}
		label := unit.zh
		if language == "en-US" {
			label = unit.en
			if count != 1 {
				label += "s"
			}
		}
		parts = append(parts, strconv.FormatInt(count, 10)+" "+label)
	}
	return strings.Join(parts, " ")
}

// Resolve the current recipient preference; empty, invalid and host-local zones
// consistently fall back to Shanghai. Embedded tzdata also covers minimal images.
func emailTimeZone(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name != "" && name != "Local" {
		if location, err := time.LoadLocation(name); err == nil {
			return location
		}
	}
	location, _ := time.LoadLocation("Asia/Shanghai")
	return location
}
