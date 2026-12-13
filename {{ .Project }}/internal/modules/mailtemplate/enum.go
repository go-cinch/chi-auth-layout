package mailtemplate

import "fmt"

const (
	mailCategoryVerification int16 = 1
	mailCategoryConfirmation int16 = 2
	mailCategorySecurity     int16 = 3
	mailCategoryNotification int16 = 4
	mailCategoryRecovery     int16 = 5
)

func categoryCode(value string) (int16, bool) {
	switch value {
	case "verification":
		return mailCategoryVerification, true
	case "confirmation":
		return mailCategoryConfirmation, true
	case "security":
		return mailCategorySecurity, true
	case "notification":
		return mailCategoryNotification, true
	case "recovery":
		return mailCategoryRecovery, true
	default:
		return 0, false
	}
}

func categoryName(code int16) (string, error) {
	switch code {
	case mailCategoryVerification:
		return "verification", nil
	case mailCategoryConfirmation:
		return "confirmation", nil
	case mailCategorySecurity:
		return "security", nil
	case mailCategoryNotification:
		return "notification", nil
	case mailCategoryRecovery:
		return "recovery", nil
	default:
		return "", fmt.Errorf("unknown mail template category code: %d", code)
	}
}

type categoryScanner struct {
	dest *string
}

func (s *categoryScanner) Scan(src any) error {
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
		return fmt.Errorf("unexpected category value: %T", src)
	}
	name, err := categoryName(code)
	if err != nil {
		return err
	}
	*s.dest = name
	return nil
}

func scanCategory(dest *string) *categoryScanner { return &categoryScanner{dest: dest} }
