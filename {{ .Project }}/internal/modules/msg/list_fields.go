package msg

import "{{ .Computed.module_name_final }}/internal/common/report"

var listFields = []string{"id", "created_at", "updated_at", "title", "content", "summary", "type", "scope", "sender_id", "published_at", "expired_at", "withdrawn_at", "read_at"}

func listProjection(value *Message, fields report.Fields) report.Projection {
	value.selectedFields = fields
	p := report.Projection{Fields: fields}
	p.Add("id", "m.id", &value.ID)
	p.Add("created_at", "m.created_at", &value.CreatedAt)
	p.Add("updated_at", "m.updated_at", &value.UpdatedAt)
	p.Add("title", "m.title", &value.Title)
	p.Add("content", "m.content", &value.Content)
	p.Add("summary", "LEFT(m.content, 160)", &value.Summary)
	p.Add("type", "m.type", scanMsgType(&value.Type))
	p.Add("scope", "m.scope", scanMsgScope(&value.Scope))
	p.Add("sender_id", "m.sender_id", &value.SenderID)
	p.Add("published_at", "m.published_at", &value.PublishedAt)
	p.Add("expired_at", "m.expired_at", &value.ExpiredAt)
	p.Add("withdrawn_at", "m.withdrawn_at", &value.WithdrawnAt)
	p.Add("read_at", "NULL::bigint", &value.ReadAt)
	return p
}

func (value Message) MarshalJSON() ([]byte, error) {
	type plain Message
	if value.selectedFields != nil {
		return report.MarshalFields(struct {
			plain
			Summary      string      `json:"summary"`
			RecipientIDs []int64     `json:"recipient_ids"`
			Recipients   []Recipient `json:"recipients"`
		}{plain(value), value.Summary, value.RecipientIDs, value.Recipients}, value.selectedFields)
	}
	return report.MarshalFields(plain(value), value.selectedFields)
}
