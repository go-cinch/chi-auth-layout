package msg

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestSentDetailFieldProjection(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	targeted, err := m.Create(ctx, 1, CreateInput{
		Title:        "Targeted Title",
		Content:      strings.Repeat("a", 170),
		Type:         "notice",
		Scope:        "targeted",
		RecipientIDs: []int64{2},
	})
	if err != nil {
		t.Fatal(err)
	}
	broadcast, err := m.Create(ctx, 1, CreateInput{
		Title:   "Broadcast Title",
		Content: "Broadcast body",
		Type:    "system",
		Scope:   "all",
	})
	if err != nil {
		t.Fatal(err)
	}

	check := func(id int64, fields report.Fields, want string) {
		t.Helper()
		value, err := m.GetSentSelected(ctx, id, fields)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(value)
		if err != nil || string(raw) != want {
			t.Fatalf("response=%s error=%v want=%s", raw, err, want)
		}
	}

	check(targeted.ID, report.Fields{"title", "summary", "read_at"}, `{"read_at":null,"summary":"`+strings.Repeat("a", 160)+`","title":"Targeted Title"}`)
	check(targeted.ID, report.Fields{"recipient_ids"}, `{"recipient_ids":[2]}`)

	// Check recipient_ids + recipients together for targeted message.
	withRecipients, err := m.GetSentSelected(ctx, targeted.ID, report.Fields{"recipient_ids", "recipients"})
	if err != nil {
		t.Fatal(err)
	}
	if len(withRecipients.RecipientIDs) != 1 || withRecipients.RecipientIDs[0] != 2 || len(withRecipients.Recipients) != 1 || withRecipients.Recipients[0].Username != "guest" || withRecipients.Recipients[0].Code == "" {
		t.Fatalf("targeted recipients: %+v", withRecipients)
	}

	// Broadcast returns empty slices for recipient_ids and recipients.
	check(broadcast.ID, report.Fields{"recipient_ids", "recipients"}, `{"recipient_ids":[],"recipients":[]}`)

	// Targeted with deleted recipient rows also returns empty slices.
	dbtest.Exec(t, store, `DELETE FROM t_msg_recipient WHERE msg_id = $1`, targeted.ID)
	check(targeted.ID, report.Fields{"recipient_ids", "recipients"}, `{"recipient_ids":[],"recipients":[]}`)

	// Nil fields delegates to full GetSent detail.
	legacy, err := m.GetSentSelected(ctx, broadcast.ID, nil)
	if err != nil || legacy.Title != "Broadcast Title" {
		t.Fatalf("legacy detail: %+v %v", legacy, err)
	}
}

func TestSentDetailSelectionFailures(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	for _, fields := range []report.Fields{
		{},
		{"unknown"},
		{"title", "title"},
	} {
		if _, err := m.GetSentSelected(ctx, 1, fields); err == nil {
			t.Fatalf("invalid fields accepted: %v", fields)
		}
	}
	if _, err := m.GetSentSelected(ctx, 0, report.Fields{"title"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.GetSentSelected(ctx, 999999, report.Fields{"title"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing message = %v, want ErrNotFound", err)
	}
	if _, err := rawTestModule(t).GetSentSelected(ctx, 1, report.Fields{"title"}); err == nil {
		t.Fatal("expected DB error on raw schema")
	}
}
