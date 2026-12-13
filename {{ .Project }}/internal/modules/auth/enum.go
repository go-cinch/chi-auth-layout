package auth

import "fmt"

const (
	emailPurposeLogin               int16 = 1
	emailPurposeBind                int16 = 2
	emailPurposeEmailChange         int16 = 3
	emailPurposeSensitive           int16 = 4
	emailPurposeUnlink              int16 = 5
	emailPurposeTOTPReset           int16 = 6
	emailPurposeUnlinkNotice        int16 = 7
	emailPurposeTOTPBound           int16 = 8
	emailPurposeTOTPRebound         int16 = 9
	emailPurposeSensitiveNotice     int16 = 10
	emailPurposeEmailLinked         int16 = 11
	emailPurposeEmailChangeRecovery int16 = 12
	emailPurposeEmailUnlinkRecovery int16 = 13
	emailPurposeEmailRecovered      int16 = 14

	emailOutboxStatusPending   int16 = 1
	emailOutboxStatusDelivered int16 = 2
	emailOutboxStatusCancelled int16 = 3

	emailRecoveryActionChange int16 = 1
	emailRecoveryActionUnbind int16 = 2

	emailRecoveryStatusActive      int16 = 1
	emailRecoveryStatusReverted    int16 = 2
	emailRecoveryStatusInvalidated int16 = 3

	sensitiveOperationKindCreate int16 = 1
	sensitiveOperationKindUpdate int16 = 2
	sensitiveOperationKindDelete int16 = 3
	sensitiveOperationKindOther  int16 = 4
)

func emailDeliveryQueue(purpose int16) string {
	if purpose >= emailPurposeUnlinkNotice {
		return "auth_email_notice"
	}
	return "auth_email_interactive"
}

func emailPurposeCode(purpose string) (int16, bool) {
	switch purpose {
	case "login":
		return emailPurposeLogin, true
	case "bind":
		return emailPurposeBind, true
	case "email_change":
		return emailPurposeEmailChange, true
	case "sensitive":
		return emailPurposeSensitive, true
	case "unlink":
		return emailPurposeUnlink, true
	case "unlink_notice":
		return emailPurposeUnlinkNotice, true
	case "totp_bound":
		return emailPurposeTOTPBound, true
	case "totp_rebound":
		return emailPurposeTOTPRebound, true
	case "sensitive_notice":
		return emailPurposeSensitiveNotice, true
	case "totp_reset":
		return emailPurposeTOTPReset, true
	case "email_linked":
		return emailPurposeEmailLinked, true
	case "email_change_recovery":
		return emailPurposeEmailChangeRecovery, true
	case "email_unlink_recovery":
		return emailPurposeEmailUnlinkRecovery, true
	case "email_recovered":
		return emailPurposeEmailRecovered, true
	default:
		return 0, false
	}
}

func emailPurposeName(code int16) (string, error) {
	switch code {
	case emailPurposeLogin:
		return "login", nil
	case emailPurposeBind:
		return "bind", nil
	case emailPurposeEmailChange:
		return "email_change", nil
	case emailPurposeSensitive:
		return "sensitive", nil
	case emailPurposeUnlink:
		return "unlink", nil
	case emailPurposeUnlinkNotice:
		return "unlink_notice", nil
	case emailPurposeTOTPBound:
		return "totp_bound", nil
	case emailPurposeTOTPRebound:
		return "totp_rebound", nil
	case emailPurposeSensitiveNotice:
		return "sensitive_notice", nil
	case emailPurposeTOTPReset:
		return "totp_reset", nil
	case emailPurposeEmailLinked:
		return "email_linked", nil
	case emailPurposeEmailChangeRecovery:
		return "email_change_recovery", nil
	case emailPurposeEmailUnlinkRecovery:
		return "email_unlink_recovery", nil
	case emailPurposeEmailRecovered:
		return "email_recovered", nil
	default:
		return "", fmt.Errorf("unknown email purpose code: %d", code)
	}
}

func emailRecoveryActionCode(action string) (int16, bool) {
	switch action {
	case "change":
		return emailRecoveryActionChange, true
	case "unbind":
		return emailRecoveryActionUnbind, true
	default:
		return 0, false
	}
}

func emailRecoveryActionName(code int16) (string, error) {
	switch code {
	case emailRecoveryActionChange:
		return "change", nil
	case emailRecoveryActionUnbind:
		return "unbind", nil
	default:
		return "", fmt.Errorf("unknown email recovery action code: %d", code)
	}
}

func emailRecoveryStatusName(code int16) (string, error) {
	switch code {
	case emailRecoveryStatusActive:
		return "active", nil
	case emailRecoveryStatusReverted:
		return "reverted", nil
	case emailRecoveryStatusInvalidated:
		return "invalidated", nil
	default:
		return "", fmt.Errorf("unknown email recovery status code: %d", code)
	}
}

type enumScanner struct {
	dest   *string
	decode func(int16) (string, error)
}

func (s *enumScanner) Scan(src any) error {
	var code int16
	switch v := src.(type) {
	case int16:
		code = v
	case int32:
		code = int16(v)
	case int64:
		code = int16(v)
	case int:
		code = int16(v)
	default:
		return fmt.Errorf("unexpected enum value: %T", src)
	}
	name, err := s.decode(code)
	if err != nil {
		return err
	}
	*s.dest = name
	return nil
}

func scanEmailPurpose(dest *string) *enumScanner {
	return &enumScanner{dest: dest, decode: emailPurposeName}
}

func scanEmailRecoveryAction(dest *string) *enumScanner {
	return &enumScanner{dest: dest, decode: emailRecoveryActionName}
}

func scanEmailRecoveryStatus(dest *string) *enumScanner {
	return &enumScanner{dest: dest, decode: emailRecoveryStatusName}
}

func sensitiveOperationKindCode(kind string) int16 {
	switch kind {
	case "create":
		return sensitiveOperationKindCreate
	case "update":
		return sensitiveOperationKindUpdate
	case "delete":
		return sensitiveOperationKindDelete
	default:
		return sensitiveOperationKindOther
	}
}
