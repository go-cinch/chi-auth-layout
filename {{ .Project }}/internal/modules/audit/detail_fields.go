package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/report"
)

var detailFields = append(append([]string{}, listFields...), "header", "request_params", "response_params")

func (m *Module) GetSelected(ctx context.Context, kind string, id int64, fields report.Fields) (*Event, error) {
	if err := fields.Validate(detailFields...); err != nil {
		return nil, err
	}
	kindCode, ok := auditKindCode(kind)
	if id <= 0 || !ok {
		return nil, ErrFilter
	}
	var value Event
	projection := detailProjection(&value, fields)
	err := m.store.SQL(ctx).QueryRow(ctx, projection.SQL("t_audit_event")+kindWhere()+" AND id=$2", kindCode, id).Scan(projection.Targets...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func detailProjection(value *Event, fields report.Fields) report.Projection {
	p := listProjection(value, fields)
	p.Add("header", "header", scanNullableRawJSON(&value.Header))
	p.Add("request_params", "request_params", scanNullableRawJSON(&value.RequestParams))
	p.Add("response_params", "response_params", scanNullableRawJSON(&value.ResponseParams))
	return p
}

type nullableRawJSONScanner struct {
	target *json.RawMessage
}

func scanNullableRawJSON(target *json.RawMessage) *nullableRawJSONScanner {
	return &nullableRawJSONScanner{target: target}
}

func (s *nullableRawJSONScanner) Scan(src any) error {
	switch value := src.(type) {
	case nil:
		*s.target = json.RawMessage("null")
		return nil
	case []byte:
		if len(bytes.TrimSpace(value)) == 0 {
			*s.target = json.RawMessage("null")
			return nil
		}
		*s.target = append(json.RawMessage(nil), value...)
		return nil
	case string:
		if strings.TrimSpace(value) == "" {
			*s.target = json.RawMessage("null")
			return nil
		}
		*s.target = json.RawMessage(value)
		return nil
	default:
		return fmt.Errorf("unexpected audit jsonb scan type %T", src)
	}
}
