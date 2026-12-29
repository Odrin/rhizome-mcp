//go:build integration

package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/ports"
)

// TestIntegrationBoardCommand builds a mixed-status scenario (open, ready,
// blocked-with-reason, a claimed/leased attempt, and an open review request)
// through the MCP server, then verifies `rhizome-mcp board` in all three
// modes: --format table, --format json, and --output (self-contained HTML).
func TestIntegrationBoardCommand(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	openIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board open task", "status": "open",
	})
	readyIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board ready task (to be leased)", "status": "ready",
	})
	blockedIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board blocked task", "status": "blocked", "blocked_reason": "waiting on an external dependency",
	})
	reviewIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "bug", "title": "Board review bug", "status": "review",
	})

	claimed := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id":      readyIssue.DisplayID,
		"lease_seconds": 600,
	})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseExpiresAt time.Time `json:"lease_expires_at"`
	}
	decodeIntegrationResult(t, claimed, &claim)
	if claimed.IsError || claim.Attempt.ID == "" {
		t.Fatalf("claim_issue result = %#v, decoded = %#v", claimed, claim)
	}

	databasePath := mustProjectDatabasePath(t, env)
	db, err := sqlite.Open(context.Background(), databasePath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open project database: %v", err)
	}
	defer func() {
		if closeErr := db.Close(context.Background()); closeErr != nil {
			t.Fatalf("close project database: %v", closeErr)
		}
	}()
	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatalf("new review repository: %v", err)
	}
	targetVersion, targetEventID := currentReviewTarget(t, db, reviewIssue.ID)
	reviewCreated, err := reviewRepository.CreateReviewRequest(context.Background(), ports.CreateReviewRequestCommand{
		RequestID: newIntegrationULID(t), TargetID: newIntegrationULID(t),
		Purposes:           []string{"implementation"},
		IssueID:            reviewIssue.ID,
		TargetIssueVersion: targetVersion,
		TargetEventID:      targetEventID,
		OccurredAt:         time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create review request: %v", err)
	}
	var reviewRequest struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	reviewRequest.ID = reviewCreated.Request.ID
	reviewRequest.Status = string(reviewCreated.Request.Status)

	// --format table (also exercised as the default with no --format flag).
	tableOutput := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board")
	tableText := string(tableOutput)
	if len(strings.TrimSpace(tableText)) == 0 {
		t.Fatalf("board table output is empty")
	}
	for _, want := range []string{"blocked", readyIssue.DisplayID, blockedIssue.DisplayID, claim.Attempt.ID, reviewRequest.ID} {
		if !strings.Contains(tableText, want) {
			t.Fatalf("board table output missing %q; output:\n%s", want, tableText)
		}
	}

	explicitTableOutput := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--format", "table")
	if len(strings.TrimSpace(string(explicitTableOutput))) == 0 {
		t.Fatalf("board --format table output is empty")
	}

	// --format json.
	jsonOutput := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--format", "json")
	var board struct {
		StatusCounts []struct {
			EffectiveStatus string `json:"effective_status"`
			Count           int64  `json:"count"`
		} `json:"status_counts"`
		ActiveAttempts []struct {
			AttemptID      string `json:"attempt_id"`
			IssueDisplayID string `json:"issue_display_id"`
		} `json:"active_attempts"`
		BlockedIssues []struct {
			DisplayID     string `json:"display_id"`
			BlockedReason string `json:"blocked_reason"`
		} `json:"blocked_issues"`
		ReviewRequests []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"review_requests"`
		PlanningGraph struct {
			Nodes []struct {
				DisplayID string `json:"display_id"`
			} `json:"nodes"`
		} `json:"planning_graph"`
		Truncation struct {
			BlockedIssues      bool `json:"blocked_issues"`
			ActiveAttempts     bool `json:"active_attempts"`
			ActiveReservations bool `json:"active_reservations"`
			ReviewRequests     bool `json:"review_requests"`
		} `json:"truncation"`
	}
	if err := json.Unmarshal(jsonOutput, &board); err != nil {
		t.Fatalf("decode board --format json output: %v\noutput:\n%s", err, jsonOutput)
	}

	foundOpenStatus, foundBlockedStatus := false, false
	for _, count := range board.StatusCounts {
		switch count.EffectiveStatus {
		case "open":
			foundOpenStatus = count.Count >= 1
		case "blocked":
			foundBlockedStatus = count.Count >= 1
		}
	}
	if !foundOpenStatus || !foundBlockedStatus {
		t.Fatalf("board status_counts missing expected open/blocked entries: %#v", board.StatusCounts)
	}

	attemptFound := false
	for _, attempt := range board.ActiveAttempts {
		if attempt.AttemptID == claim.Attempt.ID && attempt.IssueDisplayID == readyIssue.DisplayID {
			attemptFound = true
		}
	}
	if !attemptFound {
		t.Fatalf("board active_attempts missing claimed attempt %s for issue %s: %#v", claim.Attempt.ID, readyIssue.DisplayID, board.ActiveAttempts)
	}

	blockedFound := false
	for _, issue := range board.BlockedIssues {
		if issue.DisplayID == blockedIssue.DisplayID && issue.BlockedReason == "waiting on an external dependency" {
			blockedFound = true
		}
	}
	if !blockedFound {
		t.Fatalf("board blocked_issues missing %s with its reason: %#v", blockedIssue.DisplayID, board.BlockedIssues)
	}

	reviewFound := false
	for _, request := range board.ReviewRequests {
		if request.ID == reviewRequest.ID && request.Status == "open" {
			reviewFound = true
		}
	}
	if !reviewFound {
		t.Fatalf("board review_requests missing %s: %#v", reviewRequest.ID, board.ReviewRequests)
	}

	graphHasReadyIssue := false
	for _, node := range board.PlanningGraph.Nodes {
		if node.DisplayID == readyIssue.DisplayID {
			graphHasReadyIssue = true
		}
	}
	if !graphHasReadyIssue {
		t.Fatalf("board planning_graph nodes missing %s: %#v", readyIssue.DisplayID, board.PlanningGraph.Nodes)
	}

	// The truncation object must actually be in the payload -- decoding into a
	// struct alone would leave every flag false if the key were missing -- and
	// every flag must be false on a fixture project well under every bound.
	for _, key := range []string{"truncation", "blocked_issues", "active_attempts", "active_reservations", "review_requests"} {
		if !bytes.Contains(jsonOutput, []byte("\""+key+"\"")) {
			t.Fatalf("board JSON is missing %q:\n%s", key, jsonOutput)
		}
	}
	if board.Truncation.BlockedIssues || board.Truncation.ActiveAttempts || board.Truncation.ActiveReservations || board.Truncation.ReviewRequests {
		t.Fatalf("truncation flags should all be false on small fixture project: %#v", board.Truncation)
	}

	// --output writes a fully self-contained HTML board alongside table or JSON stdout.
	htmlPath := filepath.Join(t.TempDir(), "board.html")
	tableWithOutput := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--output", htmlPath)
	if !strings.Contains(string(tableWithOutput), claim.Attempt.ID) {
		t.Fatalf("board --output table stdout missing attempt %s:\n%s", claim.Attempt.ID, tableWithOutput)
	}
	assertSelfContainedSnapshot := func(path string) {
		t.Helper()
		htmlBytes, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read board HTML output: %v", err)
		}
		htmlText := string(htmlBytes)
		if len(strings.TrimSpace(htmlText)) == 0 {
			t.Fatalf("board HTML output is empty")
		}
		for _, forbidden := range []string{
			"<script",
			"localStorage",
			"/issues/",
			"<form",
			`<link rel="stylesheet" href=`,
			"http://",
			"https://",
		} {
			if strings.Contains(htmlText, forbidden) {
				t.Fatalf("board HTML unexpectedly contains %q:\n%s", forbidden, htmlText)
			}
		}
		for _, want := range []string{
			`<body class="board-snapshot">`,
			`id="theme-system"`,
			`@media print`,
			`Mermaid source`,
			`<svg`,
			openIssue.DisplayID,
			readyIssue.DisplayID,
			blockedIssue.DisplayID,
			reviewIssue.DisplayID,
			claim.Attempt.ID,
			reviewRequest.ID,
		} {
			if !strings.Contains(htmlText, want) {
				t.Fatalf("board HTML missing %q", want)
			}
		}
	}
	assertSelfContainedSnapshot(htmlPath)

	jsonHTMLPath := filepath.Join(t.TempDir(), "board-json.html")
	jsonWithOutput := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--format", "json", "--output", jsonHTMLPath)
	var boardWithOutput struct {
		ActiveAttempts []struct {
			AttemptID string `json:"attempt_id"`
		} `json:"active_attempts"`
	}
	if err := json.Unmarshal(jsonWithOutput, &boardWithOutput); err != nil {
		t.Fatalf("decode board --format json --output stdout: %v\noutput:\n%s", err, jsonWithOutput)
	}
	assertSelfContainedSnapshot(jsonHTMLPath)

	// --serve and --output remain mutually exclusive.
	mutualPath := filepath.Join(t.TempDir(), "mutual.html")
	mutualStdout, mutualStderr, _ := runIntegrationCommandExpectingFailure(t, env.repository, "--data-root", env.dataRoot, "board", "--serve", "--output", mutualPath)
	if !strings.Contains(mutualStdout+mutualStderr, "mutually exclusive") {
		t.Fatalf("expected mutual-exclusion error, got stdout=%q stderr=%q", mutualStdout, mutualStderr)
	}
}

func TestIntegrationBoardServe(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)
	openIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board serve issue", "status": "open",
	})
	readyIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board serve claimed issue", "status": "ready",
	})
	relatedIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board serve related issue", "status": "ready",
	})
	relationResult := callIntegrationTool(t, session, "manage_issue_relation", map[string]any{
		"action":          "add",
		"source_issue_id": relatedIssue.DisplayID,
		"target_issue_id": openIssue.DisplayID,
		"relation_type":   "related_to",
	})
	if relationResult.IsError {
		t.Fatalf("manage_issue_relation result = %#v", relationResult)
	}

	claimed := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id":      readyIssue.DisplayID,
		"lease_seconds": 600,
	})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
	}
	decodeIntegrationResult(t, claimed, &claim)
	if claimed.IsError || claim.Attempt.ID == "" {
		t.Fatalf("claim_issue result = %#v, decoded = %#v", claimed, claim)
	}

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })

	endpoint := server.waitForEndpoint(t)
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") || !strings.HasSuffix(endpoint, "/") {
		t.Fatalf("canonical board URL = %q, want loopback URL ending in /", endpoint)
	}

	client := &http.Client{Timeout: integrationTimeout}
	response, err := client.Get(endpoint)
	if err != nil {
		t.Fatalf("get board page: %v", err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatalf("read board page body: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("board page status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("board page content type = %q, want html", response.Header.Get("Content-Type"))
	}
	if got := response.Header.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'none'") {
		t.Fatalf("board page CSP = %q", got)
	}
	if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("board page nosniff = %q", got)
	}
	if got := response.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("board page referrer policy = %q", got)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("board page cache control = %q", got)
	}
	if !strings.Contains(string(body), "Overview — Rhizome") {
		t.Fatalf("board page body missing heading: %s", body)
	}
	if !strings.Contains(string(body), `<template id="board-bootstrap">`) {
		t.Fatalf("board page body missing Vue bootstrap template")
	}

	activeHref := findBoardAnchorHref(t, string(body), readyIssue.DisplayID)
	activeResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + activeHref)
	if err != nil {
		t.Fatalf("follow active attempt link: %v", err)
	}
	activeBody, err := io.ReadAll(activeResponse.Body)
	activeResponse.Body.Close()
	if err != nil {
		t.Fatalf("read active attempt link body: %v", err)
	}
	if activeResponse.StatusCode != http.StatusOK {
		t.Fatalf("active attempt link status = %d, want %d", activeResponse.StatusCode, http.StatusOK)
	}
	if !strings.Contains(string(activeBody), readyIssue.DisplayID) {
		t.Fatalf("active attempt link body missing display id %q: %s", readyIssue.DisplayID, activeBody)
	}

	svgHref, svgLabel := findBoardSVGAnchorHref(t, string(body), relatedIssue.DisplayID)
	if svgLabel != relatedIssue.DisplayID {
		t.Fatalf("svg anchor aria-label = %q, want %q", svgLabel, relatedIssue.DisplayID)
	}
	svgResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + svgHref)
	if err != nil {
		t.Fatalf("follow svg anchor link: %v", err)
	}
	svgBody, err := io.ReadAll(svgResponse.Body)
	svgResponse.Body.Close()
	if err != nil {
		t.Fatalf("read svg anchor link body: %v", err)
	}
	if svgResponse.StatusCode != http.StatusOK {
		t.Fatalf("svg anchor link status = %d, want %d", svgResponse.StatusCode, http.StatusOK)
	}
	if !strings.Contains(string(svgBody), relatedIssue.DisplayID) {
		t.Fatalf("svg anchor link body missing display id %q: %s", relatedIssue.DisplayID, svgBody)
	}

	detailResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/issues/" + openIssue.DisplayID)
	if err != nil {
		t.Fatalf("get issue detail page: %v", err)
	}
	detailBody, err := io.ReadAll(detailResponse.Body)
	detailResponse.Body.Close()
	if err != nil {
		t.Fatalf("read issue detail page body: %v", err)
	}
	if detailResponse.StatusCode != http.StatusOK {
		t.Fatalf("issue detail page status = %d, want %d", detailResponse.StatusCode, http.StatusOK)
	}
	if !strings.Contains(string(detailBody), openIssue.DisplayID) {
		t.Fatalf("issue detail page missing display id: %s", detailBody)
	}

	malformedResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/issues/")
	if err != nil {
		t.Fatalf("get malformed issue path: %v", err)
	}
	malformedBody, err := io.ReadAll(malformedResponse.Body)
	malformedResponse.Body.Close()
	if err != nil {
		t.Fatalf("read malformed issue path body: %v", err)
	}
	if malformedResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed issue path status = %d, want %d", malformedResponse.StatusCode, http.StatusBadRequest)
	}
	if len(strings.TrimSpace(string(malformedBody))) == 0 {
		t.Fatalf("malformed issue path body empty: %s", malformedBody)
	}

	missingResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/issues/ISSUE-999999")
	if err != nil {
		t.Fatalf("get missing issue path: %v", err)
	}
	missingBody, err := io.ReadAll(missingResponse.Body)
	missingResponse.Body.Close()
	if err != nil {
		t.Fatalf("read missing issue path body: %v", err)
	}
	if missingResponse.StatusCode != http.StatusNotFound {
		t.Fatalf("missing issue path status = %d, want %d", missingResponse.StatusCode, http.StatusNotFound)
	}
	if len(strings.TrimSpace(string(missingBody))) == 0 {
		t.Fatalf("missing issue path body empty: %s", missingBody)
	}

	apiResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/api/board")
	if err != nil {
		t.Fatalf("get board api: %v", err)
	}
	apiBody, err := io.ReadAll(apiResponse.Body)
	apiResponse.Body.Close()
	if err != nil {
		t.Fatalf("read board api body: %v", err)
	}
	if apiResponse.StatusCode != http.StatusOK {
		t.Fatalf("board api status = %d, want %d", apiResponse.StatusCode, http.StatusOK)
	}
	var payload struct {
		ProjectID    string `json:"project_id"`
		GeneratedAt  string `json:"generated_at"`
		StatusCounts []struct {
			EffectiveStatus string `json:"effective_status"`
			Count           int    `json:"count"`
		} `json:"status_counts"`
		ReviewRequests []struct {
			ID              string `json:"id"`
			TargetEventID   int64  `json:"target_event_id"`
			TargetFreshness string `json:"target_freshness"`
			ReviewClaimable bool   `json:"review_claimable"`
		} `json:"review_requests"`
	}
	if err := json.Unmarshal(apiBody, &payload); err != nil {
		t.Fatalf("decode board api response: %v\nbody: %s", err, apiBody)
	}
	if payload.GeneratedAt == "" {
		t.Fatalf("board api payload missing generated_at: %s", apiBody)
	}
	if payload.StatusCounts == nil {
		t.Fatalf("board api payload missing status counts: %s", apiBody)
	}

	dbPath := mustProjectDatabasePath(t, env)
	projectDB, err := sqlite.Open(context.Background(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open project db for project_id check: %v", err)
	}
	var wantProjectID string
	if err := projectDB.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&wantProjectID)
	}); err != nil {
		_ = projectDB.Close(context.Background())
		t.Fatalf("read projects.id: %v", err)
	}
	if closeErr := projectDB.Close(context.Background()); closeErr != nil {
		t.Fatalf("close project db: %v", closeErr)
	}
	if payload.ProjectID != wantProjectID {
		t.Fatalf("board api project_id = %q, want %q", payload.ProjectID, wantProjectID)
	}

	issueAPIRsp, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/api/issues/" + openIssue.DisplayID)
	if err != nil {
		t.Fatalf("get issue detail api: %v", err)
	}
	issueAPIBody, err := io.ReadAll(issueAPIRsp.Body)
	issueAPIRsp.Body.Close()
	if err != nil {
		t.Fatalf("read issue detail api body: %v", err)
	}
	if issueAPIRsp.StatusCode != http.StatusOK {
		t.Fatalf("issue detail api status = %d, want %d", issueAPIRsp.StatusCode, http.StatusOK)
	}
	var detailPayload struct {
		ProjectID     string `json:"project_id"`
		PromptContext *struct {
			IsClaimable     bool    `json:"is_claimable"`
			IsBlocked       bool    `json:"is_blocked"`
			ResumeAttemptID *string `json:"resume_attempt_id"`
		} `json:"prompt_context"`
	}
	if err := json.Unmarshal(issueAPIBody, &detailPayload); err != nil {
		t.Fatalf("decode issue detail api: %v\nbody: %s", err, issueAPIBody)
	}
	if detailPayload.ProjectID != wantProjectID {
		t.Fatalf("issue detail project_id = %q, want %q", detailPayload.ProjectID, wantProjectID)
	}
	if detailPayload.PromptContext == nil || detailPayload.PromptContext.IsClaimable || detailPayload.PromptContext.IsBlocked || detailPayload.PromptContext.ResumeAttemptID != nil {
		t.Fatalf("open issue prompt_context = %+v, want non-claimable unblocked nil resume", detailPayload.PromptContext)
	}
	detailETag := issueAPIRsp.Header.Get("ETag")
	condReq, err := http.NewRequest(http.MethodGet, strings.TrimSuffix(endpoint, "/")+"/api/issues/"+openIssue.DisplayID, nil)
	if err != nil {
		t.Fatalf("construct conditional issue request: %v", err)
	}
	condReq.Header.Set("If-None-Match", detailETag)
	condResp, err := client.Do(condReq)
	if err != nil {
		t.Fatalf("conditional issue request: %v", err)
	}
	condResp.Body.Close()
	if condResp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional issue detail status = %d, want 304", condResp.StatusCode)
	}

	postRequest, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		t.Fatalf("construct POST request: %v", err)
	}
	postResponse, err := client.Do(postRequest)
	if err != nil {
		t.Fatalf("send POST request: %v", err)
	}
	postResponse.Body.Close()
	if postResponse.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want %d", postResponse.StatusCode, http.StatusMethodNotAllowed)
	}
	if got := postResponse.Header.Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("POST allow header = %q, want %q", got, "GET, HEAD")
	}

	hostRequest, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatalf("construct hostile request: %v", err)
	}
	hostRequest.Host = "example.com:8080"
	hostResponse, err := client.Do(hostRequest)
	if err != nil {
		t.Fatalf("send hostile host request: %v", err)
	}
	hostResponse.Body.Close()
	if hostResponse.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("host mismatch status = %d, want %d", hostResponse.StatusCode, http.StatusMisdirectedRequest)
	}

	baseURL := strings.TrimSuffix(endpoint, "/")
	// /api/issue-list contract checks on the live served binary.
	bareIssuesResp, err := client.Get(baseURL + "/api/issues")
	if err != nil {
		t.Fatalf("GET /api/issues: %v", err)
	}
	bareIssuesResp.Body.Close()
	if bareIssuesResp.StatusCode != http.StatusNotFound {
		t.Fatalf("bare GET /api/issues status = %d, want 404", bareIssuesResp.StatusCode)
	}

	listResp, err := client.Get(baseURL + "/api/issue-list?effective_status=open&limit=10")
	if err != nil {
		t.Fatalf("GET /api/issue-list: %v", err)
	}
	listBody, err := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if err != nil {
		t.Fatalf("read /api/issue-list body: %v", err)
	}
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/issue-list status = %d, want 200 (body=%s)", listResp.StatusCode, listBody)
	}
	var listPayload struct {
		Items []struct {
			DisplayID       string `json:"display_id"`
			EffectiveStatus string `json:"effective_status"`
		} `json:"items"`
		HasMore bool `json:"has_more"`
	}
	if err := json.Unmarshal(listBody, &listPayload); err != nil {
		t.Fatalf("decode /api/issue-list: %v", err)
	}
	if len(listPayload.Items) != 1 || listPayload.Items[0].DisplayID != openIssue.DisplayID || listPayload.Items[0].EffectiveStatus != "open" {
		t.Fatalf("unexpected /api/issue-list items: %+v", listPayload.Items)
	}
	for _, forbidden := range []string{"description", "acceptance_criteria", "created_by_session_id", "archived_by_session_id", "lease_token", "comparison_value"} {
		if strings.Contains(string(listBody), forbidden) {
			t.Fatalf("/api/issue-list leaked forbidden field %q", forbidden)
		}
	}

	headListReq, err := http.NewRequest(http.MethodHead, baseURL+"/api/issue-list?effective_status=open&limit=10", nil)
	if err != nil {
		t.Fatalf("construct HEAD /api/issue-list: %v", err)
	}
	headListResp, err := client.Do(headListReq)
	if err != nil {
		t.Fatalf("HEAD /api/issue-list: %v", err)
	}
	headListBody, _ := io.ReadAll(headListResp.Body)
	headListResp.Body.Close()
	if headListResp.StatusCode != http.StatusOK || len(headListBody) != 0 {
		t.Fatalf("HEAD /api/issue-list = (%d, len=%d), want (200, len=0)", headListResp.StatusCode, len(headListBody))
	}

	badListResp, err := client.Get(baseURL + "/api/issue-list?effective_status=bogus")
	if err != nil {
		t.Fatalf("GET invalid /api/issue-list: %v", err)
	}
	badListResp.Body.Close()
	if badListResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid /api/issue-list status = %d, want 400", badListResp.StatusCode)
	}

	postListReq, err := http.NewRequest(http.MethodPost, baseURL+"/api/issue-list", nil)
	if err != nil {
		t.Fatalf("construct POST /api/issue-list: %v", err)
	}
	postListResp, err := client.Do(postListReq)
	if err != nil {
		t.Fatalf("POST /api/issue-list: %v", err)
	}
	postListResp.Body.Close()
	if postListResp.StatusCode != http.StatusMethodNotAllowed || postListResp.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST /api/issue-list = (%d, Allow=%q), want (405, GET, HEAD)", postListResp.StatusCode, postListResp.Header.Get("Allow"))
	}

	originListReq, err := http.NewRequest(http.MethodGet, baseURL+"/api/issue-list", nil)
	if err != nil {
		t.Fatalf("construct bad Origin /api/issue-list: %v", err)
	}
	originListReq.Header.Set("Origin", "https://evil.example")
	originListResp, err := client.Do(originListReq)
	if err != nil {
		t.Fatalf("bad Origin /api/issue-list: %v", err)
	}
	originListResp.Body.Close()
	if originListResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad Origin /api/issue-list status = %d, want 403", originListResp.StatusCode)
	}

	hostListReq, err := http.NewRequest(http.MethodGet, baseURL+"/api/issue-list", nil)
	if err != nil {
		t.Fatalf("construct bad Host /api/issue-list: %v", err)
	}
	hostListReq.Host = "example.com:8080"
	hostListResp, err := client.Do(hostListReq)
	if err != nil {
		t.Fatalf("bad Host /api/issue-list: %v", err)
	}
	hostListResp.Body.Close()
	if hostListResp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("bad Host /api/issue-list status = %d, want 421", hostListResp.StatusCode)
	}

	stopIntegrationBoardServer(t, server)
	if err := server.waitForExit(t); err != nil {
		t.Fatalf("wait for board server exit: %v", err)
	}
}

func TestIntegrationBoardServeSSE(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)
	_ = mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Initial SSE issue", "status": "ready",
	})

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := strings.TrimSuffix(server.waitForEndpoint(t), "/")

	headReq, err := http.NewRequest(http.MethodHead, endpoint+"/api/events", nil)
	if err != nil {
		t.Fatalf("construct HEAD /api/events: %v", err)
	}
	headResp, err := (&http.Client{Timeout: integrationTimeout}).Do(headReq)
	if err != nil {
		t.Fatalf("HEAD /api/events: %v", err)
	}
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD /api/events status = %d, want %d", headResp.StatusCode, http.StatusOK)
	}
	if ct := headResp.Header.Get("Content-Type"); ct != "text/event-stream; charset=utf-8" {
		t.Fatalf("HEAD Content-Type = %q, want text/event-stream; charset=utf-8", ct)
	}

	sseCtx, cancelSSE := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, endpoint+"/api/events", nil)
	if err != nil {
		t.Fatalf("construct GET /api/events: %v", err)
	}
	sseResp, err := (&http.Client{}).Do(sseReq)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/events status = %d, want %d", sseResp.StatusCode, http.StatusOK)
	}

	chunks := make(chan string, 16)
	go func() {
		defer close(chunks)
		reader := bufio.NewReader(sseResp.Body)
		var buf strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if line != "" {
				buf.WriteString(line)
				if line == "\n" {
					chunks <- buf.String()
					buf.Reset()
				}
			}
			if err != nil {
				return
			}
		}
	}()

	waitChunk := func(substr string) string {
		t.Helper()
		timer := time.NewTimer(integrationTimeout)
		defer timer.Stop()
		for {
			select {
			case chunk, ok := <-chunks:
				if !ok {
					t.Fatalf("SSE stream closed before %q", substr)
				}
				if strings.Contains(chunk, substr) {
					return chunk
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for SSE chunk %q", substr)
			}
		}
	}
	extractWatermark := func(chunk string) string {
		t.Helper()
		for _, line := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(line, "data: ") {
				var payload struct {
					Watermark string `json:"watermark"`
				}
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload); err != nil {
					t.Fatalf("decode SSE data payload %q: %v", line, err)
				}
				return payload.Watermark
			}
		}
		t.Fatalf("SSE chunk missing data line: %q", chunk)
		return ""
	}

	client := &http.Client{Timeout: integrationTimeout}
	initialBoardResp, err := client.Get(endpoint + "/api/board")
	if err != nil {
		t.Fatalf("get initial /api/board: %v", err)
	}
	_, _ = io.ReadAll(initialBoardResp.Body)
	initialBoardResp.Body.Close()
	if initialBoardResp.StatusCode != http.StatusOK {
		t.Fatalf("initial /api/board status = %d, want %d", initialBoardResp.StatusCode, http.StatusOK)
	}
	initialBoardETag := initialBoardResp.Header.Get("ETag")
	if !strings.HasPrefix(initialBoardETag, `"`) || !strings.HasSuffix(initialBoardETag, `"`) {
		t.Fatalf("initial /api/board ETag = %q, want quoted strong ETag", initialBoardETag)
	}

	waitChunk("retry: 2000\n")
	readyChunk := waitChunk("event: ready\n")
	readyWatermark := extractWatermark(readyChunk)
	if readyWatermark == "" {
		t.Fatalf("ready SSE watermark is empty in chunk %q", readyChunk)
	}

	_ = mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Cross-process SSE trigger", "status": "open",
	})
	changedChunk := waitChunk("event: board_changed\n")
	changedWatermark := extractWatermark(changedChunk)
	if changedWatermark == "" {
		t.Fatalf("board_changed SSE watermark is empty in chunk %q", changedChunk)
	}
	if changedWatermark == readyWatermark {
		t.Fatalf("board_changed watermark %q equals ready watermark %q", changedWatermark, readyWatermark)
	}

	afterChangeReq, err := http.NewRequest(http.MethodGet, endpoint+"/api/board", nil)
	if err != nil {
		t.Fatalf("construct conditional /api/board after change: %v", err)
	}
	afterChangeReq.Header.Set("If-None-Match", initialBoardETag)
	afterChangeResp, err := client.Do(afterChangeReq)
	if err != nil {
		t.Fatalf("GET conditional /api/board after change: %v", err)
	}
	_, _ = io.ReadAll(afterChangeResp.Body)
	afterChangeResp.Body.Close()
	if afterChangeResp.StatusCode != http.StatusOK {
		t.Fatalf("post-change /api/board status = %d, want %d", afterChangeResp.StatusCode, http.StatusOK)
	}
	afterChangeETag := afterChangeResp.Header.Get("ETag")
	if afterChangeETag == "" || afterChangeETag == initialBoardETag || !strings.HasPrefix(afterChangeETag, `"`) || !strings.HasSuffix(afterChangeETag, `"`) {
		t.Fatalf("post-change /api/board ETag = %q, want new quoted strong ETag different from %q", afterChangeETag, initialBoardETag)
	}

	cancelSSE()
	_ = sseResp.Body.Close()

	stopIntegrationBoardServer(t, server)
	if err := server.waitForExit(t); err != nil {
		t.Fatalf("wait for board server exit: %v", err)
	}
}

func TestIntegrationBoardServeSearch(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	issue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board search issue", "status": "ready",
	})
	commentResult := callIntegrationTool(t, session, "add_comment", map[string]any{
		"issue_id": issue.DisplayID,
		"content":  "board_search_comment_token",
	})
	if commentResult.IsError {
		t.Fatalf("add_comment result = %#v", commentResult)
	}
	decisionResult := callIntegrationTool(t, session, "record_decision", map[string]any{
		"issue_id": issue.DisplayID,
		"title":    "board_search_decision_token",
		"summary":  "board search decision summary",
		"content":  "board_search_decision_content",
		"status":   "active",
	})
	if decisionResult.IsError {
		t.Fatalf("record_decision result = %#v", decisionResult)
	}

	databasePath := mustProjectDatabasePath(t, env)
	db, err := sqlite.Open(context.Background(), databasePath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open project database: %v", err)
	}
	defer func() {
		if closeErr := db.Close(context.Background()); closeErr != nil {
			t.Fatalf("close project database: %v", closeErr)
		}
	}()
	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatalf("new review repository: %v", err)
	}
	targetVersion, targetEventID := currentReviewTarget(t, db, issue.ID)
	reviewCreated, err := reviewRepository.CreateReviewRequest(context.Background(), ports.CreateReviewRequestCommand{
		RequestID: newIntegrationULID(t), TargetID: newIntegrationULID(t),
		Purposes:           []string{"implementation"},
		IssueID:            issue.ID,
		TargetIssueVersion: targetVersion,
		TargetEventID:      targetEventID,
		ArtifactIDs:        []string{"board_search_review_token"},
		OccurredAt:         time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create review request: %v", err)
	}
	var review struct {
		ID string `json:"id"`
	}
	review.ID = reviewCreated.Request.ID
	claimResult := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id":      issue.DisplayID,
		"lease_seconds": 60,
	})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeIntegrationResult(t, claimResult, &claim)
	if claimResult.IsError || claim.Attempt.ID == "" {
		t.Fatalf("claim_issue result = %#v, decoded = %#v", claimResult, claim)
	}
	noteResult := callIntegrationTool(t, session, "save_attempt_note", map[string]any{
		"attempt_id":  claim.Attempt.ID,
		"lease_token": claim.LeaseToken,
		"kind":        "checkpoint",
		"content":     "board_search_attempt_note_token",
	})
	if noteResult.IsError {
		t.Fatalf("save_attempt_note result = %#v", noteResult)
	}

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := server.waitForEndpoint(t)
	client := &http.Client{Timeout: integrationTimeout}

	searchURL := strings.TrimSuffix(endpoint, "/") + "/api/search?q=board_search_comment_token&entity_type=comment"
	searchResponse, err := client.Get(searchURL)
	if err != nil {
		t.Fatalf("get comment search api: %v", err)
	}
	searchBody, err := io.ReadAll(searchResponse.Body)
	searchResponse.Body.Close()
	if err != nil {
		t.Fatalf("read comment search api body: %v", err)
	}
	if searchResponse.StatusCode != http.StatusOK {
		t.Fatalf("comment search api status = %d, want %d, body: %s", searchResponse.StatusCode, http.StatusOK, string(searchBody))
	}
	var searchPayload struct {
		Results []struct {
			EntityType string  `json:"entity_type"`
			EntityID   string  `json:"entity_id"`
			IssueID    *string `json:"issue_id"`
			Title      string  `json:"title"`
		} `json:"results"`
	}
	if err := json.Unmarshal(searchBody, &searchPayload); err != nil {
		t.Fatalf("decode comment search api response: %v\nbody: %s", err, string(searchBody))
	}
	if len(searchPayload.Results) == 0 || searchPayload.Results[0].EntityType != "comment" {
		t.Fatalf("comment search payload = %#v", searchPayload)
	}

	pageURL := strings.TrimSuffix(endpoint, "/") + "/search?q=board_search_decision_token"
	pageResponse, err := client.Get(pageURL)
	if err != nil {
		t.Fatalf("get search page: %v", err)
	}
	pageBody, err := io.ReadAll(pageResponse.Body)
	pageResponse.Body.Close()
	if err != nil {
		t.Fatalf("read search page body: %v", err)
	}
	if pageResponse.StatusCode != http.StatusOK {
		t.Fatalf("search page status = %d, want %d", pageResponse.StatusCode, http.StatusOK)
	}
	if !strings.Contains(string(pageBody), `href="/issues/`+issue.DisplayID+`"`) {
		t.Fatalf("search page missing issue link for %q: %s", issue.DisplayID, string(pageBody))
	}
	if !strings.Contains(string(pageBody), "board_search_decision_token") {
		t.Fatalf("search page missing decision token output: %s", string(pageBody))
	}

	hyphenSearchResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/api/search?q=multi-project")
	if err != nil {
		t.Fatalf("get hyphenated plain-text search api: %v", err)
	}
	hyphenBody, err := io.ReadAll(hyphenSearchResponse.Body)
	hyphenSearchResponse.Body.Close()
	if err != nil {
		t.Fatalf("read hyphenated plain-text search api body: %v", err)
	}
	if hyphenSearchResponse.StatusCode != http.StatusOK {
		t.Fatalf("hyphenated plain-text search api status = %d, want %d, body: %s", hyphenSearchResponse.StatusCode, http.StatusOK, string(hyphenBody))
	}

	directIssueResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/api/search?q=" + issue.DisplayID)
	if err != nil {
		t.Fatalf("get direct issue search api: %v", err)
	}
	directIssueBody, err := io.ReadAll(directIssueResponse.Body)
	directIssueResponse.Body.Close()
	if err != nil {
		t.Fatalf("read direct issue search api body: %v", err)
	}
	if directIssueResponse.StatusCode != http.StatusOK {
		t.Fatalf("direct issue search api status = %d, want %d, body: %s", directIssueResponse.StatusCode, http.StatusOK, string(directIssueBody))
	}
	var directPayload struct {
		Results []struct {
			EntityType string  `json:"entity_type"`
			IssueID    *string `json:"issue_id"`
		} `json:"results"`
	}
	if err := json.Unmarshal(directIssueBody, &directPayload); err != nil {
		t.Fatalf("decode direct issue search api response: %v\nbody: %s", err, string(directIssueBody))
	}
	if len(directPayload.Results) == 0 || directPayload.Results[0].EntityType != "issue" || directPayload.Results[0].IssueID == nil || *directPayload.Results[0].IssueID != issue.DisplayID {
		t.Fatalf("direct issue search payload = %#v, want first result issue %q", directPayload, issue.DisplayID)
	}

	invalidSearchResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/api/search?q=board_search_decision_token&entity_type=invalid")
	if err != nil {
		t.Fatalf("get invalid search api: %v", err)
	}
	invalidBody, err := io.ReadAll(invalidSearchResponse.Body)
	invalidSearchResponse.Body.Close()
	if err != nil {
		t.Fatalf("read invalid search api body: %v", err)
	}
	if invalidSearchResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid search api status = %d, want %d, body: %s", invalidSearchResponse.StatusCode, http.StatusBadRequest, string(invalidBody))
	}
	var invalidPayload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(invalidBody, &invalidPayload); err != nil {
		t.Fatalf("decode invalid search api response: %v\nbody: %s", err, string(invalidBody))
	}
	if strings.TrimSpace(invalidPayload.Error) == "" {
		t.Fatalf("invalid search api returned empty error message: %s", string(invalidBody))
	}

	issue2 := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board search issue 2", "status": "ready",
	})
	issue3 := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board search issue 3", "status": "ready",
	})
	for _, issueRef := range []boardIssueRef{issue2, issue3} {
		if result := callIntegrationTool(t, session, "add_comment", map[string]any{"issue_id": issueRef.DisplayID, "content": "board_search_cursor_token"}); result.IsError {
			t.Fatalf("add_comment for cursor token failed: %#v", result)
		}
	}

	cursorSearchURL := strings.TrimSuffix(endpoint, "/") + "/api/search?q=board_search_cursor_token&entity_type=comment&limit=1"
	cursorResponse, err := client.Get(cursorSearchURL)
	if err != nil {
		t.Fatalf("get cursor search api: %v", err)
	}
	cursorBody, err := io.ReadAll(cursorResponse.Body)
	cursorResponse.Body.Close()
	if err != nil {
		t.Fatalf("read cursor search api body: %v", err)
	}
	if cursorResponse.StatusCode != http.StatusOK {
		t.Fatalf("cursor search api status = %d, want %d, body: %s", cursorResponse.StatusCode, http.StatusOK, string(cursorBody))
	}
	var cursorPayload struct {
		Results    []map[string]any `json:"results"`
		NextCursor *string          `json:"next_cursor"`
		HasMore    bool             `json:"has_more"`
	}
	if err := json.Unmarshal(cursorBody, &cursorPayload); err != nil {
		t.Fatalf("decode cursor search api response: %v\nbody: %s", err, string(cursorBody))
	}
	if len(cursorPayload.Results) == 0 || cursorPayload.NextCursor == nil || !cursorPayload.HasMore {
		t.Fatalf("cursor search payload = %#v", cursorPayload)
	}
	cursorFollowURL := strings.TrimSuffix(endpoint, "/") + "/api/search?q=board_search_cursor_token&entity_type=comment&limit=1&cursor=" + url.QueryEscape(*cursorPayload.NextCursor)
	cursorFollowResponse, err := client.Get(cursorFollowURL)
	if err != nil {
		t.Fatalf("get cursor follow-up search api: %v", err)
	}
	cursorFollowBody, err := io.ReadAll(cursorFollowResponse.Body)
	cursorFollowResponse.Body.Close()
	if err != nil {
		t.Fatalf("read cursor follow-up search api body: %v", err)
	}
	if cursorFollowResponse.StatusCode != http.StatusOK {
		t.Fatalf("cursor follow-up search api status = %d, want %d, body: %s", cursorFollowResponse.StatusCode, http.StatusOK, string(cursorFollowBody))
	}

	newCommentToken := fmt.Sprintf("board_search_live_%d", time.Now().UnixNano())
	newCommentResult := callIntegrationTool(t, session, "add_comment", map[string]any{"issue_id": issue.DisplayID, "content": newCommentToken})
	if newCommentResult.IsError {
		t.Fatalf("add_comment for live token failed: %#v", newCommentResult)
	}
	liveSearchResponse, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/api/search?q=" + url.QueryEscape(newCommentToken) + "&entity_type=comment")
	if err != nil {
		t.Fatalf("get live search api: %v", err)
	}
	liveSearchBody, err := io.ReadAll(liveSearchResponse.Body)
	liveSearchResponse.Body.Close()
	if err != nil {
		t.Fatalf("read live search api body: %v", err)
	}
	if liveSearchResponse.StatusCode != http.StatusOK {
		t.Fatalf("live search status = %d, want %d, body: %s", liveSearchResponse.StatusCode, http.StatusOK, string(liveSearchBody))
	}
	var livePayload struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(liveSearchBody, &livePayload); err != nil || len(livePayload.Results) == 0 {
		t.Fatalf("live search payload = %s, decode error = %v", string(liveSearchBody), err)
	}
}

func TestIntegrationBoardRefresh(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)
	issue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board refresh issue", "status": "open",
	})
	unrelatedIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board refresh unrelated issue", "status": "open",
	})

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := server.waitForEndpoint(t)
	client := &http.Client{Timeout: integrationTimeout}
	baseURL := strings.TrimSuffix(endpoint, "/")
	boardURL := baseURL + "/api/board"
	issueURL := baseURL + "/api/issues/" + issue.DisplayID

	initialResponse, err := client.Get(boardURL)
	if err != nil {
		t.Fatalf("get initial board api: %v", err)
	}
	initialBody, err := io.ReadAll(initialResponse.Body)
	initialResponse.Body.Close()
	if err != nil {
		t.Fatalf("read initial board api body: %v", err)
	}
	if initialResponse.StatusCode != http.StatusOK {
		t.Fatalf("initial board api status = %d, want %d", initialResponse.StatusCode, http.StatusOK)
	}
	initialETag := initialResponse.Header.Get("ETag")
	if initialETag == "" {
		t.Fatalf("initial board api missing ETag: %s", initialBody)
	}

	// Legacy HTML GET / and HEAD / still expose ETag and X-Board-ETag equal to /api/board.
	htmlResp, err := client.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("get legacy HTML board page: %v", err)
	}
	_, _ = io.ReadAll(htmlResp.Body)
	htmlResp.Body.Close()
	if htmlResp.StatusCode != http.StatusOK {
		t.Fatalf("legacy HTML board status = %d, want %d", htmlResp.StatusCode, http.StatusOK)
	}
	if got := htmlResp.Header.Get("ETag"); got != initialETag {
		t.Fatalf("legacy HTML GET ETag = %q, want %q", got, initialETag)
	}
	if got := htmlResp.Header.Get("X-Board-ETag"); got != initialETag {
		t.Fatalf("legacy HTML GET X-Board-ETag = %q, want %q", got, initialETag)
	}

	headHTMLReq, err := http.NewRequest(http.MethodHead, baseURL+"/", nil)
	if err != nil {
		t.Fatalf("construct HEAD / request: %v", err)
	}
	headHTMLResp, err := client.Do(headHTMLReq)
	if err != nil {
		t.Fatalf("HEAD / request: %v", err)
	}
	headHTMLResp.Body.Close()
	if headHTMLResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD / status = %d, want %d", headHTMLResp.StatusCode, http.StatusOK)
	}
	if got := headHTMLResp.Header.Get("ETag"); got != initialETag {
		t.Fatalf("legacy HTML HEAD ETag = %q, want %q", got, initialETag)
	}
	if got := headHTMLResp.Header.Get("X-Board-ETag"); got != initialETag {
		t.Fatalf("legacy HTML HEAD X-Board-ETag = %q, want %q", got, initialETag)
	}

	condHTMLReq, err := http.NewRequest(http.MethodGet, baseURL+"/", nil)
	if err != nil {
		t.Fatalf("construct conditional HTML / request: %v", err)
	}
	condHTMLReq.Header.Set("If-None-Match", initialETag)
	condHTMLResp, err := client.Do(condHTMLReq)
	if err != nil {
		t.Fatalf("GET conditional HTML /: %v", err)
	}
	condHTMLBody, err := io.ReadAll(condHTMLResp.Body)
	condHTMLResp.Body.Close()
	if err != nil {
		t.Fatalf("read conditional HTML body: %v", err)
	}
	if condHTMLResp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional HTML / status = %d, want %d", condHTMLResp.StatusCode, http.StatusNotModified)
	}
	if len(condHTMLBody) != 0 {
		t.Fatalf("conditional HTML / body length = %d, want 0", len(condHTMLBody))
	}
	if got := condHTMLResp.Header.Get("ETag"); got != initialETag {
		t.Fatalf("conditional HTML / ETag = %q, want %q", got, initialETag)
	}
	if got := condHTMLResp.Header.Get("X-Board-ETag"); got != initialETag {
		t.Fatalf("conditional HTML / X-Board-ETag = %q, want %q", got, initialETag)
	}

	conditionalRequest, err := http.NewRequest(http.MethodGet, boardURL, nil)
	if err != nil {
		t.Fatalf("construct initial conditional board request: %v", err)
	}
	conditionalRequest.Header.Set("If-None-Match", initialETag)
	conditionalResponse, err := client.Do(conditionalRequest)
	if err != nil {
		t.Fatalf("get initial conditional board api: %v", err)
	}
	conditionalBody, err := io.ReadAll(conditionalResponse.Body)
	conditionalResponse.Body.Close()
	if err != nil {
		t.Fatalf("read initial conditional body: %v", err)
	}
	if conditionalResponse.StatusCode != http.StatusNotModified {
		t.Fatalf("initial conditional board api status = %d, want %d", conditionalResponse.StatusCode, http.StatusNotModified)
	}
	if len(conditionalBody) != 0 {
		t.Fatalf("initial conditional board api body length = %d, want 0", len(conditionalBody))
	}

	// Independent /api/issues/{id} validator namespace.
	initialIssueResp, err := client.Get(issueURL)
	if err != nil {
		t.Fatalf("get initial issue api: %v", err)
	}
	_, _ = io.ReadAll(initialIssueResp.Body)
	initialIssueResp.Body.Close()
	if initialIssueResp.StatusCode != http.StatusOK {
		t.Fatalf("initial issue api status = %d, want %d", initialIssueResp.StatusCode, http.StatusOK)
	}
	initialIssueETag := initialIssueResp.Header.Get("ETag")
	if !strings.HasPrefix(initialIssueETag, `"`) || !strings.HasSuffix(initialIssueETag, `"`) {
		t.Fatalf("initial issue api ETag = %q, want quoted strong ETag", initialIssueETag)
	}
	if initialIssueETag == initialETag {
		t.Fatalf("issue api ETag %q should differ from board api ETag %q", initialIssueETag, initialETag)
	}

	crossValidatorReq, err := http.NewRequest(http.MethodGet, issueURL, nil)
	if err != nil {
		t.Fatalf("construct cross-validator issue request: %v", err)
	}
	crossValidatorReq.Header.Set("If-None-Match", initialETag)
	crossValidatorResp, err := client.Do(crossValidatorReq)
	if err != nil {
		t.Fatalf("get cross-validator issue api: %v", err)
	}
	_, _ = io.ReadAll(crossValidatorResp.Body)
	crossValidatorResp.Body.Close()
	if crossValidatorResp.StatusCode != http.StatusOK {
		t.Fatalf("issue api with board ETag status = %d, want %d", crossValidatorResp.StatusCode, http.StatusOK)
	}

	condIssueReq, err := http.NewRequest(http.MethodGet, issueURL, nil)
	if err != nil {
		t.Fatalf("construct initial conditional issue request: %v", err)
	}
	condIssueReq.Header.Set("If-None-Match", initialIssueETag)
	condIssueResp, err := client.Do(condIssueReq)
	if err != nil {
		t.Fatalf("get initial conditional issue api: %v", err)
	}
	condIssueBody, err := io.ReadAll(condIssueResp.Body)
	condIssueResp.Body.Close()
	if err != nil {
		t.Fatalf("read initial conditional issue body: %v", err)
	}
	if condIssueResp.StatusCode != http.StatusNotModified {
		t.Fatalf("initial conditional issue api status = %d, want %d", condIssueResp.StatusCode, http.StatusNotModified)
	}
	if len(condIssueBody) != 0 {
		t.Fatalf("initial conditional issue body length = %d, want 0", len(condIssueBody))
	}
	if got := condIssueResp.Header.Get("ETag"); got != initialIssueETag {
		t.Fatalf("initial conditional issue ETag = %q, want %q", got, initialIssueETag)
	}

	// Updating an unrelated issue changes /api/board while /api/issues/{issue} stays 304.
	unrelatedUpdate := callIntegrationTool(t, session, "update_issue", map[string]any{
		"issue_id":         unrelatedIssue.DisplayID,
		"expected_version": 1,
		"changes":          map[string]any{"title": "Board refresh unrelated issue revised"},
	})
	if unrelatedUpdate.IsError {
		t.Fatalf("update_issue unrelated result = %#v", unrelatedUpdate)
	}

	boardAfterUnrelatedReq, err := http.NewRequest(http.MethodGet, boardURL, nil)
	if err != nil {
		t.Fatalf("construct board after unrelated update request: %v", err)
	}
	boardAfterUnrelatedReq.Header.Set("If-None-Match", initialETag)
	boardAfterUnrelatedResp, err := client.Do(boardAfterUnrelatedReq)
	if err != nil {
		t.Fatalf("get board after unrelated update: %v", err)
	}
	_, _ = io.ReadAll(boardAfterUnrelatedResp.Body)
	boardAfterUnrelatedResp.Body.Close()
	if boardAfterUnrelatedResp.StatusCode != http.StatusOK {
		t.Fatalf("board after unrelated update status = %d, want %d", boardAfterUnrelatedResp.StatusCode, http.StatusOK)
	}
	boardAfterUnrelatedETag := boardAfterUnrelatedResp.Header.Get("ETag")
	if boardAfterUnrelatedETag == "" || boardAfterUnrelatedETag == initialETag {
		t.Fatalf("board ETag after unrelated update = %q, want changed from %q", boardAfterUnrelatedETag, initialETag)
	}

	issueAfterUnrelatedReq, err := http.NewRequest(http.MethodGet, issueURL, nil)
	if err != nil {
		t.Fatalf("construct issue after unrelated update request: %v", err)
	}
	issueAfterUnrelatedReq.Header.Set("If-None-Match", initialIssueETag)
	issueAfterUnrelatedResp, err := client.Do(issueAfterUnrelatedReq)
	if err != nil {
		t.Fatalf("get issue after unrelated update: %v", err)
	}
	issueAfterUnrelatedBody, err := io.ReadAll(issueAfterUnrelatedResp.Body)
	issueAfterUnrelatedResp.Body.Close()
	if err != nil {
		t.Fatalf("read issue after unrelated update body: %v", err)
	}
	if issueAfterUnrelatedResp.StatusCode != http.StatusNotModified {
		t.Fatalf("issue after unrelated update status = %d, want %d", issueAfterUnrelatedResp.StatusCode, http.StatusNotModified)
	}
	if len(issueAfterUnrelatedBody) != 0 {
		t.Fatalf("issue after unrelated update body length = %d, want 0", len(issueAfterUnrelatedBody))
	}

	updateResult := callIntegrationTool(t, session, "update_issue", map[string]any{
		"issue_id":         issue.DisplayID,
		"expected_version": 1,
		"changes":          map[string]any{"title": "Board refresh issue revised"},
	})
	if updateResult.IsError {
		t.Fatalf("update_issue result = %#v", updateResult)
	}

	changedRequest, err := http.NewRequest(http.MethodGet, boardURL, nil)
	if err != nil {
		t.Fatalf("construct changed board request: %v", err)
	}
	changedRequest.Header.Set("If-None-Match", boardAfterUnrelatedETag)
	changedResponse, err := client.Do(changedRequest)
	if err != nil {
		t.Fatalf("get changed board api: %v", err)
	}
	changedBody, err := io.ReadAll(changedResponse.Body)
	changedResponse.Body.Close()
	if err != nil {
		t.Fatalf("read changed board api body: %v", err)
	}
	if changedResponse.StatusCode != http.StatusOK {
		t.Fatalf("changed board api status = %d, want %d", changedResponse.StatusCode, http.StatusOK)
	}
	changedETag := changedResponse.Header.Get("ETag")
	if changedETag == "" || changedETag == boardAfterUnrelatedETag {
		t.Fatalf("changed board api ETag = %q, want changed from %q", changedETag, boardAfterUnrelatedETag)
	}
	if len(changedBody) == 0 {
		t.Fatalf("changed board api body empty")
	}

	conditionalChangedRequest, err := http.NewRequest(http.MethodGet, boardURL, nil)
	if err != nil {
		t.Fatalf("construct conditional changed board request: %v", err)
	}
	conditionalChangedRequest.Header.Set("If-None-Match", changedETag)
	conditionalChangedResponse, err := client.Do(conditionalChangedRequest)
	if err != nil {
		t.Fatalf("get conditional changed board api: %v", err)
	}
	conditionalChangedBody, err := io.ReadAll(conditionalChangedResponse.Body)
	conditionalChangedResponse.Body.Close()
	if err != nil {
		t.Fatalf("read conditional changed board api body: %v", err)
	}
	if conditionalChangedResponse.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional changed board api status = %d, want %d", conditionalChangedResponse.StatusCode, http.StatusNotModified)
	}
	if len(conditionalChangedBody) != 0 {
		t.Fatalf("conditional changed board api body length = %d, want 0", len(conditionalChangedBody))
	}

	// Updating the target issue invalidates its own validator and returns the updated title.
	changedIssueReq, err := http.NewRequest(http.MethodGet, issueURL, nil)
	if err != nil {
		t.Fatalf("construct changed issue request: %v", err)
	}
	changedIssueReq.Header.Set("If-None-Match", initialIssueETag)
	changedIssueResp, err := client.Do(changedIssueReq)
	if err != nil {
		t.Fatalf("get changed issue api: %v", err)
	}
	changedIssueBody, err := io.ReadAll(changedIssueResp.Body)
	changedIssueResp.Body.Close()
	if err != nil {
		t.Fatalf("read changed issue api body: %v", err)
	}
	if changedIssueResp.StatusCode != http.StatusOK {
		t.Fatalf("changed issue api status = %d, want %d", changedIssueResp.StatusCode, http.StatusOK)
	}
	changedIssueETag := changedIssueResp.Header.Get("ETag")
	if changedIssueETag == "" || changedIssueETag == initialIssueETag {
		t.Fatalf("changed issue api ETag = %q, want changed from %q", changedIssueETag, initialIssueETag)
	}
	var updatedIssuePayload struct {
		Issue struct {
			Title string `json:"Title"`
		} `json:"Issue"`
	}
	if err := json.Unmarshal(changedIssueBody, &updatedIssuePayload); err != nil {
		t.Fatalf("decode changed issue payload: %v", err)
	}
	if updatedIssuePayload.Issue.Title != "Board refresh issue revised" {
		t.Fatalf("changed issue title = %q, want %q", updatedIssuePayload.Issue.Title, "Board refresh issue revised")
	}

	condChangedIssueReq, err := http.NewRequest(http.MethodGet, issueURL, nil)
	if err != nil {
		t.Fatalf("construct conditional changed issue request: %v", err)
	}
	condChangedIssueReq.Header.Set("If-None-Match", changedIssueETag)
	condChangedIssueResp, err := client.Do(condChangedIssueReq)
	if err != nil {
		t.Fatalf("get conditional changed issue api: %v", err)
	}
	condChangedIssueBody, err := io.ReadAll(condChangedIssueResp.Body)
	condChangedIssueResp.Body.Close()
	if err != nil {
		t.Fatalf("read conditional changed issue body: %v", err)
	}
	if condChangedIssueResp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional changed issue api status = %d, want %d", condChangedIssueResp.StatusCode, http.StatusNotModified)
	}
	if len(condChangedIssueBody) != 0 {
		t.Fatalf("conditional changed issue body length = %d, want 0", len(condChangedIssueBody))
	}

	// Vanished / missing issue returns 404.
	missingIssueResp, err := client.Get(baseURL + "/api/issues/ISSUE-999999")
	if err != nil {
		t.Fatalf("get missing issue api: %v", err)
	}
	_, _ = io.ReadAll(missingIssueResp.Body)
	missingIssueResp.Body.Close()
	if missingIssueResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing issue api status = %d, want %d", missingIssueResp.StatusCode, http.StatusNotFound)
	}
}

func findBoardAnchorHref(t *testing.T, body, displayID string) string {
	t.Helper()
	re := regexp.MustCompile(`<a[^>]*href="([^"]+)"[^>]*>([^<]*)</a>`)
	for _, match := range re.FindAllStringSubmatch(body, -1) {
		if strings.TrimSpace(match[2]) == displayID {
			return match[1]
		}
	}
	t.Fatalf("missing anchor for display ID %q in HTML body", displayID)
	return ""
}

func findBoardSVGAnchorHref(t *testing.T, body, displayID string) (string, string) {
	t.Helper()
	re := regexp.MustCompile(`<a[^>]*href="([^"]+)"[^>]*aria-label="([^"]+)"[^>]*>.*?</a>`)
	for _, match := range re.FindAllStringSubmatch(body, -1) {
		if match[2] == displayID {
			return match[1], match[2]
		}
	}
	t.Fatalf("missing svg anchor for display ID %q in HTML body", displayID)
	return "", ""
}

type integrationBoardServer struct {
	cmd       *exec.Cmd
	output    *capturedOutput
	endpointC chan string
	doneC     chan error

	exitedMu sync.Mutex
	exited   bool
}

func (server *integrationBoardServer) hasExited() bool {
	server.exitedMu.Lock()
	defer server.exitedMu.Unlock()
	return server.exited
}

func launchIntegrationBoardServer(t *testing.T, env integrationEnvironment, httpAddress string) *integrationBoardServer {
	t.Helper()
	args := []string{"--data-root", env.dataRoot, "board", "--serve", "--http-address", httpAddress}
	cmd := exec.Command(integrationBinary, args...)
	cmd.Dir = env.repository

	stdoutReader, stdoutWriter := io.Pipe()
	stderrReader, stderrWriter := io.Pipe()
	output := &capturedOutput{}
	server := &integrationBoardServer{
		cmd:       cmd,
		output:    output,
		endpointC: make(chan string, 1),
		doneC:     make(chan error, 1),
	}
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter

	if err := cmd.Start(); err != nil {
		t.Fatalf("start integration board server: %v", err)
	}

	var readersWG sync.WaitGroup
	readersWG.Add(2)
	go func() {
		defer readersWG.Done()
		scanner := bufio.NewScanner(stdoutReader)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			output.WriteString(line + "\n")
			if endpoint := parseIntegrationBoardServeURL(line); endpoint != "" {
				select {
				case server.endpointC <- endpoint:
				default:
				}
			}
		}
		_ = scanner.Err()
		_ = stdoutReader.Close()
	}()
	go func() {
		defer readersWG.Done()
		scanner := bufio.NewScanner(stderrReader)
		for scanner.Scan() {
			output.WriteString(scanner.Text() + "\n")
		}
		_ = scanner.Err()
		_ = stderrReader.Close()
	}()
	go func() {
		err := cmd.Wait()
		_ = stdoutWriter.Close()
		_ = stderrWriter.Close()
		readersWG.Wait()
		server.exitedMu.Lock()
		server.exited = true
		server.exitedMu.Unlock()
		server.doneC <- err
	}()
	return server
}

func (server *integrationBoardServer) waitForEndpoint(t *testing.T) string {
	t.Helper()
	deadline := time.NewTimer(integrationTimeout)
	defer deadline.Stop()
	for {
		select {
		case endpoint := <-server.endpointC:
			return endpoint
		case err := <-server.doneC:
			t.Fatalf("integration board server exited before listening: %v\noutput:\n%s", err, server.output.String())
		case <-deadline.C:
			t.Fatalf("timed out waiting for integration board server endpoint\noutput:\n%s", server.output.String())
		}
	}
}

func (server *integrationBoardServer) waitForExit(t *testing.T) error {
	t.Helper()
	if server.hasExited() {
		return nil
	}
	select {
	case err := <-server.doneC:
		return err
	case <-time.After(integrationTimeout):
		t.Fatalf("timed out waiting for integration board server exit\noutput:\n%s", server.output.String())
		return nil
	}
}

func stopIntegrationBoardServer(t *testing.T, server *integrationBoardServer) {
	t.Helper()
	if server == nil || server.cmd == nil || server.cmd.Process == nil {
		return
	}
	if server.hasExited() {
		return
	}
	if err := server.cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
		_ = server.cmd.Process.Kill()
	}
	select {
	case <-server.doneC:
	case <-time.After(2 * time.Second):
		_ = server.cmd.Process.Kill()
		select {
		case <-server.doneC:
		case <-time.After(integrationTimeout):
		}
	}
}

func parseIntegrationBoardServeURL(line string) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	return ""
}

func TestIntegrationGraphProjectionStaysBoundedWithLargeBodies(t *testing.T) {
	t.Parallel()
	const largeGraphFixtureTimeout = 30 * time.Second

	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	root := mustCreateBoardIssueWithTimeout(t, session, map[string]any{"type": "task", "title": "Root graph", "status": "ready"}, largeGraphFixtureTimeout)
	for i := 0; i < 99; i++ {
		issue := mustCreateBoardIssueWithTimeout(t, session, map[string]any{
			"type": "task", "title": "Graph node " + string(rune('A'+i%26)), "status": "ready",
			"description": strings.Repeat("long-body-", 2000),
		}, largeGraphFixtureTimeout)
		result := callIntegrationToolWithTimeout(t, session, "manage_issue_relation", map[string]any{
			"action": "add", "source_issue_id": issue.DisplayID, "target_issue_id": root.DisplayID, "relation_type": "blocks",
		}, largeGraphFixtureTimeout)
		if result.IsError {
			t.Fatalf("manage_issue_relation %d error = %#v", i, result)
		}
	}

	graphResult := callIntegrationToolWithTimeout(t, session, "get_issue_graph", map[string]any{
		"root_issue_id": root.DisplayID, "depth": 1, "max_nodes": 100,
	}, largeGraphFixtureTimeout)
	if graphResult.IsError {
		t.Fatalf("get_issue_graph error = %#v", graphResult)
	}
	data, err := json.Marshal(graphResult.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if len(data) > 96*1024 {
		t.Fatalf("graph payload size = %d bytes, want <= %d", len(data), 96*1024)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("decode graph payload: %v", err)
	}
	nodes, ok := payload["nodes"].([]any)
	if !ok || len(nodes) != 100 {
		t.Fatalf("graph nodes = %#v", payload["nodes"])
	}
	for index, entry := range nodes {
		node, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("graph node %d = %#v", index, entry)
		}
		for _, field := range []string{"description", "acceptance_criteria", "labels", "parent_issue_id", "blocked_reason", "created_at", "updated_at", "closed_at", "archived_at", "active_attempt_id"} {
			if _, exists := node[field]; exists {
				t.Fatalf("graph node %d unexpectedly includes %q: %#v", index, field, node)
			}
		}
	}
}

type boardIssueRef struct {
	ID        string
	DisplayID string
}

func mustCreateBoardIssue(t *testing.T, session *mcp.ClientSession, arguments map[string]any) boardIssueRef {
	t.Helper()
	return mustCreateBoardIssueWithTimeout(t, session, arguments, integrationTimeout)
}

// TestIntegrationBoardTruncationReportsTrueEntryPoints verifies that when
// the planning graph is truncated, the board still reports an entry-point
// *count* computed over the whole snapshot rather than over retained nodes,
// and marks the graph truncated. With include_terminal=false the board
// excludes done/cancelled issues from the node budget, so enough non-terminal
// issues are created to exceed the 100-node budget.
//
// ISSUE-225 Q2 bounded the serialized list: the count still covers every
// claimable issue, so truncation never shrinks how much claimable work the
// client is told about, but the emitted list is capped at the same node
// budget so a project with thousands of claimable issues does not ship
// thousands of ULIDs on every board poll. count > len(list) plus the
// truncation reason is what makes the shrink explicit instead of silent.
func TestIntegrationBoardTruncationReportsTrueEntryPoints(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	// Create 110 ready issues to exceed the 100-node budget (they all count
	// against the budget since include_terminal=false excludes only done/cancelled)
	readyIssues := make([]boardIssueRef, 0)
	for i := 0; i < 110; i++ {
		issue := mustCreateBoardIssue(t, session, map[string]any{
			"type": "task", "title": fmt.Sprintf("Ready task %d", i), "status": "ready",
		})
		readyIssues = append(readyIssues, issue)
	}

	// Also create some done issues that should not consume the budget
	for i := 0; i < 50; i++ {
		mustCreateBoardIssue(t, session, map[string]any{
			"type": "task", "title": fmt.Sprintf("Done task %d", i), "status": "done",
		})
	}

	// Run the board command with JSON output
	jsonOutput := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--format", "json")
	var board struct {
		PlanningGraph struct {
			Truncated         bool     `json:"truncated"`
			RetainedNodeCount int      `json:"retained_node_count"`
			EntryPoints       []string `json:"entry_points"`
			Summary           struct {
				EntryPointCount int `json:"entry_point_count"`
			} `json:"summary"`
		} `json:"planning_graph"`
	}
	if err := json.Unmarshal(jsonOutput, &board); err != nil {
		t.Fatalf("decode board --format json output: %v\noutput:\n%s", err, jsonOutput)
	}

	// Verify truncation is reported
	if !board.PlanningGraph.Truncated {
		t.Fatal("expected planning_graph.truncated = true when graph exceeds 100-node budget")
	}

	// Verify retained node count is reported
	if board.PlanningGraph.RetainedNodeCount == 0 {
		t.Fatal("expected planning_graph.retained_node_count > 0")
	}
	if board.PlanningGraph.RetainedNodeCount > 100 {
		t.Fatalf("retained_node_count = %d, want at most 100 (the node budget)", board.PlanningGraph.RetainedNodeCount)
	}

	// The count still covers every claimable issue -- this is the ISSUE-219
	// guarantee, and it is what a client reads to learn how much work exists.
	if board.PlanningGraph.Summary.EntryPointCount != 110 {
		t.Fatalf("summary.entry_point_count = %d, want 110 (all ready issues, computed over the full snapshot)", board.PlanningGraph.Summary.EntryPointCount)
	}
	// The serialized list is bounded by the same 100-node budget, and the gap
	// between count and list is the explicit signal that it was bounded.
	if len(board.PlanningGraph.EntryPoints) != 100 {
		t.Fatalf("len(entry_points) = %d, want 100 (capped at the node budget)", len(board.PlanningGraph.EntryPoints))
	}
	if board.PlanningGraph.Summary.EntryPointCount <= len(board.PlanningGraph.EntryPoints) {
		t.Fatal("entry_point_count must exceed the emitted list so the cap is never silent")
	}
	// Every emitted entry point is still a real claimable issue, and the
	// emitted set is a subset of the ready issues rather than an arbitrary mix.
	readyByID := make(map[string]bool, len(readyIssues))
	for _, readyIssue := range readyIssues {
		readyByID[readyIssue.ID] = true
	}
	for _, entryPoint := range board.PlanningGraph.EntryPoints {
		if !readyByID[entryPoint] {
			t.Fatalf("entry_points contains %s, which is not one of the ready issues", entryPoint)
		}
	}
}

func mustCreateBoardIssueWithTimeout(t *testing.T, session *mcp.ClientSession, arguments map[string]any, timeout time.Duration) boardIssueRef {
	t.Helper()
	created := callIntegrationToolWithTimeout(t, session, "create_issue", arguments, timeout)
	var issue struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
	}
	decodeIntegrationResult(t, created, &issue)
	if created.IsError || issue.ID == "" || issue.DisplayID == "" {
		t.Fatalf("create_issue result = %#v, decoded = %#v", created, issue)
	}
	return boardIssueRef{ID: issue.ID, DisplayID: issue.DisplayID}
}

// TestIntegrationBoardRejectsPlaygroundAndKeepsDistClean verifies that the
// development-only Playground is excluded from served routes, HTML output,
// offline snapshots, and shipped dist assets.
func TestIntegrationBoardRejectsPlaygroundAndKeepsDistClean(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)
	issue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Board playground exclusion check", "status": "ready",
	})

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := strings.TrimSuffix(server.waitForEndpoint(t), "/")
	client := &http.Client{Timeout: integrationTimeout}

	for _, path := range []string{"/playground/", "/playground/index.html"} {
		resp, err := client.Get(endpoint + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want %d", path, resp.StatusCode, http.StatusNotFound)
		}
	}

	markers := []string{"playground-root", "/playground/", "playground/main.ts", "@vite/client"}
	for _, route := range []string{"/", "/issues/" + issue.DisplayID, "/search?q=exclusion"} {
		resp, err := client.Get(endpoint + route)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			t.Fatalf("read %s: %v", route, readErr)
		}
		text := string(body)
		for _, marker := range markers {
			if strings.Contains(text, marker) {
				t.Fatalf("GET %s unexpectedly contains %q", route, marker)
			}
		}
	}

	snapshotPath := filepath.Join(t.TempDir(), "snapshot.html")
	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--output", snapshotPath)
	snapshotBytes, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	for _, marker := range markers {
		if strings.Contains(string(snapshotBytes), marker) {
			t.Fatalf("offline snapshot unexpectedly contains %q", marker)
		}
	}

	distDir := filepath.Join("..", "internal", "adapters", "cli", "board_ui", "dist")
	entries, err := os.ReadDir(distDir)
	if err != nil {
		t.Fatalf("read dist dir %s: %v", distDir, err)
	}
	wantFiles := []string{"board.css", "board.js", "snapshot.css"}
	if len(entries) != len(wantFiles) {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("dist entries = %v, want %v", names, wantFiles)
	}
	for i, want := range wantFiles {
		if entries[i].IsDir() || entries[i].Name() != want {
			t.Fatalf("dist entry[%d] = %q (dir=%t), want file %q", i, entries[i].Name(), entries[i].IsDir(), want)
		}
		data, err := os.ReadFile(filepath.Join(distDir, want))
		if err != nil {
			t.Fatalf("read dist/%s: %v", want, err)
		}
		for _, marker := range markers {
			if strings.Contains(string(data), marker) {
				t.Fatalf("dist/%s unexpectedly contains %q", want, marker)
			}
		}
	}
}

func TestIntegrationBoardServeReviewFreshness(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	reviewIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Integration review freshness", "status": "review",
	})

	getIssue := func() (int64, error) {
		res := callIntegrationTool(t, session, "get_issue", map[string]any{"issue_id": reviewIssue.DisplayID})
		var decoded struct {
			Version int64 `json:"version"`
		}
		decodeIntegrationResult(t, res, &decoded)
		if res.IsError {
			return 0, fmt.Errorf("get_issue error: %#v", res)
		}
		return decoded.Version, nil
	}

	getLatestEvent := func() int64 {
		res := callIntegrationTool(t, session, "get_project", map[string]any{})
		var decoded struct {
			LatestEventID int64 `json:"latest_event_id"`
		}
		decodeIntegrationResult(t, res, &decoded)
		if res.IsError {
			t.Fatalf("get_project error: %#v", res)
		}
		return decoded.LatestEventID
	}

	v1, err := getIssue()
	if err != nil {
		t.Fatal(err)
	}
	createRes := callIntegrationTool(t, session, "create_review_request", map[string]any{
		"issue_id":             reviewIssue.DisplayID,
		"target_issue_version": v1,
		"target_event_id":      getLatestEvent(),
	})
	var req1 struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
	}
	decodeIntegrationResult(t, createRes, &req1)
	if createRes.IsError || req1.ID == "" {
		t.Fatalf("create_review_request failed: %#v", createRes)
	}

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := strings.TrimSuffix(server.waitForEndpoint(t), "/")
	client := &http.Client{Timeout: integrationTimeout}

	type apiReview struct {
		ID              string `json:"id"`
		TargetFreshness string `json:"target_freshness"`
		ReviewClaimable bool   `json:"review_claimable"`
		TargetEventID   int64  `json:"target_event_id"`
	}
	fetchReviews := func() ([]apiReview, string) {
		t.Helper()
		resp, err := client.Get(endpoint + "/api/board")
		if err != nil {
			t.Fatalf("GET /api/board: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("GET /api/board status = %d, body = %s", resp.StatusCode, body)
		}
		var payload struct {
			ReviewRequests []apiReview `json:"review_requests"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			t.Fatalf("decode /api/board: %v", err)
		}
		return payload.ReviewRequests, resp.Header.Get("ETag")
	}

	r1, e1 := fetchReviews()
	if len(r1) != 1 || r1[0].ID != req1.ID || r1[0].TargetFreshness != "fresh" || !r1[0].ReviewClaimable {
		t.Fatalf("initial /api/board reviews = %+v", r1)
	}

	// Adding a comment keeps issue version unchanged but invalidates review freshness.
	commentRes := callIntegrationTool(t, session, "add_comment", map[string]any{
		"issue_id": reviewIssue.DisplayID,
		"content":  "Comment changing issue state at equal version",
	})
	if commentRes.IsError {
		t.Fatalf("add_comment failed: %#v", commentRes)
	}
	vAfterComment, err := getIssue()
	if err != nil {
		t.Fatal(err)
	}
	if vAfterComment != v1 {
		t.Fatalf("issue version changed after comment: %d -> %d", v1, vAfterComment)
	}
	r2, e2 := fetchReviews()
	if len(r2) != 1 || r2[0].TargetFreshness != "stale" || r2[0].ReviewClaimable {
		t.Fatalf("post-comment /api/board reviews = %+v, want stale/unclaimable", r2)
	}
	if e2 == e1 {
		t.Fatalf("ETag unchanged after stale transition: %q", e2)
	}

	// Replace stale request with fresh successor.
	replaceRes := callIntegrationTool(t, session, "replace_review_request", map[string]any{
		"predecessor_request_id":       req1.ID,
		"predecessor_expected_version": req1.Version,
		"target_issue_version":         vAfterComment,
		"target_event_id":              getLatestEvent(),
		"idempotency_key":              "integration-review-freshness-replace",
	})
	var replaced struct {
		Successor struct {
			ID      string `json:"id"`
			Version int64  `json:"version"`
		} `json:"successor"`
	}
	decodeIntegrationResult(t, replaceRes, &replaced)
	if replaceRes.IsError || replaced.Successor.ID == "" {
		t.Fatalf("replace_review_request failed: %#v", replaceRes)
	}
	r3, e3 := fetchReviews()
	if len(r3) != 1 || r3[0].ID != replaced.Successor.ID || r3[0].TargetFreshness != "fresh" || !r3[0].ReviewClaimable {
		t.Fatalf("post-replace /api/board reviews = %+v, want successor %s fresh", r3, replaced.Successor.ID)
	}
	if e3 == e2 {
		t.Fatalf("ETag unchanged after replace: %q", e3)
	}

	// Cancel successor removes it from open review_requests.
	cancelRes := callIntegrationTool(t, session, "cancel_review_request", map[string]any{
		"review_request_id": replaced.Successor.ID,
		"expected_version":  replaced.Successor.Version,
	})
	if cancelRes.IsError {
		t.Fatalf("cancel_review_request failed: %#v", cancelRes)
	}
	r4, e4 := fetchReviews()
	if len(r4) != 0 {
		t.Fatalf("post-cancel /api/board reviews = %+v, want empty", r4)
	}
	if e4 == e3 {
		t.Fatalf("ETag unchanged after cancel: %q", e4)
	}
}

func TestIntegrationBoardServeChanges(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	src := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "SECRET_SRC_TITLE", "status": "ready",
	})
	dst := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "SECRET_DST_TITLE", "status": "ready",
	})
	if res := callIntegrationTool(t, session, "manage_issue_relation", map[string]any{
		"action":          "add",
		"source_issue_id": src.DisplayID,
		"target_issue_id": dst.DisplayID,
		"relation_type":   "blocks",
	}); res.IsError {
		t.Fatalf("manage_issue_relation failed: %#v", res)
	}
	claimRes := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id":      src.DisplayID,
		"lease_seconds": 600,
	})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeIntegrationResult(t, claimRes, &claim)
	if res := callIntegrationTool(t, session, "finish_attempt", map[string]any{
		"attempt_id":          claim.Attempt.ID,
		"lease_token":         claim.LeaseToken,
		"outcome":             "completed",
		"target_issue_status": "review",
		"result_summary":      "SECRET_RESULT_SUMMARY",
	}); res.IsError {
		t.Fatalf("finish_attempt failed: %#v", res)
	}

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := strings.TrimSuffix(server.waitForEndpoint(t), "/")
	client := &http.Client{Timeout: integrationTimeout}

	resp, err := client.Get(endpoint + "/api/changes?since_event_id=0&category=highlights&limit=50")
	if err != nil {
		t.Fatalf("GET /api/changes: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/changes status = %d, body = %s", resp.StatusCode, body)
	}
	text := string(body)
	for _, forbidden := range []string{"SECRET_RESULT_SUMMARY", "session_id", "lease_token", `"payload"`} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("/api/changes leaked %q in %s", forbidden, text)
		}
	}
	var page struct {
		Events []struct {
			ID             int64  `json:"id"`
			EventType      string `json:"event_type"`
			IssueDisplayID string `json:"issue_display_id"`
			IssueTitle     string `json:"issue_title"`
		} `json:"events"`
		LatestEventID int64 `json:"latest_event_id"`
		CursorReset   bool  `json:"cursor_reset"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode /api/changes: %v", err)
	}
	foundBlock, foundComplete := false, false
	for _, ev := range page.Events {
		if ev.EventType == "relation_added" {
			foundBlock = true
			if ev.IssueDisplayID != src.DisplayID || ev.IssueTitle != "SECRET_SRC_TITLE" {
				t.Fatalf("relation_added missing issue metadata: %+v", ev)
			}
		}
		if ev.EventType == "attempt_completed" {
			foundComplete = true
			if ev.IssueDisplayID != src.DisplayID || ev.IssueTitle != "SECRET_SRC_TITLE" {
				t.Fatalf("attempt_completed missing issue metadata: %+v", ev)
			}
		}
	}
	if !foundBlock || !foundComplete {
		t.Fatalf("/api/changes missing expected events: %+v", page.Events)
	}

	// Cursor beyond latest event reports cursor_reset: true.
	resetResp, err := client.Get(fmt.Sprintf("%s/api/changes?since_event_id=%d", endpoint, page.LatestEventID+500))
	if err != nil {
		t.Fatalf("GET cursor reset: %v", err)
	}
	defer resetResp.Body.Close()
	var resetPage struct {
		CursorReset bool `json:"cursor_reset"`
		Events      []any `json:"events"`
	}
	if err := json.NewDecoder(resetResp.Body).Decode(&resetPage); err != nil {
		t.Fatal(err)
	}
	if !resetPage.CursorReset || len(resetPage.Events) != 0 {
		t.Fatalf("cursor reset response = %+v, want reset with empty events", resetPage)
	}
}

func TestIntegrationBoardServeIssueHistory(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	issue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "History pagination issue", "status": "ready",
	})
	for i := 0; i < 24; i++ {
		if res := callIntegrationTool(t, session, "add_comment", map[string]any{
			"issue_id": issue.DisplayID,
			"content":  fmt.Sprintf("Comment %02d", i+1),
		}); res.IsError {
			t.Fatalf("add_comment %d failed: %#v", i, res)
		}
	}
	claimRes := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id":      issue.DisplayID,
		"lease_seconds": 600,
	})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeIntegrationResult(t, claimRes, &claim)
	resources := make([]map[string]any, 0, 22)
	for i := 0; i < 22; i++ {
		resources = append(resources, map[string]any{
			"kind": "file",
			"path": fmt.Sprintf("pkg/file_%02d.go", i+1),
		})
	}
	if res := callIntegrationTool(t, session, "reserve_resources", map[string]any{
		"attempt_id":  claim.Attempt.ID,
		"lease_token": claim.LeaseToken,
		"resources":   resources,
	}); res.IsError {
		t.Fatalf("reserve_resources failed: %#v", res)
	}
	if res := callIntegrationTool(t, session, "finish_attempt", map[string]any{
		"attempt_id":          claim.Attempt.ID,
		"lease_token":         claim.LeaseToken,
		"outcome":             "completed",
		"target_issue_status": "done",
		"result_summary":      "done",
	}); res.IsError {
		t.Fatalf("finish_attempt failed: %#v", res)
	}

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := strings.TrimSuffix(server.waitForEndpoint(t), "/")
	client := &http.Client{Timeout: integrationTimeout}

	// Paginate activity beyond initial 20 items.
	actResp1, err := client.Get(endpoint + "/api/issues/" + issue.DisplayID + "/activity?limit=20")
	if err != nil {
		t.Fatal(err)
	}
	var act1 struct {
		Items      []struct{ EntityID string `json:"entity_id"` } `json:"items"`
		NextCursor *string `json:"next_cursor"`
		HasMore    bool    `json:"has_more"`
	}
	if err := json.NewDecoder(actResp1.Body).Decode(&act1); err != nil {
		t.Fatal(err)
	}
	actResp1.Body.Close()
	if actResp1.StatusCode != http.StatusOK || len(act1.Items) != 20 || !act1.HasMore || act1.NextCursor == nil {
		t.Fatalf("activity page 1 = (status=%d len=%d hasMore=%v cursor=%v)", actResp1.StatusCode, len(act1.Items), act1.HasMore, act1.NextCursor)
	}
	actResp2, err := client.Get(endpoint + "/api/issues/" + issue.DisplayID + "/activity?limit=20&cursor=" + url.QueryEscape(*act1.NextCursor))
	if err != nil {
		t.Fatal(err)
	}
	var act2 struct {
		Items []struct{ EntityID string `json:"entity_id"` } `json:"items"`
	}
	if err := json.NewDecoder(actResp2.Body).Decode(&act2); err != nil {
		t.Fatal(err)
	}
	actResp2.Body.Close()
	if actResp2.StatusCode != http.StatusOK || len(act2.Items) == 0 {
		t.Fatalf("activity page 2 = (status=%d len=%d)", actResp2.StatusCode, len(act2.Items))
	}

	// Paginate reservations beyond 20 items and verify no comparison_value leakage.
	resResp1, err := client.Get(endpoint + "/api/issues/" + issue.DisplayID + "/reservations?limit=20&status=released")
	if err != nil {
		t.Fatal(err)
	}
	resBody1, _ := io.ReadAll(resResp1.Body)
	resResp1.Body.Close()
	if strings.Contains(string(resBody1), "comparison_value") || strings.Contains(string(resBody1), "lease_token") {
		t.Fatalf("reservations leaked private field: %s", resBody1)
	}
	var res1 struct {
		Items      []struct{ ID string `json:"id"` } `json:"items"`
		NextCursor *string `json:"next_cursor"`
		HasMore    bool    `json:"has_more"`
	}
	if err := json.Unmarshal(resBody1, &res1); err != nil {
		t.Fatal(err)
	}
	if resResp1.StatusCode != http.StatusOK || len(res1.Items) != 20 || !res1.HasMore || res1.NextCursor == nil {
		t.Fatalf("reservations page 1 = (status=%d len=%d hasMore=%v cursor=%v)", resResp1.StatusCode, len(res1.Items), res1.HasMore, res1.NextCursor)
	}
	resResp2, err := client.Get(endpoint + "/api/issues/" + issue.DisplayID + "/reservations?limit=20&status=released&cursor=" + url.QueryEscape(*res1.NextCursor))
	if err != nil {
		t.Fatal(err)
	}
	var res2 struct {
		Items []struct{ ID string `json:"id"` } `json:"items"`
	}
	if err := json.NewDecoder(resResp2.Body).Decode(&res2); err != nil {
		t.Fatal(err)
	}
	resResp2.Body.Close()
	if resResp2.StatusCode != http.StatusOK || len(res2.Items) != 2 {
		t.Fatalf("reservations page 2 = (status=%d len=%d), want 2", resResp2.StatusCode, len(res2.Items))
	}

	// Missing issue returns 404; malformed cursor returns 400.
	missResp, err := client.Get(endpoint + "/api/issues/ISSUE-99999/reservations")
	if err != nil {
		t.Fatal(err)
	}
	missResp.Body.Close()
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing issue reservations = %d, want 404", missResp.StatusCode)
	}
	badCursorResp, err := client.Get(endpoint + "/api/issues/" + issue.DisplayID + "/activity?cursor=not-a-valid-cursor")
	if err != nil {
		t.Fatal(err)
	}
	badCursorResp.Body.Close()
	if badCursorResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid cursor activity = %d, want 400", badCursorResp.StatusCode)
	}
}

func TestIntegrationBoardScopedExport(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	epic := mustCreateBoardIssue(t, session, map[string]any{
		"type": "epic", "title": "Scoped Export Epic", "status": "open",
	})
	child := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Included <script>alert(1)</script> child", "parent_issue_id": epic.DisplayID, "status": "ready",
	})
	archivedChild := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "ARCHIVED_CHILD_SECRET", "parent_issue_id": epic.DisplayID, "status": "open",
	})
	if res := callIntegrationTool(t, session, "archive_issue", map[string]any{
		"issue_id": archivedChild.DisplayID, "expected_version": 1,
	}); res.IsError {
		t.Fatalf("archive_issue archivedChild failed: %#v", res)
	}
	archivedTask := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "ARCHIVED_TASK_SECRET", "status": "open",
	})
	if res := callIntegrationTool(t, session, "archive_issue", map[string]any{
		"issue_id": archivedTask.DisplayID, "expected_version": 1,
	}); res.IsError {
		t.Fatalf("archive_issue archivedTask failed: %#v", res)
	}
	archivedEpic := mustCreateBoardIssue(t, session, map[string]any{
		"type": "epic", "title": "ARCHIVED_EPIC_SECRET", "status": "open",
	})
	if res := callIntegrationTool(t, session, "archive_issue", map[string]any{
		"issue_id": archivedEpic.DisplayID, "expected_version": 1,
	}); res.IsError {
		t.Fatalf("archive_issue archivedEpic failed: %#v", res)
	}
	unrelated := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "UNRELATED_SECRET_TITLE", "status": "ready",
	})
	unrelatedBlocked := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "UNRELATED_BLOCKED_TITLE", "status": "blocked", "blocked_reason": "UNRELATED_SECRET_REASON",
	})
	claimUnrelated := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id":      unrelated.DisplayID,
		"lease_seconds": 600,
		"resources":     []map[string]any{{"kind": "file", "path": "secret/unrelated_path.go"}},
	})
	if claimUnrelated.IsError {
		t.Fatalf("claim unrelated failed: %#v", claimUnrelated)
	}
	if res := callIntegrationTool(t, session, "manage_issue_relation", map[string]any{
		"action":          "add",
		"source_issue_id": unrelated.DisplayID,
		"target_issue_id": child.DisplayID,
		"relation_type":   "blocks",
	}); res.IsError {
		t.Fatalf("manage_issue_relation failed: %#v", res)
	}

	// 1. Epic preview JSON.
	previewJSON := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--epic", epic.DisplayID, "--preview", "--format", "json")
	var preview struct {
		ScopeKind             string `json:"scope_kind"`
		RootDisplayID         string `json:"root_display_id"`
		IncludedCount         int    `json:"included_count"`
		CrossBoundaryIncoming int    `json:"cross_boundary_incoming"`
		Included              []struct {
			DisplayID string `json:"display_id"`
		} `json:"included"`
	}
	if err := json.Unmarshal(previewJSON, &preview); err != nil {
		t.Fatalf("decode epic preview JSON: %v\n%s", err, previewJSON)
	}
	if preview.ScopeKind != "epic" || preview.RootDisplayID != epic.DisplayID || preview.IncludedCount != 2 || preview.CrossBoundaryIncoming < 1 {
		t.Fatalf("unexpected epic preview: %+v", preview)
	}
	if strings.Contains(string(previewJSON), "UNRELATED_SECRET_TITLE") || strings.Contains(string(previewJSON), "ARCHIVED_CHILD_SECRET") {
		t.Fatalf("preview leaked unrelated or archived title: %s", previewJSON)
	}

	// 2. Epic scoped offline HTML export omits unrelated secrets and escapes hostile title.
	scopedPath := filepath.Join(t.TempDir(), "scoped.html")
	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--epic", epic.DisplayID, "--output", scopedPath)
	scopedBytes, err := os.ReadFile(scopedPath)
	if err != nil {
		t.Fatal(err)
	}
	scopedHTML := string(scopedBytes)
	for _, want := range []string{"Scoped offline export (epic: " + epic.DisplayID + ")", "Cross-boundary edges omitted for redaction:", child.DisplayID} {
		if !strings.Contains(scopedHTML, want) {
			t.Fatalf("scoped HTML missing %q:\n%s", want, scopedHTML)
		}
	}
	for _, forbidden := range []string{"UNRELATED_SECRET_TITLE", "UNRELATED_BLOCKED_TITLE", "UNRELATED_SECRET_REASON", "ARCHIVED_CHILD_SECRET", "secret/unrelated_path.go", unrelated.DisplayID, unrelatedBlocked.DisplayID, archivedChild.DisplayID, "<script>", "http://", "https://", "/issues/"} {
		if strings.Contains(scopedHTML, forbidden) {
			t.Fatalf("scoped HTML leaked %q:\n%s", forbidden, scopedHTML)
		}
	}

	// 3. Root-scoped fragment with depth/max-nodes truncation works.
	fragPreview := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--root", epic.DisplayID, "--depth", "1", "--max-nodes", "1", "--preview", "--format", "table")
	for _, want := range []string{"scope\tgraph", epic.DisplayID, "truncated\ttrue"} {
		if !strings.Contains(string(fragPreview), want) {
			t.Fatalf("root preview table missing %q:\n%s", want, fragPreview)
		}
	}
	truncPath := filepath.Join(t.TempDir(), "truncated.html")
	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--root", epic.DisplayID, "--depth", "1", "--max-nodes", "1", "--output", truncPath)
	truncBytes, err := os.ReadFile(truncPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(truncBytes), "Scoped snapshot is truncated") {
		t.Fatalf("truncated HTML missing truncation notice:\n%s", truncBytes)
	}

	// 4. Default unscoped export remains untouched (no scope notice banner).
	fullPath := filepath.Join(t.TempDir(), "full.html")
	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--output", fullPath)
	fullBytes, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(fullBytes), "Scoped offline export") || strings.Contains(string(fullBytes), "scope-notice") {
		t.Fatalf("default unscoped HTML unexpectedly contained scope notice")
	}

	// 5. Both ends of the supported graph depth range are inclusive.
	for _, depth := range []string{"0", "5"} {
		runIntegrationCommand(t, env, "--data-root", env.dataRoot, "board", "--root", epic.DisplayID, "--depth", depth, "--preview")
	}

	// 6. An explicit blank scope must never fall back to exporting the whole board.
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.html")
	missing := filepath.Join(dir, "missing.html")
	const original = "previous export"
	if err := os.WriteFile(existing, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, badArgs := range [][]string{
		{"board", "--epic", "", "--output", existing},
		{"board", "--root", " \t ", "--output", existing},
		{"board", "--epic=  ", "--output", missing},
		{"board", "--root=", "--output", missing},
		{"board", "--root", "invalid-id", "--output", existing},
		{"board", "--root", "ISSUE-99999", "--output", missing},
		{"board", "--root", epic.DisplayID, "--depth", "6", "--preview"},
		{"board", "--root", epic.DisplayID, "--depth", "-1", "--preview"},
		{"board", "--epic", "ISSUE-99999", "--preview"},
		{"board", "--epic", epic.DisplayID, "--root", child.DisplayID},
		{"board", "--serve", "--epic", epic.DisplayID},
		{"board", "--depth", "1"},
		{"board", "--preview"},
		{"board", "--epic", epic.DisplayID, "--preview", "--output", filepath.Join(t.TempDir(), "no.html")},
		{"board", "--epic", child.DisplayID},
		{"board", "--epic", archivedEpic.DisplayID},
		{"board", "--root", archivedTask.DisplayID},
	} {
		args := append([]string{"--data-root", env.dataRoot}, badArgs...)
		stdout, stderr, err := runIntegrationCommandExpectingFailure(t, env.repository, args...)
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 || stdout != "" || stderr == "" {
			t.Errorf("%q: want usage error (exit 2) and stderr only, got %v, stdout=%q stderr=%q", badArgs, err, stdout, stderr)
		}
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != original {
		t.Fatalf("invalid export changed existing file: %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no output file after invalid export, stat error: %v", err)
	}
}

func TestIntegrationBoardEnrichedAPIs(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	// Configure project display name directly in SQLite.
	db, err := sqlite.Open(context.Background(), mustProjectDatabasePath(t, env), sqlite.Options{})
	if err != nil {
		t.Fatalf("open project DB: %v", err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE projects SET name = ?`, "Rhizome Enriched Demo")
		return err
	}); err != nil {
		t.Fatalf("set project name: %v", err)
	}
	_ = db.Close(context.Background())

	// Active issue with one checkpoint note (note body must stay redacted).
	activeIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Active checkpoint task", "status": "ready",
	})
	activeClaimRes := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id": activeIssue.DisplayID, "lease_seconds": 600,
	})
	var activeClaim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeIntegrationResult(t, activeClaimRes, &activeClaim)
	if res := callIntegrationTool(t, session, "save_attempt_note", map[string]any{
		"attempt_id": activeClaim.Attempt.ID, "lease_token": activeClaim.LeaseToken,
		"kind": "checkpoint", "content": "SECRET_ACTIVE_CHECKPOINT_BODY",
	}); res.IsError {
		t.Fatalf("save_attempt_note failed: %#v", res)
	}

	// Resumable entry-point task: interrupted work attempt with checkpoint.
	resumeIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Resumable task", "status": "ready",
	})
	resClaimRes := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id": resumeIssue.DisplayID, "lease_seconds": 600,
	})
	var resClaim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeIntegrationResult(t, resClaimRes, &resClaim)
	if res := callIntegrationTool(t, session, "save_attempt_note", map[string]any{
		"attempt_id": resClaim.Attempt.ID, "lease_token": resClaim.LeaseToken,
		"kind": "checkpoint", "content": "SECRET_RESUME_CHECKPOINT_BODY",
	}); res.IsError {
		t.Fatalf("save_attempt_note (resume) failed: %#v", res)
	}
	if res := callIntegrationTool(t, session, "finish_attempt", map[string]any{
		"attempt_id": resClaim.Attempt.ID, "lease_token": resClaim.LeaseToken,
		"outcome": "interrupted", "interruption_reason_code": "handoff",
		"result_summary": "paused for handoff",
	}); res.IsError {
		t.Fatalf("finish_attempt (resume) failed: %#v", res)
	}

	// Review issue with >25 comments pushing attempt, review, and decision past 20 activity items.
	reviewIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Review summaries issue", "status": "ready",
	})
	revClaimRes := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id": reviewIssue.DisplayID, "lease_seconds": 600,
	})
	var revClaim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeIntegrationResult(t, revClaimRes, &revClaim)
	if res := callIntegrationTool(t, session, "finish_attempt", map[string]any{
		"attempt_id": revClaim.Attempt.ID, "lease_token": revClaim.LeaseToken,
		"outcome": "completed", "target_issue_status": "review",
		"result_summary": "ready for enriched review",
	}); res.IsError {
		t.Fatalf("finish_attempt (review) failed: %#v", res)
	}
	var gotIssue struct {
		Version int64 `json:"version"`
	}
	decodeIntegrationResult(t, callIntegrationTool(t, session, "get_issue", map[string]any{
		"issue_id": reviewIssue.DisplayID,
	}), &gotIssue)
	var latestEvt struct {
		LatestEventID int64 `json:"latest_event_id"`
	}
	decodeIntegrationResult(t, callIntegrationTool(t, session, "get_changes", map[string]any{
		"since_event_id": 0, "limit": 1,
	}), &latestEvt)
	if res := callIntegrationTool(t, session, "create_review_request", map[string]any{
		"issue_id":             reviewIssue.DisplayID,
		"target_issue_version": gotIssue.Version,
		"target_event_id":      latestEvt.LatestEventID,
		"purposes":             []string{"implementation", "security"},
	}); res.IsError {
		t.Fatalf("create_review_request failed: %#v", res)
	}
	if res := callIntegrationTool(t, session, "record_decision", map[string]any{
		"issue_id": reviewIssue.DisplayID,
		"title":    "Use enriched APIs",
		"summary":  "authoritative summaries",
		"content":  "full decision rationale",
	}); res.IsError {
		t.Fatalf("record_decision failed: %#v", res)
	}
	for i := 0; i < 25; i++ {
		if res := callIntegrationTool(t, session, "add_comment", map[string]any{
			"issue_id": reviewIssue.DisplayID,
			"content":  fmt.Sprintf("filler comment %d", i),
		}); res.IsError {
			t.Fatalf("add_comment %d failed: %#v", i, res)
		}
	}

	// Done, cancelled, and archived issues for /api/changes metadata resolution.
	doneIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Done metadata title", "status": "done",
	})
	cancelledIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "bug", "title": "Cancelled metadata title", "status": "cancelled",
	})
	archivedIssue := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Archived metadata title", "status": "done",
	})
	var archivedGet struct {
		Version int64 `json:"version"`
	}
	decodeIntegrationResult(t, callIntegrationTool(t, session, "get_issue", map[string]any{
		"issue_id": archivedIssue.DisplayID,
	}), &archivedGet)
	if res := callIntegrationTool(t, session, "archive_issue", map[string]any{
		"issue_id": archivedIssue.DisplayID, "expected_version": archivedGet.Version,
	}); res.IsError {
		t.Fatalf("archive_issue failed: %#v", res)
	}

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := strings.TrimSuffix(server.waitForEndpoint(t), "/")
	client := &http.Client{Timeout: integrationTimeout}

	// 1. /api/board enriched fields, redaction, and 304 conditional GET.
	boardResp, err := client.Get(endpoint + "/api/board")
	if err != nil {
		t.Fatal(err)
	}
	boardBytes, _ := io.ReadAll(boardResp.Body)
	boardResp.Body.Close()
	if boardResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/board = %d, %s", boardResp.StatusCode, boardBytes)
	}
	for _, forbidden := range []string{"SECRET_ACTIVE_CHECKPOINT_BODY", "SECRET_RESUME_CHECKPOINT_BODY", "lease_token"} {
		if strings.Contains(string(boardBytes), forbidden) {
			t.Fatalf("/api/board leaked %q", forbidden)
		}
	}
	var boardDTO struct {
		ProjectName    string `json:"project_name"`
		ActiveAttempts []struct {
			AttemptID        string  `json:"attempt_id"`
			CheckpointCount  int     `json:"checkpoint_count"`
			LastCheckpointAt *string `json:"last_checkpoint_at"`
		} `json:"active_attempts"`
		ReviewRequests []struct {
			IssueID  string   `json:"issue_id"`
			Purposes []string `json:"purposes"`
		} `json:"review_requests"`
		EntryPointPrompts []struct {
			IssueID         string  `json:"issue_id"`
			ResumeAttemptID *string `json:"resume_attempt_id"`
		} `json:"entry_point_prompts"`
	}
	if err := json.Unmarshal(boardBytes, &boardDTO); err != nil {
		t.Fatalf("decode /api/board: %v\n%s", err, boardBytes)
	}
	if boardDTO.ProjectName != "Rhizome Enriched Demo" {
		t.Fatalf("board project_name = %q", boardDTO.ProjectName)
	}
	if len(boardDTO.ActiveAttempts) != 1 || boardDTO.ActiveAttempts[0].CheckpointCount != 1 || boardDTO.ActiveAttempts[0].LastCheckpointAt == nil {
		t.Fatalf("unexpected active attempts: %+v", boardDTO.ActiveAttempts)
	}
	if len(boardDTO.ReviewRequests) != 1 || strings.Join(boardDTO.ReviewRequests[0].Purposes, ",") != "implementation,security" {
		t.Fatalf("unexpected review requests: %+v", boardDTO.ReviewRequests)
	}
	foundResume := false
	for _, ep := range boardDTO.EntryPointPrompts {
		if ep.IssueID == resumeIssue.ID && ep.ResumeAttemptID != nil && *ep.ResumeAttemptID == resClaim.Attempt.ID {
			foundResume = true
		}
	}
	if !foundResume {
		t.Fatalf("entry_point_prompts missing resumable %s (%s): %+v", resumeIssue.ID, resClaim.Attempt.ID, boardDTO.EntryPointPrompts)
	}
	condReq, _ := http.NewRequest(http.MethodGet, endpoint+"/api/board", nil)
	condReq.Header.Set("If-None-Match", boardResp.Header.Get("ETag"))
	condResp, err := client.Do(condReq)
	if err != nil {
		t.Fatal(err)
	}
	condResp.Body.Close()
	if condResp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional GET /api/board = %d, want 304", condResp.StatusCode)
	}

	// 2. /search bootstrap includes project_name.
	searchResp, err := client.Get(endpoint + "/search")
	if err != nil {
		t.Fatal(err)
	}
	searchHTML, _ := io.ReadAll(searchResp.Body)
	searchResp.Body.Close()
	if searchResp.StatusCode != http.StatusOK || !strings.Contains(html.UnescapeString(string(searchHTML)), `"project_name":"Rhizome Enriched Demo"`) {
		t.Fatalf("/search missing project_name: status=%d", searchResp.StatusCode)
	}

	// 3. /api/issues/{id} authoritative summaries beyond 20-item activity slice.
	detailResp, err := client.Get(endpoint + "/api/issues/" + reviewIssue.DisplayID)
	if err != nil {
		t.Fatal(err)
	}
	detailBytes, _ := io.ReadAll(detailResp.Body)
	detailResp.Body.Close()
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET detail = %d, %s", detailResp.StatusCode, detailBytes)
	}
	var detailDTO struct {
		ProjectName     string `json:"project_name"`
		LatestAttempt   *struct{ ID string }
		OpenReview      *struct{ ID string; Purposes []string }
		OpenReviewState *struct {
			TargetFreshness string `json:"target_freshness"`
			ReviewClaimable bool   `json:"review_claimable"`
		} `json:"OpenReviewState"`
		LatestDecision *struct{ Title string }
		Decisions      []struct{ Title string }
	}
	if err := json.Unmarshal(detailBytes, &detailDTO); err != nil {
		t.Fatal(err)
	}
	if detailDTO.ProjectName != "Rhizome Enriched Demo" ||
		detailDTO.LatestAttempt == nil || detailDTO.LatestAttempt.ID != revClaim.Attempt.ID ||
		detailDTO.OpenReview == nil || strings.Join(detailDTO.OpenReview.Purposes, ",") != "implementation,security" ||
		detailDTO.OpenReviewState == nil || detailDTO.OpenReviewState.TargetFreshness != "stale" || detailDTO.OpenReviewState.ReviewClaimable ||
		detailDTO.LatestDecision == nil || detailDTO.LatestDecision.Title != "Use enriched APIs" ||
		len(detailDTO.Decisions) != 1 {
		t.Fatalf("unexpected authoritative detail DTO: %+v", detailDTO)
	}

	// 4. /api/changes resolves done, cancelled, and archived issue display IDs & titles.
	changesResp, err := client.Get(endpoint + "/api/changes?since_event_id=0&limit=100")
	if err != nil {
		t.Fatal(err)
	}
	changesBytes, _ := io.ReadAll(changesResp.Body)
	changesResp.Body.Close()
	if changesResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/changes = %d, %s", changesResp.StatusCode, changesBytes)
	}
	var changesDTO struct {
		Events []struct {
			IssueDisplayID string `json:"issue_display_id"`
			IssueTitle     string `json:"issue_title"`
		} `json:"events"`
	}
	if err := json.Unmarshal(changesBytes, &changesDTO); err != nil {
		t.Fatal(err)
	}
	seenTitles := map[string]string{}
	for _, ev := range changesDTO.Events {
		if ev.IssueDisplayID != "" {
			seenTitles[ev.IssueDisplayID] = ev.IssueTitle
		}
	}
	for id, want := range map[string]string{
		doneIssue.DisplayID:      "Done metadata title",
		cancelledIssue.DisplayID: "Cancelled metadata title",
		archivedIssue.DisplayID:  "Archived metadata title",
	} {
		if got := seenTitles[id]; got != want {
			t.Fatalf("/api/changes issue %s title = %q, want %q", id, got, want)
		}
	}

	// 5. /api/issues/{id}/activity entity_type filtering + enriched summaries + 400 validation.
	actResp, err := client.Get(endpoint + "/api/issues/" + reviewIssue.DisplayID + "/activity?entity_type=decision&entity_type=attempt&entity_type=review&limit=20")
	if err != nil {
		t.Fatal(err)
	}
	actBytes, _ := io.ReadAll(actResp.Body)
	actResp.Body.Close()
	if actResp.StatusCode != http.StatusOK {
		t.Fatalf("GET filtered activity = %d, %s", actResp.StatusCode, actBytes)
	}
	actText := string(actBytes)
	for _, want := range []string{"Use enriched APIs — authoritative summaries", "work attempt (completed", "review open (v"} {
		if !strings.Contains(actText, want) {
			t.Fatalf("filtered activity missing %q in %s", want, actText)
		}
	}
	if strings.Contains(actText, "session_id") {
		t.Fatalf("filtered activity leaked session_id: %s", actText)
	}
	for _, badQuery := range []string{"?entity_type=", "?entity_type=bogus", "?entity_type=decision&entity_type=decision"} {
		badResp, err := client.Get(endpoint + "/api/issues/" + reviewIssue.DisplayID + "/activity" + badQuery)
		if err != nil {
			t.Fatal(err)
		}
		badBody, _ := io.ReadAll(badResp.Body)
		badResp.Body.Close()
		if badResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(badBody), `"error"`) {
			t.Fatalf("GET activity%s = (%d, %s), want 400 JSON", badQuery, badResp.StatusCode, badBody)
		}
	}
}

func TestIntegrationBoardGraphParentFilterAndSearchParity(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	session := env.connect(t)

	epic := mustCreateBoardIssue(t, session, map[string]any{
		"type": "epic", "title": "Scoped Graph Epic", "status": "open",
		"description": "SECRET_EPIC_DESC_455",
	})
	otherEpic := mustCreateBoardIssue(t, session, map[string]any{
		"type": "epic", "title": "Other Graph Epic", "status": "open",
	})
	childA := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Alpha graph child", "status": "ready",
		"parent_issue_id": epic.DisplayID, "labels": []string{"backend"}, "create_missing_labels": true,
		"description": "SECRET_CHILD_DESC_455",
		"acceptance_criteria": "SECRET_CHILD_AC_455",
	})
	childB := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Done graph child", "status": "done",
		"parent_issue_id": epic.DisplayID, "labels": []string{"frontend"}, "create_missing_labels": true,
	})
	outside := mustCreateBoardIssue(t, session, map[string]any{
		"type": "task", "title": "Outside graph blocker", "status": "ready",
		"parent_issue_id": otherEpic.DisplayID,
	})

	// Add workflow policy and gate evidence for search entity_type parity before adding the blocker relation.
	mustCreateGatePolicy(t, session, []map[string]any{
		{"key": "evidence-455", "kind": "attempt_evidence", "evidence_key": "ev-455"},
	})
	claimRes := callIntegrationTool(t, session, "claim_issue", map[string]any{
		"issue_id": childA.DisplayID, "lease_seconds": 300,
	})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeIntegrationResult(t, claimRes, &claim)
	if claimRes.IsError || claim.Attempt.ID == "" || claim.LeaseToken == "" {
		t.Fatalf("claim_issue(childA) failed: %#v", claimRes)
	}
	if res := callIntegrationTool(t, session, "submit_gate_evidence", map[string]any{
		"attempt_id": claim.Attempt.ID, "lease_token": claim.LeaseToken,
		"key": "ev-455", "result": "satisfied",
		"summary": "gate evidence token455", "details": "passed verification455",
	}); res.IsError {
		t.Fatalf("submit_gate_evidence failed: %#v", res)
	}

	if res := callIntegrationTool(t, session, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": outside.DisplayID, "target_issue_id": childA.DisplayID, "relation_type": "blocks",
	}); res.IsError {
		t.Fatalf("add incoming blocks relation failed: %#v", res)
	}
	if res := callIntegrationTool(t, session, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": childA.DisplayID, "target_issue_id": childB.DisplayID, "relation_type": "related_to",
	}); res.IsError {
		t.Fatalf("add intra related_to relation failed: %#v", res)
	}
	if res := callIntegrationTool(t, session, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": childA.DisplayID, "target_issue_id": outside.DisplayID, "relation_type": "related_to",
	}); res.IsError {
		t.Fatalf("add outgoing related_to relation failed: %#v", res)
	}

	server := launchIntegrationBoardServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationBoardServer(t, server) })
	endpoint := strings.TrimSuffix(server.waitForEndpoint(t), "/")
	client := &http.Client{Timeout: integrationTimeout}

	get := func(path string) (int, http.Header, []byte) {
		t.Helper()
		resp, err := client.Get(endpoint + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return resp.StatusCode, resp.Header, body
	}

	// 1. /api/issue-list?parent_issue_id=...
	status, _, listBody := get("/api/issue-list?parent_issue_id=" + strings.ToLower(epic.DisplayID))
	if status != http.StatusOK {
		t.Fatalf("GET /api/issue-list?parent_issue_id = %d, %s", status, listBody)
	}
	var listResp struct {
		Items []struct {
			ID        string `json:"id"`
			DisplayID string `json:"display_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(listBody, &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Items) != 2 {
		t.Fatalf("parent_issue_id list len = %d, want 2: %s", len(listResp.Items), listBody)
	}

	// 2. /api/graph: unscoped, epic, root, ETag/304, cross-boundary counts, redaction, 400/404.
	status, headers, unscopedBody := get("/api/graph")
	if status != http.StatusOK {
		t.Fatalf("GET /api/graph = %d, %s", status, unscopedBody)
	}
	etag := headers.Get("ETag")
	if etag == "" {
		t.Fatal("GET /api/graph missing ETag")
	}
	for _, forbidden := range []string{"SECRET_EPIC_DESC_455", "SECRET_CHILD_DESC_455", "SECRET_CHILD_AC_455", "created_by_session_id", "lease_token"} {
		if strings.Contains(string(unscopedBody), forbidden) {
			t.Fatalf("/api/graph leaked %q", forbidden)
		}
	}
	condReq, _ := http.NewRequest(http.MethodGet, endpoint+"/api/graph", nil)
	condReq.Header.Set("If-None-Match", etag)
	condResp, err := client.Do(condReq)
	if err != nil {
		t.Fatal(err)
	}
	condResp.Body.Close()
	if condResp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional GET /api/graph = %d, want 304", condResp.StatusCode)
	}

	// Epic scope with include_terminal=false omits done childB.
	status, _, epicOpenBody := get("/api/graph?epic=" + epic.DisplayID + "&include_terminal=false")
	if status != http.StatusOK {
		t.Fatalf("GET epic graph (no terminal) = %d, %s", status, epicOpenBody)
	}
	var epicOpen struct {
		Scope *struct {
			Kind                  string `json:"kind"`
			RootDisplayID         string `json:"root_display_id"`
			CrossBoundaryIncoming int    `json:"cross_boundary_incoming"`
			CrossBoundaryOutgoing int    `json:"cross_boundary_outgoing"`
		} `json:"scope"`
		Nodes []struct {
			DisplayID string `json:"display_id"`
		} `json:"nodes"`
		Edges []struct {
			Type string `json:"type"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(epicOpenBody, &epicOpen); err != nil {
		t.Fatal(err)
	}
	if epicOpen.Scope == nil || epicOpen.Scope.Kind != "epic" || epicOpen.Scope.RootDisplayID != epic.DisplayID ||
		epicOpen.Scope.CrossBoundaryIncoming != 1 || epicOpen.Scope.CrossBoundaryOutgoing != 1 || len(epicOpen.Nodes) != 2 {
		t.Fatalf("unexpected epic open graph: %+v (%s)", epicOpen, epicOpenBody)
	}

	// Root scope with depth=0 isolates childA and reports cross-boundary counts
	// (include_hierarchy=false excludes epic->childA contains edge).
	status, _, rootBody := get("/api/graph?root=" + childA.DisplayID + "&depth=0&relation_type=blocks&include_hierarchy=false")
	if status != http.StatusOK {
		t.Fatalf("GET root graph = %d, %s", status, rootBody)
	}
	var rootGraph struct {
		Scope *struct {
			Kind                  string `json:"kind"`
			CrossBoundaryIncoming int    `json:"cross_boundary_incoming"`
			CrossBoundaryOutgoing int    `json:"cross_boundary_outgoing"`
		} `json:"scope"`
		Nodes []struct {
			DisplayID string `json:"display_id"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(rootBody, &rootGraph); err != nil {
		t.Fatal(err)
	}
	if rootGraph.Scope == nil || rootGraph.Scope.Kind != "graph" || len(rootGraph.Nodes) != 1 || rootGraph.Scope.CrossBoundaryIncoming != 1 || rootGraph.Scope.CrossBoundaryOutgoing != 0 {
		t.Fatalf("unexpected root graph: %+v (%s)", rootGraph, rootBody)
	}

	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/graph?epic=" + childA.DisplayID, http.StatusBadRequest},
		{"/api/graph?epic=ISSUE-9999", http.StatusNotFound},
		{"/api/graph?epic=" + epic.DisplayID + "&root=" + childA.DisplayID, http.StatusBadRequest},
	} {
		code, _, body := get(tc.path)
		if code != tc.want || !strings.Contains(string(body), `"error"`) {
			t.Fatalf("GET %s = (%d, %s), want %d JSON", tc.path, code, body, tc.want)
		}
	}

	// 3. /api/search filter parity including workflow_policy, gate_evidence, and direct ISSUE-N match filtering.
	searchChecks := []struct {
		query string
		want  int
	}{
		{"q=evidence-455&entity_type=workflow_policy", 1},
		{"q=token455&entity_type=gate_evidence", 1},
		{"q=" + url.QueryEscape(childA.DisplayID) + "&epic_id=" + epic.DisplayID + "&status=ready&label=backend", 1},
		{"q=" + url.QueryEscape(childA.DisplayID) + "&epic_id=" + otherEpic.DisplayID, 0},
		{"q=" + url.QueryEscape(childA.DisplayID) + "&status=done", 0},
		{"q=" + url.QueryEscape(childA.DisplayID) + "&label=frontend", 0},
		{"q=" + url.QueryEscape(childA.DisplayID) + "&issue_id=" + outside.DisplayID, 0},
	}
	for _, sc := range searchChecks {
		code, _, body := get("/api/search?" + sc.query)
		if code != http.StatusOK {
			t.Fatalf("GET /api/search?%s = %d, %s", sc.query, code, body)
		}
		var sResp struct {
			Results []map[string]any `json:"results"`
		}
		if err := json.Unmarshal(body, &sResp); err != nil {
			t.Fatal(err)
		}
		if len(sResp.Results) != sc.want {
			t.Fatalf("GET /api/search?%s len = %d, want %d (body=%s)", sc.query, len(sResp.Results), sc.want, body)
		}
	}
}
