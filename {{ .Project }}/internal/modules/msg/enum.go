package msg

import "fmt"

const (
	msgTypeSystem int16 = 1
	msgTypeNotice int16 = 2

	msgScopeAll      int16 = 1
	msgScopeTargeted int16 = 2
)

func msgTypeCode(value string) (int16, bool) {
	switch value {
	case "system":
		return msgTypeSystem, true
	case "notice":
		return msgTypeNotice, true
	default:
		return 0, false
	}
}

func msgTypeName(code int16) (string, error) {
	switch code {
	case msgTypeSystem:
		return "system", nil
	case msgTypeNotice:
		return "notice", nil
	default:
		return "", fmt.Errorf("unknown msg type code: %d", code)
	}
}

func msgScopeCode(value string) (int16, bool) {
	switch value {
	case "all":
		return msgScopeAll, true
	case "targeted":
		return msgScopeTargeted, true
	default:
		return 0, false
	}
}

func msgScopeName(code int16) (string, error) {
	switch code {
	case msgScopeAll:
		return "all", nil
	case msgScopeTargeted:
		return "targeted", nil
	default:
		return "", fmt.Errorf("unknown msg scope code: %d", code)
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

func scanMsgType(dest *string) *enumScanner  { return &enumScanner{dest: dest, decode: msgTypeName} }
func scanMsgScope(dest *string) *enumScanner { return &enumScanner{dest: dest, decode: msgScopeName} }
