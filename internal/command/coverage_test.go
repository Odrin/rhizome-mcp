package command

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	cliadapter "rhizome-mcp/internal/adapters/cli"
	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/compose"
	"rhizome-mcp/internal/config"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/projectconfig"
)

type testBoardServeService struct{}

func TestGlobalOptionScansRespectTerminator(t *testing.T) {
	args := []string{"serve", "--", "--project-root", "x", "--data-root", "y"}
	remaining, dataRoot, err := extractDataRootOption(args)
	if err != nil || dataRoot != "" || !reflect.DeepEqual(remaining, args) {
		t.Fatalf("data-root: %v, %q, %v", remaining, dataRoot, err)
	}
	remaining, projectRoot, err := extractServeProjectRootOption(args)
	if err != nil || projectRoot != "" || !reflect.DeepEqual(remaining, args) {
		t.Fatalf("project-root: %v, %q, %v", remaining, projectRoot, err)
	}
	var stdout, stderr bytes.Buffer
	err = testProcess.runCLI(context.Background(), &config.Config{}, &stdout, &stderr, []string{"unknown", "--", "--version"}, t.TempDir(), projectconfig.PathInputs{})
	if err == nil || cliadapter.ExitCodeFor(err) != cliadapter.ExitUsage || stdout.Len() != 0 {
		t.Fatalf("terminator version scan: stdout=%q err=%v", stdout.String(), err)
	}
	args = []string{"project", "import", "--input", "--data-root", "--dry-run"}
	remaining, dataRoot, err = extractDataRootOption(args)
	if err != nil || dataRoot != "" || !reflect.DeepEqual(remaining, args) {
		t.Fatalf("flag value mistaken for data-root: %v, %q, %v", remaining, dataRoot, err)
	}
	stdout.Reset()
	stderr.Reset()
	err = testProcess.runCLI(context.Background(), &config.Config{}, &stdout, &stderr, []string{"unknown", "--input", "--version"}, t.TempDir(), projectconfig.PathInputs{})
	if err == nil || stdout.Len() != 0 {
		t.Fatalf("flag value mistaken for version: stdout=%q err=%v", stdout.String(), err)
	}
}

func TestProjectCommandUsageErrorsBeforeOpeningProject(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"project", "import"},
		{"project", "export", "--unknown"},
		{"backup"},
		{"issue", "list", "--format", "invalid"},
		{"--data-root", "/dev/null", "issue", "list", "--sort", "invalid"},
		{"issue", "list", "--limit", "-1"},
		{"issue", "list", "--cursor", "!"},
		{"search", "probe", "--cursor", "!"},
		{"maintenance", "release-attempt", "not-an-id"},
		{"board", "--serve", "--output", "board.html"},
		{"serve", "--http-address", "not-an-address"},
		{"serve", "--project-root", "/dev/null", "--profile", "invalid"},
	} {
		var stdout, stderr bytes.Buffer
		err := testProcess.runCLI(context.Background(), &config.Config{}, &stdout, &stderr, args, dir, projectconfig.PathInputs{})
		if got := cliadapter.ExitCodeFor(err); got != cliadapter.ExitUsage {
			t.Errorf("%v: exit=%d, err=%v", args, got, err)
		}
	}
}

func TestSignalShutdownAndCleanupErrors(t *testing.T) {
	if os.Getenv("RHIZOME_TEST_SIGNAL_CHILD") == "1" {
		dir := os.Getenv("RHIZOME_TEST_SIGNAL_DIR")
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		t.Setenv("RHIZOME_PROJECT_ROOT", "")
		t.Setenv("RHIZOME_LOG_LEVEL", "info")
		t.Setenv("RHIZOME_TOOL_PROFILE", "full")
		t.Setenv("RHIZOME_TOOLSETS", "")
		t.Setenv("RHIZOME_CONTENT_MODE", "")
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
		os.Args = []string{"rhizome-mcp", "serve", "--http-address", "127.0.0.1:0"}
		if os.Getenv("RHIZOME_TEST_SIGNAL_STDIO") == "1" {
			os.Args = []string{"rhizome-mcp", "serve"}
		}
		Run("dev", "none", "unknown", nil)
		return
	}
	if cancellationOnly(errors.Join(context.Canceled, errors.New("cleanup failed"))) {
		t.Fatal("cancellation suppressed an independent cleanup failure")
	}
	if !cancellationOnly(errors.Join(context.Canceled, fmt.Errorf("wrapped: %w", context.Canceled))) {
		t.Fatal("pure cancellation was not recognized")
	}
	if goruntime.GOOS == "windows" {
		t.Skip("process signals are not supported on Windows")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		signal os.Signal
	}{{"interrupt", os.Interrupt}, {"terminate", syscall.SIGTERM}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(executable, "-test.run=^TestSignalShutdownAndCleanupErrors$")
			cmd.Env = append(os.Environ(), "RHIZOME_TEST_SIGNAL_CHILD=1", "RHIZOME_TEST_SIGNAL_DIR="+dir)
			cmd.Stdout = io.Discard
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			wait := make(chan error, 1)
			go func() { wait <- cmd.Wait() }()
			reaped := false
			t.Cleanup(func() {
				if !reaped {
					select {
					case <-wait:
						return
					default:
					}
					_ = cmd.Process.Kill()
					<-wait
				}
			})
			ready := make(chan struct{})
			stderrOutput := &captureWriter{}
			go func() {
				scanner := bufio.NewScanner(stderr)
				for scanner.Scan() {
					_, _ = fmt.Fprintln(stderrOutput, scanner.Text())
					if strings.Contains(scanner.Text(), "http server listening") {
						close(ready)
						return
					}
				}
			}()
			select {
			case <-ready:
			case err := <-wait:
				reaped = true
				t.Fatalf("server exited before readiness: %v; stderr: %s", err, stderrOutput.String())
			case <-time.After(15 * time.Second):
				t.Fatal("server did not become ready")
			}
			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-wait:
				reaped = true
				if err != nil {
					t.Fatalf("signal shutdown: %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("server did not exit")
			}
		})
	}
}

func TestStdioSignalShutdown(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("process signals are not supported on Windows")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cmd := exec.Command(executable, "-test.run=^TestSignalShutdownAndCleanupErrors$")
	cmd.Env = append(os.Environ(), "RHIZOME_TEST_SIGNAL_CHILD=1", "RHIZOME_TEST_SIGNAL_STDIO=1", "RHIZOME_TEST_SIGNAL_DIR="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &captureWriter{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			_ = cmd.Process.Kill()
			<-wait
		}
	})
	if _, err := fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"test"}}}`); err != nil {
		t.Fatal(err)
	}
	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			ready <- scanner.Text()
		} else {
			ready <- ""
		}
	}()
	select {
	case line := <-ready:
		if !strings.Contains(line, `"result"`) {
			t.Fatalf("initialization failed: %s; stderr: %s", line, stderr.String())
		}
	case err := <-wait:
		reaped = true
		t.Fatalf("server exited before readiness: %v; stderr: %s", err, stderr.String())
	case <-time.After(15 * time.Second):
		t.Fatal("stdio server did not become ready")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-wait:
		reaped = true
		if err != nil {
			t.Fatalf("stdio signal shutdown: %v; stderr: %s", err, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("stdio server did not exit")
	}
}

func (testBoardServeService) GetBoard(context.Context) (domain.BoardResult, error) {
	return domain.BoardResult{}, nil
}

func (testBoardServeService) GetIssueDetail(context.Context, string) (domain.IssueDetail, error) {
	return domain.IssueDetail{}, nil
}

func (testBoardServeService) Search(context.Context, domain.SearchInput) (domain.SearchPage, error) {
	return domain.SearchPage{}, nil
}

type captureWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	ch   chan string
	once sync.Once
}

func (writer *captureWriter) Write(p []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	n, err := writer.buf.Write(p)
	if writer.ch != nil {
		writer.once.Do(func() {
			writer.ch <- writer.buf.String()
		})
	}
	return n, err
}

func (writer *captureWriter) String() string {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.buf.String()
}

func TestBoardServeServiceReportsMissingDependencies(t *testing.T) {
	service := boardServeService{}

	if _, err := service.GetBoard(context.Background()); err == nil || !strings.Contains(err.Error(), "board service is not configured") {
		t.Fatalf("GetBoard() error = %v, want missing board service", err)
	}
	if _, err := service.GetIssueDetail(context.Background(), "ISSUE-1"); err == nil || !strings.Contains(err.Error(), "issue detail service is not configured") {
		t.Fatalf("GetIssueDetail() error = %v, want missing issue detail service", err)
	}
	if _, err := service.Search(context.Background(), domain.SearchInput{}); err == nil || !strings.Contains(err.Error(), "search service is not configured") {
		t.Fatalf("Search() error = %v, want missing search service", err)
	}
	if _, err := service.ListIssues(context.Background(), domain.ListIssuesInput{}); err == nil || !strings.Contains(err.Error(), "issue service is not configured") {
		t.Fatalf("ListIssues() error = %v, want missing issue service", err)
	}
	if _, err := service.GetIssue(context.Background(), "ISSUE-1"); err == nil || !strings.Contains(err.Error(), "issue service is not configured") {
		t.Fatalf("GetIssue() error = %v, want missing issue service", err)
	}
	if _, err := service.GetIssueProjection(context.Background(), "ISSUE-1"); err == nil || !strings.Contains(err.Error(), "issue service is not configured") {
		t.Fatalf("GetIssueProjection() error = %v, want missing issue service", err)
	}
	if _, err := service.GetIssueGraph(context.Background(), domain.GetIssueGraphInput{}); err == nil || !strings.Contains(err.Error(), "graph service is not configured") {
		t.Fatalf("GetIssueGraph() error = %v, want missing graph service", err)
	}
	if _, err := service.GetPlanningGraph(context.Background(), domain.GetPlanningGraphInput{}); err == nil || !strings.Contains(err.Error(), "graph service is not configured") {
		t.Fatalf("GetPlanningGraph() error = %v, want missing graph service", err)
	}
}

func TestRunBoardServeStartsLoopbackServerAndStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stdout := &captureWriter{ch: make(chan string, 1)}
	errCh := make(chan error, 1)
	go func() {
		errCh <- runBoardServe(ctx, &config.Config{HTTPAddress: "127.0.0.1:0"}, stdout, testBoardServeService{})
	}()

	var listenerURL string
	select {
	case listenerURL = <-stdout.ch:
		listenerURL = strings.TrimSpace(listenerURL)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for listener URL")
	}
	if !strings.HasPrefix(listenerURL, "http://") {
		t.Fatalf("listener URL = %q, want loopback URL", listenerURL)
	}

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get(listenerURL)
	if err != nil {
		t.Fatalf("GET %s: %v", listenerURL, err)
	}
	_, copyErr := io.Copy(io.Discard, resp.Body)
	closeErr := resp.Body.Close()
	if copyErr != nil {
		t.Fatalf("read %s body: %v", listenerURL, copyErr)
	}
	if closeErr != nil {
		t.Fatalf("close %s body: %v", listenerURL, closeErr)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want %d", listenerURL, resp.StatusCode, http.StatusOK)
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runBoardServe() error = %v, want %v", err, context.Canceled)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server shutdown")
	}
}

func TestNewHTTPHandlerRejectsNilRouterAndRoutesMCPPaths(t *testing.T) {
	if _, err := testProcess.newHTTPHandler(&config.Config{ServerName: "test", Version: "v1"}, nil); err == nil || !strings.Contains(err.Error(), "project router is required") {
		t.Fatalf("process{}.newHTTPHandler(nil router) error = %v, want required-router error", err)
	}

	router := compose.NewRouter(filepath.Join(t.TempDir(), "data"), clock.RealClock{}, sqlite.Options{}, nil)
	handler, err := testProcess.newHTTPHandler(&config.Config{ServerName: "test", Version: "v1"}, router)
	if err != nil {
		t.Fatalf("newHTTPHandler(router) error = %v", err)
	}

	for _, path := range []string{"/mcp", "/mcp/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code == http.StatusNotFound {
			t.Fatalf("handler for %s returned 404, want routed handler", path)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/not-mcp", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("handler for /not-mcp status = %d, want 404", rr.Code)
	}
}

func TestRunServeHTTPRejectsNilRouter(t *testing.T) {
	err := testProcess.runServeHTTP(context.Background(), &config.Config{HTTPAddress: "127.0.0.1:0"}, io.Discard, nil)
	if err == nil || !strings.Contains(err.Error(), "project router is required") {
		t.Fatalf("process{}.runServeHTTP(nil router) error = %v, want required-router error", err)
	}
}

func TestRunServeHTTPUsesEscapedJSONRPCEnvelopeLimit(t *testing.T) {
	tempDir := t.TempDir()
	projectRoot := filepath.Join(tempDir, "project")
	dataRoot := filepath.Join(tempDir, "data")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	pathInputs := projectconfig.PathInputs{GOOS: "linux", HomeDir: tempDir, XDGDataHome: tempDir}
	if err := testProcess.runCLI(context.Background(), &config.Config{}, io.Discard, io.Discard, []string{"--data-root", dataRoot, "init"}, projectRoot, pathInputs); err != nil {
		t.Fatal(err)
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	address := reserved.Addr().String()
	if err := reserved.Close(); err != nil {
		t.Fatalf("close reserved listener: %v", err)
	}

	router := compose.NewRouter(dataRoot, clock.RealClock{}, sqlite.Options{}, nil)
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = router.Close(closeCtx)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- testProcess.runServeHTTP(ctx, &config.Config{
			HTTPAddress: address,
			ServerName:  "test",
			Version:     "v1",
		}, io.Discard, router)
	}()

	const outerLimit = 60*1024*1024 + 64*1024
	client := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(3 * time.Second)
	var lastStatus int
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodPost, "http://"+address+"/mcp", strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("build POST: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			lastStatus = resp.StatusCode
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lastStatus == 0 {
		t.Fatal("runServeHTTP listener did not become reachable")
	}
	if lastStatus == http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want envelope below outer limit accepted by HTTP wrapper", lastStatus)
	}

	const sentinel = "oversized-apply-import-must-not-echo"
	call := func(tool string, arguments map[string]any) map[string]any {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": arguments},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, "http://"+address+"/mcp", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var response io.Reader = resp.Body
		if tool == "apply_import" {
			response = io.LimitReader(response, 4097)
		}
		body, err := io.ReadAll(response)
		if err != nil {
			t.Fatal(err)
		}
		if tool == "apply_import" && (len(body) > 4096 || bytes.Contains(body, []byte(sentinel))) {
			t.Fatalf("apply_import returned excessive or echoed input: %d bytes read", len(body))
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s HTTP %d: %s", tool, resp.StatusCode, body)
		}
		var envelope struct {
			Result map[string]any `json:"result"`
			Error  any            `json:"error"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error != nil {
			t.Fatalf("%s response %s: %v", tool, body, err)
		}
		return envelope.Result
	}
	opened := call("open_project", map[string]any{"project_root": projectRoot})
	content, ok := opened["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("open_project result = %#v", opened)
	}
	projectRef, ok := content["project_ref"].(string)
	if !ok {
		t.Fatalf("open_project structured content = %#v", content)
	}
	instructions := strings.Repeat("<", 1100*1024)
	document := `{"format":"rhizome-logical-project","version":1,"exported_at":"2026-07-17T18:24:06Z",` +
		`"project":{"id":"01ARZ3NDEKTSV4RRFFQ69G5FAV","name":null,"instructions":"` +
		instructions +
		`","created_at":"2026-07-17T18:24:06Z","updated_at":"2026-07-17T18:24:06Z"},` +
		`"issues":[],"labels":[],"issue_labels":[],"relations":[],"comments":[],"decisions":[],` +
		`"attempts":[],"attempt_notes":[],"artifacts":[],"events":[]}`
	encoded, err := json.Marshal(document)
	if err != nil || len(document) >= domain.MaxLogicalProjectImportBytes || len(encoded) <= 6*1024*1024+64*1024 {
		t.Fatalf("fixture lengths decoded=%d encoded=%d error=%v", len(document), len(encoded), err)
	}
	validated := call("validate_import", map[string]any{"project_ref": projectRef, "document": document})
	if validated["isError"] == true {
		t.Fatalf("escaped logical import validation failed: %#v", validated)
	}
	export := func() map[string]any {
		t.Helper()
		result := call("export_project", map[string]any{"project_ref": projectRef, "delivery": "inline"})
		document, ok := result["structuredContent"].(map[string]any)
		if !ok || result["isError"] == true {
			t.Fatalf("export_project result = %#v", result)
		}
		delete(document, "exported_at")
		return document
	}
	before := export()
	oversized := sentinel + strings.Repeat(" ", domain.MaxLogicalProjectImportBytes+1-len(sentinel))
	rejected := call("apply_import", map[string]any{"project_ref": projectRef, "document": oversized})
	failure, _ := rejected["structuredContent"].(map[string]any)
	if rejected["isError"] != true || failure["code"] != domain.CodeLimitExceeded {
		t.Fatalf("oversized decoded import: isError=%v code=%v", rejected["isError"], failure["code"])
	}
	details, _ := failure["details"].([]any)
	if len(details) != 1 {
		t.Fatalf("oversized decoded import: %d details", len(details))
	}
	detail, _ := details[0].(map[string]any)
	if detail["code"] != "MAX_BYTES" || detail["field"] != "$.document" || detail["message"] != "maximum 10485760" {
		t.Fatalf("wrong logical limit detail: %v", detail)
	}
	if after := export(); !reflect.DeepEqual(before, after) {
		t.Fatal("oversized import changed destination")
	}
	applied := call("apply_import", map[string]any{"project_ref": projectRef, "document": document})
	if applied["isError"] == true {
		t.Fatalf("escaped logical import failed: %#v", applied)
	}
	loaded := call("get_project", map[string]any{"project_ref": projectRef, "include_instructions": true})
	loadedContent, _ := loaded["structuredContent"].(map[string]any)
	project, ok := loadedContent["project"].(map[string]any)
	if !ok || project["instructions"] != instructions {
		t.Fatal("escaped logical import did not preserve project instructions")
	}

	// Probe the real listener's Content-Length admission boundary without
	// allocating two full 60 MiB request bodies. A 100 response means the
	// wrapper accepted the length and started reading the request.
	for _, tc := range []struct{ size, status int }{
		{outerLimit, http.StatusContinue},
		{outerLimit + 1, http.StatusRequestEntityTooLarge},
	} {
		conn, err := net.DialTimeout("tcp", address, 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		_, err = fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", address, tc.size)
		if err != nil {
			conn.Close()
			t.Fatal(err)
		}
		response, err := http.ReadResponse(bufio.NewReader(conn), nil)
		conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("Content-Length %d: HTTP %d, want %d", tc.size, response.StatusCode, tc.status)
		}
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runServeHTTP shutdown error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runServeHTTP did not stop after cancellation")
	}
}

func TestComposedServicesNilSafeAccessorsAndClose(t *testing.T) {
	var bundle *compose.Services
	if got := bundle.ProjectRef(); got != "" {
		t.Fatalf("nil ProjectRef() = %q, want empty", got)
	}
	services := bundle.Bundle()
	if services.IssueService != nil || services.ProjectService != nil || services.RelationService != nil || services.GraphService != nil || services.PlanningService != nil || services.CommentService != nil || services.DecisionService != nil || services.ActivityService != nil || services.SearchService != nil || services.ReviewService != nil || services.AttemptService != nil || services.SessionService != nil || services.WorkContextService != nil {
		t.Fatalf("nil Bundle() returned non-zero services: %#v", services)
	}
	if err := bundle.Close(context.Background()); err != nil {
		t.Fatalf("nil Close() error = %v, want nil", err)
	}

	bundle = &compose.Services{}
	if got := bundle.ProjectRef(); got != "" {
		t.Fatalf("empty ProjectRef() = %q, want empty", got)
	}
	if err := bundle.Close(context.Background()); err != nil {
		t.Fatalf("empty Close() error = %v, want nil", err)
	}
}

func TestConnectGlobalUsesEnvironmentHome(t *testing.T) {
	outsideDir := t.TempDir()
	cliHome := filepath.Join(t.TempDir(), "cli-home")
	if err := os.MkdirAll(cliHome, 0o755); err != nil {
		t.Fatalf("create cli-home: %v", err)
	}
	t.Setenv("HOME", cliHome)
	t.Setenv("USERPROFILE", cliHome)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", "")
	var stdout, stderr bytes.Buffer
	if err := testProcess.runCLI(context.Background(), &config.Config{}, &stdout, &stderr, []string{"connect", "zed", "--global", "--profile", "agent"}, outsideDir, projectconfig.PathInputs{}); err != nil {
		t.Fatalf("runCLI(connect zed --global) error = %v", err)
	}
	zedPath := filepath.Join(cliHome, ".config", "zed", "settings.json")
	if goruntime.GOOS == "windows" {
		zedPath = filepath.Join(cliHome, "AppData", "Roaming", "Zed", "settings.json")
	}
	if !strings.Contains(stdout.String(), "Wrote "+zedPath+".") {
		t.Fatalf("zed stdout = %q, want Wrote %s.", stdout.String(), zedPath)
	}
	raw, err := os.ReadFile(zedPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Servers map[string]struct{ Args []string } `json:"context_servers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"serve", "--profile", "agent"}
	if gotArgs := cfg.Servers["rhizome-mcp"].Args; !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("zed global profile args = %v, want %v", gotArgs, wantArgs)
	}
}
