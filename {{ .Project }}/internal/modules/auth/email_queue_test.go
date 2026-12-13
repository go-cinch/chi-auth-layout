package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"github.com/riverqueue/river"
)

type retrySMTP struct {
	failures int
	bodies   []string
}

func (*retrySMTP) Ready() bool { return true }

func (s *retrySMTP) SendHTML(_ context.Context, _ string, _ string, body, _ string) error {
	s.bodies = append(s.bodies, body)
	if len(s.bodies) <= s.failures {
		return errors.New("temporary SMTP failure")
	}
	return nil
}

func TestEmailWorkerSMTPOutcomes(t *testing.T) {
	t.Parallel()
	codes, store, _ := newEmailCodeTest(t)
	dbtest.Exec(t, store, `UPDATE t_user SET metadata='{"timezone":"Asia/Tokyo"}'::jsonb WHERE id=1`)
	for _, scenario := range []struct{ limit, failures int }{
		{1, 0}, {1, 1}, {3, 0}, {3, 2}, {3, 3}, {5, 4}, {5, 5},
	} {
		limit, failures := scenario.limit, scenario.failures
		t.Run(fmt.Sprintf("limit_%d_failures_%d", limit, failures), func(t *testing.T) {
			smtp := &retrySMTP{failures: failures}
			codes.sender = smtp
			codes.config.SendLimit = limit
			codes.sentQueue = newSentEmailQueue("test-token")
			ticketID := fmt.Sprintf("ticket-%d-%d", limit, failures)
			now := time.Now().UnixMilli()
			expires := now + time.Minute.Milliseconds()
			if err := codes.insertSealedEmail(t.Context(), outboxEnvelope{
				ticketID:          ticketID,
				userID:            1,
				challengeID:       insertTestChallengeID(t, codes, ticketID, emailPurposeLogin, now, expires),
				purposeCode:       emailPurposeLogin,
				recipient:         "to@example.test",
				credentialVersion: 1,
				createdAt:         now,
				expiredAt:         expires,
				account:           "t***",
				language:          "en-US",
			}); err != nil {
				t.Fatal(err)
			}
			n := min(failures+1, limit)
			for attempt := 1; attempt <= n; attempt++ {
				// Clear delivery_after so each retry attempt runs immediately.
				dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET delivery_after=NULL WHERE ticket_id=$1`, ticketID)
				err := codes.handleEmail(t.Context(), ticketID, "auth_email_interactive")
				if attempt < n {
					var snooze *river.JobSnoozeError
					wantDelay := emailRetryDelay(attempt)
					if !errors.As(err, &snooze) || snooze.Duration != wantDelay {
						t.Fatalf("attempt %d: want snooze %s, got %v", attempt, wantDelay, err)
					}
				} else if err != nil {
					t.Fatalf("attempt %d: unexpected error %v", attempt, err)
				}
			}
			if len(smtp.bodies) != n {
				t.Fatalf("sent %d times, want %d", len(smtp.bodies), n)
			}
			for _, body := range smtp.bodies {
				if body != smtp.bodies[0] {
					t.Fatal("OTP changed during retry")
				}
			}
			items := codes.sentQueue.list("to@example.test", ticketID)
			if failures == limit {
				if len(items) != 0 {
					t.Fatal("failed delivery appeared in sent queue")
				}
			} else if len(items) != 1 || items[0].Queue != "auth_email_interactive" || items[0].Purpose != "login" || items[0].Code != codes.verificationCode(ticketID) || !strings.Contains(smtp.bodies[0], items[0].Code) || items[0].SentAt == 0 {
				t.Fatal("sent queue should contain exactly one copy of the successful delivery")
			}
		})
	}
}

func TestEmailWorkerSkipsStaleOrOrphaned(t *testing.T) {
	t.Parallel()
	codes, store, smtp := newEmailCodeTest(t)
	if err := codes.handleEmail(t.Context(), "stale", "auth_email_interactive"); err != nil || smtp.body != "" {
		t.Fatal("stale job was sent or retained")
	}
	now := time.Now().UnixMilli()
	expires := now + time.Minute.Milliseconds()
	// Insert outbox for a nonexistent user_id (user deleted after enqueue).
	mac := codes.deliveryMAC("orphan", emailAttempt{userID: 99999, recipient: "to@example.test", expires: expires, purpose: "login", created: now, account: "t***", language: "en-US"})
	orphanCID := insertTestChallengeID(t, codes, "orphan", emailPurposeLogin, now, expires)
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_outbox (ticket_id, created_at, user_id, challenge_id, expired_at, credential_version, purpose, status, recipient, delivery_account, delivery_language, delivery_mac)
		VALUES ('orphan', $1, 99999, $2, $3, 1, $4, $5, 'to@example.test', 't***', 'en-US', $6)
	`, now, *orphanCID, expires, emailPurposeLogin, emailOutboxStatusPending, mac)
	if err := codes.handleEmail(t.Context(), "orphan", "auth_email_interactive"); err != nil || smtp.body != "" {
		t.Fatalf("deleted-user job was sent or failed: %v", err)
	}
	var status int16
	if err := store.DB.QueryRow(t.Context(), `SELECT status FROM t_auth_email_outbox WHERE ticket_id='orphan'`).Scan(&status); err != nil || status != emailOutboxStatusCancelled {
		t.Fatalf("orphan status=%d err=%v", status, err)
	}
}

func TestRiverScanScheduleAndStartupError(t *testing.T) {
	t.Parallel()
	slot := tenMinuteSlot{}
	boundary := time.Date(2026, 11, 10, 14, 10, 0, 0, time.UTC)
	if next := slot.Next(boundary.Add(-time.Nanosecond)); !next.Equal(boundary) {
		t.Fatalf("scan shifted to %s", next)
	}
	if next := slot.Next(boundary); !next.Equal(boundary.Add(10 * time.Minute)) {
		t.Fatalf("repeated scan slot %s", next)
	}
	codes, _, _ := newEmailCodeTest(t)
	if stop, err := codes.StartWorkers(canceledContext(t)); err == nil || stop != nil {
		t.Fatal("cancelled worker startup reported success")
	}
}

func TestEmailWorkerHonorsReducedSendLimit(t *testing.T) {
	t.Parallel()
	codes, store, smtp := newEmailCodeTest(t)
	codes.config.SendLimit = 2
	now := time.Now().UnixMilli()
	expires := now + time.Minute.Milliseconds()
	if err := codes.insertSealedEmail(t.Context(), outboxEnvelope{
		ticketID: "ticket-reduced", userID: 1, challengeID: insertTestChallengeID(t, codes, "ticket-reduced", emailPurposeLogin, now, expires), purposeCode: emailPurposeLogin, recipient: "to@example.test",
		credentialVersion: 1, createdAt: now, expiredAt: expires, account: "t***", language: "en-US",
	}); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET attempts=3 WHERE ticket_id='ticket-reduced'`)
	if err := codes.handleEmail(t.Context(), "ticket-reduced", "auth_email_interactive"); err != nil || smtp.body != "" {
		t.Fatal("sent beyond lowered limit", err)
	}
}

type stubSkipTemplateError struct{}

func (stubSkipTemplateError) Error() string { return "missing template translation" }

func (stubSkipTemplateError) SkipEmailDelivery() bool { return true }

func TestEmailWorkerSkipsImmediatelyWhenTemplateLocaleMissing(t *testing.T) {
	var logBuf bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	codes, _, _ := newEmailCodeTest(t)
	smtp := &retrySMTP{}
	codes.sender = smtp
	codes.config.SendLimit = 5
	codes.sentQueue = newSentEmailQueue("test-token")
	codes.SetLocales(stubEmailLocales{defaultLocale: "ja-JP", enabled: []string{"ja-JP", "zh-CN", "en-US"}})
	codes.SetEmailTemplates(&captureEmailTemplate{err: stubSkipTemplateError{}})
	now := time.Now().UnixMilli()
	expires := now + time.Minute.Milliseconds()
	if err := codes.insertSealedEmail(t.Context(), outboxEnvelope{
		ticketID: "ticket-skip", userID: 1, challengeID: insertTestChallengeID(t, codes, "ticket-skip", emailPurposeLogin, now, expires), purposeCode: emailPurposeLogin, recipient: "to@example.test",
		credentialVersion: 1, createdAt: now, expiredAt: expires, account: "t***", language: "",
	}); err != nil {
		t.Fatal(err)
	}
	logBuf.Reset()
	if err := codes.handleEmail(t.Context(), "ticket-skip", "auth_email_interactive"); err != nil {
		t.Fatal(err)
	}
	if len(smtp.bodies) != 0 {
		t.Fatalf("SMTP called %d times, want 0", len(smtp.bodies))
	}
	if items := codes.sentQueue.list("to@example.test", "ticket-skip"); len(items) != 0 {
		t.Fatalf("skipped email recorded in sent queue: %+v", items)
	}
	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &entry); err != nil {
		t.Fatalf("parse skip log %q: %v", logBuf.String(), err)
	}
	if entry["operation"] != "email_template_render" || entry["outcome"] != "aborted" ||
		entry["purpose"] != "login" || entry["template_id"] != "auth.sign_in_code" ||
		entry["language"] != "" || entry["default_locale"] != "ja-JP" {
		t.Fatalf("unexpected skip log fields: %+v", entry)
	}
	msg, _ := entry["msg"].(string)
	if !strings.Contains(msg, "auth.sign_in_code") || !strings.Contains(msg, "ja-JP") || strings.Contains(logBuf.String(), "to@example.test") {
		t.Fatalf("unexpected skip log message or PII leak: %s", logBuf.String())
	}
}

func TestEmailWorkerSnoozesInsteadOfSleeping(t *testing.T) {
	t.Parallel()
	codes, store, smtp := newEmailCodeTest(t)
	now := time.Now()
	nowMS := now.UnixMilli()
	expires := now.Add(time.Minute).UnixMilli()
	if err := codes.insertSealedEmail(t.Context(), outboxEnvelope{
		ticketID: "ticket-lease", userID: 1, challengeID: insertTestChallengeID(t, codes, "ticket-lease", emailPurposeLogin, nowMS, expires), purposeCode: emailPurposeLogin, recipient: "to@example.test",
		credentialVersion: 1, createdAt: nowMS, expiredAt: expires, account: "t***", language: "en-US",
	}); err != nil {
		t.Fatal(err)
	}
	lease := now.Add(5 * time.Second).UnixMilli()
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET attempts=1, delivery_after=$1 WHERE ticket_id='ticket-lease'`, lease)
	err := codes.handleEmail(t.Context(), "ticket-lease", "auth_email_interactive")
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) || snooze.Duration <= 0 || snooze.Duration > 6*time.Second {
		t.Fatalf("active lease: want ~5s snooze, got %v", err)
	}
	if smtp.body != "" {
		t.Fatal("active lease sent email")
	}

	// Claim error on canceled context returns underlying error (not snooze).
	err = codes.handleEmail(canceledContext(t), "ticket-lease", "auth_email_interactive")
	if errors.As(err, &snooze) || !errors.Is(err, context.Canceled) {
		t.Fatalf("claim error: want context.Canceled, got %v", err)
	}
}
