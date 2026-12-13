package msg

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func testModule(t *testing.T) (*Module, *db.Store) {
	t.Helper()
	store := dbtest.Open(t)
	dbtest.SeedParticipants(t, store)
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	return New(store, limits), store
}

func rawTestModule(t *testing.T) *Module {
	t.Helper()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	return New(dbtest.OpenRaw(t), limits)
}

func TestEnumsAndAffected(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		code int16
	}{
		{"system", msgTypeSystem},
		{"notice", msgTypeNotice},
	} {
		if code, ok := msgTypeCode(tc.name); !ok || code != tc.code {
			t.Fatalf("msgTypeCode(%q) = %d, %v", tc.name, code, ok)
		}
		if got, err := msgTypeName(tc.code); err != nil || got != tc.name {
			t.Fatalf("msgTypeName(%d) = %q, %v", tc.code, got, err)
		}
	}
	if _, ok := msgTypeCode("other"); ok {
		t.Fatal("unknown type accepted")
	}
	if _, err := msgTypeName(99); err == nil {
		t.Fatal("unknown type code accepted")
	}
	for _, tc := range []struct {
		name string
		code int16
	}{
		{"all", msgScopeAll},
		{"targeted", msgScopeTargeted},
	} {
		if code, ok := msgScopeCode(tc.name); !ok || code != tc.code {
			t.Fatalf("msgScopeCode(%q) = %d, %v", tc.name, code, ok)
		}
		if got, err := msgScopeName(tc.code); err != nil || got != tc.name {
			t.Fatalf("msgScopeName(%d) = %q, %v", tc.code, got, err)
		}
	}
	if _, ok := msgScopeCode("other"); ok {
		t.Fatal("unknown scope accepted")
	}
	if _, err := msgScopeName(99); err == nil {
		t.Fatal("unknown scope code accepted")
	}
	var scanned string
	for _, raw := range []any{int16(1), int32(2), int64(1), int(2)} {
		if err := scanMsgType(&scanned).Scan(raw); err != nil {
			t.Fatalf("scan %T: %v", raw, err)
		}
	}
	for _, bad := range []any{"bad", int16(99)} {
		if err := scanMsgScope(&scanned).Scan(bad); err == nil {
			t.Fatalf("accepted invalid scan value %#v", bad)
		}
	}
	if !errors.Is(affected(pgconn.NewCommandTag("UPDATE 0"), nil), ErrNotFound) {
		t.Fatal("missing rows affected did not return ErrNotFound")
	}
	sentinel := errors.New("boom")
	if !errors.Is(affected(pgconn.CommandTag{}, sentinel), sentinel) {
		t.Fatal("error hidden")
	}
}

func TestCreate(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	// Broadcast with explicit expiry (also verify lockBroadcastState recreates singleton if absent).
	dbtest.Exec(t, store, `DELETE FROM t_msg_broadcast_state`)
	expiry := time.Now().Add(time.Hour).UnixMilli()
	broadcast, err := m.Create(ctx, 1, CreateInput{
		Title:     " title ",
		Content:   " body ",
		Type:      "notice",
		Scope:     "all",
		ExpiredAt: &expiry,
	})
	if err != nil || broadcast.Title != "title" || broadcast.Content != "body" || broadcast.ExpiredAt == nil || *broadcast.ExpiredAt != expiry || broadcast.WithdrawnAt != nil || broadcast.Scope != "all" {
		t.Fatalf("broadcast create: %#v %v", broadcast, err)
	}

	// Broadcast with default configured expiry and upper bound enforcement.
	m.SetBroadcastExpiryDays(0)
	broadcastDefault, err := m.Create(ctx, 1, CreateInput{
		Title:   "default ttl",
		Content: "broadcast body",
		Type:    "system",
		Scope:   "all",
	})
	if err != nil || broadcastDefault.ExpiredAt == nil || *broadcastDefault.ExpiredAt-broadcastDefault.PublishedAt != (90*24*time.Hour).Milliseconds() {
		t.Fatalf("default ttl broadcast: %#v %v", broadcastDefault, err)
	}
	m.SetBroadcastExpiryDays(30)
	customDefault, err := m.Create(ctx, 1, CreateInput{
		Title:   "custom ttl",
		Content: "broadcast body",
		Type:    "system",
		Scope:   "all",
	})
	if err != nil || customDefault.ExpiredAt == nil || *customDefault.ExpiredAt-customDefault.PublishedAt != (30*24*time.Hour).Milliseconds() {
		t.Fatalf("custom ttl broadcast: %#v %v", customDefault, err)
	}
	tooFar := time.Now().Add(31 * 24 * time.Hour).UnixMilli()
	if _, err := m.Create(ctx, 1, CreateInput{
		Title:     "too far",
		Content:   "broadcast body",
		Type:      "notice",
		Scope:     "all",
		ExpiredAt: &tooFar,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("broadcast expiry beyond limit = %v, want ErrInvalid", err)
	}
	m.SetBroadcastExpiryDays(90)

	// Targeted message deduplicates recipients and returns recipient metadata.
	targeted, err := m.Create(ctx, 1, CreateInput{
		Title:        " targeted ",
		Content:      " hello ",
		Type:         "notice",
		Scope:        "targeted",
		RecipientIDs: []int64{3, 2, 2},
		ExpiredAt:    &expiry,
	})
	if err != nil || targeted.Title != "targeted" || len(targeted.RecipientIDs) != 2 || targeted.RecipientIDs[0] != 2 || targeted.RecipientIDs[1] != 3 || len(targeted.Recipients) != 2 || targeted.Recipients[0].Username != "guest" {
		t.Fatalf("targeted create: %#v %v", targeted, err)
	}

	// Idempotency key: replay returns same message; different payload returns DuplicateRequest; withdrawn returns ErrNotFound.
	idemInput := CreateInput{
		requestKey:   "req-idem-1",
		Title:        "idem title",
		Content:      "idem body",
		Type:         "notice",
		Scope:        "targeted",
		RecipientIDs: []int64{2},
	}
	firstIdem, err := m.Create(ctx, 1, idemInput)
	if err != nil {
		t.Fatal(err)
	}
	replayIdem, err := m.Create(ctx, 1, idemInput)
	if err != nil || replayIdem.ID != firstIdem.ID {
		t.Fatalf("idempotent replay: %#v vs %#v (%v)", replayIdem, firstIdem, err)
	}
	differentPayload := idemInput
	differentPayload.Title = "changed"
	if _, err := m.Create(ctx, 1, differentPayload); !errors.Is(err, apperror.DuplicateRequest) {
		t.Fatalf("different payload = %v, want DuplicateRequest", err)
	}
	if err := m.DeleteSent(ctx, firstIdem.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, 1, idemInput); !errors.Is(err, ErrNotFound) {
		t.Fatalf("withdrawn replay = %v, want ErrNotFound", err)
	}

	// Validation errors.
	for _, input := range []CreateInput{
		{},
		{Title: "x", Content: "x", Scope: "other", Type: "system"},
		{Title: "x", Content: "x", Scope: "targeted", Type: "system"},
		{Title: "x", Content: "x", Scope: "all", Type: "system", RecipientIDs: []int64{1}},
		{Title: "x", Content: "x", Scope: "targeted", Type: "system", RecipientIDs: []int64{-1}},
		{Title: "bad\x00title", Content: "body", Type: "notice", Scope: "all"},
		{Title: "title", Content: "bad\x00body", Type: "notice", Scope: "all"},
		{Title: strings.Repeat("a", 201), Content: "body", Type: "notice", Scope: "all"},
	} {
		if _, err := m.Create(ctx, 1, input); err == nil {
			t.Fatalf("invalid create accepted: %+v", input)
		}
	}
	if _, err := m.Create(ctx, 0, CreateInput{Title: "x", Content: "x", Scope: "all", Type: "system"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, exp := range []int64{0, -1, 253402300800000} {
		e := exp
		if _, err := m.Create(ctx, 1, CreateInput{Title: "x", Content: "x", Scope: "all", Type: "system", ExpiredAt: &e}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid expiry %d = %v", exp, err)
		}
	}
	// Expired at database time (past timestamp > 0) is rejected with ErrInvalid.
	past := time.Now().Add(-time.Hour).UnixMilli()
	if _, err := m.Create(ctx, 1, CreateInput{Title: "expired", Content: "body", Type: "notice", Scope: "all", ExpiredAt: &past}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("past expiry = %v, want ErrInvalid", err)
	}
	// Nonexistent recipient returns ErrRecipient.
	if _, err := m.Create(ctx, 1, CreateInput{Title: "x", Content: "x", Scope: "targeted", Type: "system", RecipientIDs: []int64{999999}}); !errors.Is(err, ErrRecipient) {
		t.Fatalf("missing recipient = %v, want ErrRecipient", err)
	}
	// Nonexistent sender triggers FK 23503 -> ErrNotFound.
	if _, err := m.Create(ctx, 999999, CreateInput{Title: "x", Content: "x", Scope: "targeted", Type: "system", RecipientIDs: []int64{2}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing sender = %v, want ErrNotFound", err)
	}
}

func TestInboxAndManagement(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	broadcast, err := m.Create(ctx, 1, CreateInput{
		Title:   "System 100%_! Notice",
		Content: "Upgrade details for everyone",
		Type:    "notice",
		Scope:   "all",
	})
	if err != nil {
		t.Fatal(err)
	}
	targeted, err := m.Create(ctx, 1, CreateInput{
		Title:        "Direct Alert",
		Content:      "Hello user two",
		Type:         "system",
		Scope:        "targeted",
		RecipientIDs: []int64{2, 3},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Personal inbox Get returns message without exposing other recipients.
	personal, err := m.Get(ctx, 2, targeted.ID)
	if err != nil || personal.ID != targeted.ID || len(personal.Recipients) != 0 || len(personal.RecipientIDs) != 0 || personal.ReadAt != nil {
		t.Fatalf("personal get: %#v %v", personal, err)
	}
	// User 4 is not a recipient of targeted message -> ErrNotFound.
	if _, err := m.Get(ctx, 4, targeted.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-recipient get = %v", err)
	}
	if _, err := m.Get(ctx, 2, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing get = %v", err)
	}

	// GetSent exposes recipients for targeted messages and empty for broadcast.
	sentTargeted, err := m.GetSent(ctx, targeted.ID)
	if err != nil || len(sentTargeted.Recipients) != 2 || len(sentTargeted.RecipientIDs) != 2 {
		t.Fatalf("sent targeted: %#v %v", sentTargeted, err)
	}
	sentBroadcast, err := m.GetSent(ctx, broadcast.ID)
	if err != nil || len(sentBroadcast.Recipients) != 0 {
		t.Fatalf("sent broadcast: %#v %v", sentBroadcast, err)
	}
	if _, err := m.GetSent(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing sent = %v", err)
	}

	// Keyword escaping + filters in List and ListSent.
	unread := false
	page, size := int32(1), int32(10)
	escaped, err := m.List(ctx, 2, ListInput{Query: " 100%_! ", Type: "notice", Scope: "all", Read: &unread, Page: &page, PageSize: &size})
	if err != nil || escaped.Total != 1 || len(escaped.Items) != 1 || escaped.Items[0].ID != broadcast.ID {
		t.Fatalf("escaped inbox search: %#v %v", escaped, err)
	}
	byID, err := m.List(ctx, 2, ListInput{ID: &targeted.ID, Query: "hello"})
	if err != nil || byID.Total != 1 || byID.Items[0].ID != targeted.ID {
		t.Fatalf("id+query inbox search: %#v %v", byID, err)
	}
	sentList, err := m.ListSent(ctx, ListInput{Query: "100%_!", Type: "notice", Scope: "all"})
	if err != nil || sentList.Total != 1 || sentList.Items[0].ID != broadcast.ID {
		t.Fatalf("sent list: %#v %v", sentList, err)
	}
	// Out-of-range page and offset >= total return empty slices.
	zero := int32(0)
	if value, err := m.List(ctx, 2, ListInput{Page: &zero}); err != nil || value.Total != 0 || len(value.Items) != 0 {
		t.Fatalf("out of range: %#v %v", value, err)
	}
	farPage := int32(5)
	if value, err := m.List(ctx, 2, ListInput{Page: &farPage, PageSize: &size}); err != nil || value.Total != 2 || len(value.Items) != 0 {
		t.Fatalf("offset >= total: %#v %v", value, err)
	}

	// Read single message, verify Read=true filter, then ReadAll.
	if err := m.Read(ctx, 2, broadcast.ID); err != nil {
		t.Fatal(err)
	}
	readTrue := true
	readList, err := m.List(ctx, 2, ListInput{Read: &readTrue})
	if err != nil || readList.Total != 1 || readList.Items[0].ID != broadcast.ID || readList.Items[0].ReadAt == nil {
		t.Fatalf("read filter: %#v %v", readList, err)
	}
	if err := m.ReadAll(ctx, 2); err != nil {
		t.Fatal(err)
	}
	status, err := m.Status(ctx, 2)
	if err != nil || status.Count != 0 {
		t.Fatalf("status after ReadAll: %#v %v", status, err)
	}

	// Personal Delete removes from inbox and is idempotent on repeat delete; missing message returns ErrNotFound.
	if err := m.Delete(ctx, 2, broadcast.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, 2, broadcast.ID); err != nil {
		t.Fatalf("idempotent delete failed: %v", err)
	}
	if _, err := m.Get(ctx, 2, broadcast.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted broadcast still visible: %v", err)
	}
	if err := m.Delete(ctx, 2, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing = %v, want ErrNotFound", err)
	}

	// DeleteSent soft-withdraws broadcast and targeted messages for everyone.
	if err := m.DeleteSent(ctx, broadcast.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteSent(ctx, broadcast.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double withdraw = %v, want ErrNotFound", err)
	}
	if err := m.DeleteSent(ctx, targeted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, 3, targeted.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("withdrawn targeted still visible: %v", err)
	}
	if _, err := m.GetSent(ctx, targeted.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("withdrawn sent still visible: %v", err)
	}
	// Withdrawing a targeted message with no remaining recipient rows succeeds cleanly.
	orphan, err := m.Create(ctx, 1, CreateInput{Title: "orphan", Content: "body", Type: "notice", Scope: "targeted", RecipientIDs: []int64{2}})
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `DELETE FROM t_msg_recipient WHERE msg_id = $1`, orphan.ID)
	if err := m.DeleteSent(ctx, orphan.ID); err != nil {
		t.Fatalf("withdraw targeted without recipients: %v", err)
	}

	// RecipientOptions filters by username substring.
	opts, err := m.RecipientOptions(ctx, "guest")
	if err != nil || len(opts) != 1 || opts[0].Username != "guest" {
		t.Fatalf("recipient options: %#v %v", opts, err)
	}
	allOpts, err := m.RecipientOptions(ctx, "")
	if err != nil || len(allOpts) < 2 {
		t.Fatalf("all recipient options: %#v %v", allOpts, err)
	}
}

func TestValidationAndDatabaseFailures(t *testing.T) {
	t.Parallel()
	m := rawTestModule(t)
	ctx := t.Context()

	if _, err := m.Get(ctx, 0, 1); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.GetSent(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.List(ctx, 0, ListInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.ListSent(ctx, ListInput{Type: "invalid"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	read := true
	if _, err := m.ListSent(ctx, ListInput{Read: &read}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, invalid := range []int64{0, -1} {
		v := invalid
		if _, err := m.List(ctx, 2, ListInput{ID: &v}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if _, err := m.List(ctx, 2, ListInput{Query: "a\x00b"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.RecipientOptions(ctx, "a\x00b"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.RecipientOptions(ctx, strings.Repeat("a", 65)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, err := range []error{m.Read(ctx, 0, 1), m.Delete(ctx, 1, 0), m.ReadAll(ctx, 0), m.DeleteSent(ctx, 0)} {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid, got %v", err)
		}
	}

	// Database errors propagate cleanly on empty/raw schema.
	if _, err := m.Get(ctx, 2, 1); err == nil {
		t.Fatal("expected Get DB error")
	}
	if _, err := m.GetSent(ctx, 1); err == nil {
		t.Fatal("expected GetSent DB error")
	}
	if _, err := m.ListSent(ctx, ListInput{}); err == nil {
		t.Fatal("expected ListSent DB error")
	}
	if _, err := m.Create(ctx, 1, CreateInput{Title: "x", Content: "x", Scope: "all", Type: "system"}); err == nil {
		t.Fatal("expected Create DB error")
	}
	if _, err := m.RecipientOptions(ctx, ""); err == nil {
		t.Fatal("expected RecipientOptions DB error")
	}
}
