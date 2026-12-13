package app

import (
	"context"
	"net/http"
	"testing"
	"time"

{{- if .Computed.enable_trace_final }}
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
{{- end }}
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/metadata"
	"{{ .Computed.module_name_final }}/internal/modules/msg"
)

func TestRunStopsMessageExpiryWorker(t *testing.T) {
	store := dbtest.Open(t)
{{- if .Computed.enable_trace_final }}
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
{{- end }}
	limits, _ := pagination.New(100, 100)
	application := &Application{server: &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}, msgModule: msg.New(store, limits)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
{{- if .Computed.enable_trace_final }}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var saw bool
		for _, span := range recorder.Ended() {
			if span.Name() == "message_expire_status" {
				saw = true
				break
			}
		}
		if saw {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
{{- else }}
	time.Sleep(50 * time.Millisecond)
{{- end }}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expiry worker did not stop")
	}
{{- if .Computed.enable_trace_final }}
	var sawWorkerSpan bool
	for _, span := range recorder.Ended() {
		if span.Name() == "message_expire_status" {
			sawWorkerSpan = true
		}
	}
	if !sawWorkerSpan {
		t.Fatalf("expected message_expire_status worker span, got %#v", recorder.Ended())
	}
{{- end }}
}

func TestRunLocalizationRefreshInterval(t *testing.T) {
	for _, interval := range []time.Duration{0, 15 * time.Millisecond} {
		t.Run(interval.String(), func(t *testing.T) {
			store := dbtest.Open(t)
{{- if .Computed.enable_trace_final }}
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() {
				otel.SetTracerProvider(previous)
				_ = provider.Shutdown(context.Background())
			})
{{- end }}
			loc := localization.New()
			module, err := metadata.New(store, loc)
			if err != nil {
				t.Fatal(err)
			}
			if err := module.LoadLocalization(t.Context()); err != nil {
				t.Fatal(err)
			}
			// Mutate t_system_metadata directly in SQL to verify polling picks up out-of-band updates.
			dbtest.Exec(t, store, `UPDATE t_system_metadata SET default_locale='en-US', revision=revision+1 WHERE id=1`)
			application := &Application{
				server:                      &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()},
				metadataModule:              module,
				metadataRefreshInterval:     interval,
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- application.Run(ctx) }()
			if interval > 0 {
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					if loc.DefaultLocale() == "en-US" {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if loc.DefaultLocale() != "en-US" {
					cancel()
					<-done
					t.Fatalf("configured interval did not refresh default locale, got %q", loc.DefaultLocale())
				}
			} else {
				time.Sleep(50 * time.Millisecond)
				if loc.DefaultLocale() == "en-US" {
					cancel()
					<-done
					t.Fatal("zero interval must disable polling")
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
{{- if .Computed.enable_trace_final }}
			if interval > 0 {
				var sawRefreshSpan bool
				for _, span := range recorder.Ended() {
					if span.Name() == "refresh_localization" {
						sawRefreshSpan = true
					}
				}
				if !sawRefreshSpan {
					t.Fatalf("expected refresh_localization worker span, got %#v", recorder.Ended())
				}
			}
{{- end }}
		})
	}
}
