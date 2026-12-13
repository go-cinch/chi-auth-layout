package auth

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"github.com/riverqueue/river"
)

func insertTestChallengeID(t *testing.T, e *EmailCodes, ticketID string, purpose int16, createdAt, expiredAt int64) *int64 {
	t.Helper()
	if purpose < 1 || purpose > 6 {
		return nil
	}
	var id int64
	if err := e.store.DB.QueryRow(t.Context(), `
		INSERT INTO t_auth_email_challenge (created_at, verification_id, browser_uuid, purpose, identifier, recipient, user_id, credential_version, code_hash, expired_at)
		VALUES ($1, $2, $3, $4, 'user@example.test', 'user@example.test', 3, 1, $5, $6)
		RETURNING id
	`, createdAt, ticketID, emailTestUUID, purpose, e.mac(ticketID, "123456"), expiredAt).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return &id
}

func TestInsertSealedEmailAndEnqueueRoutingAndErrors(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	for _, tc := range []struct {
		name       string
		purpose    int16
		wantQueue  string
		enqueueErr error
		wantErr    error
	}{
		{"interactive", emailPurposeBind, "auth_email_interactive", nil, nil},
		{"notice", emailPurposeEmailLinked, "auth_email_notice", nil, nil},
		{"enqueue-failure", emailPurposeLogin, "auth_email_interactive", errors.New("river unavailable"), ErrEmailUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotArgs emailDelivery
			var gotOpts *river.InsertOpts
			e.enqueueJob = func(_ context.Context, args river.JobArgs, opts *river.InsertOpts) error {
				delivery, ok := args.(emailDelivery)
				if !ok {
					t.Fatalf("unexpected job args type %T", args)
				}
				gotArgs, gotOpts = delivery, opts
				return tc.enqueueErr
			}
			ticketID := "ticket-" + tc.name
			challengeID := insertTestChallengeID(t, e, ticketID, tc.purpose, 100, 200)
			err := e.insertSealedEmail(t.Context(), outboxEnvelope{
				ticketID:          ticketID,
				userID:            3,
				challengeID:       challengeID,
				purposeCode:       tc.purpose,
				recipient:         "user@example.test",
				credentialVersion: 1,
				createdAt:         100,
				expiredAt:         200,
				account:           "owner",
				language:          "en-US",
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("insertSealedEmail() err = %v, want %v", err, tc.wantErr)
			}
			if gotArgs.TicketID != ticketID || gotOpts == nil || gotOpts.Queue != tc.wantQueue || gotOpts.MaxAttempts != river.MaxAttemptsDefault {
				t.Fatalf("enqueued args=%+v opts=%+v", gotArgs, gotOpts)
			}
		})
	}
	fresh, err := NewEmailCodes(e.store, e.sender, emailTestConfig(), authTestKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.enqueueEmail(t.Context(), "ticket-no-tx", emailPurposeLogin); !errors.Is(err, ErrEmailUnavailable) {
		t.Fatalf("enqueue without tx err = %v, want ErrEmailUnavailable", err)
	}
}

func TestEmailIntegrityCoversDeliveryInputs(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	original := emailAttempt{userID: 1, recipient: "user@example.test", purpose: "bind", created: 1, expires: 2, detail: `{"version":2,"create_count":1}`, account: "owner", language: "zh-CN"}
	original.signature = e.deliveryMAC("ticket", original)
	if !e.validDelivery("ticket", original) {
		t.Fatal("valid signature rejected")
	}
	// PostgreSQL jsonb::text formats keys with spaces and length-first ordering.
	pgFormatted := original
	pgFormatted.detail = `{"create_count": 1, "version": 2}`
	if !e.validDelivery("ticket", pgFormatted) {
		t.Fatal("canonical JSONB formatting mismatch")
	}
	for _, change := range []func(*emailAttempt){
		func(j *emailAttempt) { j.recipient = "attacker@example.test" }, func(j *emailAttempt) { j.purpose = "login" },
		func(j *emailAttempt) { j.userID++ }, func(j *emailAttempt) { j.created++ }, func(j *emailAttempt) { j.expires++ },
		func(j *emailAttempt) { j.detail = `{"version":2,"create_count":9}` }, func(j *emailAttempt) { j.account = "other" },
		func(j *emailAttempt) { j.language = "en-US" }, func(j *emailAttempt) { j.signature = nil },
	} {
		job := original
		change(&job)
		if e.validDelivery("ticket", job) {
			t.Fatal("tampering accepted")
		}
	}
	if e.validDelivery("other-ticket", original) {
		t.Fatal("signature transplant accepted")
	}
}

func TestInsertSealedEmailResolvesLanguageFromUserHeaderOrDefault(t *testing.T) {
	t.Parallel()
	e, store, _ := newEmailCodeTest(t)
	for _, tc := range []struct {
		name         string
		userLanguage string
		acceptHeader string
		wantLanguage string
	}{
		{"user preference wins", "zh-CN", "en-US", "zh-CN"},
		{"accept header fallback", "", "en-US", "en-US"},
		{"unsupported header falls back to default", "", "fr-FR", ""},
		{"missing header falls back to default", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.acceptHeader != "" {
				ctx = i18n.WithAcceptLanguage(ctx, tc.acceptHeader)
			}
			ticketID := "ticket-lang-" + tc.name
			wantMAC := e.deliveryMAC(ticketID, emailAttempt{
				userID: 3, recipient: "user@example.test", purpose: "login",
				created: 100, expires: 200, account: "owner", language: tc.wantLanguage,
			})
			challengeID := insertTestChallengeID(t, e, ticketID, emailPurposeLogin, 100, 200)
			err := e.insertSealedEmail(ctx, outboxEnvelope{
				ticketID:          ticketID,
				userID:            3,
				challengeID:       challengeID,
				purposeCode:       emailPurposeLogin,
				recipient:         "user@example.test",
				credentialVersion: 1,
				createdAt:         100,
				expiredAt:         200,
				account:           "owner",
				language:          tc.userLanguage,
			})
			if err != nil {
				t.Fatalf("insertSealedEmail() err = %v", err)
			}
			var storedLang string
			var storedMAC []byte
			if err := store.DB.QueryRow(t.Context(), `SELECT delivery_language, delivery_mac FROM t_auth_email_outbox WHERE ticket_id=$1`, ticketID).Scan(&storedLang, &storedMAC); err != nil {
				t.Fatal(err)
			}
			if storedLang != tc.wantLanguage || !bytes.Equal(storedMAC, wantMAC) {
				t.Fatalf("stored lang=%q want=%q macMatch=%v", storedLang, tc.wantLanguage, bytes.Equal(storedMAC, wantMAC))
			}
		})
	}
}
