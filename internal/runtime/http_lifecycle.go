package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type serverShutdownContextKey struct{}
type rejectedConnectionsContextKey struct{}
type acceptedConnectionContextKey struct{}

type rejectedConnections struct {
	mu           sync.Mutex
	pending      int
	idle         chan struct{}
	force        chan struct{}
	forced       bool
	conns        map[net.Conn]struct{}
	writeTimeout time.Duration
}

func newRejectedConnections() *rejectedConnections {
	return &rejectedConnections{
		force: make(chan struct{}), conns: make(map[net.Conn]struct{}),
		writeTimeout: defaultHTTPWriteTimeout,
	}
}

func (r *rejectedConnections) begin(conn net.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forced {
		return false
	}
	if r.pending == 0 {
		r.idle = make(chan struct{})
	}
	r.pending++
	r.conns[conn] = struct{}{}
	return true
}

func (r *rejectedConnections) end(conn net.Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.conns, conn)
	r.pending--
	if r.pending == 0 {
		close(r.idle)
	}
}

func (r *rejectedConnections) wait(ctx context.Context) error {
	r.mu.Lock()
	if r.pending == 0 {
		r.mu.Unlock()
		return nil
	}
	idle := r.idle
	r.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *rejectedConnections) close(logger *slog.Logger) {
	r.mu.Lock()
	if r.forced {
		r.mu.Unlock()
		return
	}
	r.forced = true
	close(r.force)
	conns := make([]net.Conn, 0, len(r.conns))
	for conn := range r.conns {
		conns = append(conns, conn)
	}
	r.mu.Unlock()
	for _, conn := range conns {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			logger.Warn("failed to force-close rejected HTTP connection", "error", err)
		}
	}
}

// ServerShutdownDone returns a channel that closes as soon as ServeHTTPServer
// initiates graceful shutdown, or nil when ctx did not originate from
// ServeHTTPServer. Long-lived streaming handlers (such as SSE) select on both
// ctx.Done() and ServerShutdownDone(ctx) so they return promptly instead of
// blocking http.Server.Shutdown until ShutdownTimeout expires.
func ServerShutdownDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	ch, _ := ctx.Value(serverShutdownContextKey{}).(<-chan struct{})
	return ch
}

var (
	errInvalidRequestHost  = errors.New("invalid request host")
	errMisdirectedRequest  = errors.New("misdirected request")
	errOriginMismatch      = errors.New("origin mismatch")
	errRequestBodyTooLarge = errors.New("request body too large")
)

const (
	defaultHTTPReadHeaderTimeout = 10 * time.Second
	defaultHTTPReadTimeout       = 30 * time.Second
	defaultHTTPWriteTimeout      = 30 * time.Second
	defaultHTTPIdleTimeout       = 60 * time.Second
	defaultHTTPMaxHeaderBytes    = 8 << 10
	defaultHTTPMaxBodyBytes      = 1 << 20
	defaultHTTPShutdownTimeout   = 5 * time.Second
)

// HTTPServerOptions configures the loopback-only HTTP lifecycle.
type HTTPServerOptions struct {
	Address             string
	Logger              *slog.Logger
	Handler             http.Handler
	ShutdownTimeout     time.Duration
	ReadHeaderTimeout   time.Duration
	ReadTimeout         time.Duration
	WriteTimeout        time.Duration
	IdleTimeout         time.Duration
	MaxHeaderBytes      int
	MaxRequestBodyBytes int64
	OnListener          func(net.Listener)
	Listen              func(network, address string) (net.Listener, error)
}

type statusRecorder struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(statusCode int) {
	if r.wroteHeader {
		return
	}
	r.statusCode = statusCode
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(statusCode)
}

func (r *statusRecorder) Write(data []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(data)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *statusRecorder) Flush() {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(r.ResponseWriter).Flush()
}

// WrapHTTPHandler hardens a local HTTP handler by validating the request host
// and origin against the configured loopback endpoint before the next handler
// runs, and by recovering panics to return a 500 without leaking payloads.
func WrapHTTPHandler(handler http.Handler, authority string, logger *slog.Logger) http.Handler {
	return wrapHTTPHandler(handler, authority, logger, 0)
}

// WrapHTTPHandlerWithBodyLimit hardens a local HTTP handler and applies a
// request-body size limit before the next handler runs.
func WrapHTTPHandlerWithBodyLimit(handler http.Handler, authority string, logger *slog.Logger, maxRequestBodyBytes int64) http.Handler {
	return wrapHTTPHandler(handler, authority, logger, maxRequestBodyBytes)
}

func wrapHTTPHandler(handler http.Handler, authority string, logger *slog.Logger, maxRequestBodyBytes int64) http.Handler {
	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		})
	}
	if logger == nil {
		logger = slog.Default()
	}
	canonicalAuthority, authorityErr := normalizeLoopbackAuthority(authority)
	var allowedAuthority parsedAuthority
	authorityValid := false
	if authorityErr == nil {
		allowedAuthority, authorityErr = parseAuthority(canonicalAuthority)
		authorityValid = authorityErr == nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		startedAt := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, statusCode: http.StatusOK}
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Error("http handler panic", "error", recovered)
				if !recorder.wroteHeader {
					recorder.WriteHeader(http.StatusInternalServerError)
				}
				if recorder.statusCode == http.StatusOK {
					recorder.statusCode = http.StatusInternalServerError
				}
			}
			method, protocolVersion, mcpMethod, toolName := "", "", "", ""
			if request != nil {
				method = request.Method
				protocolVersion = strings.TrimSpace(request.Header.Get("Mcp-Protocol-Version"))
				mcpMethod = strings.TrimSpace(request.Header.Get("Mcp-Method"))
				toolName = strings.TrimSpace(request.Header.Get("Mcp-Name"))
			}
			attrs := []any{"method", method, "path", requestPath(request), "status", recorder.statusCode, "duration", time.Since(startedAt)}
			if protocolVersion != "" {
				attrs = append(attrs, "mcp_protocol_version", protocolVersion)
			}
			if mcpMethod != "" {
				attrs = append(attrs, "mcp_method", mcpMethod)
			}
			if toolName != "" {
				attrs = append(attrs, "mcp_tool", toolName)
			}
			logger.Info("http request completed", attrs...)
		}()

		if err := validateParsedRequest(request, canonicalAuthority, allowedAuthority, authorityValid); err != nil {
			switch {
			case errors.Is(err, errInvalidRequestHost):
				http.Error(recorder, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			case errors.Is(err, errMisdirectedRequest):
				http.Error(recorder, http.StatusText(http.StatusMisdirectedRequest), http.StatusMisdirectedRequest)
			case errors.Is(err, errOriginMismatch):
				http.Error(recorder, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			default:
				http.Error(recorder, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			}
			return
		}
		if maxRequestBodyBytes > 0 {
			if request != nil && request.Body != nil && request.Body != http.NoBody {
				if request.ContentLength > maxRequestBodyBytes {
					rejectRequestBody(recorder, request, http.StatusRequestEntityTooLarge, logger)
					return
				}
				originalBody := request.Body
				body, err := preReadRequestBody(originalBody, maxRequestBodyBytes)
				if errors.Is(err, errRequestBodyTooLarge) {
					rejectRequestBody(recorder, request, http.StatusRequestEntityTooLarge, logger)
					return
				}
				if err != nil {
					rejectRequestBody(recorder, request, http.StatusBadRequest, logger)
					return
				}
				if err := originalBody.Close(); err != nil {
					http.Error(recorder, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
					return
				}
				request.Body = io.NopCloser(bytes.NewReader(body))
			}
		}
		handler.ServeHTTP(recorder, request)
	})
}

func rejectRequestBody(recorder *statusRecorder, request *http.Request, status int, logger *slog.Logger) {
	tracker, _ := request.Context().Value(rejectedConnectionsContextKey{}).(*rejectedConnections)
	writeTimeout := defaultHTTPWriteTimeout
	if tracker != nil {
		// Register before hijacking removes the connection from net/http's shutdown tracking.
		trackedConn, ok := request.Context().Value(acceptedConnectionContextKey{}).(net.Conn)
		if !ok {
			logger.Error("rejected HTTP request has no tracked connection")
			http.Error(recorder, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if !tracker.begin(trackedConn) {
			recorder.Header().Set("Connection", "close")
			http.Error(recorder, http.StatusText(status), status)
			return
		}
		defer tracker.end(trackedConn)
		writeTimeout = tracker.writeTimeout
	}
	// A normal HTTP/1 response drains the remaining request body after the handler returns.
	conn, writer, err := http.NewResponseController(recorder).Hijack()
	if err != nil {
		if !errors.Is(err, http.ErrNotSupported) {
			logger.Warn("failed to detach rejected HTTP request", "error", err)
		}
		recorder.Header().Set("Connection", "close")
		http.Error(recorder, http.StatusText(status), status)
		return
	}
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			logger.Warn("failed to close rejected HTTP connection", "error", err)
		}
	}()
	recorder.statusCode = status
	recorder.wroteHeader = true
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		logger.Warn("failed to set rejected HTTP response deadline", "error", err)
		return
	}
	message := http.StatusText(status) + "\n"
	header := recorder.Header().Clone()
	header.Set("Content-Type", "text/plain; charset=utf-8")
	header.Set("X-Content-Type-Options", "nosniff")
	response := &http.Response{
		StatusCode: status, ProtoMajor: 1, ProtoMinor: 1,
		Header: header, Body: io.NopCloser(strings.NewReader(message)),
		ContentLength: int64(len(message)), Close: true,
	}
	if err := response.Write(writer); err != nil {
		logger.Warn("failed to write rejected HTTP response", "error", err)
	} else if err := writer.Flush(); err != nil {
		logger.Warn("failed to flush rejected HTTP response", "error", err)
	} else if halfCloser, ok := conn.(interface{ CloseWrite() error }); ok {
		if err := halfCloser.CloseWrite(); err != nil {
			logger.Warn("failed to half-close rejected HTTP connection", "error", err)
		} else {
			// Match net/http's bounded delay so clients can receive the 413 before a TCP reset.
			if tracker == nil {
				time.Sleep(500 * time.Millisecond)
			} else {
				timer := time.NewTimer(500 * time.Millisecond)
				select {
				case <-timer.C:
				case <-tracker.force:
				}
				timer.Stop()
			}
		}
	}
}

func requestPath(request *http.Request) string {
	if request == nil {
		return ""
	}
	if request.URL != nil && request.URL.Path != "" {
		return request.URL.Path
	}
	return "/"
}

func preReadRequestBody(body io.Reader, limit int64) ([]byte, error) {
	if body == nil || limit <= 0 {
		return nil, nil
	}

	var buffered bytes.Buffer
	remaining := limit
	zeroReads := 0
	data := make([]byte, 32*1024)
	for {
		readSize := 32 * 1024
		if remaining < int64(readSize) {
			readSize = int(remaining) + 1
		}
		n, err := body.Read(data[:readSize])
		if n < 0 || n > readSize {
			return nil, io.ErrNoProgress
		}
		if n > 0 {
			zeroReads = 0
			if int64(n) > remaining {
				return nil, errRequestBodyTooLarge
			}
			_, _ = buffered.Write(data[:n])
			remaining -= int64(n)
		} else if err == nil {
			zeroReads++
			if zeroReads >= 100 {
				return nil, io.ErrNoProgress
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return buffered.Bytes(), nil
			}
			return nil, err
		}
	}
}

func validateRequest(request *http.Request, authority string) error {
	if request == nil {
		return errInvalidRequestHost
	}
	if authority == "" {
		return errInvalidRequestHost
	}
	canonicalAuthority, err := normalizeLoopbackAuthority(authority)
	if err != nil {
		return errInvalidRequestHost
	}
	allowedAuthority, err := parseAuthority(canonicalAuthority)
	if err != nil {
		return errInvalidRequestHost
	}
	return validateParsedRequest(request, canonicalAuthority, allowedAuthority, true)
}

func validateParsedRequest(request *http.Request, canonicalAuthority string, allowedAuthority parsedAuthority, authorityValid bool) error {
	if request == nil || !authorityValid || canonicalAuthority == "" {
		return errInvalidRequestHost
	}
	requestHost := strings.TrimSpace(request.Host)
	if requestHost == "" && request.URL != nil {
		requestHost = strings.TrimSpace(request.URL.Host)
	}
	if requestHost == "" {
		return errInvalidRequestHost
	}
	requestAuthority, err := parseAuthority(requestHost)
	if err != nil {
		return errInvalidRequestHost
	}
	if requestAuthority.host != allowedAuthority.host || requestAuthority.port != allowedAuthority.port {
		return errMisdirectedRequest
	}
	var origins []string
	for name, values := range request.Header {
		if strings.EqualFold(name, "Origin") {
			origins = append(origins, values...)
		}
	}
	if len(origins) == 0 {
		return nil
	}
	if len(origins) != 1 {
		return errOriginMismatch
	}
	origin := strings.TrimSpace(origins[0])
	if origin == "" {
		return errOriginMismatch
	}
	scheme := "http"
	if request.TLS != nil {
		scheme = "https"
	}
	expectedOrigin := scheme + "://" + canonicalAuthority
	if origin != expectedOrigin {
		return errOriginMismatch
	}
	return nil
}

type parsedAuthority struct {
	host string
	port string
}

func parseAuthority(value string) (parsedAuthority, error) {
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		return parsedAuthority{}, err
	}
	if host == "" || port == "" {
		return parsedAuthority{}, errInvalidRequestHost
	}
	ip := net.ParseIP(host)
	if ip != nil {
		return parsedAuthority{host: ip.String(), port: port}, nil
	}
	return parsedAuthority{host: strings.ToLower(host), port: port}, nil
}

func normalizeLoopbackAuthority(value string) (string, error) {
	canonical, err := ValidateLoopbackAddress(value)
	if err != nil {
		return "", err
	}
	return canonical, nil
}

// ServeHTTPServer starts a loopback-only HTTP listener and blocks until the
// context is canceled or the server stops.
func ServeHTTPServer(ctx context.Context, options HTTPServerOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Handler == nil {
		options.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		})
	}
	if options.ShutdownTimeout <= 0 {
		options.ShutdownTimeout = defaultHTTPShutdownTimeout
	}
	if options.ReadHeaderTimeout <= 0 {
		options.ReadHeaderTimeout = defaultHTTPReadHeaderTimeout
	}
	if options.ReadTimeout <= 0 {
		options.ReadTimeout = defaultHTTPReadTimeout
	}
	if options.WriteTimeout <= 0 {
		options.WriteTimeout = defaultHTTPWriteTimeout
	}
	if options.IdleTimeout <= 0 {
		options.IdleTimeout = defaultHTTPIdleTimeout
	}
	if options.MaxHeaderBytes <= 0 {
		options.MaxHeaderBytes = defaultHTTPMaxHeaderBytes
	}
	if options.MaxRequestBodyBytes <= 0 {
		options.MaxRequestBodyBytes = defaultHTTPMaxBodyBytes
	}

	address, err := ValidateLoopbackAddress(options.Address)
	if err != nil {
		return err
	}

	listen := options.Listen
	if listen == nil {
		listen = net.Listen
	}
	listener, err := listen("tcp", address)
	if err != nil {
		return err
	}
	if options.OnListener != nil {
		options.OnListener(listener)
	}
	options.Logger.Info("http server listening", "endpoint", listener.Addr().String())

	// baseCtx is the parent of every request context this server hands to
	// handlers (via BaseContext, and per-request from there). It is
	// canceled once Shutdown returns below — whether because every
	// connection went idle or because its grace period elapsed — so a
	// handler still in flight (and the router lease its context is bound
	// to) unwinds promptly instead of staying blocked past this function's
	// return, which previously left the caller's own shutdown wait (e.g.
	// router.Close's activeCount drain) to time out separately.
	baseCtx, cancelBaseCtx := context.WithCancel(context.Background())
	defer cancelBaseCtx()

	shutdownCh := make(chan struct{})
	closeShutdown := sync.OnceFunc(func() { close(shutdownCh) })
	handlerBaseCtx := context.WithValue(baseCtx, serverShutdownContextKey{}, (<-chan struct{})(shutdownCh))
	rejections := newRejectedConnections()
	rejections.writeTimeout = options.WriteTimeout
	defer rejections.close(options.Logger)
	handlerBaseCtx = context.WithValue(handlerBaseCtx, rejectedConnectionsContextKey{}, rejections)

	hardeningHandler := WrapHTTPHandlerWithBodyLimit(options.Handler, listener.Addr().String(), options.Logger, options.MaxRequestBodyBytes)
	server := &http.Server{
		Handler:           hardeningHandler,
		ReadHeaderTimeout: options.ReadHeaderTimeout,
		ReadTimeout:       options.ReadTimeout,
		WriteTimeout:      options.WriteTimeout,
		IdleTimeout:       options.IdleTimeout,
		MaxHeaderBytes:    options.MaxHeaderBytes,
		BaseContext:       func(net.Listener) context.Context { return handlerBaseCtx },
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, acceptedConnectionContextKey{}, conn)
		},
	}
	server.RegisterOnShutdown(closeShutdown)
	serveErrs := make(chan error, 1)
	go func() {
		serveErrs <- server.Serve(listener)
	}()

	select {
	case err := <-serveErrs:
		closeShutdown()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		closeShutdown()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), options.ShutdownTimeout)
		defer cancel()
		shutdownErr := server.Shutdown(shutdownCtx)
		cancelBaseCtx()
		var closeErr error
		if shutdownErr == nil {
			shutdownErr = rejections.wait(shutdownCtx)
		}
		if shutdownErr != nil && !errors.Is(shutdownErr, http.ErrServerClosed) {
			rejections.close(options.Logger)
			closeErr = server.Close()
		}
		if err := <-serveErrs; err != nil && !errors.Is(err, http.ErrServerClosed) {
			if shutdownErr != nil {
				shutdownErr = errors.Join(shutdownErr, err)
			} else {
				shutdownErr = err
			}
		}
		if closeErr != nil {
			shutdownErr = errors.Join(shutdownErr, closeErr)
		}
		if shutdownErr != nil && !errors.Is(shutdownErr, http.ErrServerClosed) {
			return shutdownErr
		}
		return ctx.Err()
	}
}

// ValidateLoopbackAddress parses and validates a literal loopback bind address.
// IPv4 127/8 and IPv6 ::1 are accepted; hostnames and other addresses are rejected.
func ValidateLoopbackAddress(address string) (string, error) {
	if strings.TrimSpace(address) == "" {
		return "", errors.New("http address is required")
	}
	if !strings.Contains(address, ":") {
		return "", fmt.Errorf("invalid http address %q", address)
	}

	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("invalid http address %q: %w", address, err)
	}
	if host == "" {
		return "", fmt.Errorf("invalid http address %q: empty host", address)
	}
	if port == "" {
		return "", fmt.Errorf("invalid http address %q: empty port", address)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 0 || portNum > 65535 {
		return "", fmt.Errorf("invalid http address %q: invalid port %q", address, port)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "", fmt.Errorf("invalid http address %q: hostnames are not supported", address)
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0x7f {
			return net.JoinHostPort(ip.String(), port), nil
		}
		return "", fmt.Errorf("invalid http address %q: only 127/8 is allowed", address)
	}
	if ip.Equal(net.ParseIP("::1")) {
		return net.JoinHostPort("::1", port), nil
	}
	return "", fmt.Errorf("invalid http address %q: only ::1 is allowed", address)
}
