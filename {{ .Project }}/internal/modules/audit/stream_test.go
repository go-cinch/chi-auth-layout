package audit

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
{{- if .Computed.enable_trace_final }}
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
{{- end }}
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/infra/rds"
)

func TestPersistDeliveryIdempotencyAndRetryRollback(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	ctx := t.Context()

	// Paired login + additional_user_operation commits both rows in one transaction,
	// and replaying the same delivery_id is idempotent via ON CONFLICT DO NOTHING.
	fields := map[string]any{
		"event":                     `{"kind":"login","module":"auth","method":"POST","path":"/pub/login","status":200,"operation":"login","occurred_at":1760000000000}`,
		"delivery_id":               "delivery-1",
		"additional_user_operation": "recover_totp",
	}
	if err := m.persistDelivery(ctx, fields); err != nil {
		t.Fatalf("first persistDelivery failed: %v", err)
	}
	if err := m.persistDelivery(ctx, fields); err != nil {
		t.Fatalf("duplicate persistDelivery failed: %v", err)
	}
	var count int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event WHERE delivery_id = 'delivery-1'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("delivery-1 row count = %d, want 2", count)
	}

	// Persistent DB constraint failure exhausts retries and rolls back the paired login insert.
	dbtest.Exec(t, store, `ALTER TABLE t_audit_event ADD CONSTRAINT ck_test_stream_poison CHECK (operation <> 'poison_op')`)
	badFields := map[string]any{
		"event":                     `{"kind":"login","module":"auth","method":"POST","path":"/pub/login","status":200,"operation":"login","occurred_at":1760000001000}`,
		"delivery_id":               "delivery-poison",
		"additional_user_operation": "poison_op",
	}
	if err := m.persistDelivery(ctx, badFields); err == nil {
		t.Fatal("expected persistDelivery error for constraint violation")
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event WHERE delivery_id = 'delivery-poison'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected rollback on poison delivery, got %d rows", count)
	}
}

func TestInvalidOrCanceledDelivery(t *testing.T) {
	t.Parallel()
	var m Module
	if err := m.persistDelivery(t.Context(), map[string]any{"event": "oops"}); err == nil {
		t.Fatal("malformed delivery accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if waitStream(ctx, config.DefaultAudit().RecordTimeout) {
		t.Fatal("canceled wait did not stop")
	}
}

func TestPersistBatchSingleTransaction(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	ctx := t.Context()

	items := []decodedDelivery{
		{
			msg:        redis.XMessage{ID: "1-0"},
			event:      auditctx.Event{Kind: "login", Module: "auth", Method: http.MethodPost, Path: "/pub/login", Status: 200, Operation: "login", OccurredAt: 1760000002000},
			deliveryID: "batch-d1",
		},
		{
			msg:        redis.XMessage{ID: "2-0"},
			event:      auditctx.Event{Kind: "operation", Module: "user", Method: http.MethodPatch, Path: "/user/1", Status: 200, Operation: "update", OccurredAt: 1760000002001},
			deliveryID: "batch-d2",
		},
	}
	if err := m.persistBatch(ctx, items); err != nil {
		t.Fatalf("persistBatch failed: %v", err)
	}
	var count int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event WHERE delivery_id IN ('batch-d1','batch-d2')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("batch row count = %d, want 2", count)
	}

	// Second item failing a constraint rolls back the entire batch.
	dbtest.Exec(t, store, `ALTER TABLE t_audit_event ADD CONSTRAINT ck_test_batch_poison CHECK (operation <> 'batch_poison')`)
	badItems := []decodedDelivery{
		{
			msg:        redis.XMessage{ID: "3-0"},
			event:      auditctx.Event{Kind: "login", Module: "auth", Method: http.MethodPost, Path: "/pub/login", Status: 200, Operation: "login", OccurredAt: 1760000003000},
			deliveryID: "batch-rollback-1",
		},
		{
			msg:        redis.XMessage{ID: "4-0"},
			event:      auditctx.Event{Kind: "operation", Module: "user", Method: http.MethodPatch, Path: "/user/1", Status: 200, Operation: "batch_poison", OccurredAt: 1760000003001},
			deliveryID: "batch-rollback-2",
		},
	}
	if err := m.persistBatch(ctx, badItems); err == nil {
		t.Fatal("expected batch error on poison row")
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event WHERE delivery_id IN ('batch-rollback-1','batch-rollback-2')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected batch rollback to leave 0 rows, got %d", count)
	}
}

func TestStreamEnqueueAndConsumeWithRedis(t *testing.T) {
	t.Parallel()
	dsn := os.Getenv("CHI_AUTH_TEST_REDIS_DSN")
	if dsn == "" {
		t.Skip("set CHI_AUTH_TEST_REDIS_DSN to run real Redis stream test")
	}
	m, store := openModule(t)
	ctx := t.Context()

	var cfg config.Config
	cfg.Redis.DSN = dsn
	cfg.Server.Env = "test"
	cfg.Server.Name = fmt.Sprintf("audit-stream-%d", time.Now().UnixNano())
	client, cleanup, err := rds.New(ctx, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)

	m.settings.Stream = "audit:pkg-test"
	m.UseRedisStream(client)
	t.Cleanup(func() {
		_ = client.Del(context.Background(), m.settings.Stream, m.settings.Stream+":failed").Err()
	})

	if err := m.stream.EnsureGroup(ctx); err != nil {
		t.Fatal(err)
	}

	// Empty slice is a no-op.
	if err := m.processMessages(ctx, "c1", nil); err != nil {
		t.Fatal(err)
	}

	// Enqueue paired login + operation and an independent operation via RecordHTTP.
	if err := m.RecordHTTP(ctx, auditctx.Event{
		Kind: "login", UserID: 5, Username: "stream-user", Module: "auth", Method: http.MethodPost,
		Path: "/pub/login", Status: 200, Operation: "login", OccurredAt: 1760000010000, AdditionalUserOperation: "recover_totp",
	}); err != nil {
		t.Fatal(err)
	}
	// Enqueue a malformed message directly to exercise dead-lettering inside a batch.
	if err := m.stream.Add(ctx, map[string]any{"delivery_id": "bad", "event": "not-json"}); err != nil {
		t.Fatal(err)
	}
	// Enqueue a single valid event + a poison event that triggers batch fallback to per-entry retry.
	dbtest.Exec(t, store, `ALTER TABLE t_audit_event ADD CONSTRAINT ck_test_stream_fallback CHECK (operation <> 'fallback_poison')`)
	if err := m.RecordHTTP(ctx, auditctx.Event{
		Kind: "operation", UserID: 5, Username: "stream-user", Module: "user", Method: http.MethodPost,
		Path: "/user", Status: 200, Operation: "fallback_poison", OccurredAt: 1760000010001,
	}); err != nil {
		t.Fatal(err)
	}

	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.ConsumeStream(workerCtx)
	}()
	t.Cleanup(func() { cancel(); <-done })

	deadline := time.Now().Add(15 * time.Second)
	for {
		var rows int
		if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event WHERE username = 'stream-user'`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stream consumer did not persist expected 2 rows (got %d)", rows)
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	<-done
}
{{- if .Computed.enable_trace_final }}

func TestPersistDeliveryRecordsConsumerSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	m, _ := openModule(t)
	const traceID = "0123456789abcdef0123456789abcdef"
	fields := map[string]any{
		"event":       `{"kind":"login","module":"auth","method":"POST","path":"/pub/login","status":200,"trace_id":"` + traceID + `","occurred_at":1760000005000}`,
		"delivery_id": "id-1",
	}
	if err := m.persistDelivery(t.Context(), fields); err != nil {
		t.Fatal(err)
	}
	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Name() != "audit.persist_delivery" {
		t.Fatalf("ended spans = %#v", ended)
	}
	var sawTraceAttr bool
	for _, attr := range ended[0].Attributes() {
		if string(attr.Key) == "audit.trace_id" && attr.Value.AsString() == traceID {
			sawTraceAttr = true
		}
	}
	if !sawTraceAttr {
		t.Fatalf("audit.trace_id missing in %#v", ended[0].Attributes())
	}
}
{{- end }}
