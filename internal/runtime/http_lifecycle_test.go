package runtime

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

type pausedHijackWriter struct {
	header  http.Header
	conn    net.Conn
	entered chan struct{}
	resume  <-chan struct{}
}

func (w *pausedHijackWriter) Header() http.Header { return w.header }
func (w *pausedHijackWriter) WriteHeader(int)     {}
func (w *pausedHijackWriter) Write(data []byte) (int, error) {
	return len(data), nil
}
func (w *pausedHijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	close(w.entered)
	<-w.resume
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

type trackedReadCloser struct {
	data          []byte
	readErr       error
	bytesRead     int
	maxRead       int
	zeroReads     int
	finalBytesEOF bool
	closed        bool
}

func (r *trackedReadCloser) Read(p []byte) (int, error) {
	if r.zeroReads > 0 {
		r.zeroReads--
		return 0, nil
	}
	if r.maxRead < len(p) {
		r.maxRead = len(p)
	}
	if len(r.data) == 0 {
		if r.readErr != nil {
			err := r.readErr
			r.readErr = nil
			return 0, err
		}
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	r.bytesRead += n
	if r.finalBytesEOF && len(r.data) == 0 {
		return n, io.EOF
	}
	if r.readErr != nil && len(r.data) == 0 {
		err := r.readErr
		r.readErr = nil
		return n, err
	}
	return n, nil
}

func (r *trackedReadCloser) Close() error {
	r.closed = true
	return nil
}

func (buffer *lockedBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.Buffer.Write(data)
}

func (buffer *lockedBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.Buffer.String()
}

func (buffer *lockedBuffer) Len() int {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.Buffer.Len()
}

func TestValidateLoopbackAddress(t *testing.T) {
	accepted := []string{"127.0.0.1:0", "127.255.255.255:8080", "[::1]:0", "[::1]:8080"}
	for _, address := range accepted {
		got, err := ValidateLoopbackAddress(address)
		if err != nil {
			t.Fatalf("ValidateLoopbackAddress(%q) returned error: %v", address, err)
		}
		if got == "" {
			t.Fatalf("ValidateLoopbackAddress(%q) returned empty address", address)
		}
	}

	rejected := []string{"0.0.0.0:8080", ":8080", "localhost:8080", "8.8.8.8:8080", "[::]:8080", "[::2]:8080", "[2001:db8::1]:8080", "example.com:8080", "127.0.0.1"}
	for _, address := range rejected {
		if _, err := ValidateLoopbackAddress(address); err == nil {
			t.Fatalf("ValidateLoopbackAddress(%q) accepted invalid address", address)
		}
	}
}

func TestServeHTTPServerInvokesListenerCallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	notified := make(chan net.Listener, 1)
	done := make(chan error, 1)
	go func() {
		done <- ServeHTTPServer(ctx, HTTPServerOptions{Address: "127.0.0.1:0", Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), OnListener: func(listener net.Listener) { notified <- listener }})
	}()

	select {
	case listener := <-notified:
		defer listener.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for listener callback")
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown returned %v, want context.Canceled", err)
	}
}

func TestServeHTTPServerPropagatesListenFailure(t *testing.T) {
	err := ServeHTTPServer(context.Background(), HTTPServerOptions{
		Address: "127.0.0.1:0",
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		Listen: func(network, address string) (net.Listener, error) {
			return nil, errors.New("listen failed")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "listen failed") {
		t.Fatalf("error = %v, want listen failure", err)
	}
}

func TestServeHTTPServerRejectsOccupiedPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on ephemeral port: %v", err)
	}
	defer listener.Close()

	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("split listener address: %v", err)
	}
	if err := ServeHTTPServer(context.Background(), HTTPServerOptions{Address: "127.0.0.1:" + port, Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}); err == nil {
		t.Fatal("expected occupied-port error")
	}
}

func TestServeHTTPServerUsesEphemeralListenerAndShutdowns(t *testing.T) {
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- ServeHTTPServer(ctx, HTTPServerOptions{Address: "127.0.0.1:0", Logger: logger})
	}()

	var endpoint string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if logs.Len() > 0 {
			endpoint = extractEndpoint(logs.String())
			if endpoint != "" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if endpoint == "" {
		t.Fatal("expected endpoint to be logged")
	}

	resp, err := http.Get("http://" + endpoint + "/")
	if err != nil {
		t.Fatalf("GET placeholder endpoint: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown returned %v, want context.Canceled", err)
	}
}

func TestServeHTTPServerForcesCloseOfStalledConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	requestStarted := make(chan struct{})
	releaseHandler := make(chan struct{})
	defer close(releaseHandler)
	addrCh := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- ServeHTTPServer(ctx, HTTPServerOptions{
			Address:         "127.0.0.1:0",
			Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
			ShutdownTimeout: 100 * time.Millisecond,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(requestStarted)
				<-releaseHandler
			}),
			OnListener: func(listener net.Listener) {
				addrCh <- listener.Addr().String()
			},
		})
	}()

	addr := ""
	select {
	case addr = <-addrCh:
	case <-time.After(2 * time.Second):
		t.Fatal("listener was not started")
	}
	clientDone := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + addr + "/")
		if err == nil {
			resp.Body.Close()
		}
		clientDone <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled handler was never started")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("ServeHTTPServer() = %v, want shutdown timeout error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeHTTPServer did not force-close the stalled connection")
	}
	<-clientDone
}

// TestServeHTTPServerCancelsInFlightRequestContextOnShutdown is the
// ISSUE-204 regression for the HTTP half of the bug: previously Shutdown
// only stopped accepting new connections and waited for existing ones to go
// idle, but never canceled an in-flight handler's request context, so a
// still-running MCP tool call (and the router lease its context is bound
// to) stayed live past ServeHTTPServer's own return. The handler here
// blocks on its request context exactly like a long-running tool call
// would; it must be canceled once Shutdown's grace period elapses, and
// ServeHTTPServer must still return within that same grace period rather
// than hanging on the still-open connection.
func TestServeHTTPServerCancelsInFlightRequestContextOnShutdown(t *testing.T) {
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const shutdownGrace = 200 * time.Millisecond
	requestStarted := make(chan struct{})
	requestContextCanceled := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-r.Context().Done()
		close(requestContextCanceled)
	})

	done := make(chan error, 1)
	go func() {
		done <- ServeHTTPServer(ctx, HTTPServerOptions{
			Address: "127.0.0.1:0", Logger: logger, Handler: handler, ShutdownTimeout: shutdownGrace,
		})
	}()

	var endpoint string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if logs.Len() > 0 {
			endpoint = extractEndpoint(logs.String())
			if endpoint != "" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if endpoint == "" {
		t.Fatal("expected endpoint to be logged")
	}

	clientErrs := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + endpoint + "/")
		if err == nil {
			resp.Body.Close()
		}
		clientErrs <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("request never reached the handler")
	}

	cancel()

	select {
	case <-requestContextCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler's request context was never canceled by shutdown")
	}

	// The handler never returns on its own within shutdownGrace (it only
	// exits once its context is canceled, which — per the fix under test —
	// happens after Shutdown's own wait gives up), so Shutdown times out
	// waiting for that connection to go idle and ServeHTTPServer surfaces
	// that timeout rather than the outer ctx's cancellation. What matters
	// here is that it returns promptly instead of hanging on the
	// still-open connection, and that the handler was in fact canceled.
	select {
	case err := <-done:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("ServeHTTPServer() = %v, want a non-nil shutdown-timeout error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeHTTPServer did not return within its shutdown grace period")
	}
	<-clientErrs
}

func TestWrapHTTPHandlerAcceptsLoopbackHostAndOrigin(t *testing.T) {
	for _, tc := range []struct {
		name     string
		address  string
		host     string
		origin   string
		wantCode int
	}{
		{name: "ipv4", address: "127.0.0.1:8080", host: "127.0.0.1:8080", wantCode: http.StatusNoContent},
		{name: "ipv6", address: "[::1]:8080", host: "[::1]:8080", wantCode: http.StatusNoContent},
		{name: "ipv4-with-origin", address: "127.0.0.1:8080", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080", wantCode: http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := WrapHTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}), tc.address, slog.New(slog.NewTextHandler(io.Discard, nil)))
			request := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/mcp", nil)
			request.Host = tc.host
			if tc.origin != "" {
				request.Header.Set("Origin", tc.origin)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.wantCode)
			}
		})
	}
}

func TestWrapHTTPHandlerRejectsHostAndOrigin(t *testing.T) {
	handler := WrapHTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)))

	t.Run("host mismatch", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "example.com:8080"
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusMisdirectedRequest {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusMisdirectedRequest)
		}
	})

	t.Run("origin mismatch", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Header.Set("Origin", "http://127.0.0.1:9090")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusForbidden)
		}
	})

	t.Run("duplicate origin", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", strings.NewReader("body"))
		request.Host = "127.0.0.1:8080"
		request.Header["Origin"] = []string{"http://127.0.0.1:8080", "http://127.0.0.1:8080"}
		recorder := httptest.NewRecorder()
		handlerWithLimit := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), 1)
		handlerWithLimit.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusForbidden)
		}
	})

	t.Run("empty origin", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", strings.NewReader("body"))
		request.Host = "127.0.0.1:8080"
		request.Header["Origin"] = []string{""}
		recorder := httptest.NewRecorder()
		handlerWithLimit := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), 1)
		handlerWithLimit.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusForbidden)
		}
	})

	t.Run("forwards ignored", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Header.Set("X-Forwarded-Host", "evil.example")
		request.Header.Set("Forwarded", "for=8.8.8.8")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNoContent)
		}
	})
}

func TestWrapHTTPHandlerLogsSafeMCPIdentity(t *testing.T) {
	var logs bytes.Buffer
	handler := WrapHTTPHandler(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusNoContent)
	}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(&logs, nil)))
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", strings.NewReader(`{"agent_session_handle":"secret-handle","lease_token":"secret-token"}`))
	request.Host = "127.0.0.1:8080"
	request.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "create_issue")
	request.Header.Set("Mcp-Session-Id", "legacy-session")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNoContent)
	}
	output := logs.String()
	for _, expected := range []string{"mcp_protocol_version=2026-07-28", "mcp_method=tools/call", "mcp_tool=create_issue"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("log %q does not contain %q", output, expected)
		}
	}
	for _, secret := range []string{"legacy-session", "secret-handle", "secret-token"} {
		if strings.Contains(output, secret) {
			t.Fatalf("log leaked %q: %q", secret, output)
		}
	}
}

func TestWrapHTTPHandlerRecoversPanics(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	handler := WrapHTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		panic("leaked payload")
	}), "127.0.0.1:8080", logger)

	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
	request.Host = "127.0.0.1:8080"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusInternalServerError)
	}
	if body := recorder.Body.String(); strings.Contains(body, "leaked") || strings.Contains(body, "payload") {
		t.Fatalf("unexpected panic payload in response body: %q", body)
	}
	if !strings.Contains(logs.String(), "http handler panic") {
		t.Fatalf("expected panic to be logged, got %q", logs.String())
	}
}

func TestServeHTTPServerRejectsOversizedBody(t *testing.T) {
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- ServeHTTPServer(ctx, HTTPServerOptions{Address: "127.0.0.1:0", Logger: logger, Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			_, _ = io.ReadAll(request.Body)
			w.WriteHeader(http.StatusNoContent)
		}), MaxRequestBodyBytes: 8})
	}()

	var endpoint string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if logs.Len() > 0 {
			endpoint = extractEndpoint(logs.String())
			if endpoint != "" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if endpoint == "" {
		t.Fatal("expected endpoint to be logged")
	}

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Post("http://"+endpoint+"/mcp", "application/octet-stream", strings.NewReader(strings.Repeat("x", 16)))
	if err != nil {
		t.Fatalf("POST oversized body: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusRequestEntityTooLarge)
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown returned %v, want context.Canceled", err)
	}
}

type generatedBody struct{}

func (generatedBody) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestWrapHTTPHandlerStreamedMCPEnvelopeLimit(t *testing.T) {
	const limit int64 = 6*10*1024*1024 + 64*1024
	for _, tc := range []struct {
		size   int64
		status int
	}{
		{limit, http.StatusNoContent},
		{limit + 1, http.StatusRequestEntityTooLarge},
	} {
		body := &io.LimitedReader{R: generatedBody{}, N: tc.size}
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", body)
		request.ContentLength = -1
		request.TransferEncoding = []string{"chunked"}
		called := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			if n, err := io.Copy(io.Discard, r.Body); err != nil || n != limit {
				t.Fatalf("restored body: %d bytes, err=%v", n, err)
			}
			w.WriteHeader(http.StatusNoContent)
		}), request.Host, slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if body.N != 0 || response.Code != tc.status || called != (tc.size == limit) {
			t.Fatalf("streamed %d bytes: unread=%d status=%d called=%t", tc.size, body.N, response.Code, called)
		}
	}
}

func TestWrapHTTPHandlerPreReadsRequestBody(t *testing.T) {
	const limit = int64(8)

	t.Run("maximum limit", func(t *testing.T) {
		body, err := preReadRequestBody(strings.NewReader("payload"), math.MaxInt64)
		if err != nil || string(body) != "payload" {
			t.Fatalf("body = %q, error = %v", body, err)
		}
	})

	t.Run("exact cap", func(t *testing.T) {
		original := &trackedReadCloser{data: []byte("12345678")}
		handlerCalled := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlerCalled = true
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("handler ReadAll error = %v", err)
			}
			if string(body) != "12345678" {
				t.Fatalf("restored body = %q, want exact payload", body)
			}
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Body = original
		request.ContentLength = limit
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNoContent)
		}
		if !handlerCalled {
			t.Fatal("handler was not called")
		}
		if !original.closed {
			t.Fatal("original body was not closed")
		}
	})

	t.Run("unknown exact cap", func(t *testing.T) {
		original := &trackedReadCloser{data: []byte("12345678")}
		handlerCalled := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlerCalled = true
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("handler ReadAll error = %v", err)
			}
			if string(body) != "12345678" {
				t.Fatalf("restored body = %q, want exact payload", body)
			}
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Body = original
		request.ContentLength = -1
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNoContent)
		}
		if !handlerCalled {
			t.Fatal("handler was not called")
		}
	})

	t.Run("known length over", func(t *testing.T) {
		original := &trackedReadCloser{data: []byte("123456789")}
		handlerCalled := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			handlerCalled = true
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Body = original
		request.ContentLength = 9
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestEntityTooLarge)
		}
		if handlerCalled {
			t.Fatal("handler called for known oversized body")
		}
	})

	t.Run("unknown length one byte over", func(t *testing.T) {
		original := &trackedReadCloser{data: []byte("123456789")}
		handlerCalled := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			handlerCalled = true
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Body = original
		request.ContentLength = -1
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestEntityTooLarge)
		}
		if handlerCalled {
			t.Fatal("handler called for unknown oversized body")
		}
		if original.bytesRead != 9 {
			t.Fatalf("unknown body bytes read = %d, want 9", original.bytesRead)
		}
	})

	t.Run("final read bytes and EOF", func(t *testing.T) {
		original := &trackedReadCloser{data: []byte("12345678"), finalBytesEOF: true}
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("handler ReadAll error = %v", err)
			}
			if string(body) != "12345678" {
				t.Fatalf("restored body = %q, want exact payload", body)
			}
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Body = original
		request.ContentLength = -1
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNoContent)
		}
	})

	t.Run("overflowing final read with EOF", func(t *testing.T) {
		original := &trackedReadCloser{data: []byte("123456789"), finalBytesEOF: true}
		handlerCalled := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			handlerCalled = true
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Body, request.ContentLength = original, -1
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge || handlerCalled || original.bytesRead != 9 {
			t.Fatalf("status=%d, handlerCalled=%v, bytesRead=%d", recorder.Code, handlerCalled, original.bytesRead)
		}
	})

	t.Run("read error", func(t *testing.T) {
		original := &trackedReadCloser{readErr: errors.New("body read failed")}
		handlerCalled := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			handlerCalled = true
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Body = original
		request.ContentLength = -1
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
		}
		if handlerCalled {
			t.Fatal("handler called after body read error")
		}
	})

	t.Run("zero reads and ignored body cannot mutate", func(t *testing.T) {
		original := &trackedReadCloser{data: []byte("123456789"), zeroReads: 2}
		mutated := false
		handler := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mutated = true
			w.WriteHeader(http.StatusNoContent)
		}), "127.0.0.1:8080", slog.New(slog.NewTextHandler(io.Discard, nil)), limit)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
		request.Host = "127.0.0.1:8080"
		request.Body = original
		request.ContentLength = -1
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestEntityTooLarge)
		}
		if mutated {
			t.Fatal("ignored oversized body mutated state")
		}
		if original.bytesRead != 9 {
			t.Fatalf("body bytes read = %d, want detection byte count 9", original.bytesRead)
		}
	})
}

func TestWrapHTTPHandlerRejectsStalledOversizedUpload(t *testing.T) {
	server := httptest.NewUnstartedServer(nil)
	authority := server.Listener.Addr().String()
	server.Config.Handler = WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("handler called for oversized request")
	}), authority, slog.New(slog.NewTextHandler(io.Discard, nil)), 8)
	server.Start()
	defer server.Close()

	conn, err := net.Dial("tcp", authority)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	request := "POST /mcp HTTP/1.1\r\nHost: " + authority + "\r\nTransfer-Encoding: chunked\r\n\r\n9\r\n123456789\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read response before upload finishes: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusRequestEntityTooLarge)
	}
	if _, err := io.ReadAll(response.Body); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("connection remained open after oversized upload: %v", err)
	}
}

func TestServeHTTPServerShutdownWaitsForRejectedConnection(t *testing.T) {
	for _, tc := range []struct {
		name        string
		timeout     time.Duration
		wantTimeout bool
	}{
		{name: "graceful", timeout: 2 * time.Second},
		{name: "deadline", timeout: 50 * time.Millisecond, wantTimeout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			address := make(chan string, 1)
			done := make(chan error, 1)
			go func() {
				done <- ServeHTTPServer(ctx, HTTPServerOptions{
					Address: "127.0.0.1:0", Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
					ShutdownTimeout: tc.timeout, MaxRequestBodyBytes: 8,
					OnListener: func(listener net.Listener) { address <- listener.Addr().String() },
				})
			}()
			addr := <-address
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			request := "POST / HTTP/1.1\r\nHost: " + addr + "\r\nTransfer-Encoding: chunked\r\n\r\n9\r\n123456789\r\n"
			if _, err := io.WriteString(conn, request); err != nil {
				t.Fatal(err)
			}
			response, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413", response.StatusCode)
			}
			cancel()
			if !tc.wantTimeout {
				select {
				case err := <-done:
					t.Fatalf("shutdown returned before rejected connection closed: %v", err)
				case <-time.After(100 * time.Millisecond):
				}
			}
			select {
			case err := <-done:
				if tc.wantTimeout && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("shutdown error = %v, want deadline exceeded", err)
				}
				if !tc.wantTimeout && !errors.Is(err, context.Canceled) {
					t.Fatalf("shutdown error = %v, want canceled", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("shutdown did not finish")
			}
		})
	}
}

func TestRejectedConnectionShutdownDuringHijack(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	tracker := newRejectedConnections()
	tracker.writeTimeout = 50 * time.Millisecond
	resume := make(chan struct{})
	writer := &pausedHijackWriter{header: make(http.Header), conn: conn, entered: make(chan struct{}), resume: resume}
	ctx := context.WithValue(context.Background(), rejectedConnectionsContextKey{}, tracker)
	ctx = context.WithValue(ctx, acceptedConnectionContextKey{}, conn)
	request := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan struct{})
	go func() {
		rejectRequestBody(&statusRecorder{ResponseWriter: writer}, request, http.StatusRequestEntityTooLarge, logger)
		close(done)
	}()
	<-writer.entered
	if err := peer.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	tracker.close(logger)
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("connection not closed during hijack handoff: %v", err)
	}
	peer.Close()
	close(resume)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("rejection handler did not finish")
	}
}

func TestRejectedConnectionWriteDeadline(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	tracker := newRejectedConnections()
	tracker.writeTimeout = 50 * time.Millisecond
	resume := make(chan struct{})
	close(resume)
	writer := &pausedHijackWriter{header: make(http.Header), conn: conn, entered: make(chan struct{}), resume: resume}
	ctx := context.WithValue(context.Background(), rejectedConnectionsContextKey{}, tracker)
	ctx = context.WithValue(ctx, acceptedConnectionContextKey{}, conn)
	request := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan struct{})
	go func() {
		rejectRequestBody(&statusRecorder{ResponseWriter: writer}, request, http.StatusRequestEntityTooLarge, logger)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Error("rejected response write exceeded its deadline")
		peer.Close()
		<-done
	}
}

func TestServeHTTPServerRejectsMalformedRequest(t *testing.T) {
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- ServeHTTPServer(ctx, HTTPServerOptions{Address: "127.0.0.1:0", Logger: logger, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})})
	}()

	var endpoint string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if logs.Len() > 0 {
			endpoint = extractEndpoint(logs.String())
			if endpoint != "" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if endpoint == "" {
		t.Fatal("expected endpoint to be logged")
	}

	conn, err := net.Dial("tcp", endpoint)
	if err != nil {
		t.Fatalf("dial endpoint: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /mcp HTTP/1.1\r\nHost: 127.0.0.1:" + strings.Split(endpoint, ":")[1] + "\r\nBad header\r\n\r\n")); err != nil {
		t.Fatalf("write malformed request: %v", err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read malformed response: %v", err)
	}
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusBadRequest)
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown returned %v, want context.Canceled", err)
	}
}

func extractEndpoint(logs string) string {
	prefix := "endpoint="
	start := strings.Index(logs, prefix)
	if start < 0 {
		return ""
	}
	start += len(prefix)
	end := strings.IndexAny(logs[start:], " \t\n")
	if end < 0 {
		return logs[start:]
	}
	return logs[start : start+end]
}

type fakeControllableResponseWriter struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (w *fakeControllableResponseWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}

func TestStatusRecorderUnwrapAndFlush(t *testing.T) {
	inner := &fakeControllableResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	wrapped := WrapHTTPHandlerWithBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		controller := http.NewResponseController(w)
		if err := controller.SetWriteDeadline(time.Time{}); err != nil {
			t.Fatalf("SetWriteDeadline() error = %v", err)
		}
		if err := controller.Flush(); err != nil {
			t.Fatalf("Flush() error = %v", err)
		}
	}), "127.0.0.1:8080", slog.Default(), 0)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/events", nil)
	req.Host = "127.0.0.1:8080"
	wrapped.ServeHTTP(inner, req)

	if len(inner.deadlines) != 1 || !inner.deadlines[0].IsZero() {
		t.Fatalf("SetWriteDeadline calls = %v, want single zero time", inner.deadlines)
	}
	if !inner.Flushed {
		t.Fatal("expected inner ResponseWriter to be flushed")
	}
	if inner.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", inner.Code, http.StatusOK)
	}
}

func TestServeHTTPServerSignalsServerShutdownDone(t *testing.T) {
	if ch := ServerShutdownDone(nil); ch != nil {
		t.Fatalf("ServerShutdownDone(nil) = %v, want nil", ch)
	}
	if ch := ServerShutdownDone(context.Background()); ch != nil {
		t.Fatalf("ServerShutdownDone(background) = %v, want nil", ch)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	streamStarted := make(chan struct{})
	handlerExited := make(chan struct{})
	addrCh := make(chan string, 1)
	done := make(chan error, 1)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerExited)
		controller := http.NewResponseController(w)
		_ = controller.SetWriteDeadline(time.Time{})
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready\n"))
		_ = controller.Flush()
		close(streamStarted)
		select {
		case <-ServerShutdownDone(r.Context()):
		case <-r.Context().Done():
		}
	})

	go func() {
		done <- ServeHTTPServer(ctx, HTTPServerOptions{
			Address:         "127.0.0.1:0",
			Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
			Handler:         handler,
			ShutdownTimeout: 5 * time.Second,
			OnListener: func(l net.Listener) {
				addrCh <- l.Addr().String()
			},
		})
	}()

	addr := <-addrCh
	resp, err := (&http.Client{}).Get("http://" + addr + "/events")
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer resp.Body.Close()

	buf := make([]byte, 6)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatalf("read stream header: %v", err)
	}
	<-streamStarted

	started := time.Now()
	cancel()
	select {
	case <-handlerExited:
	case <-time.After(1 * time.Second):
		t.Fatal("streaming handler did not exit on ServerShutdownDone")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ServeHTTPServer() = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(started); elapsed >= time.Second {
			t.Fatalf("ServeHTTPServer shutdown took %s, want < 1s", elapsed)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ServeHTTPServer did not shut down promptly")
	}
}
