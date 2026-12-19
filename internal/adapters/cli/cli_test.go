package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/pagination"
	"rhizome-mcp/internal/querycursor"
)

func testIssueCursor(t *testing.T) string {
	t.Helper()
	cursor, err := pagination.NewCodec[querycursor.Issue](0).Encode(querycursor.Issue{PriorityRank: 1, SequenceNo: 1})
	if err != nil {
		t.Fatal(err)
	}
	return cursor
}

func testSearchCursor(t *testing.T) string {
	t.Helper()
	cursor, err := pagination.NewCodec[querycursor.Search](0).Encode(querycursor.Search{
		Score: -1, EntityType: "issue", EntityID: "01ARZ3NDEKTSV4RRFFQ69G5FAV",
	})
	if err != nil {
		t.Fatal(err)
	}
	return cursor
}

func TestInvalidQueryCursorsAreRejectedBeforeServices(t *testing.T) {
	badIssue, err := pagination.NewCodec[querycursor.Issue](0).Encode(querycursor.Issue{PriorityRank: 5, SequenceNo: 1})
	if err != nil {
		t.Fatal(err)
	}
	wrongSort, err := pagination.NewCodec[querycursor.Issue](0).Encode(querycursor.Issue{Sort: "sequence_desc", SequenceNo: 1})
	if err != nil {
		t.Fatal(err)
	}
	badSearch, err := pagination.NewCodec[querycursor.Search](0).Encode(querycursor.Search{Score: -1, EntityType: "issue", EntityID: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"issue", "list", "--cursor", badIssue},
		{"issue", "list", "--cursor", wrongSort},
		{"search", "query", "--cursor", badSearch},
	} {
		issue := &stubIssueService{}
		search := &stubSearchService{}
		adapter := New(Services{IssueService: issue, SearchService: search}, io.Discard, io.Discard, nil, nil)
		err := adapter.Run(context.Background(), args)
		if ExitCodeFor(err) != ExitUsage || !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
			t.Errorf("%v: expected invalid-argument usage error, got %v", args, err)
		}
		if issue.listCalls != 0 || search.calls != 0 {
			t.Fatalf("%v: invalid cursor reached a service", args)
		}
	}
}

func TestFlagParsingPreservesDashValuesAndTerminator(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	value := fs.String("input", "", "")
	cli := New(Services{}, io.Discard, io.Discard, nil, nil)
	positionals, err := cli.parseFlags(fs, []string{"before", "--input", "-filename", "--", "--input", "after"})
	if err != nil || *value != "-filename" || !reflect.DeepEqual(positionals, []string{"before", "--input", "after"}) {
		t.Fatalf("value=%q positionals=%v err=%v", *value, positionals, err)
	}
	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	value = fs.String("input", "", "")
	positionals, err = cli.parseFlags(fs, []string{"--input", "--", "after"})
	if err != nil || *value != "--" || !reflect.DeepEqual(positionals, []string{"after"}) {
		t.Fatalf("terminator as value=%q positionals=%v err=%v", *value, positionals, err)
	}
	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	value = fs.String("input", "", "")
	positionals, err = cli.parseFlags(fs, []string{"-", "--input", "after"})
	if err != nil || *value != "after" || !reflect.DeepEqual(positionals, []string{"-"}) {
		t.Fatalf("standalone dash: value=%q positionals=%v err=%v", *value, positionals, err)
	}
}

func TestInvocationErrorsUseUsageExitCode(t *testing.T) {
	project := &stubProjectService{}
	cli := New(Services{ProjectService: project}, io.Discard, io.Discard, nil, nil)
	for _, args := range [][]string{
		{"project", "import", "--unknown"},
		{"project", "import"},
		{"project", "import", "--input", "file", "--dry-run", "--apply"},
		{"project", "export"},
	} {
		err := cli.Run(context.Background(), args)
		if got := ExitCodeFor(err); got != ExitUsage {
			t.Errorf("%v: exit=%d, err=%v", args, got, err)
		}
	}
	if project.calls != 0 {
		t.Fatalf("invalid requests reached project service %d times", project.calls)
	}
}

func TestReadProjectImportInputFileBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project.json")
	for _, size := range []int{domain.MaxLogicalProjectImportBytes, domain.MaxLogicalProjectImportBytes + 1} {
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		data, err := readProjectImportInput(path, nil)
		if size == domain.MaxLogicalProjectImportBytes {
			if err != nil || len(data) != size {
				t.Fatalf("exact limit: %d bytes, %v", len(data), err)
			}
		} else if err == nil || data != nil {
			t.Fatalf("over limit: %d bytes, %v", len(data), err)
		} else if !errors.Is(err, &domain.Error{Code: domain.CodeLimitExceeded}) || !strings.Contains(err.Error(), "10485760 bytes") {
			t.Fatalf("unexpected size error: %v", err)
		}
	}
}

type stubProjectService struct {
	project domain.Project
	export  []byte
	err     error
	calls   int
}

func (s *stubProjectService) GetProject(context.Context) (domain.Project, error) {
	s.calls++
	return s.project, s.err
}

func (s *stubProjectService) ExportLogicalProject(context.Context) ([]byte, error) {
	s.calls++
	if s.export != nil {
		return s.export, s.err
	}
	return []byte(`{
  "format": "rhizome-logical-project",
  "version": 1,
  "project": {},
  "issues": [],
  "labels": [],
  "issue_labels": [],
  "relations": [],
  "comments": [],
  "decisions": [],
  "attempts": [],
  "attempt_notes": [],
  "artifacts": [],
  "events": []
}`), s.err
}

func (s *stubProjectService) ValidateLogicalProjectImport(context.Context, []byte) (domain.LogicalProjectImportDryRun, error) {
	s.calls++
	return domain.LogicalProjectImportDryRun{}, s.err
}

func (s *stubProjectService) ApplyLogicalProjectImport(context.Context, []byte) (domain.LogicalProjectImportApplyResult, error) {
	s.calls++
	return domain.LogicalProjectImportApplyResult{}, s.err
}

type stubIssueService struct {
	listInput      domain.ListIssuesInput
	listPage       domain.IssueList
	showID         string
	showIssue      domain.Issue
	showProjection domain.IssueProjection
	listErr        error
	showErr        error
	listCalls      int
	showCalls      int
}

func (s *stubIssueService) ListIssues(ctx context.Context, input domain.ListIssuesInput) (domain.IssueList, error) {
	s.listCalls++
	s.listInput = input
	return s.listPage, s.listErr
}

func (s *stubIssueService) GetIssue(ctx context.Context, identifier string) (domain.Issue, error) {
	s.showCalls++
	s.showID = identifier
	return s.showIssue, s.showErr
}

func (s *stubIssueService) GetIssueProjection(ctx context.Context, identifier string) (domain.IssueProjection, error) {
	s.showCalls++
	s.showID = identifier
	return s.showProjection, s.showErr
}

type stubSearchService struct {
	input domain.SearchInput
	page  domain.SearchPage
	err   error
	calls int
}

func (s *stubSearchService) Search(ctx context.Context, input domain.SearchInput) (domain.SearchPage, error) {
	s.calls++
	s.input = input
	return s.page, s.err
}

type stubGraphService struct {
	input domain.GetIssueGraphInput
	graph domain.GraphResult
	err   error
	calls int
}

func (s *stubGraphService) GetIssueGraph(ctx context.Context, input domain.GetIssueGraphInput) (domain.GraphResult, error) {
	s.calls++
	s.input = input
	return s.graph, s.err
}

type stubMaintenanceService struct {
	releaseResult application.ForceReleaseAttemptResult
	releaseErr    error
	rebuildErr    error
	calledRelease bool
	calledRebuild bool
	releaseID     string
}

type stubBoardService struct {
	calls      int
	board      domain.BoardResult
	detail     domain.IssueDetail
	searchPage domain.SearchPage
	searchErr  error
	err        error
}

func (s *stubBoardService) GetBoard(context.Context) (domain.BoardResult, error) {
	s.calls++
	return s.board, s.err
}

func (s *stubBoardService) GetIssueDetail(context.Context, string) (domain.IssueDetail, error) {
	s.calls++
	return s.detail, s.err
}

func (s *stubBoardService) Search(context.Context, domain.SearchInput) (domain.SearchPage, error) {
	return s.searchPage, s.searchErr
}

func (s *stubMaintenanceService) ForceReleaseAttempt(ctx context.Context, attemptID string) (application.ForceReleaseAttemptResult, error) {
	s.calledRelease = true
	s.releaseID = attemptID
	return s.releaseResult, s.releaseErr
}

func (s *stubMaintenanceService) RebuildSearchIndex(ctx context.Context) error {
	s.calledRebuild = true
	return s.rebuildErr
}

func TestRunUsageAndErrors(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantUsage   bool
		wantErrText string
	}{
		{name: "no args", args: nil, wantUsage: true},
		{name: "unknown command", args: []string{"unknown"}, wantUsage: true},
		{name: "invalid format", args: []string{"project", "info", "--format", "markdown"}, wantUsage: false, wantErrText: "unsupported format"},
		{name: "missing issue show arg", args: []string{"issue", "show"}, wantUsage: false, wantErrText: "usage error"},
		{name: "duplicate search issue filter", args: []string{"search", "query", "--issue", "ISSUE-1", "--issue", "ISSUE-2"}, wantUsage: false, wantErrText: "may only be specified once"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			services := Services{
				ProjectService: &stubProjectService{project: domain.Project{}},
				IssueService:   &stubIssueService{},
				SearchService:  &stubSearchService{},
			}
			cli := New(services, &stdout, &stderr, nil, nil)
			err := cli.Run(context.Background(), tt.args)
			if err == nil {
				t.Fatalf("expected error")
			}
			if tt.wantUsage && !strings.Contains(stderr.String(), "rhizome-mcp [--data-root PATH] project info") {
				t.Fatalf("expected usage text in stderr, got %q", stderr.String())
			}
			if tt.wantErrText != "" && !strings.Contains(err.Error(), tt.wantErrText) {
				t.Fatalf("expected error to contain %q, got %q", tt.wantErrText, err.Error())
			}
		})
	}
}

func TestProjectsMigrateCommandParsesProjectID(t *testing.T) {
	var stdout, stderr bytes.Buffer
	var capturedProjectID string
	cli := New(Services{}, &stdout, &stderr, nil, nil)
	cli.SetProjectsMigrateHandler(func(_ context.Context, projectID string) error {
		capturedProjectID = projectID
		return nil
	})
	if err := cli.Run(context.Background(), []string{"projects", "migrate", "--project-id", "01ARZ3NDEKTSV4RRFFQ69G5FAV"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if capturedProjectID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" {
		t.Fatalf("captured project ID = %q, want %q", capturedProjectID, "01ARZ3NDEKTSV4RRFFQ69G5FAV")
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got %q", stderr.String())
	}
}

func TestServeCommandParsesHTTPAddress(t *testing.T) {
	var stdout, stderr bytes.Buffer
	var captured ServeOptions
	cli := New(Services{}, &stdout, &stderr, nil, func(_ context.Context, opts ServeOptions) error {
		captured = opts
		return nil
	})
	if err := cli.Run(context.Background(), []string{"serve", "--http-address", "127.0.0.1:0"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if captured.HTTPAddress != "127.0.0.1:0" {
		t.Fatalf("captured HTTP address = %q, want %q", captured.HTTPAddress, "127.0.0.1:0")
	}
	if captured.ToolProfile != "" {
		t.Fatalf("captured profile = %q, want blank when --profile is not passed", captured.ToolProfile)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got %q", stderr.String())
	}
}

func TestServeCommandParsesToolProfile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	var captured ServeOptions
	cli := New(Services{}, &stdout, &stderr, nil, func(_ context.Context, opts ServeOptions) error {
		captured = opts
		return nil
	})
	if err := cli.Run(context.Background(), []string{"serve", "--profile", "agent"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if captured.ToolProfile != "agent" {
		t.Fatalf("captured profile = %q, want %q", captured.ToolProfile, "agent")
	}
}

func TestServeCommandRejectsUnknownToolProfile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{}, &stdout, &stderr, nil, func(context.Context, ServeOptions) error {
		t.Fatal("serve handler unexpectedly invoked for an unsupported profile")
		return nil
	})
	err := cli.Run(context.Background(), []string{"serve", "--profile", "read-write"})
	if err == nil {
		t.Fatal("expected an error for an unsupported tool profile")
	}
	if !strings.Contains(err.Error(), "read-write") || !strings.Contains(err.Error(), "valid profiles") {
		t.Fatalf("error = %v, want an actionable message naming the value and valid profiles", err)
	}
}

func TestServeCommandParsesToolsets(t *testing.T) {
	var stdout, stderr bytes.Buffer
	var captured ServeOptions
	cli := New(Services{}, &stdout, &stderr, nil, func(_ context.Context, opts ServeOptions) error {
		captured = opts
		return nil
	})
	if err := cli.Run(context.Background(), []string{"serve", "--toolsets", "issues,planning"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if captured.Toolsets != "issues,planning" {
		t.Fatalf("captured toolsets = %q, want %q", captured.Toolsets, "issues,planning")
	}
	if captured.ToolProfile != "" {
		t.Fatalf("captured profile = %q, want blank when --toolsets is passed", captured.ToolProfile)
	}
}

func TestServeCommandRejectsUnknownToolset(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{}, &stdout, &stderr, nil, func(context.Context, ServeOptions) error {
		t.Fatal("serve handler unexpectedly invoked for an unsupported toolset")
		return nil
	})
	err := cli.Run(context.Background(), []string{"serve", "--toolsets", "issues,repos"})
	if err == nil {
		t.Fatal("expected an error for an unsupported toolset")
	}
	if !strings.Contains(err.Error(), "repos") || !strings.Contains(err.Error(), "valid toolsets") {
		t.Fatalf("error = %v, want an actionable message naming the value and valid toolsets", err)
	}
}

// TestServeCommandRejectsProfileWithToolsets asserts the two catalog
// selection flags are mutually exclusive and fail as a usage error (exit
// code 2) before the serve handler runs.
func TestServeCommandRejectsProfileWithToolsets(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{}, &stdout, &stderr, nil, func(context.Context, ServeOptions) error {
		t.Fatal("serve handler unexpectedly invoked with both --profile and --toolsets")
		return nil
	})
	err := cli.Run(context.Background(), []string{"serve", "--profile", "agent", "--toolsets", "issues"})
	if err == nil {
		t.Fatal("expected an error for --profile combined with --toolsets")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error = %v, want a mutually-exclusive message", err)
	}
	if ExitCodeFor(err) != ExitUsage {
		t.Fatalf("ExitCodeFor(%v) = %d, want %d (usage error)", err, ExitCodeFor(err), ExitUsage)
	}
}

func TestServeCommandParsesContentMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	var captured ServeOptions
	cli := New(Services{}, &stdout, &stderr, nil, func(_ context.Context, opts ServeOptions) error {
		captured = opts
		return nil
	})
	if err := cli.Run(context.Background(), []string{"serve", "--content-mode", "structured"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if captured.ContentMode != "structured" {
		t.Fatalf("captured content mode = %q, want %q", captured.ContentMode, "structured")
	}
}

func TestServeCommandRejectsUnknownContentMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{}, &stdout, &stderr, nil, func(context.Context, ServeOptions) error {
		t.Fatal("serve handler unexpectedly invoked for an unsupported content mode")
		return nil
	})
	err := cli.Run(context.Background(), []string{"serve", "--content-mode", "hybrid"})
	if err == nil {
		t.Fatal("expected an error for an unsupported content mode")
	}
	if !strings.Contains(err.Error(), "hybrid") || !strings.Contains(err.Error(), "valid modes") {
		t.Fatalf("error = %v, want an actionable message naming the value and valid modes", err)
	}
}

func TestConnectCommandAcceptsAllValidTargetsAndParsesFlags(t *testing.T) {
	validTargets := []string{"claude", "codex", "vscode", "cursor", "windsurf", "zed", "gemini", "json"}
	for _, target := range validTargets {
		t.Run(target, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			var captured ConnectOptions
			cli := New(Services{}, &stdout, &stderr, nil, nil)
			cli.SetConnectHandler(func(_ context.Context, opts ConnectOptions) error {
				captured = opts
				return nil
			})
			if err := cli.Run(context.Background(), []string{"connect", target, "--print", "--command", "--project-root", "/tmp/repo", "--profile", "agent"}); err != nil {
				t.Fatalf("connect %s unexpected error: %v", target, err)
			}
			want := ConnectOptions{
				Target:      target,
				PrintOnly:   true,
				BareCommand: true,
				ProjectRoot: "/tmp/repo",
				ToolProfile: "agent",
			}
			if captured != want {
				t.Fatalf("captured = %#v, want %#v", captured, want)
			}
		})
	}

	t.Run("global and toolsets before target", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		var captured ConnectOptions
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		cli.SetConnectHandler(func(_ context.Context, opts ConnectOptions) error {
			captured = opts
			return nil
		})
		if err := cli.Run(context.Background(), []string{"connect", "--global", "--toolsets", "issues,planning", "cursor"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := ConnectOptions{
			Target:   "cursor",
			Global:   true,
			Toolsets: "issues,planning",
		}
		if captured != want {
			t.Fatalf("captured = %#v, want %#v", captured, want)
		}
	})

	t.Run("vscode global with print succeeds", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		var captured ConnectOptions
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		cli.SetConnectHandler(func(_ context.Context, opts ConnectOptions) error {
			captured = opts
			return nil
		})
		if err := cli.Run(context.Background(), []string{"connect", "vscode", "--global", "--print"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if captured.Target != "vscode" || !captured.Global || !captured.PrintOnly {
			t.Fatalf("captured = %#v, want target=vscode global=true print=true", captured)
		}
	})
}

func TestConnectCommandRejectsUnsupportedTargetListingAllValidTargets(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{}, &stdout, &stderr, nil, nil)
	cli.SetConnectHandler(func(context.Context, ConnectOptions) error {
		t.Fatal("connect handler unexpectedly invoked for unsupported target")
		return nil
	})
	err := cli.Run(context.Background(), []string{"connect", "emacs"})
	if err == nil {
		t.Fatal("expected unsupported target error")
	}
	if ExitCodeFor(err) != ExitUsage {
		t.Fatalf("ExitCodeFor(%v) = %d, want %d", err, ExitCodeFor(err), ExitUsage)
	}
	for _, target := range []string{"claude", "codex", "vscode", "cursor", "windsurf", "zed", "gemini", "json"} {
		if !strings.Contains(err.Error(), target) {
			t.Fatalf("error %q does not list valid target %q", err.Error(), target)
		}
	}
}

func TestConnectCommandRejectsInvalidFlagCombinationsAndValues(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		wantContains []string
		wantExitCode int
	}{
		{
			name:         "missing target",
			args:         []string{"connect"},
			wantContains: []string{"usage error"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "extra positional",
			args:         []string{"connect", "claude", "extra"},
			wantContains: []string{"usage error"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "global and project-root mutually exclusive",
			args:         []string{"connect", "claude", "--global", "--project-root", "/tmp/repo"},
			wantContains: []string{"mutually exclusive", "--global", "--project-root"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "global and empty project-root mutually exclusive",
			args:         []string{"connect", "claude", "--global", "--project-root="},
			wantContains: []string{"mutually exclusive"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "empty project-root rejected",
			args:         []string{"connect", "claude", "--project-root="},
			wantContains: []string{"--project-root", "non-empty"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "profile and toolsets mutually exclusive",
			args:         []string{"connect", "cursor", "--profile", "agent", "--toolsets", "issues"},
			wantContains: []string{"mutually exclusive", "--profile", "--toolsets"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "unknown profile rejected",
			args:         []string{"connect", "cursor", "--profile", "admin"},
			wantContains: []string{"admin", "valid profiles"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "unknown toolsets rejected",
			args:         []string{"connect", "cursor", "--toolsets", "issues,unknown"},
			wantContains: []string{"unknown", "valid toolsets"},
			wantExitCode: ExitUsage,
		},
		{
			name:         "vscode global without print rejected",
			args:         []string{"connect", "vscode", "--global"},
			wantContains: []string{"workspace-scoped", "--print"},
			wantExitCode: ExitUsage,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cli := New(Services{}, &stdout, &stderr, nil, nil)
			cli.SetConnectHandler(func(context.Context, ConnectOptions) error {
				t.Fatal("connect handler unexpectedly invoked")
				return nil
			})
			err := cli.Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("expected error for %v", tc.args)
			}
			for _, token := range tc.wantContains {
				if !strings.Contains(err.Error(), token) {
					t.Fatalf("error %q does not contain %q", err.Error(), token)
				}
			}
			if ExitCodeFor(err) != tc.wantExitCode {
				t.Fatalf("ExitCodeFor(%v) = %d, want %d", err, ExitCodeFor(err), tc.wantExitCode)
			}
		})
	}
}

func TestBoardCommandRejectsServeAndOutputCombination(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{BoardService: &stubBoardService{}}, &stdout, &stderr, nil, nil)
	cli.SetBoardServeHandler(func(context.Context, string, io.Writer) error {
		t.Fatal("board serve handler unexpectedly invoked")
		return nil
	})
	err := cli.Run(context.Background(), []string{"board", "--serve", "--output", "/tmp/board.html"})
	if err == nil {
		t.Fatal("expected an error for mutually exclusive board flags")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error = %v, want a mutually exclusive flag error", err)
	}
}

func TestBoardCommandServesWithConfiguredHandler(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{}, &stdout, &stderr, nil, nil)
	var capturedAddress string
	var capturedWriter io.Writer
	cli.SetBoardServeHandler(func(_ context.Context, httpAddress string, writer io.Writer) error {
		capturedAddress = httpAddress
		capturedWriter = writer
		return nil
	})
	if err := cli.Run(context.Background(), []string{"board", "--serve", "--http-address", "127.0.0.1:0"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if capturedAddress != "127.0.0.1:0" {
		t.Fatalf("captured address = %q, want %q", capturedAddress, "127.0.0.1:0")
	}
	if capturedWriter != &stdout {
		t.Fatalf("captured writer = %T, want %T", capturedWriter, &stdout)
	}
}

func TestRunProjectImportApply(t *testing.T) {
	var stdout, stderr bytes.Buffer
	services := Services{ProjectService: &stubProjectService{}}
	cli := New(services, &stdout, &stderr, nil, nil)
	if err := cli.Run(context.Background(), []string{"project", "import", "--input", "-", "--apply"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got %q", stderr.String())
	}
	if stdout.Len() == 0 {
		t.Fatal("expected JSON output")
	}
}

func TestRunProjectExport(t *testing.T) {
	t.Run("exact limit stays importable and error writes nothing", func(t *testing.T) {
		var stdout bytes.Buffer
		data := bytes.Repeat([]byte(" "), domain.MaxLogicalProjectImportBytes)
		copy(data, "{}")
		project := &stubProjectService{export: data}
		cli := New(Services{ProjectService: project}, &stdout, io.Discard, nil, nil)
		path := filepath.Join(t.TempDir(), "export.json")
		for _, output := range []string{"-", path} {
			stdout.Reset()
			project.err = nil
			args := []string{"project", "export", "--output", output, "--overwrite"}
			if err := cli.Run(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			got, err := readProjectImportInput(output, &stdout)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%s: exact-limit export not readable: len=%d err=%v", output, len(got), err)
			}
			if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			project.err = domain.ValidateLogicalProjectSize("$.document", len(data)+1)
			if err := cli.Run(context.Background(), args); !errors.Is(err, &domain.Error{Code: domain.CodeLimitExceeded}) {
				t.Fatalf("unexpected export error: %v", err)
			}
			if kept, err := os.ReadFile(path); err != nil || string(kept) != "original" || stdout.Len() != 0 {
				t.Fatal("failed export changed output")
			}
		}
	})

	t.Run("stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{ProjectService: &stubProjectService{}}, &stdout, &stderr, nil, nil)
		if err := cli.Run(context.Background(), []string{"project", "export", "--output", "-"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		output := stdout.String()
		if !strings.Contains(output, "\"format\": \"rhizome-logical-project\"") || !strings.HasSuffix(output, "\n") {
			t.Fatalf("expected newline-terminated JSON stdout, got %q", output)
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected no stderr output, got %q", stderr.String())
		}
	})

	t.Run("file overwrite", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "export.json")
		if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
			t.Fatalf("write existing file: %v", err)
		}
		var stdout, stderr bytes.Buffer
		cli := New(Services{ProjectService: &stubProjectService{}}, &stdout, &stderr, nil, nil)
		if err := cli.Run(context.Background(), []string{"project", "export", "--output", path, "--overwrite"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected no stdout output for file export, got %q", stdout.String())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read exported file: %v", err)
		}
		if !strings.Contains(string(data), "\"format\": \"rhizome-logical-project\"") || !strings.HasSuffix(string(data), "\n") {
			t.Fatalf("expected exported file JSON, got %q", string(data))
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat exported file: %v", err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
		}
		if runtime.GOOS == "windows" {
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatalf("open exported file for writing: %v", err)
			}
			if err := file.Close(); err != nil {
				t.Fatalf("close writable export file: %v", err)
			}
		}
	})

	t.Run("refuse overwrite", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "export.json")
		if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
			t.Fatalf("write existing file: %v", err)
		}
		var stdout, stderr bytes.Buffer
		cli := New(Services{ProjectService: &stubProjectService{}}, &stdout, &stderr, nil, nil)
		err := cli.Run(context.Background(), []string{"project", "export", "--output", path})
		if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
			t.Fatalf("expected overwrite refusal, got %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected no stdout output, got %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected no stderr output, got %q", stderr.String())
		}
	})
}

func TestRunBackup(t *testing.T) {
	t.Run("requires output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		called := false
		cli.SetBackupHandler(func(context.Context, string) (BackupReport, error) {
			called = true
			return BackupReport{}, nil
		})
		err := cli.Run(context.Background(), []string{"backup"})
		if err == nil || err.Error() != "output is required" {
			t.Fatalf("expected output is required error, got %v", err)
		}
		if called {
			t.Fatal("backup handler should not be called")
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected no stdout output, got %q", stdout.String())
		}
	})

	t.Run("table output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		cli.SetBackupHandler(func(context.Context, string) (BackupReport, error) {
			return BackupReport{OutputPath: "/tmp/backup.db", SchemaVersion: 3}, nil
		})
		if err := cli.Run(context.Background(), []string{"backup", "--output", "/tmp/backup.db"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		output := stdout.String()
		for _, token := range []string{"output", "/tmp/backup.db", "schema_version", "3", "validated", "true"} {
			if !strings.Contains(output, token) {
				t.Fatalf("expected output to contain %q, got %q", token, output)
			}
		}
	})

	t.Run("json output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		cli.SetBackupHandler(func(context.Context, string) (BackupReport, error) {
			return BackupReport{OutputPath: "/tmp/backup.db", SchemaVersion: 3}, nil
		})
		if err := cli.Run(context.Background(), []string{"backup", "--output", "/tmp/backup.db", "--format", "json"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		output := stdout.String()
		for _, token := range []string{"\"output\"", "\"schema_version\"", "\"validated\"", "true"} {
			if !strings.Contains(output, token) {
				t.Fatalf("expected output to contain %q, got %q", token, output)
			}
		}
	})

	t.Run("handler error no stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		cli.SetBackupHandler(func(context.Context, string) (BackupReport, error) {
			return BackupReport{}, errors.New("boom")
		})
		err := cli.Run(context.Background(), []string{"backup", "--output", "/tmp/backup.db"})
		if err == nil || err.Error() != "boom" {
			t.Fatalf("expected boom error, got %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected no successful output, got %q", stdout.String())
		}
	})
}

func TestRunDoctor(t *testing.T) {
	t.Run("json output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		full := false
		cli.SetDoctorHandler(func(_ context.Context, receivedFull bool) (DoctorReport, error) {
			full = receivedFull
			return DoctorReport{Full: receivedFull, Checks: []DoctorCheck{{Check: "ping", Healthy: true, Message: "ok"}}}, nil
		})
		if err := cli.Run(context.Background(), []string{"doctor", "--full", "--format", "json"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !full {
			t.Fatal("expected --full to be passed to the doctor handler")
		}
		output := stdout.String()
		for _, token := range []string{"\"full\"", "\"healthy\"", "\"checks\"", "\"ping\""} {
			if !strings.Contains(output, token) {
				t.Fatalf("expected output to contain %q, got %q", token, output)
			}
		}
	})

	t.Run("unhealthy output before error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		cli.SetDoctorHandler(func(context.Context, bool) (DoctorReport, error) {
			return DoctorReport{Full: false, Checks: []DoctorCheck{{Check: "ping", Healthy: false, Message: "failed"}}}, errors.New("boom")
		})

		t.Run("unhealthy report without handler error", func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cli := New(Services{}, &stdout, &stderr, nil, nil)
			cli.SetDoctorHandler(func(context.Context, bool) (DoctorReport, error) {
				return DoctorReport{Checks: []DoctorCheck{{Check: "ping", Healthy: false, Message: "failed"}}}, nil
			})
			err := cli.Run(context.Background(), []string{"doctor", "--format", "json"})
			if err == nil || err.Error() != "doctor found failed checks" {
				t.Fatalf("expected doctor found failed checks error, got %v", err)
			}
			if !strings.Contains(stdout.String(), "\"healthy\": false") {
				t.Fatalf("expected unhealthy JSON report, got %q", stdout.String())
			}
		})
		err := cli.Run(context.Background(), []string{"doctor"})
		if err == nil || err.Error() != "doctor found failed checks" {
			t.Fatalf("expected doctor found failed checks error, got %v", err)
		}
		output := stdout.String()
		if !strings.Contains(output, "ping") || !strings.Contains(output, "overall_health") {
			t.Fatalf("expected output to include report, got %q", output)
		}
	})

	t.Run("handler error no stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{}, &stdout, &stderr, nil, nil)
		cli.SetDoctorHandler(func(context.Context, bool) (DoctorReport, error) {
			return DoctorReport{Full: true, Checks: []DoctorCheck{{Check: "ping", Healthy: true, Message: "ok"}}}, errors.New("boom")
		})
		err := cli.Run(context.Background(), []string{"doctor"})
		if err == nil || err.Error() != "boom" {
			t.Fatalf("expected boom error, got %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected no successful output, got %q", stdout.String())
		}
	})
}

func TestRunJSONOutput(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		setup     func(*Services)
		want      []string
		wantTrail string
	}{
		{
			name: "project info json",
			args: []string{"project", "info", "--format", "json"},
			setup: func(services *Services) {
				services.ProjectService = &stubProjectService{project: domain.Project{ID: "p-1", NextIssueNumber: 7}}
			},
			want:      []string{"\"project\"", "\"next_issue_number\"", "7"},
			wantTrail: "\n",
		},
		{
			name: "issue list json",
			args: []string{"issue", "list", "--format", "json"},
			setup: func(services *Services) {
				services.IssueService = &stubIssueService{listPage: domain.IssueList{Items: []domain.IssueProjection{{Issue: domain.Issue{ID: "i-1", DisplayID: "ISSUE-1", Title: "First"}}}, NextCursor: strPtr("cursor"), HasMore: true}}
			},
			want:      []string{"\"items\"", "\"next_cursor\"", "\"cursor\"", "\"has_more\""},
			wantTrail: "\n",
		},
		{
			name: "search json",
			args: []string{"search", "alpha", "--format", "json"},
			setup: func(services *Services) {
				services.SearchService = &stubSearchService{page: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: "e-1", Title: "Alpha"}}, NextCursor: strPtr("next"), HasMore: false}}
			},
			want:      []string{"\"results\"", "\"next_cursor\"", "\"has_more\"", "\"results\""},
			wantTrail: "\n",
		},
		{
			name: "pagination metadata includes nil cursor",
			args: []string{"issue", "list", "--format", "json"},
			setup: func(services *Services) {
				services.IssueService = &stubIssueService{listPage: domain.IssueList{}}
			},
			want:      []string{"\"next_cursor\": null", "\"has_more\": false"},
			wantTrail: "\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			services := Services{}
			tt.setup(&services)
			cli := New(services, &stdout, &stderr, nil, nil)
			if err := cli.Run(context.Background(), tt.args); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			output := stdout.String()
			for _, token := range tt.want {
				if !strings.Contains(output, token) {
					t.Fatalf("expected output to contain %q, got %q", token, output)
				}
			}
			if !strings.HasSuffix(output, tt.wantTrail) {
				t.Fatalf("expected output to end with %q, got %q", tt.wantTrail, output)
			}
		})
	}
}

func TestRunMapsServiceInputs(t *testing.T) {
	issueCursor, searchCursor := testIssueCursor(t), testSearchCursor(t)
	tests := []struct {
		name       string
		args       []string
		assertFunc func(*testing.T, *stubIssueService, *stubSearchService, *stubGraphService)
	}{
		{
			name: "issue list default delegation",
			args: []string{"issue", "list", "--type", "epic", "--status", "open", "--effective-status", "open", "--priority", "low", "--limit", "12", "--cursor", issueCursor, "--include-archived"},
			assertFunc: func(t *testing.T, issueService *stubIssueService, searchService *stubSearchService, graphService *stubGraphService) {
				if len(issueService.listInput.Types) != 1 || issueService.listInput.Types[0] != domain.TypeEpic {
					t.Fatalf("expected type epic, got %#v", issueService.listInput.Types)
				}
				if len(issueService.listInput.Statuses) != 1 || issueService.listInput.Statuses[0] != domain.StatusOpen {
					t.Fatalf("expected status open, got %#v", issueService.listInput.Statuses)
				}
				if len(issueService.listInput.EffectiveStatuses) != 1 || issueService.listInput.EffectiveStatuses[0] != domain.EffectiveStatusOpen {
					t.Fatalf("expected effective status open, got %#v", issueService.listInput.EffectiveStatuses)
				}
				if len(issueService.listInput.Priorities) != 1 || issueService.listInput.Priorities[0] != domain.PriorityLow {
					t.Fatalf("expected priority low, got %#v", issueService.listInput.Priorities)
				}
				if issueService.listInput.Limit != 12 || issueService.listInput.Cursor != issueCursor || !issueService.listInput.IncludeArchived || issueService.listInput.Sort != "" {
					t.Fatalf("unexpected issue list input: %#v", issueService.listInput)
				}
			},
		},
		{
			name: "issue list sort flag delegation",
			args: []string{"issue", "list", "--sort", " updated_desc "},
			assertFunc: func(t *testing.T, issueService *stubIssueService, searchService *stubSearchService, graphService *stubGraphService) {
				if issueService.listInput.Sort != domain.IssueSortUpdatedDesc {
					t.Fatalf("expected sort updated_desc, got %q", issueService.listInput.Sort)
				}
			},
		},
		{
			name: "search default delegation",
			args: []string{"search", "alpha", "--entity-type", "issue", "--issue", "ISSUE-1", "--epic", "ISSUE-2", "--status", "open", "--label", "alpha", "--include-archived", "--snippet-length", "33", "--limit", "5", "--cursor", searchCursor},
			assertFunc: func(t *testing.T, issueService *stubIssueService, searchService *stubSearchService, graphService *stubGraphService) {
				if searchService.input.Query != "alpha" {
					t.Fatalf("expected query alpha, got %q", searchService.input.Query)
				}
				if len(searchService.input.EntityTypes) != 1 || searchService.input.EntityTypes[0] != domain.SearchEntityTypeIssue {
					t.Fatalf("expected entity type issue, got %#v", searchService.input.EntityTypes)
				}
				if searchService.input.IssueID == nil || *searchService.input.IssueID != "ISSUE-1" {
					t.Fatalf("expected issue filter ISSUE-1, got %#v", searchService.input.IssueID)
				}
				if searchService.input.EpicID == nil || *searchService.input.EpicID != "ISSUE-2" {
					t.Fatalf("expected epic filter ISSUE-2, got %#v", searchService.input.EpicID)
				}
				if searchService.input.Limit != 5 || searchService.input.Cursor != searchCursor || searchService.input.SnippetLength != 33 || !searchService.input.IncludeArchived {
					t.Fatalf("unexpected search input: %#v", searchService.input)
				}
				if len(searchService.input.Statuses) != 1 || searchService.input.Statuses[0] != domain.StatusOpen {
					t.Fatalf("expected status open, got %#v", searchService.input.Statuses)
				}
				if len(searchService.input.Labels) != 1 || searchService.input.Labels[0] != "alpha" {
					t.Fatalf("expected label alpha, got %#v", searchService.input.Labels)
				}
			},
		},
		{
			name: "graph default delegation",
			args: []string{"graph", "ISSUE-42", "--depth", "3", "--max-nodes", "25", "--direction", "outgoing", "--relation-type", "blocks", "--include-hierarchy", "--include-terminal"},
			assertFunc: func(t *testing.T, issueService *stubIssueService, searchService *stubSearchService, graphService *stubGraphService) {
				if graphService.input.RootIssueID != "ISSUE-42" {
					t.Fatalf("expected root ISSUE-42, got %q", graphService.input.RootIssueID)
				}
				if graphService.input.Depth == nil || *graphService.input.Depth != 3 {
					t.Fatalf("expected depth 3, got %#v", graphService.input.Depth)
				}
				if graphService.input.MaxNodes == nil || *graphService.input.MaxNodes != 25 {
					t.Fatalf("expected max nodes 25, got %#v", graphService.input.MaxNodes)
				}
				if graphService.input.Direction != domain.GraphDirectionOutgoing {
					t.Fatalf("expected outgoing direction, got %q", graphService.input.Direction)
				}
				if len(graphService.input.RelationTypes) != 1 || graphService.input.RelationTypes[0] != domain.RelationTypeBlocks {
					t.Fatalf("expected relation type blocks, got %#v", graphService.input.RelationTypes)
				}
				if graphService.input.IncludeHierarchy == nil || !*graphService.input.IncludeHierarchy {
					t.Fatalf("expected include hierarchy true, got %#v", graphService.input.IncludeHierarchy)
				}
				if graphService.input.IncludeTerminal == nil || !*graphService.input.IncludeTerminal {
					t.Fatalf("expected include terminal true, got %#v", graphService.input.IncludeTerminal)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			issueService := &stubIssueService{}
			searchService := &stubSearchService{}
			graphService := &stubGraphService{}
			services := Services{IssueService: issueService, SearchService: searchService, GraphService: graphService}
			cli := New(services, &stdout, &stderr, nil, nil)
			if err := cli.Run(context.Background(), tt.args); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			tt.assertFunc(t, issueService, searchService, graphService)
		})
	}
}

func TestRunBackupUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cli := New(Services{}, &stdout, &stderr, nil, nil)
	cli.SetBackupHandler(func(context.Context, string) (BackupReport, error) {
		return BackupReport{}, nil
	})
	if err := cli.Run(context.Background(), []string{"backup", "unexpected"}); err == nil {
		t.Fatal("expected usage error")
	}
	if !strings.Contains(stderr.String(), "backup --output PATH") {
		t.Fatalf("expected usage text in stderr, got %q", stderr.String())
	}
}

func TestRunMaintenanceCommands(t *testing.T) {
	t.Run("release attempt table", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		finishedAt := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
		interruptionReason := domain.InterruptionReasonUserRequest
		maintenanceService := &stubMaintenanceService{releaseResult: application.ForceReleaseAttemptResult{Attempt: domain.WorkAttempt{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", Status: domain.AttemptStatusInterrupted, InterruptionReasonCode: &interruptionReason, FinishedAt: &finishedAt}, LatestEventID: 7}}
		cli := New(Services{MaintenanceService: maintenanceService}, &stdout, &stderr, nil, nil)
		if err := cli.Run(context.Background(), []string{"maintenance", "release-attempt", "01ARZ3NDEKTSV4RRFFQ69G5FAV"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		output := stdout.String()
		for _, token := range []string{"attempt_id", "status", "interruption_reason", "finished_at", "latest_event_id", "01ARZ3NDEKTSV4RRFFQ69G5FAV", "interrupted", "user_request", "2026-07-14T12:00:00Z", "7"} {
			if !strings.Contains(output, token) {
				t.Fatalf("expected output to contain %q, got %q", token, output)
			}
		}
		if !strings.HasSuffix(output, "\n") {
			t.Fatalf("expected output to end with newline, got %q", output)
		}
	})

	t.Run("release attempt json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		maintenanceService := &stubMaintenanceService{releaseResult: application.ForceReleaseAttemptResult{Attempt: domain.WorkAttempt{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV"}, LatestEventID: 7}}
		cli := New(Services{MaintenanceService: maintenanceService}, &stdout, &stderr, nil, nil)
		if err := cli.Run(context.Background(), []string{"maintenance", "release-attempt", "01ARZ3NDEKTSV4RRFFQ69G5FAV", "--format", "json"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		output := stdout.String()
		for _, token := range []string{"\"attempt\"", "\"latest_event_id\"", "7"} {
			if !strings.Contains(output, token) {
				t.Fatalf("expected output to contain %q, got %q", token, output)
			}
		}
		if !strings.HasSuffix(output, "\n") {
			t.Fatalf("expected output to end with newline, got %q", output)
		}
	})

	t.Run("rebuild table", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		maintenanceService := &stubMaintenanceService{}
		cli := New(Services{MaintenanceService: maintenanceService}, &stdout, &stderr, nil, nil)
		if err := cli.Run(context.Background(), []string{"maintenance", "rebuild-search-index"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if stdout.String() != "search index rebuilt\n" {
			t.Fatalf("unexpected output %q", stdout.String())
		}
	})

	t.Run("rebuild json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		maintenanceService := &stubMaintenanceService{}
		cli := New(Services{MaintenanceService: maintenanceService}, &stdout, &stderr, nil, nil)
		if err := cli.Run(context.Background(), []string{"maintenance", "rebuild-search-index", "--format", "json"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		output := stdout.String()
		for _, token := range []string{"\"rebuilt\"", "true"} {
			if !strings.Contains(output, token) {
				t.Fatalf("expected output to contain %q, got %q", token, output)
			}
		}
		if !strings.HasSuffix(output, "\n") {
			t.Fatalf("expected output to end with newline, got %q", output)
		}
	})
}

func TestRunMaintenancePropagatesErrorsWithoutSuccessOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	maintenanceService := &stubMaintenanceService{releaseErr: errors.New("boom")}
	cli := New(Services{MaintenanceService: maintenanceService}, &stdout, &stderr, nil, nil)

	err := cli.Run(context.Background(), []string{"maintenance", "release-attempt", "01ARZ3NDEKTSV4RRFFQ69G5FAV"})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("expected boom error, got %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected no successful output, got %q", stdout.String())
	}
}

func TestRunPropagatesServiceErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	issueService := &stubIssueService{showErr: errors.New("boom")}
	cli := New(Services{IssueService: issueService}, &stdout, &stderr, nil, nil)

	err := cli.Run(context.Background(), []string{"issue", "show", "ISSUE-1"})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("expected boom error, got %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected no successful output, got %q", stdout.String())
	}
}

func TestIssueShowAndListComputedFieldsMatch(t *testing.T) {
	// Create one issue and claim it (active lease)
	activeIssue := domain.Issue{
		ID:        "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		DisplayID: "ISSUE-1",
		Title:     "Active Issue",
		Type:      domain.TypeTask,
		Status:    domain.StatusReady,
		Priority:  domain.PriorityHigh,
	}
	activeAttemptID := "attempt-001"
	activeProjection := domain.IssueProjection{
		Issue:                  activeIssue,
		EffectiveStatus:        domain.EffectiveStatusInProgress,
		UnresolvedBlockerCount: 0,
		IsBlocked:              false,
		IsClaimable:            false,
		ActiveAttemptID:        &activeAttemptID,
	}

	// Create one issue with a blocker (is_blocked = true)
	blockedIssue := domain.Issue{
		ID:        "01ARZ3NDEKTSV4RRFFQ69G5FBV",
		DisplayID: "ISSUE-2",
		Title:     "Blocked Issue",
		Type:      domain.TypeTask,
		Status:    domain.StatusReady,
		Priority:  domain.PriorityHigh,
	}
	blockedProjection := domain.IssueProjection{
		Issue:                  blockedIssue,
		EffectiveStatus:        domain.EffectiveStatusBlocked,
		UnresolvedBlockerCount: 1,
		IsBlocked:              true,
		IsClaimable:            false,
		ActiveAttemptID:        nil,
	}

	// Set up the stub service
	issueService := &stubIssueService{
		listPage: domain.IssueList{
			Items: []domain.IssueProjection{activeProjection, blockedProjection},
		},
	}

	// Test issue show for the active issue
	t.Run("issue show returns computed fields for active issue", func(t *testing.T) {
		issueService.showProjection = activeProjection
		var stdout, stderr bytes.Buffer
		cli := New(Services{IssueService: issueService}, &stdout, &stderr, nil, nil)

		if err := cli.Run(context.Background(), []string{"issue", "show", "ISSUE-1", "--format", "json"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		output := stdout.String()
		if !strings.Contains(output, `"effective_status": "in_progress"`) {
			t.Fatalf("expected effective_status to be 'in_progress', got %q", output)
		}
		if !strings.Contains(output, `"is_blocked": false`) {
			t.Fatalf("expected is_blocked to be false, got %q", output)
		}
		if !strings.Contains(output, `"is_claimable": false`) {
			t.Fatalf("expected is_claimable to be false, got %q", output)
		}
		if !strings.Contains(output, `"unresolved_blocker_count": 0`) {
			t.Fatalf("expected unresolved_blocker_count to be 0, got %q", output)
		}
		if !strings.Contains(output, fmt.Sprintf(`"active_attempt_id": "%s"`, activeAttemptID)) {
			t.Fatalf("expected active_attempt_id to be set, got %q", output)
		}
	})

	// Test issue show for the blocked issue
	t.Run("issue show returns computed fields for blocked issue", func(t *testing.T) {
		issueService.showProjection = blockedProjection
		var stdout, stderr bytes.Buffer
		cli := New(Services{IssueService: issueService}, &stdout, &stderr, nil, nil)

		if err := cli.Run(context.Background(), []string{"issue", "show", "ISSUE-2", "--format", "json"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		output := stdout.String()
		if !strings.Contains(output, `"effective_status": "blocked"`) {
			t.Fatalf("expected effective_status to be 'blocked', got %q", output)
		}
		if !strings.Contains(output, `"is_blocked": true`) {
			t.Fatalf("expected is_blocked to be true, got %q", output)
		}
		if !strings.Contains(output, `"is_claimable": false`) {
			t.Fatalf("expected is_claimable to be false, got %q", output)
		}
		if !strings.Contains(output, `"unresolved_blocker_count": 1`) {
			t.Fatalf("expected unresolved_blocker_count to be 1, got %q", output)
		}
		// When active_attempt_id is nil, it should be omitted from JSON (omitempty tag)
		if strings.Contains(output, `"active_attempt_id"`) {
			t.Fatalf("expected active_attempt_id to be omitted from JSON when nil, got %q", output)
		}
	})

	// Test that issue list returns the same fields
	t.Run("issue list returns same computed fields", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cli := New(Services{IssueService: issueService}, &stdout, &stderr, nil, nil)

		if err := cli.Run(context.Background(), []string{"issue", "list", "--format", "json"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		output := stdout.String()
		// Verify active issue fields in list
		if !strings.Contains(output, `"effective_status": "in_progress"`) {
			t.Fatalf("expected active issue to have effective_status 'in_progress' in list, got %q", output)
		}
		// Verify blocked issue fields in list
		if !strings.Contains(output, `"effective_status": "blocked"`) {
			t.Fatalf("expected blocked issue to have effective_status 'blocked' in list, got %q", output)
		}
	})
}

func TestCLIIssueListSortModesAndPagination(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 9, 3, 9, 0, 0, 0, time.UTC)
	fakeClock := clock.NewFakeClock(now)
	dbPath := filepath.Join(t.TempDir(), "cli-sort.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	if _, err := migrations.Migrate(ctx, db, fakeClock); err != nil {
		t.Fatalf("migrations.Migrate: %v", err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		ts := sqlite.FormatStorageTime(now)
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", ts, ts)
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	repo, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatalf("NewIssueRepository: %v", err)
	}
	gen, err := ids.NewGenerator(fakeClock, rand.Reader)
	if err != nil {
		t.Fatalf("NewGenerator: %v", err)
	}
	issueService, err := application.NewIssueService(repo, fakeClock, gen)
	if err != nil {
		t.Fatalf("NewIssueService: %v", err)
	}

	createdOne, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "First medium issue", Status: domain.StatusReady, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("CreateIssue(1): %v", err)
	}
	fakeClock.Advance(time.Minute)
	createdTwo, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Second low issue", Status: domain.StatusReady, Priority: domain.PriorityLow,
	})
	if err != nil {
		t.Fatalf("CreateIssue(2): %v", err)
	}
	fakeClock.Advance(time.Minute)
	createdThree, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Third critical issue", Status: domain.StatusReady, Priority: domain.PriorityCritical,
	})
	if err != nil {
		t.Fatalf("CreateIssue(3): %v", err)
	}
	fakeClock.Advance(time.Minute)
	createdFour, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Fourth high issue", Status: domain.StatusReady, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("CreateIssue(4): %v", err)
	}

	// Update ISSUE-2 later so updated_desc diverges from created_desc / sequence_desc / priority.
	fakeClock.Advance(10 * time.Minute)
	if _, err := issueService.UpdateIssue(ctx, domain.UpdateIssueInput{
		IssueID:         createdTwo.ID,
		ExpectedVersion: createdTwo.Issue.Version,
		Changes: domain.IssuePatch{
			Title: domain.OptionalValue[string]{Set: true, Value: "Second low issue (updated latest)"},
		},
	}); err != nil {
		t.Fatalf("UpdateIssue(2): %v", err)
	}

	runJSON := func(args ...string) IssueListResponse {
		t.Helper()
		var stdout, stderr bytes.Buffer
		runner := New(Services{IssueService: issueService}, &stdout, &stderr, nil, nil)
		if err := runner.Run(ctx, append([]string{"issue", "list", "--format", "json"}, args...)); err != nil {
			t.Fatalf("issue list %v failed: %v (stderr=%q)", args, err, stderr.String())
		}
		var out IssueListResponse
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("decode JSON %q: %v", stdout.String(), err)
		}
		return out
	}

	displayIDs := func(items []IssueSummary) []string {
		ids := make([]string, len(items))
		for i, item := range items {
			ids[i] = item.DisplayID
		}
		return ids
	}

	cases := []struct {
		name      string
		sortArgs  []string
		wantOrder []string
	}{
		{
			name:      "default",
			sortArgs:  nil,
			wantOrder: []string{createdThree.DisplayID, createdFour.DisplayID, createdOne.DisplayID, createdTwo.DisplayID},
		},
		{
			name:      "priority",
			sortArgs:  []string{"--sort", "priority"},
			wantOrder: []string{createdThree.DisplayID, createdFour.DisplayID, createdOne.DisplayID, createdTwo.DisplayID},
		},
		{
			name:      "created_desc",
			sortArgs:  []string{"--sort", "created_desc"},
			wantOrder: []string{createdFour.DisplayID, createdThree.DisplayID, createdTwo.DisplayID, createdOne.DisplayID},
		},
		{
			name:      "updated_desc",
			sortArgs:  []string{"--sort", "updated_desc"},
			wantOrder: []string{createdTwo.DisplayID, createdFour.DisplayID, createdThree.DisplayID, createdOne.DisplayID},
		},
		{
			name:      "sequence_desc",
			sortArgs:  []string{"--sort", "sequence_desc"},
			wantOrder: []string{createdFour.DisplayID, createdThree.DisplayID, createdTwo.DisplayID, createdOne.DisplayID},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			full := runJSON(tc.sortArgs...)
			if got := displayIDs(full.Items); !reflect.DeepEqual(got, tc.wantOrder) {
				t.Fatalf("full json order = %v, want %v", got, tc.wantOrder)
			}

			// Verify table output renders rows in the same sorted order.
			var stdout, stderr bytes.Buffer
			runner := New(Services{IssueService: issueService}, &stdout, &stderr, nil, nil)
			tableArgs := append([]string{"issue", "list", "--format", "table"}, tc.sortArgs...)
			if err := runner.Run(ctx, tableArgs); err != nil {
				t.Fatalf("table %v failed: %v", tableArgs, err)
			}
			tableOut := stdout.String()
			lastIdx := -1
			for _, wantID := range tc.wantOrder {
				idx := strings.Index(tableOut, wantID)
				if idx <= lastIdx {
					t.Fatalf("table output order mismatch for %q (idx=%d <= prev=%d):\n%s", wantID, idx, lastIdx, tableOut)
				}
				lastIdx = idx
			}

			// Verify cursor pagination across pages preserves order with no duplicates.
			page1Args := append([]string{"--limit", "2"}, tc.sortArgs...)
			page1 := runJSON(page1Args...)
			if !page1.HasMore || page1.NextCursor == nil || *page1.NextCursor == "" || len(page1.Items) != 2 {
				t.Fatalf("page1 = %#v, want 2 items with next_cursor and has_more=true", page1)
			}
			page2Args := append([]string{"--limit", "2", "--cursor", *page1.NextCursor}, tc.sortArgs...)
			page2 := runJSON(page2Args...)
			if page2.HasMore || page2.NextCursor != nil || len(page2.Items) != 2 {
				t.Fatalf("page2 = %#v, want 2 final items with has_more=false", page2)
			}
			combined := append(displayIDs(page1.Items), displayIDs(page2.Items)...)
			if !reflect.DeepEqual(combined, tc.wantOrder) {
				t.Fatalf("paginated order = %v, want %v", combined, tc.wantOrder)
			}
		})
	}

	t.Run("invalid_sort", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		runner := New(Services{IssueService: issueService}, &stdout, &stderr, nil, nil)
		err := runner.Run(ctx, []string{"issue", "list", "--sort", "not_a_sort"})
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeInvalidArgument {
			t.Fatalf("invalid sort error = %v, want %s", err, domain.CodeInvalidArgument)
		}
		if gotExit := ExitCodeFor(err); gotExit != ExitUsage {
			t.Fatalf("ExitCodeFor(invalid sort) = %d, want %d", gotExit, ExitUsage)
		}
	})
}

func strPtr(value string) *string {
	return &value
}
