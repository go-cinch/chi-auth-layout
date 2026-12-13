package server

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/config"
)

type trackingBody struct {
	reader io.Reader
	read   int
	sawEOF bool
}

func (b *trackingBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.read += n
	if err == io.EOF {
		b.sawEOF = true
	}
	return n, err
}

func (b *trackingBody) Close() error { return nil }

func TestDrainRequestBodyPreventsProxyEPIPEOnEarlyReject(t *testing.T) {
	upstream := httptest.NewServer(DrainRequestBody(1<<20)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusForbidden, ErrorResponse{ErrorCode: "HTTP_FORBIDDEN", Msg: "forbidden"})
	})))
	defer upstream.Close()

	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, closeConn := range []bool{true, false} {
		name := "keep-alive"
		if closeConn {
			name = "connection-close"
		}
		t.Run(name, func(t *testing.T) {
			proxy := httputil.NewSingleHostReverseProxy(target)
			proxy.Transport = &http.Transport{DisableKeepAlives: closeConn}
			frontend := httptest.NewServer(proxy)
			defer frontend.Close()

			payload := bytes.Repeat([]byte("a"), 400<<10)
			for range 5 {
				req, err := http.NewRequest(http.MethodPatch, frontend.URL+"/metadata", bytes.NewReader(payload))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("proxy request failed: %v", err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusForbidden {
					t.Fatalf("status = %d, want 403", resp.StatusCode)
				}
			}
		})
	}
}

func TestDrainRequestBodySkipsOversizedAndExpectContinue(t *testing.T) {
	handler := DrainRequestBody(64)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))

	oversized := &trackingBody{reader: bytes.NewReader(bytes.Repeat([]byte("x"), 128))}
	req := httptest.NewRequest(http.MethodPatch, "/metadata", oversized)
	req.ContentLength = 128
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if oversized.read != 0 {
		t.Fatalf("oversized body read = %d, want 0", oversized.read)
	}

	expect := &trackingBody{reader: strings.NewReader("hello")}
	req = httptest.NewRequest(http.MethodPatch, "/metadata", expect)
	req.ContentLength = 5
	req.Header.Set("Expect", "100-continue")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if expect.read != 0 {
		t.Fatalf("expect-continue body read = %d, want 0", expect.read)
	}

	within := &trackingBody{reader: strings.NewReader("hello")}
	req = httptest.NewRequest(http.MethodPatch, "/metadata", within)
	req.ContentLength = 5
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if within.read != 5 || !within.sawEOF {
		t.Fatalf("within-limit body read = %d, sawEOF = %v, want 5/true", within.read, within.sawEOF)
	}

	exact := &trackingBody{reader: bytes.NewReader(bytes.Repeat([]byte("z"), 64))}
	req = httptest.NewRequest(http.MethodPatch, "/metadata", exact)
	req.ContentLength = 64
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if exact.read != 64 || !exact.sawEOF {
		t.Fatalf("exact-limit body read = %d, sawEOF = %v, want 64/true", exact.read, exact.sawEOF)
	}
}

func TestMaxDrainBodyBytes(t *testing.T) {
	limits := config.DefaultHTTPBodyLimits()
	if got := maxDrainBodyBytes(limits); got != int64(limits.Dictionary) {
		t.Fatalf("maxDrainBodyBytes = %d, want %d", got, limits.Dictionary)
	}
}

func TestDrainRequestBodyDoesNotHangOnStalledOrOversizedChunkedClient(t *testing.T) {
	prevTimeout := drainBodyTimeout
	drainBodyTimeout = 50 * time.Millisecond
	t.Cleanup(func() { drainBodyTimeout = prevTimeout })

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{
			name: "stalled content-length",
			raw:  "POST /reject HTTP/1.1\r\nHost: localhost\r\nContent-Length: 10\r\n\r\n",
		},
		{
			name: "oversized incomplete chunked",
			raw:  "POST /reject HTTP/1.1\r\nHost: localhost\r\nTransfer-Encoding: chunked\r\n\r\n50\r\n" + strings.Repeat("a", 80) + "\r\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(DrainRequestBody(64)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				WriteJSON(w, http.StatusForbidden, ErrorResponse{ErrorCode: "HTTP_FORBIDDEN", Msg: "forbidden"})
			})))
			closed := make(chan struct{})
			go func() {
				<-closed
			}()

			addr := strings.TrimPrefix(srv.URL, "http://")
			conn, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				srv.Close()
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				srv.Close()
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, tc.raw); err != nil {
				srv.Close()
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				srv.Close()
				t.Fatalf("server hung or failed to respond: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				srv.Close()
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
			closeDone := make(chan struct{})
			go func() {
				srv.Close()
				close(closeDone)
			}()
			select {
			case <-closeDone:
				close(closed)
			case <-time.After(2 * time.Second):
				t.Fatal("server.Close hung: handler goroutine blocked in post-handler discard")
			}
		})
	}
}
