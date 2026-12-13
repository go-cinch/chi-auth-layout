package audit

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	auditKindLogin     int16 = 1
	auditKindOperation int16 = 2

	auditMethodUnknown int16 = 0
	auditMethodGet     int16 = 1
	auditMethodPost    int16 = 2
	auditMethodPut     int16 = 3
	auditMethodPatch   int16 = 4
	auditMethodDelete  int16 = 5
	auditMethodHead    int16 = 6
	auditMethodOptions int16 = 7
	auditMethodConnect int16 = 8
	auditMethodTrace   int16 = 9
)

func auditKindCode(kind string) (int16, bool) {
	switch kind {
	case "login":
		return auditKindLogin, true
	case "operation":
		return auditKindOperation, true
	default:
		return 0, false
	}
}

func auditKindName(code int16) (string, error) {
	switch code {
	case auditKindLogin:
		return "login", nil
	case auditKindOperation:
		return "operation", nil
	default:
		return "", fmt.Errorf("unknown audit kind code: %d", code)
	}
}

func auditMethodCode(method string) int16 {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet:
		return auditMethodGet
	case http.MethodPost:
		return auditMethodPost
	case http.MethodPut:
		return auditMethodPut
	case http.MethodPatch:
		return auditMethodPatch
	case http.MethodDelete:
		return auditMethodDelete
	case http.MethodHead:
		return auditMethodHead
	case http.MethodOptions:
		return auditMethodOptions
	case http.MethodConnect:
		return auditMethodConnect
	case http.MethodTrace:
		return auditMethodTrace
	default:
		return auditMethodUnknown
	}
}

func auditMethodName(code int16) (string, error) {
	switch code {
	case auditMethodUnknown:
		return "", nil
	case auditMethodGet:
		return http.MethodGet, nil
	case auditMethodPost:
		return http.MethodPost, nil
	case auditMethodPut:
		return http.MethodPut, nil
	case auditMethodPatch:
		return http.MethodPatch, nil
	case auditMethodDelete:
		return http.MethodDelete, nil
	case auditMethodHead:
		return http.MethodHead, nil
	case auditMethodOptions:
		return http.MethodOptions, nil
	case auditMethodConnect:
		return http.MethodConnect, nil
	case auditMethodTrace:
		return http.MethodTrace, nil
	default:
		return "", fmt.Errorf("unknown audit method code: %d", code)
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

func scanAuditKind(dest *string) *enumScanner { return &enumScanner{dest: dest, decode: auditKindName} }
func scanAuditMethod(dest *string) *enumScanner {
	return &enumScanner{dest: dest, decode: auditMethodName}
}
