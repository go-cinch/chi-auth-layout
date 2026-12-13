package auth

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type queuedTestSender struct{ testEmailSender }

func (s *queuedTestSender) TestReady() bool { return s.Ready() }

func TestTestEmailEnqueuesBeforeSMTP(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	sender := &queuedTestSender{}
	e.sender = sender
	var gotArgs testEmailDelivery
	var gotOpts *river.InsertOpts
	e.enqueueJob = func(_ context.Context, args river.JobArgs, opts *river.InsertOpts) error {
		delivery, ok := args.(testEmailDelivery)
		if !ok {
			t.Fatalf("unexpected job args type %T", args)
		}
		gotArgs, gotOpts = delivery, opts
		return nil
	}
	if err := e.EnqueueHTML(t.Context(), "owner@example.test", "subject", "actual", "<p>actual</p>"); err != nil {
		t.Fatal(err)
	}
	if sender.body != "" {
		t.Fatal("SMTP ran in request")
	}
	if gotArgs.Payload.DeliveryID == "" || !hmac.Equal(gotArgs.Signature, e.testDeliveryMAC(gotArgs.Payload)) ||
		gotArgs.Payload.Recipient != "owner@example.test" || gotArgs.Payload.HTML != "<p>actual</p>" ||
		gotOpts == nil || gotOpts.Queue != "mail_template_test" || gotOpts.MaxAttempts != e.config.SendLimit {
		t.Fatalf("enqueued args=%+v opts=%+v", gotArgs, gotOpts)
	}
	enqueueErr := errors.New("river unavailable")
	e.enqueueJob = func(context.Context, river.JobArgs, *river.InsertOpts) error { return enqueueErr }
	if err := e.EnqueueHTML(t.Context(), "owner@example.test", "subject", "actual", "<p>actual</p>"); !errors.Is(err, enqueueErr) {
		t.Fatalf("EnqueueHTML() error = %v, want %v", err, enqueueErr)
	}
}

func TestTestEmailRejectsTampering(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	sender := &queuedTestSender{}
	e.sender = sender
	e.sentQueue = newSentEmailQueue("test-token")
	original := testEmailPayload{"delivery-42", "owner@example.test", "subject", "plain", "<p>actual</p>", time.Now().Add(time.Minute).UnixMilli(), false}
	for _, field := range []string{"delivery_id", "empty_delivery_id", "recipient", "subject", "plain", "html", "expiry", "signature", "valid", "smtp_failure"} {
		t.Run(field, func(t *testing.T) {
			sender.body = ""
			sender.err = nil
			job := &river.Job[testEmailDelivery]{JobRow: &rivertype.JobRow{ID: 42, Queue: "mail_template_test"}, Args: testEmailDelivery{Payload: original, Signature: e.testDeliveryMAC(original)}}
			switch field {
			case "delivery_id":
				job.Args.Payload.DeliveryID = "delivery-43"
			case "empty_delivery_id":
				job.Args.Payload.DeliveryID = ""
				job.Args.Signature = e.testDeliveryMAC(job.Args.Payload)
			case "recipient":
				job.Args.Payload.Recipient = "attacker@example.test"
			case "subject":
				job.Args.Payload.Subject = "forged"
			case "plain":
				job.Args.Payload.Plain = "forged"
			case "html":
				job.Args.Payload.HTML = "forged"
			case "expiry":
				job.Args.Payload.Expires++
			case "signature":
				job.Args.Signature = nil
			case "smtp_failure":
				sender.err = errors.New("secret recipient")
			}
			err := e.sendTestEmail(context.Background(), job)
			if field == "valid" {
				if err != nil || sender.body != "plain" {
					t.Fatal(err)
				}
				items := e.sentQueue.list("owner@example.test", "")
				if len(items) != 1 || items[0].Queue != job.Queue || items[0].Code != "" {
					t.Fatal("editor test mail should be captured without a verification code")
				}
				return
			}
			if err == nil {
				t.Fatal("failure accepted")
			}
			if field != "smtp_failure" && sender.body != "" {
				t.Fatal("tampered mail sent")
			}
			if strings.Contains(err.Error(), "secret recipient") {
				t.Fatal("transport details leaked")
			}
		})
	}
}

func TestTestEmailMalformedArgumentsAreCancelled(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	sender := &queuedTestSender{}
	e.sender = sender
	for _, raw := range []string{`{"signature":"not base64"}`, `{"payload":{"recipient":42}}`, `{}`} {
		var args testEmailDelivery
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatal("River must dispatch invalid args to the integrity check")
		}
		if err := e.sendTestEmail(t.Context(), &river.Job[testEmailDelivery]{JobRow: &rivertype.JobRow{ID: 42}, Args: args}); err == nil || sender.body != "" {
			t.Fatal("malformed job accepted", err)
		}
	}
}

func TestSimulatedTemplateReceiptsNeverUseSMTP(t *testing.T) {
	t.Parallel()
	e, _, _ := newEmailCodeTest(t)
	sender := &queuedTestSender{}
	e.sender = sender
	e.config.Debug = true
	e.sentQueue = nil
	if e.TestReady() {
		t.Fatal("debug mode without capture must keep the unavailable response")
	}
	e.sentQueue = newSentEmailQueue("test-token")
	if !e.TestReady() {
		t.Fatal("enabled capture should accept a test template")
	}
	payload := testEmailPayload{DeliveryID: "delivery-57", Recipient: "fixture@example.test", Subject: "Test", Plain: "Hello", HTML: "<p>Hello</p>", Expires: time.Now().Add(time.Minute).UnixMilli(), Simulated: true}
	job := &river.Job[testEmailDelivery]{JobRow: &rivertype.JobRow{ID: 57, Queue: "mail_template_test"}, Args: testEmailDelivery{Payload: payload, Signature: e.testDeliveryMAC(payload)}}
	e.config.Debug = false
	if err := e.sendTestEmail(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	receipts := e.sentQueue.list(payload.Recipient, "")
	if sender.body != "" || len(receipts) != 1 || !receipts[0].Simulated || receipts[0].Purpose != "mail_template_test" ||
		receipts[0].SubjectSHA256 != templateMailDigest(payload.Subject) || receipts[0].HTMLSHA256 != templateMailDigest(payload.HTML) ||
		receipts[0].TextSHA256 != templateMailDigest(payload.Plain) || receipts[0].Code != "" {
		t.Fatal("invalid simulated receipt or unexpected SMTP transport")
	}
	e.sentQueue = nil
	if err := e.sendTestEmail(t.Context(), job); err == nil || sender.body != "" {
		t.Fatal("simulated job must never fall through to SMTP")
	}
}
