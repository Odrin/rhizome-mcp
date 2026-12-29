package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/migrations"
	projectruntime "rhizome-mcp/internal/runtime"
)

var boardHTMLScriptTagRegexp = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)

func stripBoardHTMLScripts(body string) string {
	return boardHTMLScriptTagRegexp.ReplaceAllString(body, "")
}

func TestBoardHTTPHandlerRejectsUnsupportedMethodsAndUnknownRoutes(t *testing.T) {
	handler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture()})

	t.Run("unsupported method", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusMethodNotAllowed)
		}
		if got := recorder.Header().Get("Allow"); got != "GET, HEAD" {
			t.Fatalf("allow header = %q, want %q", got, "GET, HEAD")
		}
	})

	t.Run("unknown route", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/missing", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNotFound)
		}
	})
}

func TestBoardHTTPHandlerServesHTMLAndJSONWithSecurityHeaders(t *testing.T) {
	handler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture()})

	t.Run("html", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if !strings.Contains(recorder.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("content type = %q, want html", recorder.Header().Get("Content-Type"))
		}
		if got := recorder.Header().Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'none'") {
			t.Fatalf("csp = %q", got)
		}
		if got := recorder.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("nosniff = %q", got)
		}
		if got := recorder.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("referrer policy = %q", got)
		}
		if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("cache control = %q", got)
		}
		if !strings.Contains(recorder.Body.String(), "Overview — Rhizome") {
			t.Fatalf("body = %q", recorder.Body.String())
		}
	})

	t.Run("json", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/board", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if !strings.Contains(recorder.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("content type = %q, want json", recorder.Header().Get("Content-Type"))
		}
		var payload BoardResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(payload.StatusCounts) == 0 {
			t.Fatal("expected status counts in json payload")
		}
	})
}

// ISSUE-181: the JSON API's active_reservations field is a filtered
// BoardReservation (never a raw domain.Reservation), and its
// issue_display_id is resolved from the matching ActiveAttempts row rather
// than left blank.
func TestBoardHTTPHandlerJSONIncludesActiveReservationsWithIssueDisplayID(t *testing.T) {
	board := boardResultFixture()
	board.ActiveAttempts = []domain.ActiveAttemptSummary{{AttemptID: "attempt-1", IssueID: "issue-1", IssueDisplayID: "ISSUE-1", IssueTitle: "Work", Kind: domain.AttemptKindWork}}
	board.ActiveReservations = []domain.Reservation{{ID: "reservation-1", IssueID: "issue-1", AttemptID: "attempt-1", Kind: domain.ResourceKindFile, DisplayValue: "a.go", Status: domain.ReservationStatusActive, ComparisonValue: "file:a.go", Version: 3}}
	handler := NewBoardHTTPHandler(&stubBoardService{board: board})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/board", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	var payload BoardResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.ActiveReservations) != 1 {
		t.Fatalf("active reservations = %+v, want 1", payload.ActiveReservations)
	}
	reservation := payload.ActiveReservations[0]
	if reservation.ID != "reservation-1" || reservation.AttemptID != "attempt-1" || reservation.Kind != "file" || reservation.DisplayValue != "a.go" {
		t.Fatalf("reservation = %+v", reservation)
	}
	if reservation.IssueDisplayID != "ISSUE-1" {
		t.Fatalf("reservation issue_display_id = %q, want ISSUE-1", reservation.IssueDisplayID)
	}
	if strings.Contains(recorder.Body.String(), "file:a.go") {
		t.Fatalf("json response leaked the internal comparison key: %s", recorder.Body.String())
	}
}

func TestBoardHTTPHandlerServesIssueDetailPageAndEscapesText(t *testing.T) {
	description := "Need <script>alert(1)</script>"
	detail := domain.IssueDetail{
		Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-10", Title: "Unsafe title <b>", Description: &description},
	}
	handler := NewBoardHTTPHandler(&stubBoardService{detail: detail})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/issues/ISSUE-10", nil)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), "ISSUE-10") {
		t.Fatalf("body = %q", recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "<script>") {
		t.Fatalf("body missing inline refresh script: %s", recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "Need &lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("escaped body = %q", recorder.Body.String())
	}
}

func TestBoardHTTPHandlerHandlesIssueDetailRoutes(t *testing.T) {
	t.Run("lowercase display id", func(t *testing.T) {
		handler := NewBoardHTTPHandler(&stubBoardService{detail: domain.IssueDetail{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-10"}}})
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/issues/issue-10", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if !strings.Contains(recorder.Body.String(), "ISSUE-10") {
			t.Fatalf("body = %q", recorder.Body.String())
		}
	})

	for _, tc := range []struct {
		name       string
		path       string
		wantStatus int
	}{
		{name: "empty", path: "/issues/", wantStatus: http.StatusBadRequest},
		{name: "extra segment", path: "/issues/ISSUE-10/extra", wantStatus: http.StatusBadRequest},
		{name: "encoded slash", path: "/issues/%2F", wantStatus: http.StatusBadRequest},
		{name: "missing", path: "/issues/does-not-exist", wantStatus: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &stubBoardService{err: domain.NewError(domain.CodeIssueNotFound, "missing", false)}
			if tc.name == "missing" {
				service.err = domain.NewError(domain.CodeIssueNotFound, "missing", false)
			} else {
				service.err = domain.NewError(domain.CodeInvalidArgument, "bad", false)
			}
			handler := NewBoardHTTPHandler(service)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, tc.path, nil)
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.wantStatus)
			}
		})
	}

	t.Run("percent-encoded unreserved route segments", func(t *testing.T) {
		handler := NewBoardHTTPHandler(&stubBoardService{detail: domain.IssueDetail{
			Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-10"},
		}})
		for _, path := range []string{
			"/%69ssues/ISSUE-10",
			"/%61pi/%69ssues/ISSUE-10",
		} {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
			if recorder.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want %d", path, recorder.Code, http.StatusOK)
			}
			if !strings.Contains(recorder.Body.String(), "ISSUE-10") {
				t.Fatalf("GET %s body missing resolved display id", path)
			}
		}
	})

	t.Run("encoded identifier is decoded once and separators remain rejected", func(t *testing.T) {
		service := &issuePathCapture{stubBoardService: stubBoardService{detail: domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1"}}}}
		handler := NewBoardHTTPHandler(service)
		for _, tc := range []struct {
			path       string
			wantStatus int
			wantID     string
		}{
			{path: "/issues/%2549SSUE-1", wantStatus: http.StatusOK, wantID: "%49SSUE-1"},
			{path: "/issues/ISSUE%2F1", wantStatus: http.StatusBadRequest, wantID: ""},
			{path: "/api/issues/ISSUE%5C1", wantStatus: http.StatusBadRequest, wantID: ""},
		} {
			service.identifier = ""
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if recorder.Code != tc.wantStatus {
				t.Fatalf("GET %s status = %d, want %d", tc.path, recorder.Code, tc.wantStatus)
			}
			if service.identifier != tc.wantID {
				t.Fatalf("GET %s identifier = %q, want %q", tc.path, service.identifier, tc.wantID)
			}
		}
	})
}

func TestRenderServedBoardHTMLUsesDisplayIDLinks(t *testing.T) {
	result := domain.BoardResult{
		GeneratedAt: time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC),
		ActiveAttempts: []domain.ActiveAttemptSummary{{
			AttemptID:      "attempt-1",
			IssueID:        "01ARZ3NDEKTSV4RRFFQ69G5FAV",
			IssueDisplayID: "ISSUE-10",
			IssueTitle:     "Active issue",
		}},
		BlockedIssues: []domain.IssueProjection{{
			Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-20"},
		}},
		ReviewRequests: []domain.ReviewRequest{{
			ID:                 "review-1",
			IssueID:            "01ARZ3NDEKTSV4RRFFQ69G5FAV",
			Status:             domain.ReviewRequestStatusOpen,
			TargetIssueVersion: 1,
			CreatedAt:          time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC),
		}},
		PlanningGraph: domain.GraphResult{Nodes: []domain.IssueProjection{{
			Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-30"},
		}, {
			Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV2", DisplayID: "ISSUE-40"},
		}}},
	}

	html, err := renderServedBoardHTML(result)
	if err != nil {
		t.Fatalf("renderServedBoardHTML: %v", err)
	}
	for _, want := range []string{`<a href="/issues/ISSUE-10">ISSUE-10</a>`, `<a href="/issues/ISSUE-20">ISSUE-20</a>`} {
		if !strings.Contains(html, want) {
			t.Fatalf("served board HTML missing %q:\n%s", want, html)
		}
	}
	if !strings.Contains(html, `aria-label="ISSUE-30"`) {
		t.Fatalf("served board SVG anchor missing aria-label: %s", html)
	}
	if !strings.Contains(html, `href="/issues/ISSUE-30"`) {
		t.Fatalf("served board SVG anchor missing display-id href: %s", html)
	}
	if !strings.Contains(html, `href="/issues/ISSUE-40"`) {
		t.Fatalf("served board review request mapping missing display-id href: %s", html)
	}

	detail := domain.IssueDetail{
		Issue:               domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-50"},
		RootIssueProjection: &domain.IssueProjection{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV2", DisplayID: "ISSUE-60"}},
		Graph:               domain.GraphResult{Nodes: []domain.IssueProjection{{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV2", DisplayID: "ISSUE-60"}}}},
	}
	detailHTML, err := renderIssueDetailHTML(detail)
	if err != nil {
		t.Fatalf("renderIssueDetailHTML: %v", err)
	}
	if !strings.Contains(detailHTML, `<a href="/issues/ISSUE-60">ISSUE-60</a>`) {
		t.Fatalf("detail page missing root projection link: %s", detailHTML)
	}

	staticHTML, err := renderBoardHTML(result)
	if err != nil {
		t.Fatalf("renderBoardHTML: %v", err)
	}
	if strings.Contains(staticHTML, "/issues/") {
		t.Fatalf("static board HTML unexpectedly contained issue path: %s", staticHTML)
	}
}

func TestBoardHTTPHandlerHandlesHeadAndContext(t *testing.T) {
	handler := NewBoardHTTPHandler(&stubBoardService{detail: domain.IssueDetail{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-10"}}})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodHead, "/issues/ISSUE-10", nil)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("HEAD body length = %d, want 0", recorder.Body.Len())
	}
}

func TestBoardHTTPHandlerSearchAPIMapsParamsAndErrors(t *testing.T) {
	t.Run("invalid params return 400 json", func(t *testing.T) {
		handler := NewBoardHTTPHandler(&stubBoardService{})
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/search?q=alpha&limit=abc", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
		}
		if !strings.Contains(recorder.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("content type = %q, want json", recorder.Header().Get("Content-Type"))
		}
		if !strings.Contains(recorder.Body.String(), `"error":"invalid limit"`) {
			t.Fatalf("body = %q", recorder.Body.String())
		}
	})

	t.Run("valid search returns dto and head bodyless", func(t *testing.T) {
		handler := NewBoardHTTPHandler(&stubBoardService{searchPage: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: "issue-1", IssueID: strPtr("ISSUE-1"), Title: "First", Snippet: "match [alpha]", Score: 1.5}}, NextCursor: strPtr("next"), HasMore: true}})
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/search?q=alpha&entity_type=issue&limit=2&snippet_length=11&include_archived=true", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		var payload struct {
			Results []struct {
				EntityType string  `json:"entity_type"`
				EntityID   string  `json:"entity_id"`
				IssueID    *string `json:"issue_id"`
				Title      string  `json:"title"`
				Snippet    string  `json:"snippet"`
				Score      float64 `json:"score"`
			} `json:"results"`
			NextCursor *string `json:"next_cursor"`
			HasMore    bool    `json:"has_more"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if payload.Results[0].EntityType != "issue" || payload.NextCursor == nil || !payload.HasMore || payload.Results[0].Snippet != "match [alpha]" {
			t.Fatalf("payload = %#v", payload)
		}
	})

	t.Run("invalid fts error maps 400 with actionable message", func(t *testing.T) {
		msg := `invalid FTS5 search query: hyphenated or colon-prefixed terms are parsed as FTS5 syntax; wrap literal terms in double quotes (for example, "ISSUE-123" or "multi-project")`
		handler := NewBoardHTTPHandler(&stubBoardService{searchErr: domain.NewError(domain.CodeInvalidArgument, msg, false, domain.Detail{Field: "query", Code: "INVALID_FTS_QUERY", Message: msg})})
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/search?q=bad", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
		}
		var payload struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode error body: %v (body=%q)", err, recorder.Body.String())
		}
		if payload.Error != msg {
			t.Fatalf("error = %q, want %q", payload.Error, msg)
		}
	})

	t.Run("search page surfaces actionable invalid argument message", func(t *testing.T) {
		msg := `invalid FTS5 search query: unmatched double quote; close the quote or remove it (for example, "multi-project")`
		handler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture(), searchErr: domain.NewError(domain.CodeInvalidArgument, msg, false)})
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/search?q=bad", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if !strings.Contains(recorder.Body.String(), html.EscapeString(msg)) {
			t.Fatalf("search page missing actionable message %q: %s", msg, recorder.Body.String())
		}
	})
}

func TestBoardHTTPHandlerServesSearchPageStateAndLinks(t *testing.T) {
	handler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture(), searchPage: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: "issue-1", IssueID: strPtr("ISSUE-1"), Title: "Alpha", Snippet: "match"}, {EntityType: domain.SearchEntityTypeComment, EntityID: "comment-1", Title: "Comment", Snippet: "match"}}}})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/search?q=alpha&entity_type=issue", nil)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `href="/issues/ISSUE-1"`) {
		t.Fatalf("body missing owning issue link: %s", body)
	}
	if !strings.Contains(body, "No owning issue") {
		t.Fatalf("body missing orphan marker: %s", body)
	}
	if !strings.Contains(body, "Showing 2 result(s) for \"alpha\".") && !strings.Contains(body, "Showing 2 result(s) for &#34;alpha&#34;.") {
		t.Fatalf("body missing rendered status: %s", body)
	}
}

func TestBoardHTTPHandlerMapsServiceFailuresToInternalServerError(t *testing.T) {
	handler := NewBoardHTTPHandler(&stubBoardService{err: context.Canceled})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusInternalServerError)
	}
}

func TestBoardHTTPHandlerUsesSemanticETagsForBoardAndDetailAPI(t *testing.T) {
	initialBoard := boardResultFixture()
	initialBoard.GeneratedAt = time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	service := &stubBoardService{board: initialBoard, detail: domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1", Title: "Initial title"}}}
	handler := NewBoardHTTPHandler(service)

	boardRecorder := httptest.NewRecorder()
	boardRequest := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	handler.ServeHTTP(boardRecorder, boardRequest)
	if boardRecorder.Code != http.StatusOK {
		t.Fatalf("board api status = %d, want %d", boardRecorder.Code, http.StatusOK)
	}
	etag := boardRecorder.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected board api ETag header")
	}
	if boardRecorder.Body.Len() == 0 {
		t.Fatal("expected board api body")
	}

	matchRecorder := httptest.NewRecorder()
	matchRequest := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	matchRequest.Header.Set("If-None-Match", etag)
	handler.ServeHTTP(matchRecorder, matchRequest)
	if matchRecorder.Code != http.StatusNotModified {
		t.Fatalf("board api recheck status = %d, want %d", matchRecorder.Code, http.StatusNotModified)
	}
	if got := matchRecorder.Header().Get("ETag"); got != etag {
		t.Fatalf("board api recheck ETag = %q, want %q", got, etag)
	}
	if matchRecorder.Body.Len() != 0 {
		t.Fatalf("board api 304 body length = %d, want 0", matchRecorder.Body.Len())
	}

	generatedAtOnlyBoard := initialBoard
	generatedAtOnlyBoard.GeneratedAt = time.Date(2026, 8, 6, 13, 0, 0, 0, time.UTC)
	service.board = generatedAtOnlyBoard
	generatedAtOnlyRecorder := httptest.NewRecorder()
	generatedAtOnlyRequest := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	handler.ServeHTTP(generatedAtOnlyRecorder, generatedAtOnlyRequest)
	if generatedAtOnlyRecorder.Code != http.StatusOK {
		t.Fatalf("board api generated-at-only status = %d, want %d", generatedAtOnlyRecorder.Code, http.StatusOK)
	}
	generatedAtOnlyETag := generatedAtOnlyRecorder.Header().Get("ETag")
	if generatedAtOnlyETag != etag {
		t.Fatalf("board api generated-at-only ETag = %q, want %q", generatedAtOnlyETag, etag)
	}

	generatedAtOnlyMatchRecorder := httptest.NewRecorder()
	generatedAtOnlyMatchRequest := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	generatedAtOnlyMatchRequest.Header.Set("If-None-Match", generatedAtOnlyETag)
	handler.ServeHTTP(generatedAtOnlyMatchRecorder, generatedAtOnlyMatchRequest)
	if generatedAtOnlyMatchRecorder.Code != http.StatusNotModified {
		t.Fatalf("board api generated-at-only recheck status = %d, want %d", generatedAtOnlyMatchRecorder.Code, http.StatusNotModified)
	}
	if generatedAtOnlyMatchRecorder.Body.Len() != 0 {
		t.Fatalf("board api generated-at-only 304 body length = %d, want 0", generatedAtOnlyMatchRecorder.Body.Len())
	}

	changedBoard := initialBoard
	changedBoard.GeneratedAt = time.Date(2026, 8, 6, 14, 0, 0, 0, time.UTC)
	changedBoard.StatusCounts = []domain.EffectiveStatusCount{{EffectiveStatus: domain.EffectiveStatusOpen, Count: 2}}
	service.board = changedBoard
	changedRecorder := httptest.NewRecorder()
	changedRequest := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	handler.ServeHTTP(changedRecorder, changedRequest)
	if changedRecorder.Code != http.StatusOK {
		t.Fatalf("board api changed status = %d, want %d", changedRecorder.Code, http.StatusOK)
	}
	if got := changedRecorder.Header().Get("ETag"); got == etag {
		t.Fatalf("board api changed ETag = %q, want different", got)
	}

	changedDetail := service.detail
	changedDetail.Issue.Title = "Changed title"
	service.detail = changedDetail
	detailRecorder := httptest.NewRecorder()
	detailRequest := httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-1", nil)
	handler.ServeHTTP(detailRecorder, detailRequest)
	if detailRecorder.Code != http.StatusOK {
		t.Fatalf("detail api status = %d, want %d", detailRecorder.Code, http.StatusOK)
	}
	if detailRecorder.Body.Len() == 0 {
		t.Fatal("expected detail api body")
	}
	detailETag := detailRecorder.Header().Get("ETag")
	if detailETag == "" {
		t.Fatal("expected detail api ETag header")
	}

	detailMatchRecorder := httptest.NewRecorder()
	detailMatchRequest := httptest.NewRequest(http.MethodHead, "/api/issues/ISSUE-1", nil)
	detailMatchRequest.Header.Set("If-None-Match", detailETag)
	handler.ServeHTTP(detailMatchRecorder, detailMatchRequest)
	if detailMatchRecorder.Code != http.StatusNotModified {
		t.Fatalf("detail api recheck status = %d, want %d", detailMatchRecorder.Code, http.StatusNotModified)
	}
	if detailMatchRecorder.Body.Len() != 0 {
		t.Fatalf("detail api 304 body length = %d, want 0", detailMatchRecorder.Body.Len())
	}
}

// ISSUE-181: the served board's live-refresh poll relies entirely on the
// semantic ETag changing when reservation state changes (acquire, release,
// or version bump), since the ETag payload is a separate minimal
// projection from the HTML/JSON renderers.
func TestBoardHTTPHandlerETagReflectsReservationChanges(t *testing.T) {
	board := boardResultFixture()
	board.ActiveReservations = []domain.Reservation{
		{ID: "reservation-1", IssueID: "issue-1", AttemptID: "attempt-1", Kind: domain.ResourceKindFile, DisplayValue: "a.go", Status: domain.ReservationStatusActive, Version: 1},
	}
	service := &stubBoardService{board: board}
	handler := NewBoardHTTPHandler(service)

	initialRecorder := httptest.NewRecorder()
	handler.ServeHTTP(initialRecorder, httptest.NewRequest(http.MethodGet, "/api/board", nil))
	initialETag := initialRecorder.Header().Get("ETag")
	if initialETag == "" {
		t.Fatal("expected board api ETag header")
	}

	t.Run("new active reservation changes the etag", func(t *testing.T) {
		withExtra := board
		withExtra.ActiveReservations = append([]domain.Reservation{}, board.ActiveReservations...)
		withExtra.ActiveReservations = append(withExtra.ActiveReservations, domain.Reservation{
			ID: "reservation-2", IssueID: "issue-1", AttemptID: "attempt-1", Kind: domain.ResourceKindFile, DisplayValue: "b.go", Status: domain.ReservationStatusActive, Version: 1,
		})
		service.board = withExtra
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/board", nil))
		if got := recorder.Header().Get("ETag"); got == initialETag {
			t.Fatalf("etag unchanged after acquiring a new reservation: %q", got)
		}
	})

	t.Run("released reservation changes the etag even with the same id", func(t *testing.T) {
		released := board
		released.ActiveReservations = nil
		service.board = released
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/board", nil))
		if got := recorder.Header().Get("ETag"); got == initialETag {
			t.Fatalf("etag unchanged after the only active reservation was released: %q", got)
		}
	})

	t.Run("unrelated board fields keep the etag stable", func(t *testing.T) {
		service.board = board
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/board", nil))
		if got := recorder.Header().Get("ETag"); got != initialETag {
			t.Fatalf("etag = %q, want unchanged %q for identical reservation state", got, initialETag)
		}
	})
}

func TestBoardHTTPHandlerMapsDetailAPIErrorResponses(t *testing.T) {
	handler := NewBoardHTTPHandler(&stubBoardService{err: domain.NewError(domain.CodeIssueNotFound, "missing", false)})
	for _, tc := range []struct {
		name       string
		path       string
		wantStatus int
	}{
		{name: "bad path", path: "/api/issues/", wantStatus: http.StatusBadRequest},
		{name: "missing issue", path: "/api/issues/ISSUE-404", wantStatus: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, tc.path, nil)
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.wantStatus)
			}
		})
	}
}

func TestServedBoardHTMLIncludesLiveRefreshBootstrap(t *testing.T) {
	html, err := renderServedBoardHTML(boardResultFixture())
	if err != nil {
		t.Fatalf("renderServedBoardHTML: %v", err)
	}
	for _, want := range []string{"data-board-main", "data-board-endpoint=\"/api/board\"", "data-board-route=\"/\"", "data-board-etag=", `id="board-app"`, `<template id="board-bootstrap">`, `<details id="planning-graph-mermaid-source">`} {
		if !strings.Contains(html, want) {
			t.Fatalf("served board HTML missing %q: %s", want, html)
		}
	}
	if strings.Contains(html, "__rhizomeBoardLiveClient") || strings.Contains(html, "data-board-search-script") {
		t.Fatalf("served board HTML unexpectedly includes legacy scripts")
	}
}

func TestBoardPageXBoardETagUsesExactRenderedResult(t *testing.T) {
	boardA := boardResultFixture()
	boardA.ReviewRequests = []domain.ReviewRequest{{
		ID:                 "review-1",
		IssueID:            "issue-1",
		Status:             domain.ReviewRequestStatusOpen,
		TargetIssueVersion: 1,
		CreatedAt:          time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC),
	}}
	boardA.IssueDisplayIDs = map[string]string{"issue-1": "ISSUE-100"}
	handlerA := NewBoardHTTPHandler(&stubBoardService{board: boardA})

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		recorder := httptest.NewRecorder()
		handlerA.ServeHTTP(recorder, httptest.NewRequest(method, "/", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s / status = %d, want %d", method, recorder.Code, http.StatusOK)
		}
		if got, want := recorder.Header().Get("ETag"), semanticBoardETag(boardA); got != want {
			t.Fatalf("%s / ETag = %q, want exact board result %q", method, got, want)
		}
		if got, want := recorder.Header().Get("X-Board-ETag"), semanticBoardETag(boardA); got != want {
			t.Fatalf("%s / X-Board-ETag = %q, want exact board result %q", method, got, want)
		}
		if method == http.MethodGet {
			wantAttr := `data-board-etag="` + html.EscapeString(semanticBoardETag(boardA)) + `"`
			if !strings.Contains(recorder.Body.String(), wantAttr) {
				t.Fatalf("GET / HTML missing %s", wantAttr)
			}
		}
	}

	boardB := boardA
	boardB.IssueDisplayIDs = map[string]string{"issue-1": "ISSUE-200"}
	handlerB := NewBoardHTTPHandler(&stubBoardService{board: boardB})
	recorder := httptest.NewRecorder()
	handlerB.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if got, want := recorder.Header().Get("X-Board-ETag"), semanticBoardETag(boardB); got != want {
		t.Fatalf("changed review display id X-Board-ETag = %q, want %q", got, want)
	}
	if got, unchanged := recorder.Header().Get("X-Board-ETag"), semanticBoardETag(boardA); got == unchanged {
		t.Fatalf("X-Board-ETag did not change when review display id changed: %q", got)
	}
}

func TestBoardOutOfBoundReservationDisplayIDUpdatesJSONHTMLAndETagTogether(t *testing.T) {
	boardA := boardResultFixture()
	boardA.ActiveAttempts = nil
	boardA.PlanningGraph = domain.GraphResult{Nodes: []domain.IssueProjection{}, Edges: []domain.GraphEdge{}}
	boardA.ActiveReservations = []domain.Reservation{{
		ID:           "res-1",
		IssueID:      "issue-outside-bounds",
		AttemptID:    "attempt-outside-bounds",
		Kind:         domain.ResourceKindFile,
		DisplayValue: "outside.go",
		Status:       domain.ReservationStatusActive,
		Version:      1,
	}}
	boardA.IssueDisplayIDs = map[string]string{"issue-outside-bounds": "ISSUE-100"}

	boardB := boardA
	boardB.IssueDisplayIDs = map[string]string{"issue-outside-bounds": "ISSUE-200"}

	handlerA := NewBoardHTTPHandler(&stubBoardService{board: boardA})
	handlerB := NewBoardHTTPHandler(&stubBoardService{board: boardB})

	fetch := func(handler http.Handler) (jsonLabel, htmlBody, apiETag, pageETag string) {
		t.Helper()
		apiRec := httptest.NewRecorder()
		handler.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/board", nil))
		if apiRec.Code != http.StatusOK {
			t.Fatalf("GET /api/board status = %d, want 200", apiRec.Code)
		}
		var resp BoardResponse
		if err := json.Unmarshal(apiRec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode /api/board: %v", err)
		}
		if len(resp.ActiveReservations) != 1 {
			t.Fatalf("len(ActiveReservations) = %d, want 1", len(resp.ActiveReservations))
		}
		pageRec := httptest.NewRecorder()
		handler.ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/", nil))
		if pageRec.Code != http.StatusOK {
			t.Fatalf("GET / status = %d, want 200", pageRec.Code)
		}
		return resp.ActiveReservations[0].IssueDisplayID, pageRec.Body.String(), apiRec.Header().Get("ETag"), pageRec.Header().Get("X-Board-ETag")
	}

	jsonA, htmlA, apiETagA, pageETagA := fetch(handlerA)
	jsonB, htmlB, apiETagB, pageETagB := fetch(handlerB)

	if jsonA != "ISSUE-100" || jsonB != "ISSUE-200" {
		t.Fatalf("JSON reservation labels = %q / %q, want ISSUE-100 / ISSUE-200", jsonA, jsonB)
	}
	if !strings.Contains(htmlA, "ISSUE-100") || strings.Contains(htmlA, "ISSUE-200") {
		t.Fatalf("HTML A missing ISSUE-100 or leaked ISSUE-200")
	}
	if !strings.Contains(htmlB, "ISSUE-200") || strings.Contains(htmlB, "ISSUE-100") {
		t.Fatalf("HTML B missing ISSUE-200 or leaked ISSUE-100")
	}
	if apiETagA != pageETagA || apiETagA != semanticBoardETag(boardA) {
		t.Fatalf("ETag mismatch for A: api=%q page=%q semantic=%q", apiETagA, pageETagA, semanticBoardETag(boardA))
	}
	if apiETagB != pageETagB || apiETagB != semanticBoardETag(boardB) {
		t.Fatalf("ETag mismatch for B: api=%q page=%q semantic=%q", apiETagB, pageETagB, semanticBoardETag(boardB))
	}
	if apiETagA == apiETagB {
		t.Fatalf("ETag did not change when out-of-bound reservation display ID changed: %q", apiETagA)
	}

	// GeneratedAt remains excluded from the semantic ETag and still yields 304.
	boardATick := boardA
	boardATick.GeneratedAt = boardA.GeneratedAt.Add(15 * time.Minute)
	req := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	req.Header.Set("If-None-Match", apiETagA)
	rec304 := httptest.NewRecorder()
	NewBoardHTTPHandler(&stubBoardService{board: boardATick}).ServeHTTP(rec304, req)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("conditional GET after GeneratedAt change = %d, want 304", rec304.Code)
	}
}

type boardRequestContextKey struct{}

type contextTrackingBoardService struct {
	stubBoardService
	seenCtx context.Context
}

func (s *contextTrackingBoardService) GetBoard(ctx context.Context) (domain.BoardResult, error) {
	s.seenCtx = ctx
	return s.stubBoardService.GetBoard(ctx)
}

func (s *contextTrackingBoardService) GetIssueDetail(ctx context.Context, identifier string) (domain.IssueDetail, error) {
	s.seenCtx = ctx
	return s.stubBoardService.GetIssueDetail(ctx, identifier)
}

func TestBoardHTTPHandlerPassesRequestContextToBoardService(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "html", path: "/"},
		{name: "json", path: "/api/board"},
		{name: "detail", path: "/issues/ISSUE-10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &contextTrackingBoardService{stubBoardService: stubBoardService{board: boardResultFixture()}}
			handler := NewBoardHTTPHandler(service)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, tc.path, nil).WithContext(context.WithValue(context.Background(), boardRequestContextKey{}, tc.name))
			handler.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
			}
			if service.seenCtx == nil {
				t.Fatal("expected request context to be propagated")
			}
			if got := service.seenCtx.Value(boardRequestContextKey{}); got != tc.name {
				t.Fatalf("request context value = %v, want %q", got, tc.name)
			}
		})
	}
}

// TestBoardResponseFromDomainCopiesTruncationFlags verifies that
// boardResponseFromDomain correctly copies all four truncation flags from
// the domain BoardResult to the CLI BoardResponse projection.
func TestBoardResponseFromDomainCopiesTruncationFlags(t *testing.T) {
	result := domain.BoardResult{
		GeneratedAt:  time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC),
		StatusCounts: []domain.EffectiveStatusCount{{EffectiveStatus: domain.EffectiveStatusOpen, Count: 1}},
		Truncation: domain.BoardTruncation{
			BlockedIssues:      true,
			ActiveAttempts:     false,
			ActiveReservations: true,
			ReviewRequests:     false,
		},
	}

	response := boardResponseFromDomain(result)

	if !response.Truncation.BlockedIssues {
		t.Fatalf("Truncation.BlockedIssues = false, want true")
	}
	if response.Truncation.ActiveAttempts {
		t.Fatalf("Truncation.ActiveAttempts = true, want false")
	}
	if !response.Truncation.ActiveReservations {
		t.Fatalf("Truncation.ActiveReservations = false, want true")
	}
	if response.Truncation.ReviewRequests {
		t.Fatalf("Truncation.ReviewRequests = true, want false")
	}
}

// TestBoardResponseFromDomainMarshalsTruncationJSON verifies that the
// BoardResponse's Truncation field marshals to JSON with the expected
// structure and keys.
func TestBoardResponseFromDomainMarshalsTruncationJSON(t *testing.T) {
	result := domain.BoardResult{
		GeneratedAt:  time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC),
		StatusCounts: []domain.EffectiveStatusCount{{EffectiveStatus: domain.EffectiveStatusOpen, Count: 1}},
		Truncation: domain.BoardTruncation{
			BlockedIssues:      true,
			ActiveAttempts:     false,
			ActiveReservations: true,
			ReviewRequests:     false,
		},
	}

	response := boardResponseFromDomain(result)
	jsonBytes, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	jsonStr := string(jsonBytes)
	if !strings.Contains(jsonStr, `"truncation"`) {
		t.Fatalf("JSON missing truncation field: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, `"blocked_issues":true`) {
		t.Fatalf("JSON missing or wrong blocked_issues: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, `"active_attempts":false`) {
		t.Fatalf("JSON missing or wrong active_attempts: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, `"active_reservations":true`) {
		t.Fatalf("JSON missing or wrong active_reservations: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, `"review_requests":false`) {
		t.Fatalf("JSON missing or wrong review_requests: %s", jsonStr)
	}
}

// TestSemanticBoardETagReflectsTruncationChanges verifies that the semantic
// ETag changes when any truncation flag changes, mirroring the pattern for
// gate changes.
func TestSemanticBoardETagReflectsTruncationChanges(t *testing.T) {
	baseBoard := domain.BoardResult{
		GeneratedAt:  time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC),
		StatusCounts: []domain.EffectiveStatusCount{{EffectiveStatus: domain.EffectiveStatusOpen, Count: 1}},
		Truncation: domain.BoardTruncation{
			BlockedIssues:      false,
			ActiveAttempts:     false,
			ActiveReservations: false,
			ReviewRequests:     false,
		},
	}

	tests := []struct {
		name       string
		modifyFn   func(*domain.BoardResult)
		expectDiff bool
	}{
		{
			name: "blocked_issues flag change",
			modifyFn: func(b *domain.BoardResult) {
				b.Truncation.BlockedIssues = true
			},
			expectDiff: true,
		},
		{
			name: "active_attempts flag change",
			modifyFn: func(b *domain.BoardResult) {
				b.Truncation.ActiveAttempts = true
			},
			expectDiff: true,
		},
		{
			name: "active_reservations flag change",
			modifyFn: func(b *domain.BoardResult) {
				b.Truncation.ActiveReservations = true
			},
			expectDiff: true,
		},
		{
			name: "review_requests flag change",
			modifyFn: func(b *domain.BoardResult) {
				b.Truncation.ReviewRequests = true
			},
			expectDiff: true,
		},
	}

	baseETag := semanticBoardETag(baseBoard)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			modified := baseBoard
			tt.modifyFn(&modified)
			modifiedETag := semanticBoardETag(modified)

			if tt.expectDiff && modifiedETag == baseETag {
				t.Fatalf("ETag unchanged after modifying truncation: %q", baseETag)
			}
			if !tt.expectDiff && modifiedETag != baseETag {
				t.Fatalf("ETag changed unexpectedly: %q -> %q", baseETag, modifiedETag)
			}
		})
	}
}

type sqliteBackedBoardHTTPService struct {
	boardService       *application.BoardService
	issueDetailService *application.IssueDetailService
	searchService      *application.SearchService
}

func (s sqliteBackedBoardHTTPService) GetBoard(ctx context.Context) (domain.BoardResult, error) {
	return s.boardService.GetBoard(ctx)
}

func (s sqliteBackedBoardHTTPService) GetIssueDetail(ctx context.Context, identifier string) (domain.IssueDetail, error) {
	return s.issueDetailService.GetIssueDetail(ctx, identifier)
}

func (s sqliteBackedBoardHTTPService) Search(ctx context.Context, input domain.SearchInput) (domain.SearchPage, error) {
	return s.searchService.Search(ctx, input)
}

// TestBoardHTTPHandlerServesArchivedIssueDetailHTMLAndJSON verifies the HTTP
// detail routes return 200 and render archived issue metadata cleanly.
func TestBoardHTTPHandlerServesArchivedIssueDetailHTMLAndJSON(t *testing.T) {
	archivedAt := time.Date(2026, 8, 8, 12, 30, 0, 0, time.UTC)
	issue := domain.Issue{
		ID:         "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		DisplayID:  "ISSUE-42",
		Title:      "Archived issue",
		Type:       domain.TypeTask,
		Status:     domain.StatusDone,
		Priority:   domain.PriorityMedium,
		Version:    2,
		CreatedAt:  archivedAt.Add(-time.Hour),
		UpdatedAt:  archivedAt,
		ArchivedAt: &archivedAt,
	}
	rootID := issue.ID
	detail := domain.IssueDetail{
		Issue:               issue,
		RootIssueProjection: &domain.IssueProjection{Issue: issue, EffectiveStatus: domain.EffectiveStatusDone},
		Graph:               domain.GraphResult{RootIssueID: &rootID, Nodes: []domain.IssueProjection{}, Edges: []domain.GraphEdge{}},
	}
	handler := NewBoardHTTPHandler(&stubBoardService{detail: detail})

	htmlRecorder := httptest.NewRecorder()
	handler.ServeHTTP(htmlRecorder, httptest.NewRequest(http.MethodGet, "/issues/ISSUE-42", nil))
	if htmlRecorder.Code != http.StatusOK {
		t.Fatalf("GET /issues/ISSUE-42 status = %d, want %d", htmlRecorder.Code, http.StatusOK)
	}
	htmlBody := htmlRecorder.Body.String()
	if !strings.Contains(htmlBody, "ISSUE-42") || !strings.Contains(htmlBody, archivedAt.Format(time.RFC3339)) {
		t.Fatalf("HTML detail missing archived metadata: %s", htmlBody)
	}
	if strings.Contains(stripBoardHTMLScripts(htmlBody), "Related graph") {
		t.Fatalf("HTML detail unexpectedly included Related graph section for empty graph: %s", htmlBody)
	}

	jsonRecorder := httptest.NewRecorder()
	handler.ServeHTTP(jsonRecorder, httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-42", nil))
	if jsonRecorder.Code != http.StatusOK {
		t.Fatalf("GET /api/issues/ISSUE-42 status = %d, want %d", jsonRecorder.Code, http.StatusOK)
	}
	var decoded domain.IssueDetail
	if err := json.Unmarshal(jsonRecorder.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode /api/issues/ISSUE-42 response: %v", err)
	}
	if decoded.Issue.ArchivedAt == nil || !decoded.Issue.ArchivedAt.Equal(archivedAt) {
		t.Fatalf("decoded.Issue.ArchivedAt = %v, want %v", decoded.Issue.ArchivedAt, archivedAt)
	}
	if decoded.RootIssueProjection == nil || decoded.RootIssueProjection.ArchivedAt == nil || !decoded.RootIssueProjection.ArchivedAt.Equal(archivedAt) {
		t.Fatalf("decoded.RootIssueProjection = %#v, want ArchivedAt %v", decoded.RootIssueProjection, archivedAt)
	}
	if len(decoded.Graph.Nodes) != 0 || len(decoded.Graph.Edges) != 0 {
		t.Fatalf("decoded.Graph = %#v, want empty nodes and edges", decoded.Graph)
	}
}

// TestBoardHTTPHandlerServesArchivedIssueDetailWithSQLiteIssueDetailService
// exercises the full SQLite -> IssueDetailService -> BoardHTTPHandler path to
// prove GetIssueGraph's CodeIssueArchived error path is avoided on archived
// issues while activity, reservations, gates, and active issue graphs still work.
func TestBoardHTTPHandlerServesArchivedIssueDetailWithSQLiteIssueDetailService(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	source := clock.NewFakeClock(now)
	dbPath := filepath.Join(t.TempDir(), "board-http-archived-detail.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatalf("migrations.Migrate: %v", err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatalf("ids.NewGenerator: %v", err)
	}
	issueRepo, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatalf("NewIssueRepository: %v", err)
	}
	attemptRepo, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatalf("NewAttemptRepository: %v", err)
	}
	graphRepo, err := sqlite.NewGraphRepository(db)
	if err != nil {
		t.Fatalf("NewGraphRepository: %v", err)
	}
	commentRepo, err := sqlite.NewCommentRepository(db)
	if err != nil {
		t.Fatalf("NewCommentRepository: %v", err)
	}
	searchRepo, err := sqlite.NewSearchRepository(db)
	if err != nil {
		t.Fatalf("NewSearchRepository: %v", err)
	}
	snapshotRepo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository: %v", err)
	}

	issueService, err := application.NewIssueService(issueRepo, source, generator)
	if err != nil {
		t.Fatalf("NewIssueService: %v", err)
	}
	attemptService, err := application.NewAttemptService(attemptRepo, source, generator)
	if err != nil {
		t.Fatalf("NewAttemptService: %v", err)
	}
	graphService, err := application.NewGraphService(graphRepo, source)
	if err != nil {
		t.Fatalf("NewGraphService: %v", err)
	}
	commentService, err := application.NewCommentService(commentRepo, source, generator)
	if err != nil {
		t.Fatalf("NewCommentService: %v", err)
	}
	searchService, err := application.NewSearchService(searchRepo)
	if err != nil {
		t.Fatalf("NewSearchService: %v", err)
	}
	boardService, err := application.NewBoardService(snapshotRepo, snapshotRepo, source)
	if err != nil {
		t.Fatalf("NewBoardService: %v", err)
	}
	issueDetailService, err := application.NewIssueDetailService(snapshotRepo, source)
	if err != nil {
		t.Fatalf("NewIssueDetailService: %v", err)
	}

	created, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type:   domain.TypeTask,
		Title:  "Archived end-to-end detail",
		Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatalf("CreateIssue(archived target): %v", err)
	}
	if _, err := commentService.AddComment(ctx, domain.AddCommentInput{
		IssueID: created.ID,
		Content: "note recorded before archival",
	}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	claim, err := attemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
		IssueID:   created.ID,
		Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "archived_detail.go"}},
	})
	if err != nil {
		t.Fatalf("ClaimIssue: %v", err)
	}
	targetStatus := domain.StatusDone
	if _, err := attemptService.FinishAttempt(ctx, domain.FinishAttemptInput{
		AttemptID:         claim.Attempt.ID,
		LeaseToken:        claim.LeaseToken,
		Outcome:           domain.AttemptOutcomeCompleted,
		ResultSummary:     "completed prior to archival",
		TargetIssueStatus: &targetStatus,
	}); err != nil {
		t.Fatalf("FinishAttempt: %v", err)
	}
	currentIssue, err := issueService.GetIssue(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	source.Advance(time.Minute)
	archived, err := issueService.ArchiveIssue(ctx, domain.ArchiveIssueInput{
		IssueID:         created.ID,
		ExpectedVersion: currentIssue.Version,
	})
	if err != nil {
		t.Fatalf("ArchiveIssue: %v", err)
	}

	// Prove the real SQLite graph service rejects this archived root so the
	// HTTP 200 below genuinely proves IssueDetailService avoids GetIssueGraph.
	if _, err := graphService.GetIssueGraph(ctx, domain.GetIssueGraphInput{RootIssueID: created.ID}); !errors.Is(err, &domain.Error{Code: domain.CodeIssueArchived}) {
		t.Fatalf("GetIssueGraph(archived) error = %v, want %s", err, domain.CodeIssueArchived)
	}

	active, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type:   domain.TypeTask,
		Title:  "Active issue detail",
		Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatalf("CreateIssue(active): %v", err)
	}

	handler := NewBoardHTTPHandler(sqliteBackedBoardHTTPService{
		boardService:       boardService,
		issueDetailService: issueDetailService,
		searchService:      searchService,
	})

	for _, path := range []string{"/issues/" + created.DisplayID, "/issues/" + created.ID} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d (body=%q)", path, recorder.Code, http.StatusOK, recorder.Body.String())
		}
		body := recorder.Body.String()
		for _, want := range []string{
			created.DisplayID,
			"Archived end-to-end detail",
			archived.Issue.ArchivedAt.Format(time.RFC3339),
			"note recorded before archival",
			"archived_detail.go",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("GET %s HTML missing %q:\n%s", path, want, body)
			}
		}
		if strings.Contains(stripBoardHTMLScripts(body), "Related graph") {
			t.Fatalf("GET %s HTML unexpectedly rendered Related graph for archived issue", path)
		}
	}

	for _, path := range []string{"/api/issues/" + created.DisplayID, "/api/issues/" + created.ID} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d (body=%q)", path, recorder.Code, http.StatusOK, recorder.Body.String())
		}
		var detail domain.IssueDetail
		if err := json.Unmarshal(recorder.Body.Bytes(), &detail); err != nil {
			t.Fatalf("GET %s unmarshal: %v", path, err)
		}
		if detail.Issue.ID != created.ID {
			t.Fatalf("GET %s Issue.ID = %q, want %q", path, detail.Issue.ID, created.ID)
		}
		if detail.Issue.ArchivedAt == nil || !detail.Issue.ArchivedAt.Equal(*archived.Issue.ArchivedAt) {
			t.Fatalf("GET %s Issue.ArchivedAt = %v, want %v", path, detail.Issue.ArchivedAt, archived.Issue.ArchivedAt)
		}
		if detail.RootIssueProjection == nil || detail.RootIssueProjection.ArchivedAt == nil || !detail.RootIssueProjection.ArchivedAt.Equal(*archived.Issue.ArchivedAt) {
			t.Fatalf("GET %s RootIssueProjection = %#v, want ArchivedAt %v", path, detail.RootIssueProjection, archived.Issue.ArchivedAt)
		}
		if detail.Graph.RootIssueID == nil || *detail.Graph.RootIssueID != created.ID {
			t.Fatalf("GET %s Graph.RootIssueID = %#v, want %q", path, detail.Graph.RootIssueID, created.ID)
		}
		if len(detail.Graph.Nodes) != 0 || len(detail.Graph.Edges) != 0 {
			t.Fatalf("GET %s Graph = %#v, want empty nodes and edges", path, detail.Graph)
		}
		if len(detail.Activity.Items) == 0 {
			t.Fatalf("GET %s expected non-empty activity", path)
		}
		if len(detail.Reservations) != 1 || detail.Reservations[0].DisplayValue != "archived_detail.go" {
			t.Fatalf("GET %s Reservations = %#v, want archived_detail.go", path, detail.Reservations)
		}
		if detail.Gates.Point != domain.EnforcementPointClaimWork {
			t.Fatalf("GET %s Gates.Point = %q, want %q", path, detail.Gates.Point, domain.EnforcementPointClaimWork)
		}
	}

	// Non-archived issues still run GetIssueGraph and populate Graph.Nodes.
	activeRecorder := httptest.NewRecorder()
	handler.ServeHTTP(activeRecorder, httptest.NewRequest(http.MethodGet, "/api/issues/"+active.DisplayID, nil))
	if activeRecorder.Code != http.StatusOK {
		t.Fatalf("GET /api/issues/%s status = %d, want %d", active.DisplayID, activeRecorder.Code, http.StatusOK)
	}
	var activeDetail domain.IssueDetail
	if err := json.Unmarshal(activeRecorder.Body.Bytes(), &activeDetail); err != nil {
		t.Fatalf("unmarshal active issue detail: %v", err)
	}
	if len(activeDetail.Graph.Nodes) != 1 || activeDetail.Graph.Nodes[0].ID != active.ID {
		t.Fatalf("active issue Graph.Nodes = %#v, want 1 node (%q)", activeDetail.Graph.Nodes, active.ID)
	}
}

func boardResultFixture() domain.BoardResult {
	return domain.BoardResult{GeneratedAt: time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC), StatusCounts: []domain.EffectiveStatusCount{{EffectiveStatus: domain.EffectiveStatusOpen, Count: 1}}}
}

type sseFallbackBoardService struct {
	mu    sync.Mutex
	board domain.BoardResult
	err   error
}

func (s *sseFallbackBoardService) GetBoard(_ context.Context) (domain.BoardResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.board, s.err
}

func (s *sseFallbackBoardService) SetBoard(board domain.BoardResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.board = board
}

func (s *sseFallbackBoardService) GetIssueDetail(_ context.Context, _ string) (domain.IssueDetail, error) {
	return domain.IssueDetail{}, nil
}

func (s *sseFallbackBoardService) Search(_ context.Context, _ domain.SearchInput) (domain.SearchPage, error) {
	return domain.SearchPage{}, nil
}

type sseWatermarkBoardService struct {
	sseFallbackBoardService
	wmMu      sync.Mutex
	watermark string
	wmErr     error
}

func (s *sseWatermarkBoardService) GetBoardWatermark(_ context.Context) (string, error) {
	s.wmMu.Lock()
	defer s.wmMu.Unlock()
	return s.watermark, s.wmErr
}

func (s *sseWatermarkBoardService) SetWatermark(watermark string) {
	s.wmMu.Lock()
	defer s.wmMu.Unlock()
	s.watermark = watermark
}

func (s *sseWatermarkBoardService) SetWatermarkError(err error) {
	s.wmMu.Lock()
	defer s.wmMu.Unlock()
	s.wmErr = err
}

type sqliteBoardSSEHTTPService struct {
	boardService *application.BoardService
}

func (s sqliteBoardSSEHTTPService) GetBoard(ctx context.Context) (domain.BoardResult, error) {
	return s.boardService.GetBoard(ctx)
}

func (s sqliteBoardSSEHTTPService) GetBoardWatermark(ctx context.Context) (string, error) {
	return s.boardService.GetBoardWatermark(ctx)
}

func (s sqliteBoardSSEHTTPService) GetIssueDetail(_ context.Context, _ string) (domain.IssueDetail, error) {
	return domain.IssueDetail{}, nil
}

func (s sqliteBoardSSEHTTPService) Search(_ context.Context, _ domain.SearchInput) (domain.SearchPage, error) {
	return domain.SearchPage{}, nil
}

type sseDeadlineRecorderWriter struct {
	*httptest.ResponseRecorder
	mu            sync.Mutex
	deadlineCalls []time.Time
	deadlineErr   error
}

func (w *sseDeadlineRecorderWriter) SetWriteDeadline(deadline time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadlineCalls = append(w.deadlineCalls, deadline)
	return w.deadlineErr
}

func (w *sseDeadlineRecorderWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ResponseRecorder.WriteHeader(code)
}

func (w *sseDeadlineRecorderWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ResponseRecorder.Write(p)
}

func (w *sseDeadlineRecorderWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ResponseRecorder.Flush()
}

func (w *sseDeadlineRecorderWriter) BodyString() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ResponseRecorder.Body.String()
}

func waitForSSEBodyContains(t *testing.T, rec *sseDeadlineRecorderWriter, substr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.BodyString(), substr) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("SSE body = %q, want substring %q before timeout", rec.BodyString(), substr)
}

type sseFailingResponseWriter struct {
	header          http.Header
	status          int
	writes          int
	failAfterWrites int
}

func (w *sseFailingResponseWriter) Header() http.Header  { return w.header }
func (w *sseFailingResponseWriter) WriteHeader(code int) { w.status = code }
func (w *sseFailingResponseWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= w.failAfterWrites {
		return 0, errors.New("write failed")
	}
	return len(p), nil
}

func startSSEChunkReader(t *testing.T, resp *http.Response) <-chan string {
	t.Helper()
	chunks := make(chan string, 32)
	go func() {
		defer close(chunks)
		reader := bufio.NewReader(resp.Body)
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
				if buf.Len() > 0 {
					chunks <- buf.String()
				}
				return
			}
		}
	}()
	return chunks
}

func waitForSSEChunk(t *testing.T, chunks <-chan string, substr string, timeout time.Duration) string {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				t.Fatalf("SSE stream closed before observing %q", substr)
			}
			if strings.Contains(chunk, substr) {
				return chunk
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for SSE chunk containing %q", substr)
		}
	}
}

func TestBoardHTTPHandlerEventsHeadersMethodAndServiceUnavailable(t *testing.T) {
	t.Run("nil board service returns 503 with security headers", func(t *testing.T) {
		handler := NewBoardHTTPHandler(nil)

		getRec := httptest.NewRecorder()
		handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/events", nil))
		if getRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /api/events status = %d, want %d", getRec.Code, http.StatusServiceUnavailable)
		}
		if got := getRec.Body.String(); got != "service unavailable" {
			t.Fatalf("GET /api/events body = %q, want %q", got, "service unavailable")
		}
		if csp := getRec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self'") {
			t.Fatalf("missing CSP connect-src 'self': %q", csp)
		}

		headRec := httptest.NewRecorder()
		handler.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/api/events", nil))
		if headRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("HEAD /api/events status = %d, want %d", headRec.Code, http.StatusServiceUnavailable)
		}
		if headRec.Body.Len() != 0 {
			t.Fatalf("HEAD /api/events body = %q, want empty", headRec.Body.String())
		}
	})

	service := &sseWatermarkBoardService{watermark: "wm-head"}
	handler := NewBoardHTTPHandler(service)

	t.Run("HEAD returns SSE headers without body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/api/events", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("HEAD /api/events status = %d, want %d", rec.Code, http.StatusOK)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD /api/events body = %q, want empty", rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != "text/event-stream; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/event-stream; charset=utf-8", got)
		}
		if got := rec.Header().Get("X-Accel-Buffering"); got != "no" {
			t.Fatalf("X-Accel-Buffering = %q, want no", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self'") {
			t.Fatalf("CSP = %q, want connect-src 'self'", csp)
		}
	})

	t.Run("non-GET/HEAD rejected with 405", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/events", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST /api/events status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("Allow = %q, want GET, HEAD", allow)
		}
	})

	t.Run("runtime wrapper rejects foreign host and cross-origin on /api/events", func(t *testing.T) {
		wrapped := projectruntime.WrapHTTPHandlerWithBodyLimit(handler, "127.0.0.1:8080", slog.Default(), 0)

		badHostReq := httptest.NewRequest(http.MethodHead, "http://evil.example/api/events", nil)
		badHostReq.Host = "evil.example"
		badHostRec := httptest.NewRecorder()
		wrapped.ServeHTTP(badHostRec, badHostReq)
		if badHostRec.Code != http.StatusBadRequest {
			t.Fatalf("foreign Host status = %d, want %d", badHostRec.Code, http.StatusBadRequest)
		}

		wrongPortReq := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:9999/api/events", nil)
		wrongPortReq.Host = "127.0.0.1:9999"
		wrongPortRec := httptest.NewRecorder()
		wrapped.ServeHTTP(wrongPortRec, wrongPortReq)
		if wrongPortRec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("wrong-port Host status = %d, want %d", wrongPortRec.Code, http.StatusMisdirectedRequest)
		}

		badOriginReq := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:8080/api/events", nil)
		badOriginReq.Host = "127.0.0.1:8080"
		badOriginReq.Header.Set("Origin", "https://evil.example")
		badOriginRec := httptest.NewRecorder()
		wrapped.ServeHTTP(badOriginRec, badOriginReq)
		if badOriginRec.Code != http.StatusForbidden {
			t.Fatalf("cross-origin status = %d, want %d", badOriginRec.Code, http.StatusForbidden)
		}

		validReq := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:8080/api/events", nil)
		validReq.Host = "127.0.0.1:8080"
		validReq.Header.Set("Origin", "http://127.0.0.1:8080")
		validRec := httptest.NewRecorder()
		wrapped.ServeHTTP(validRec, validReq)
		if validRec.Code != http.StatusOK {
			t.Fatalf("valid loopback Host+Origin status = %d, want %d", validRec.Code, http.StatusOK)
		}
	})

	t.Run("initial watermark error returns 500", func(t *testing.T) {
		errSvc := &sseWatermarkBoardService{wmErr: errors.New("boom")}
		errRec := httptest.NewRecorder()
		NewBoardHTTPHandler(errSvc).ServeHTTP(errRec, httptest.NewRequest(http.MethodGet, "/api/events", nil))
		if errRec.Code != http.StatusInternalServerError {
			t.Fatalf("initial watermark failure status = %d, want %d", errRec.Code, http.StatusInternalServerError)
		}

		fallbackErrSvc := &sseFallbackBoardService{err: errors.New("fallback boom")}
		fallbackErrRec := httptest.NewRecorder()
		NewBoardHTTPHandler(fallbackErrSvc).ServeHTTP(fallbackErrRec, httptest.NewRequest(http.MethodGet, "/api/events", nil))
		if fallbackErrRec.Code != http.StatusInternalServerError {
			t.Fatalf("initial fallback GetBoard failure status = %d, want %d", fallbackErrRec.Code, http.StatusInternalServerError)
		}

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		canceledRec := httptest.NewRecorder()
		NewBoardHTTPHandler(errSvc).ServeHTTP(canceledRec, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(canceledCtx))
	})

	t.Run("defaults non-positive options, handles transient poll errors, and exits on write error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		rec := &sseFailingResponseWriter{header: make(http.Header)}
		rec.failAfterWrites = 1
		newBoardHTTPHandlerWithOptions(service, boardHTTPOptions{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx))
		cancel()

		svc := &sseWatermarkBoardService{watermark: "wm-a"}
		streamCtx, streamCancel := context.WithCancel(context.Background())
		rec2 := &sseDeadlineRecorderWriter{ResponseRecorder: httptest.NewRecorder()}
		done := make(chan struct{})
		go func() {
			defer close(done)
			newBoardHTTPHandlerWithOptions(svc, boardHTTPOptions{
				pollInterval:      5 * time.Millisecond,
				keepaliveInterval: time.Second,
			}).ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(streamCtx))
		}()
		waitForSSEBodyContains(t, rec2, `"wm-a"`)
		svc.wmMu.Lock()
		svc.wmErr = errors.New("transient")
		svc.wmMu.Unlock()
		waitForSSEBodyContains(t, rec2, "event: board_error")
		svc.wmMu.Lock()
		svc.wmErr = nil
		svc.watermark = "wm-b"
		svc.wmMu.Unlock()
		waitForSSEBodyContains(t, rec2, `"wm-b"`)
		streamCancel()
		<-done
		if !strings.Contains(rec2.BodyString(), `"wm-b"`) {
			t.Fatalf("SSE body after transient error recovery = %q, want wm-b", rec2.BodyString())
		}
	})

	t.Run("clears write deadline with zero time on ResponseController writer", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
		rec := &sseDeadlineRecorderWriter{ResponseRecorder: httptest.NewRecorder()}
		done := make(chan struct{})
		go func() {
			defer close(done)
			newBoardHTTPHandlerWithOptions(service, boardHTTPOptions{
				pollInterval:      5 * time.Millisecond,
				keepaliveInterval: time.Second,
			}).ServeHTTP(rec, req)
		}()
		waitForSSEBodyContains(t, rec, "retry: 2000\n\nevent: ready\n")
		cancel()
		<-done

		rec.mu.Lock()
		calls := append([]time.Time(nil), rec.deadlineCalls...)
		rec.mu.Unlock()
		if len(calls) != 1 || !calls[0].IsZero() {
			t.Fatalf("SetWriteDeadline calls = %v, want single zero time", calls)
		}
		if !strings.Contains(rec.BodyString(), "retry: 2000\n\nevent: ready\n") {
			t.Fatalf("SSE initial body = %q, missing retry/ready frames", rec.BodyString())
		}
	})
}

func TestBoardHTTPHandlerEventsSSEStreamingAndFallback(t *testing.T) {
	t.Run("reports watermark polling failure and recovery", func(t *testing.T) {
		svc := &sseWatermarkBoardService{watermark: "wm-1"}
		server := httptest.NewServer(newBoardHTTPHandlerWithOptions(svc, boardHTTPOptions{
			pollInterval:      10 * time.Millisecond,
			keepaliveInterval: time.Second,
		}))
		defer server.Close()

		resp, err := server.Client().Get(server.URL + "/api/events")
		if err != nil {
			t.Fatalf("GET events: %v", err)
		}
		defer resp.Body.Close()
		chunks := startSSEChunkReader(t, resp)
		waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)
		svc.SetWatermarkError(errors.New("sensitive underlying failure"))
		failure := waitForSSEChunk(t, chunks, "event: board_error\n", 2*time.Second)
		if strings.Contains(failure, "sensitive underlying failure") {
			t.Fatalf("error frame exposes underlying error: %q", failure)
		}
		svc.SetWatermarkError(nil)
		recovered := waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)
		if !strings.Contains(recovered, `"watermark":"wm-1"`) {
			t.Fatalf("recovery frame = %q, want current watermark", recovered)
		}
	})

	t.Run("streams ready, keepalive, board_changed and exits promptly on disconnect", func(t *testing.T) {
		svc := &sseWatermarkBoardService{watermark: "wm-1"}
		handlerExited := make(chan struct{}, 4)
		sseHandler := newBoardHTTPHandlerWithOptions(svc, boardHTTPOptions{
			pollInterval:      10 * time.Millisecond,
			keepaliveInterval: 30 * time.Millisecond,
		})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				select {
				case handlerExited <- struct{}{}:
				default:
				}
			}()
			sseHandler.ServeHTTP(w, r)
		}))
		defer server.Close()

		reqCtx, cancel := context.WithCancel(context.Background())
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server.URL+"/api/events", nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatalf("Do GET /api/events: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/event-stream; charset=utf-8", ct)
		}
		if xab := resp.Header.Get("X-Accel-Buffering"); xab != "no" {
			t.Fatalf("X-Accel-Buffering = %q, want no", xab)
		}

		chunks := startSSEChunkReader(t, resp)
		waitForSSEChunk(t, chunks, "retry: 2000\n", 2*time.Second)
		readyChunk := waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)
		if !strings.Contains(readyChunk, `"watermark":"wm-1"`) {
			t.Fatalf("ready chunk = %q, want watermark wm-1", readyChunk)
		}

		keepaliveChunk := waitForSSEChunk(t, chunks, ": keepalive\n", 2*time.Second)
		if keepaliveChunk != ": keepalive\n\n" {
			t.Fatalf("keepalive chunk = %q, want ': keepalive\\n\\n'", keepaliveChunk)
		}

		svc.SetWatermark("wm-2")
		changedChunk := waitForSSEChunk(t, chunks, "event: board_changed\n", 2*time.Second)
		if !strings.Contains(changedChunk, `"watermark":"wm-2"`) {
			t.Fatalf("board_changed chunk = %q, want watermark wm-2", changedChunk)
		}

		cancel()
		select {
		case <-handlerExited:
		case <-time.After(2 * time.Second):
			t.Fatal("SSE handler did not exit promptly after client disconnect")
		}
	})

	t.Run("falls back to semanticBoardETag when BoardWatermarkProvider is unimplemented", func(t *testing.T) {
		svc := &sseFallbackBoardService{board: boardResultFixture()}
		server := httptest.NewServer(newBoardHTTPHandlerWithOptions(svc, boardHTTPOptions{
			pollInterval:      10 * time.Millisecond,
			keepaliveInterval: time.Second,
		}))
		defer server.Close()

		reqCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server.URL+"/api/events", nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatalf("Do GET /api/events: %v", err)
		}
		defer resp.Body.Close()

		chunks := startSSEChunkReader(t, resp)
		readyChunk := waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)
		wantReadyWM := strings.Trim(semanticBoardETag(boardResultFixture()), `"`)
		if !strings.Contains(readyChunk, wantReadyWM) {
			t.Fatalf("fallback ready chunk = %q, want semantic ETag %q", readyChunk, wantReadyWM)
		}

		updatedBoard := boardResultFixture()
		updatedBoard.StatusCounts[0].Count = 4
		svc.SetBoard(updatedBoard)

		changedChunk := waitForSSEChunk(t, chunks, "event: board_changed\n", 2*time.Second)
		wantUpdatedWM := strings.Trim(semanticBoardETag(updatedBoard), `"`)
		if !strings.Contains(changedChunk, wantUpdatedWM) {
			t.Fatalf("fallback board_changed chunk = %q, want semantic ETag %q", changedChunk, wantUpdatedWM)
		}
	})
}

func TestBoardHTTPHandlerEventsSurvivesServeHTTPServerWriteTimeout(t *testing.T) {
	svc := &sseWatermarkBoardService{watermark: "wt-1"}
	sseHandler := newBoardHTTPHandlerWithOptions(svc, boardHTTPOptions{
		pollInterval:      10 * time.Millisecond,
		keepaliveInterval: 25 * time.Millisecond,
	})

	serverCtx, serverCancel := context.WithCancel(context.Background())
	defer serverCancel()
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)

	go func() {
		errCh <- projectruntime.ServeHTTPServer(serverCtx, projectruntime.HTTPServerOptions{
			Address:         "127.0.0.1:0",
			Logger:          slog.Default(),
			Handler:         sseHandler,
			WriteTimeout:    60 * time.Millisecond,
			ShutdownTimeout: time.Second,
			OnListener: func(l net.Listener) {
				addrCh <- l.Addr().String()
			},
		})
	}()

	addr := <-addrCh
	reqCtx, reqCancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+addr+"/api/events", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer resp.Body.Close()

	chunks := startSSEChunkReader(t, resp)
	waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)

	// Wait longer than WriteTimeout (60ms) so an uncleared write deadline would kill the stream.
	time.Sleep(150 * time.Millisecond)

	svc.SetWatermark("wt-2")
	changedChunk := waitForSSEChunk(t, chunks, "event: board_changed\n", 2*time.Second)
	if !strings.Contains(changedChunk, `"watermark":"wt-2"`) {
		t.Fatalf("post-WriteTimeout board_changed chunk = %q, want watermark wt-2", changedChunk)
	}

	reqCancel()
	serverCancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("ServeHTTPServer() error = %v, want context.Canceled", err)
	}
}

type boardSSESQLiteFixture struct {
	source         *clock.FakeClock
	issueService   *application.IssueService
	attemptService *application.AttemptService
	boardService   *application.BoardService
}

func openBoardSSESQLiteFixture(t *testing.T) boardSSESQLiteFixture {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	source := clock.NewFakeClock(now)
	dbPath := filepath.Join(t.TempDir(), "board-http-sse-sqlite.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatalf("migrations.Migrate: %v", err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatalf("ids.NewGenerator: %v", err)
	}
	issueRepo, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatalf("NewIssueRepository: %v", err)
	}
	attemptRepo, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatalf("NewAttemptRepository: %v", err)
	}
	snapshotRepo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository: %v", err)
	}

	issueService, err := application.NewIssueService(issueRepo, source, generator)
	if err != nil {
		t.Fatalf("NewIssueService: %v", err)
	}
	attemptService, err := application.NewAttemptService(attemptRepo, source, generator)
	if err != nil {
		t.Fatalf("NewAttemptService: %v", err)
	}
	boardService, err := application.NewBoardService(snapshotRepo, snapshotRepo, source)
	if err != nil {
		t.Fatalf("NewBoardService: %v", err)
	}
	return boardSSESQLiteFixture{
		source:         source,
		issueService:   issueService,
		attemptService: attemptService,
		boardService:   boardService,
	}
}

func TestBoardHTTPHandlerEventsWithSQLiteMutation(t *testing.T) {
	ctx := context.Background()
	fx := openBoardSSESQLiteFixture(t)

	server := httptest.NewServer(newBoardHTTPHandlerWithOptions(
		sqliteBoardSSEHTTPService{boardService: fx.boardService},
		boardHTTPOptions{pollInterval: 15 * time.Millisecond, keepaliveInterval: 5 * time.Second},
	))
	defer server.Close()

	reqCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("Do GET /api/events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/events status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	chunks := startSSEChunkReader(t, resp)
	waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)

	if _, err := fx.issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "SSE Triggered Issue", Status: domain.StatusReady, Priority: domain.PriorityHigh,
	}); err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}

	waitForSSEChunk(t, chunks, "event: board_changed\n", 2*time.Second)
}

func TestBoardHTTPHandlerEventsDetectsClockOnlyLeaseExpiry(t *testing.T) {
	ctx := context.Background()
	fx := openBoardSSESQLiteFixture(t)

	issue, err := fx.issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "SSE Expiry Issue", Status: domain.StatusReady, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	claim, err := fx.attemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
		IssueID:   issue.ID,
		Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "sse-expiry.go"}},
	})
	if err != nil {
		t.Fatalf("ClaimIssue: %v", err)
	}

	server := httptest.NewServer(newBoardHTTPHandlerWithOptions(
		sqliteBoardSSEHTTPService{boardService: fx.boardService},
		boardHTTPOptions{pollInterval: 15 * time.Millisecond, keepaliveInterval: 5 * time.Second},
	))
	defer server.Close()

	reqCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("Do GET /api/events: %v", err)
	}
	defer resp.Body.Close()

	chunks := startSSEChunkReader(t, resp)
	waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)

	// Advance fake clock past lease expiry without any database write.
	fx.source.Advance(claim.Attempt.LeaseExpiresAt.Sub(fx.source.Now()) + time.Second)
	waitForSSEChunk(t, chunks, "event: board_changed\n", 2*time.Second)
}

func TestBoardHTTPHandlerEventsShutsDownPromptlyWithOpenTab(t *testing.T) {
	svc := &sseWatermarkBoardService{watermark: "wt-open-tab"}
	sseHandler := newBoardHTTPHandlerWithOptions(svc, boardHTTPOptions{
		pollInterval:      20 * time.Millisecond,
		keepaliveInterval: 5 * time.Second,
	})

	serverCtx, serverCancel := context.WithCancel(context.Background())
	defer serverCancel()
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)

	go func() {
		errCh <- projectruntime.ServeHTTPServer(serverCtx, projectruntime.HTTPServerOptions{
			Address:         "127.0.0.1:0",
			Logger:          slog.Default(),
			Handler:         sseHandler,
			ShutdownTimeout: 5 * time.Second,
			OnListener: func(l net.Listener) {
				addrCh <- l.Addr().String()
			},
		})
	}()

	addr := <-addrCh
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+"/api/events", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer resp.Body.Close()

	chunks := startSSEChunkReader(t, resp)
	waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)

	// Keep the browser SSE request open and shut down the server.
	started := time.Now()
	serverCancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ServeHTTPServer() error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(started); elapsed >= time.Second {
			t.Fatalf("ServeHTTPServer shutdown took %s with open SSE client, want < 1s", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeHTTPServer hung waiting for open SSE client during shutdown")
	}
}

type countingWatermarkBoardService struct {
	sseWatermarkBoardService
	calls atomic.Int64
}

func (s *countingWatermarkBoardService) GetBoardWatermark(ctx context.Context) (string, error) {
	s.calls.Add(1)
	return s.sseWatermarkBoardService.GetBoardWatermark(ctx)
}

func TestBoardHTTPHandlerSharedSSEHubPollsOncePerTick(t *testing.T) {
	svc := &countingWatermarkBoardService{
		sseWatermarkBoardService: sseWatermarkBoardService{watermark: "hub-1"},
	}
	server := httptest.NewServer(newBoardHTTPHandlerWithOptions(svc, boardHTTPOptions{
		pollInterval:      25 * time.Millisecond,
		keepaliveInterval: time.Second,
	}))
	defer server.Close()

	const clientCount = 3
	cancels := make([]context.CancelFunc, clientCount)
	chunkStreams := make([]<-chan string, clientCount)
	for i := range clientCount {
		reqCtx, cancel := context.WithCancel(context.Background())
		cancels[i] = cancel
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server.URL+"/api/events", nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext(%d): %v", i, err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatalf("GET /api/events(%d): %v", i, err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		chunks := startSSEChunkReader(t, resp)
		waitForSSEChunk(t, chunks, "event: ready\n", 2*time.Second)
		chunkStreams[i] = chunks
	}

	callsAfterConnect := svc.calls.Load()
	time.Sleep(115 * time.Millisecond)
	svc.SetWatermark("hub-2")
	for i, chunks := range chunkStreams {
		changed := waitForSSEChunk(t, chunks, "event: board_changed\n", 2*time.Second)
		if !strings.Contains(changed, `"watermark":"hub-2"`) {
			t.Fatalf("client %d board_changed = %q, want hub-2", i, changed)
		}
	}
	pollCalls := svc.calls.Load() - callsAfterConnect
	// Over ~115-140ms at 25ms interval, a single shared poller runs ~4-7 times;
	// per-client pollers would run ~12-21 times.
	if pollCalls > 10 {
		t.Fatalf("shared SSE hub made %d watermark polls for %d clients, want single-poller cadence", pollCalls, clientCount)
	}

	for _, cancel := range cancels {
		cancel()
	}
	time.Sleep(60 * time.Millisecond)
	callsAfterStop := svc.calls.Load()
	time.Sleep(100 * time.Millisecond)
	if extra := svc.calls.Load() - callsAfterStop; extra > 0 {
		t.Fatalf("SSE hub kept polling after all clients disconnected: %d extra calls", extra)
	}
}

type countingSnapshotBoardService struct {
	mu           sync.Mutex
	board        domain.BoardResult
	getBoardCall int
}

func (s *countingSnapshotBoardService) GetBoard(context.Context) (domain.BoardResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getBoardCall++
	return s.board, nil
}

func (s *countingSnapshotBoardService) GetIssueDetail(context.Context, string) (domain.IssueDetail, error) {
	return domain.IssueDetail{}, nil
}

func (s *countingSnapshotBoardService) Search(context.Context, domain.SearchInput) (domain.SearchPage, error) {
	return domain.SearchPage{}, nil
}

func (s *countingSnapshotBoardService) SetBoard(board domain.BoardResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.board = board
}

func (s *countingSnapshotBoardService) ResetCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.getBoardCall
	s.getBoardCall = 0
	return n
}

func TestBoardConditionalHTMLSingleSnapshotBudget(t *testing.T) {
	boardA := boardResultFixture()
	wantETagA := semanticBoardETag(boardA)
	svc := &countingSnapshotBoardService{board: boardA}
	handler := NewBoardHTTPHandler(svc)

	// Initial GET / -> 200, 1 GetBoard call, matching ETag/X-Board-ETag and embedded data-board-etag.
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("initial GET / status = %d, want 200", rec1.Code)
	}
	if calls := svc.ResetCount(); calls != 1 {
		t.Fatalf("initial GET / snapshot reads = %d, want 1", calls)
	}
	if got := rec1.Header().Get("ETag"); got != wantETagA {
		t.Fatalf("initial ETag = %q, want %q", got, wantETagA)
	}
	if got := rec1.Header().Get("X-Board-ETag"); got != wantETagA {
		t.Fatalf("initial X-Board-ETag = %q, want %q", got, wantETagA)
	}
	if wantAttr := `data-board-etag="` + html.EscapeString(wantETagA) + `"`; !strings.Contains(rec1.Body.String(), wantAttr) {
		t.Fatalf("initial HTML missing %s", wantAttr)
	}

	// Unchanged conditional GET / (even with advanced GeneratedAt) -> 304, 1 GetBoard call, empty body.
	boardATick := boardA
	boardATick.GeneratedAt = boardA.GeneratedAt.Add(10 * time.Minute)
	svc.SetBoard(boardATick)
	req304 := httptest.NewRequest(http.MethodGet, "/", nil)
	req304.Header.Set("If-None-Match", wantETagA)
	rec304 := httptest.NewRecorder()
	handler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("unchanged GET / status = %d, want 304", rec304.Code)
	}
	if calls := svc.ResetCount(); calls != 1 {
		t.Fatalf("unchanged GET / snapshot reads = %d, want 1", calls)
	}
	if rec304.Body.Len() != 0 {
		t.Fatalf("304 GET / wrote unexpected body (%d bytes)", rec304.Body.Len())
	}
	if rec304.Header().Get("ETag") != wantETagA || rec304.Header().Get("X-Board-ETag") != wantETagA {
		t.Fatalf("304 headers mismatch: ETag=%q X-Board-ETag=%q want=%q", rec304.Header().Get("ETag"), rec304.Header().Get("X-Board-ETag"), wantETagA)
	}
	if rec304.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("304 Cache-Control = %q, want no-store", rec304.Header().Get("Cache-Control"))
	}

	// Changed conditional GET / with stale tag -> 200, 1 GetBoard call, updated HTML and validator.
	boardB := boardA
	boardB.BlockedIssues = append([]domain.IssueProjection{}, boardA.BlockedIssues...)
	boardB.BlockedIssues = append(boardB.BlockedIssues, domain.IssueProjection{
		Issue: domain.Issue{ID: "blocked-new", DisplayID: "ISSUE-999", Title: "Newly blocked issue", Status: domain.StatusBlocked, Priority: domain.PriorityHigh},
	})
	wantETagB := semanticBoardETag(boardB)
	if wantETagB == wantETagA {
		t.Fatal("expected boardB ETag to differ from boardA")
	}
	svc.SetBoard(boardB)
	req200 := httptest.NewRequest(http.MethodGet, "/", nil)
	req200.Header.Set("If-None-Match", wantETagA)
	rec200 := httptest.NewRecorder()
	handler.ServeHTTP(rec200, req200)
	if rec200.Code != http.StatusOK {
		t.Fatalf("changed GET / status = %d, want 200", rec200.Code)
	}
	if calls := svc.ResetCount(); calls != 1 {
		t.Fatalf("changed GET / snapshot reads = %d, want 1", calls)
	}
	if rec200.Header().Get("ETag") != wantETagB || rec200.Header().Get("X-Board-ETag") != wantETagB {
		t.Fatalf("changed headers mismatch: ETag=%q X-Board-ETag=%q want=%q", rec200.Header().Get("ETag"), rec200.Header().Get("X-Board-ETag"), wantETagB)
	}
	if !strings.Contains(rec200.Body.String(), "Newly blocked issue") {
		t.Fatal("changed HTML missing updated issue title")
	}

	// Clock-only lease expiry via SQLite + FakeClock updates SSE watermark and returns 200 on conditional GET /.
	ctx := context.Background()
	now := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	dbPath := filepath.Join(t.TempDir(), "cond-html-expiry.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	fakeClock := clock.NewFakeClock(now)
	if _, err := migrations.Migrate(ctx, db, fakeClock); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		ts := sqlite.FormatStorageTime(now)
		exp := sqlite.FormatStorageTime(now.Add(2 * time.Minute))
		if _, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES ('01ARZ3NDEKTSV4RRFFQ69G5FA0', 2, ?, ?)`, ts, ts); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES ('01ARZ3NDEKTSV4RRFFQ69G5FA1', 1, 'task', 'expiring lease task', 'ready', 'high', 1, ?, ?)`, ts, ts); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at) VALUES ('01ARZ3NDEKTSV4RRFFQ69G5FA2', '01ARZ3NDEKTSV4RRFFQ69G5FA1', 'work', 'active', 1, 0, X'01', ?, ?, ?)`, exp, ts, ts); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	snapshotRepo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	boardService, err := application.NewBoardService(snapshotRepo, snapshotRepo, fakeClock)
	if err != nil {
		t.Fatal(err)
	}
	sqliteHandler := NewBoardHTTPHandler(sqliteBoardSSEHTTPService{boardService: boardService})

	wmActive, err := boardService.GetBoardWatermark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recActive := httptest.NewRecorder()
	sqliteHandler.ServeHTTP(recActive, httptest.NewRequest(http.MethodGet, "/", nil))
	if recActive.Code != http.StatusOK {
		t.Fatalf("active GET / status = %d, want 200", recActive.Code)
	}
	etagActive := recActive.Header().Get("ETag")

	fakeClock.Advance(3 * time.Minute)
	wmExpired, err := boardService.GetBoardWatermark(ctx)
	if err != nil || wmExpired == wmActive {
		t.Fatalf("expected watermark change after clock-only expiry: active=%q expired=%q err=%v", wmActive, wmExpired, err)
	}
	reqExpired := httptest.NewRequest(http.MethodGet, "/", nil)
	reqExpired.Header.Set("If-None-Match", etagActive)
	recExpired := httptest.NewRecorder()
	sqliteHandler.ServeHTTP(recExpired, reqExpired)
	if recExpired.Code != http.StatusOK {
		t.Fatalf("after clock-only expiry GET / status = %d, want 200", recExpired.Code)
	}
	if recExpired.Header().Get("ETag") == etagActive {
		t.Fatalf("expected new ETag after clock-only expiry, got unchanged %q", etagActive)
	}
}

func TestFormatBoardSearchQuery(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "issue id", raw: "ISSUE-372", want: `"ISSUE-372"`},
		{name: "hyphenated term", raw: "multi-project", want: `"multi-project"`},
		{name: "file path", raw: "internal/adapters/cli/board_http.go", want: `"internal/adapters/cli/board_http.go"`},
		{name: "version string", raw: "v1.7.0", want: `"v1.7.0"`},
		{name: "multi word plain text", raw: "renewable lease handoff", want: `"renewable" "lease" "handoff"`},
		{name: "quoted phrase preserved", raw: `"renewable lease" handoff`, want: `"renewable lease" "handoff"`},
		{name: "escaped inner quote", raw: `"say ""hi""" world`, want: `"say ""hi""" "world"`},
		{name: "unclosed quote closed safely", raw: `"multi-project router`, want: `"multi-project router"`},
		{name: "empty quotes skipped", raw: `""   "   "`, want: ""},
		{name: "boolean keywords treated literally", raw: "foo OR bar NOT baz", want: `"foo" "OR" "bar" "NOT" "baz"`},
		{name: "colon term quoted", raw: "unknown:term", want: `"unknown:term"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatBoardSearchQuery(tc.raw); got != tc.want {
				t.Fatalf("formatBoardSearchQuery(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestBoardHTTPHandlerPlainTextAndDirectIssueSearchSQLite(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	source := clock.NewFakeClock(now)
	dbPath := filepath.Join(t.TempDir(), "board-search.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatalf("migrations.Migrate: %v", err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatalf("ids.NewGenerator: %v", err)
	}
	issueRepo, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatalf("NewIssueRepository: %v", err)
	}
	commentRepo, err := sqlite.NewCommentRepository(db)
	if err != nil {
		t.Fatalf("NewCommentRepository: %v", err)
	}
	searchRepo, err := sqlite.NewSearchRepository(db)
	if err != nil {
		t.Fatalf("NewSearchRepository: %v", err)
	}
	snapshotRepo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository: %v", err)
	}

	issueService, err := application.NewIssueService(issueRepo, source, generator)
	if err != nil {
		t.Fatalf("NewIssueService: %v", err)
	}
	commentService, err := application.NewCommentService(commentRepo, source, generator)
	if err != nil {
		t.Fatalf("NewCommentService: %v", err)
	}
	searchService, err := application.NewSearchService(searchRepo)
	if err != nil {
		t.Fatalf("NewSearchService: %v", err)
	}
	boardService, err := application.NewBoardService(snapshotRepo, snapshotRepo, source)
	if err != nil {
		t.Fatalf("NewBoardService: %v", err)
	}
	issueDetailService, err := application.NewIssueDetailService(snapshotRepo, source)
	if err != nil {
		t.Fatalf("NewIssueDetailService: %v", err)
	}

	targetDesc := "Tracks multi-project router in internal/adapters/cli/board_http.go for v1.7.0 and ISSUE-1"
	target, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type:        domain.TypeTask,
		Title:       "ISSUE-1 renewable lease handoff",
		Description: &targetDesc,
		Status:      domain.StatusReady,
	})
	if err != nil {
		t.Fatalf("CreateIssue(target): %v", err)
	}
	other, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type:   domain.TypeTask,
		Title:  "Follow-up verification",
		Status: domain.StatusOpen,
	})
	if err != nil {
		t.Fatalf("CreateIssue(other): %v", err)
	}
	for _, content := range []string{
		"first mention of " + target.DisplayID,
		"second mention of " + target.DisplayID,
		"third mention of " + target.DisplayID,
	} {
		if _, err := commentService.AddComment(ctx, domain.AddCommentInput{IssueID: other.ID, Content: content}); err != nil {
			t.Fatalf("AddComment(%q): %v", content, err)
		}
	}
	archivedIssue, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type:   domain.TypeTask,
		Title:  "Archived lookup target",
		Status: domain.StatusDone,
	})
	if err != nil {
		t.Fatalf("CreateIssue(archived): %v", err)
	}
	currentArchived, err := issueService.GetIssue(ctx, archivedIssue.ID)
	if err != nil {
		t.Fatalf("GetIssue(archived): %v", err)
	}
	if _, err := issueService.ArchiveIssue(ctx, domain.ArchiveIssueInput{
		IssueID:         archivedIssue.ID,
		ExpectedVersion: currentArchived.Version,
	}); err != nil {
		t.Fatalf("ArchiveIssue: %v", err)
	}

	handler := NewBoardHTTPHandler(sqliteBackedBoardHTTPService{
		boardService:       boardService,
		issueDetailService: issueDetailService,
		searchService:      searchService,
	})

	type searchPayload struct {
		Results []struct {
			EntityType     string  `json:"entity_type"`
			EntityID       string  `json:"entity_id"`
			IssueID        *string `json:"issue_id"`
			IssueDisplayID string  `json:"issue_display_id"`
			Title          string  `json:"title"`
			Snippet        string  `json:"snippet"`
		} `json:"results"`
		NextCursor *string `json:"next_cursor"`
		HasMore    bool    `json:"has_more"`
	}
	fetchSearch := func(path string) searchPayload {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%q)", path, rec.Code, rec.Body.String())
		}
		var payload searchPayload
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return payload
	}

	t.Run("stale and absent owners preserve legacy search projections", func(t *testing.T) {
		staleID := "01ARZ3NDEKTSV4RRFFQ69G5FA9"
		if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
			for _, row := range []struct {
				id    string
				owner any
			}{{"01ARZ3NDEKTSV4RRFFQ69G5FA7", staleID}, {"01ARZ3NDEKTSV4RRFFQ69G5FA8", nil}} {
				if _, err := tx.ExecContext(ctx, `INSERT INTO search_index(entity_type, entity_id, issue_id, title, content) VALUES ('comment', ?, ?, 'staleownerneedle', 'staleownerneedle')`, row.id, row.owner); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		page, err := searchService.Search(ctx, domain.SearchInput{Query: "staleownerneedle"})
		if err != nil {
			t.Fatal(err)
		}
		legacy := searchResponseFromDomain(page)
		if len(legacy.Results) != 2 {
			t.Fatalf("legacy results = %#v", legacy.Results)
		}
		found := false
		for _, item := range legacy.Results {
			if item.EntityID == "01ARZ3NDEKTSV4RRFFQ69G5FA7" {
				found = item.IssueID != nil && *item.IssueID == staleID
			}
		}
		if !found {
			t.Fatalf("stale legacy owner lost: %#v", legacy.Results)
		}
		encoded, err := json.Marshal(legacy)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "issue_display_id") || strings.Contains(string(encoded), "IssueOwnerMissing") {
			t.Fatalf("legacy shape changed: %s", encoded)
		}
		api := fetchSearch("/api/search?q=staleownerneedle")
		if len(api.Results) != 2 {
			t.Fatalf("API results = %#v", api.Results)
		}
		for _, item := range api.Results {
			if item.IssueID != nil || item.IssueDisplayID != "" {
				t.Fatalf("API owner leaked: %#v", item)
			}
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?q=staleownerneedle", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `href="/issues/`+staleID+`"`) {
			t.Fatalf("legacy HTML owner link lost: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("plain-text punctuated and multi-word queries succeed", func(t *testing.T) {
		for _, tc := range []struct {
			query     string
			wantFound bool
		}{
			{query: "multi-project", wantFound: true},
			{query: "internal/adapters/cli/board_http.go", wantFound: true},
			{query: "v1.7.0", wantFound: true},
			{query: `"renewable lease" handoff`, wantFound: true},
			{query: `handoff "renewable lease"`, wantFound: true},
			{query: "handoff renewable", wantFound: true},
			{query: "---", wantFound: false},
			{query: `""`, wantFound: false},
		} {
			payload := fetchSearch("/api/search?q=" + url.QueryEscape(tc.query))
			if tc.wantFound && len(payload.Results) == 0 {
				t.Fatalf("query %q returned 0 results, want match", tc.query)
			}
			if !tc.wantFound && len(payload.Results) != 0 {
				t.Fatalf("query %q returned %d results, want 0", tc.query, len(payload.Results))
			}
		}
	})

	t.Run("direct ISSUE-N match works case-insensitively without duplicates", func(t *testing.T) {
		for _, raw := range []string{target.DisplayID, strings.ToLower(target.DisplayID), "  " + target.DisplayID + "  "} {
			payload := fetchSearch("/api/search?q=" + url.QueryEscape(raw))
			if len(payload.Results) < 2 {
				t.Fatalf("query %q results = %+v, want direct issue plus comments", raw, payload.Results)
			}
			first := payload.Results[0]
			if first.EntityType != "issue" || first.EntityID != target.ID || first.IssueID == nil || *first.IssueID != target.DisplayID || first.IssueDisplayID != target.DisplayID {
				t.Fatalf("query %q first result = %+v, want direct %s", raw, first, target.DisplayID)
			}
			seen := 0
			for _, item := range payload.Results {
				if item.EntityType == "issue" && item.EntityID == target.ID {
					seen++
				}
			}
			if seen != 1 {
				t.Fatalf("query %q duplicated target issue %d times: %+v", raw, seen, payload.Results)
			}
		}

		pageRec := httptest.NewRecorder()
		handler.ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/search?q="+url.QueryEscape(target.DisplayID), nil))
		if pageRec.Code != http.StatusOK {
			t.Fatalf("GET /search status = %d, want 200", pageRec.Code)
		}
		if !strings.Contains(pageRec.Body.String(), `href="/issues/`+target.DisplayID+`"`) {
			t.Fatalf("GET /search missing direct issue link for %s", target.DisplayID)
		}
	})

	t.Run("entity_type filter suppresses direct issue match", func(t *testing.T) {
		payload := fetchSearch("/api/search?q=" + url.QueryEscape(target.DisplayID) + "&entity_type=comment")
		if len(payload.Results) != 3 {
			t.Fatalf("comment-filtered results = %d, want 3", len(payload.Results))
		}
		for _, item := range payload.Results {
			if item.EntityType != "comment" || item.IssueID == nil || *item.IssueID != other.ID || item.IssueDisplayID != other.DisplayID {
				t.Fatalf("unexpected FTS owner: %+v", item)
			}
		}
	})

	t.Run("include_archived governs direct issue lookup", func(t *testing.T) {
		excluded := fetchSearch("/api/search?q=" + url.QueryEscape(archivedIssue.DisplayID))
		if len(excluded.Results) != 0 {
			t.Fatalf("archived direct lookup without flag = %+v, want empty", excluded.Results)
		}
		included := fetchSearch("/api/search?q=" + url.QueryEscape(archivedIssue.DisplayID) + "&include_archived=true")
		if len(included.Results) != 1 || included.Results[0].EntityID != archivedIssue.ID || included.Results[0].IssueID == nil || *included.Results[0].IssueID != archivedIssue.DisplayID {
			t.Fatalf("archived direct lookup with flag = %+v, want %s", included.Results, archivedIssue.DisplayID)
		}
	})

	t.Run("pagination does not duplicate or skip items when direct match is prepended", func(t *testing.T) {
		seen := make(map[string]int)
		cursor := ""
		for page := 0; page < 5; page++ {
			path := "/api/search?q=" + url.QueryEscape(target.DisplayID) + "&limit=2"
			if cursor != "" {
				path += "&cursor=" + url.QueryEscape(cursor)
			}
			payload := fetchSearch(path)
			for _, item := range payload.Results {
				seen[item.EntityType+":"+item.EntityID]++
			}
			if !payload.HasMore || payload.NextCursor == nil {
				break
			}
			cursor = *payload.NextCursor
		}
		if len(seen) != 4 {
			t.Fatalf("paginated unique results = %d (%v), want 4 (target issue + 3 comments)", len(seen), seen)
		}
		for key, count := range seen {
			if count != 1 {
				t.Fatalf("paginated result %s appeared %d times, want 1", key, count)
			}
		}
	})
}

func TestBoardAdditiveJSONAndValidators(t *testing.T) {
	id := "issue-42"
	reason := "node_limit"
	board := domain.BoardResult{ReviewRequests: []domain.ReviewRequest{{IssueID: id}}, IssueDisplayIDs: map[string]string{id: "ISSUE-42"}, IssueTitles: map[string]string{id: "Off graph"}, PlanningGraph: domain.GraphResult{Truncated: true, TruncationReason: &reason}}
	payload, err := json.Marshal(boardResponseFromDomain(board))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"issue_id":"issue-42"`, `"issue_display_id":"ISSUE-42"`, `"issue_title":"Off graph"`, `"truncation_reason":"node_limit"`} {
		if !strings.Contains(string(payload), want) {
			t.Fatalf("missing %s in %s", want, payload)
		}
	}
	handler := NewBoardHTTPHandler(&stubBoardService{board: board})
	htmlRec, apiRec := httptest.NewRecorder(), httptest.NewRecorder()
	handler.ServeHTTP(htmlRec, httptest.NewRequest(http.MethodGet, "/", nil))
	handler.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/board", nil))
	if htmlRec.Header().Get("ETag") != apiRec.Header().Get("ETag") || apiRec.Header().Get("ETag") != semanticBoardETag(board) {
		t.Fatalf("board validators disagree: %q %q", htmlRec.Header().Get("ETag"), apiRec.Header().Get("ETag"))
	}
	base := semanticBoardETag(board)
	board.GeneratedAt = time.Now()
	if semanticBoardETag(board) != base {
		t.Fatal("generated_at changed ETag")
	}
	board.IssueTitles = map[string]string{id: "Changed"}
	if semanticBoardETag(board) == base {
		t.Fatal("title did not change ETag")
	}
	board.IssueTitles = map[string]string{id: "Off graph"}
	reason = "entry_point_limit"
	if semanticBoardETag(board) == base {
		t.Fatal("reason did not change ETag")
	}
	reason = "unknown"
	unknownETag := semanticBoardETag(board)
	reason = "unrecognized"
	if semanticBoardETag(board) != unknownETag {
		t.Fatal("unknown reasons changed ETag")
	}
	reason = "unknown"
	unknown, err := json.Marshal(boardResponseFromDomain(board))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(unknown), `"truncation_reason"`) {
		t.Fatalf("unknown reason leaked: %s", unknown)
	}
	board.IssueDisplayIDs = map[string]string{id: "ISSUE-43"}
	if semanticBoardETag(board) == unknownETag {
		t.Fatal("display ID did not change ETag")
	}
	board.IssueDisplayIDs = nil
	board.IssueTitles = nil
	missing, err := json.Marshal(boardResponseFromDomain(board))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(missing), `"issue_display_id"`) || strings.Contains(string(missing), `"issue_title"`) {
		t.Fatalf("unknown owner fields: %s", missing)
	}
}

func TestIssueDetailJSONEffectiveStatusAndValidator(t *testing.T) {
	detail := domain.IssueDetail{Issue: domain.Issue{ID: "one", Status: domain.StatusOpen}, RootIssueProjection: &domain.IssueProjection{Issue: domain.Issue{ID: "other"}, EffectiveStatus: domain.EffectiveStatusBlocked}, LiveEffectiveStatus: domain.EffectiveStatusReady, Graph: domain.GraphResult{RootIssueID: ptrStringForBoardTest("other")}, Reservations: domain.SummarizeReservations([]domain.Reservation{{DisplayValue: "visible", ComparisonValue: "secret-comparison"}})}
	payload, etag, err := issueDetailJSON(detail)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["effective_status"] != string(domain.EffectiveStatusReady) || decoded["Issue"] == nil || decoded["Graph"] == nil || decoded["LiveEffectiveStatus"] != nil || etag != semanticETag(payload) {
		t.Fatalf("unexpected issue detail: %s", payload)
	}
	original, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var oldKeys map[string]any
	if err := json.Unmarshal(original, &oldKeys); err != nil {
		t.Fatal(err)
	}
	for key, value := range oldKeys {
		if !reflect.DeepEqual(decoded[key], value) {
			t.Fatalf("legacy key %q changed: %#v != %#v", key, decoded[key], value)
		}
	}
	if len(decoded) != len(oldKeys)+1 {
		t.Fatalf("unexpected additional detail fields: %s", payload)
	}
	if strings.Contains(string(payload), "secret-comparison") || strings.Contains(string(payload), "ComparisonValue") {
		t.Fatalf("reservation secret leaked: %s", payload)
	}
	handler := NewBoardHTTPHandler(&stubBoardService{detail: detail})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/issues/one", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != string(payload) || rec.Header().Get("ETag") != etag {
		t.Fatalf("detail HTTP response = %d %q %s", rec.Code, rec.Header().Get("ETag"), rec.Body.String())
	}
	conditional := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/issues/one", nil)
	req.Header.Set("If-None-Match", etag)
	handler.ServeHTTP(conditional, req)
	if conditional.Code != http.StatusNotModified || conditional.Body.Len() != 0 {
		t.Fatalf("conditional detail = %d %s", conditional.Code, conditional.Body.String())
	}
}

func TestBoardSearchOwnerProjection(t *testing.T) {
	owner := "owner"
	response := boardSearchResponseFromDomain(domain.SearchPage{Results: []domain.SearchResult{{IssueID: &owner, IssueDisplayID: "ISSUE-42"}, {IssueDisplayID: "ISSUE-99"}, {IssueID: &owner, IssueOwnerMissing: true}}})
	results := response["results"].([]map[string]any)
	if results[0]["issue_display_id"] != "ISSUE-42" || results[1]["issue_display_id"] != nil || results[1]["issue_id"] != nil || results[2]["issue_id"] != nil || results[2]["issue_display_id"] != nil {
		t.Fatalf("unexpected owners: %#v", results)
	}
}

func ptrStringForBoardTest(value string) *string { return &value }

func TestBoardBootstrapInjectedRoutes(t *testing.T) {
	hostile := `inert </template><script>sentinel</script> & \"`
	board := boardResultFixture()
	detail := domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1", Title: hostile}}
	service := &stubBoardService{board: board, detail: detail, searchPage: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: "issue-1", Title: hostile, Snippet: hostile}}}}
	handler := NewBoardHTTPHandler(service)
	for _, tc := range []struct{ path, page string }{{"/", "board"}, {"/issues/ISSUE-1", "issue"}, {"/search?q=sentinel", "search"}} {
		t.Run(tc.page, func(t *testing.T) {
			before := service.calls
			get := httptest.NewRecorder()
			handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if get.Code != 200 || service.calls != before+1 {
				t.Fatalf("status %d, calls %d", get.Code, service.calls-before)
			}
			body := get.Body.String()
			start := strings.Index(body, `<template id="board-bootstrap">`)
			end := strings.Index(body, `</template>`)
			if start < 0 || end < start {
				t.Fatal("missing seed")
			}
			seed := html.UnescapeString(body[start+len(`<template id="board-bootstrap">`) : end])
			var envelope struct {
				Version int             `json:"v"`
				Page    string          `json:"page"`
				ETag    *string         `json:"etag"`
				Data    json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal([]byte(seed), &envelope); err != nil || envelope.Version != 1 || envelope.Page != tc.page {
				t.Fatalf("invalid seed: %s %v", seed, err)
			}
			if strings.Contains(body, hostile) {
				t.Fatal("hostile text escaped its inert context")
			}
			if tc.page != "board" && !strings.Contains(string(envelope.Data), `\u003c/template\u003e`) {
				t.Fatal("missing JSON HTML escaping")
			}
			if strings.Contains(body, "__rhizomeBoardLiveClient") || strings.Contains(body, "data-board-search-script") {
				t.Fatal("legacy script in preview")
			}
			head := httptest.NewRecorder()
			handler.ServeHTTP(head, httptest.NewRequest(http.MethodHead, tc.path, nil))
			if head.Code != 200 || head.Body.Len() != 0 {
				t.Fatal("HEAD differs")
			}
			if tc.page == "board" {
				cond := httptest.NewRequest(http.MethodGet, tc.path, nil)
				cond.Header.Set("If-None-Match", get.Header().Get("ETag"))
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, cond)
				if rec.Code != http.StatusNotModified {
					t.Fatal("expected 304")
				}
			}
			if tc.page == "search" && (envelope.ETag != nil || get.Header().Get("X-Board-ETag") == "") {
				t.Fatal("search validator mismatch")
			}
			if tc.page == "board" || tc.page == "issue" {
				apiPath := "/api/board"
				if tc.page == "issue" {
					apiPath = "/api/issues/ISSUE-1"
				}
				api := httptest.NewRecorder()
				handler.ServeHTTP(api, httptest.NewRequest(http.MethodGet, apiPath, nil))
				var apiData any
				var seedData any
				if err := json.Unmarshal(api.Body.Bytes(), &apiData); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(envelope.Data, &seedData); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(apiData, seedData) || envelope.ETag == nil || *envelope.ETag != api.Header().Get("ETag") {
					t.Fatal("bootstrap differs from API payload or validator")
				}
				if tc.page == "issue" && string(envelope.Data) != api.Body.String() {
					t.Fatal("issue JSON bytes differ")
				}
			}
			if tc.page == "search" {
				api := httptest.NewRecorder()
				handler.ServeHTTP(api, httptest.NewRequest(http.MethodGet, "/api/search?q=sentinel", nil))
				var seedData map[string]any
				var apiData map[string]any
				if err := json.Unmarshal(envelope.Data, &seedData); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(api.Body.Bytes(), &apiData); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"results", "next_cursor", "has_more"} {
					if !reflect.DeepEqual(seedData[key], apiData[key]) {
						t.Fatalf("search %s mismatch", key)
					}
				}
			}
		})
	}
	for _, route := range []string{"/", "/issues/ISSUE-1", "/search?q=sentinel"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		if !strings.Contains(rec.Body.String(), `id="board-bootstrap"`) {
			t.Fatalf("default handler %s missing board-bootstrap", route)
		}
	}
}

// TestBoardBootstrapExport renders the same injected handlers for browser tests.
func TestBoardBootstrapExport(t *testing.T) {
	dir := os.Getenv("BOARD_BOOTSTRAP_EXPORT")
	if dir == "" {
		t.Skip("browser fixture export not requested")
	}
	hostile := `inert </template><script>sentinel</script> & text`
	projectID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	reviewID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	targetID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	resumeID := "01ARZ3NDEKTSV4RRFFQ69G5FA4"
	now := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	issue := domain.Issue{ID: issueID, DisplayID: "ISSUE-1", Title: hostile, Status: domain.StatusReview, Version: 2}
	projection := domain.IssueProjection{Issue: issue, EffectiveStatus: domain.EffectiveStatusReview, IsClaimable: true}
	req := domain.ReviewRequest{
		ID: reviewID, IssueID: issueID, TargetID: targetID, Status: domain.ReviewRequestStatusOpen,
		TargetIssueVersion: 2, TargetEventID: 12, Version: 1, CreatedAt: now,
	}
	board := boardResultFixture()
	board.ProjectID = projectID
	board.PlanningGraph.Nodes = []domain.IssueProjection{projection}
	board.BlockedIssues = []domain.IssueProjection{projection}
	board.ActiveAttempts = []domain.ActiveAttemptSummary{{AttemptID: resumeID, IssueID: issueID, IssueDisplayID: "ISSUE-1", IssueTitle: hostile}}
	board.ActiveReservations = []domain.Reservation{{ID: "reservation-1", IssueID: issueID, AttemptID: resumeID, DisplayValue: "src"}}
	board.ReviewRequests = []domain.ReviewRequest{req}
	board.ReviewStates = map[string]domain.BoardReviewState{
		reviewID: {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true},
	}
	detail := domain.IssueDetail{
		ProjectID: projectID,
		PromptContext: &domain.IssuePromptContext{
			IsClaimable: true,
			IsBlocked:   false,
			Review: &domain.IssuePromptReview{
				Request:         req,
				IssueDisplayID:  "ISSUE-1",
				IssueTitle:      hostile,
				TargetFreshness: domain.ReviewTargetFreshnessFresh,
				ReviewClaimable: true,
			},
			ResumeAttemptID: &resumeID,
		},
		Issue:        issue,
		OpenReview:   &req,
		Graph:        domain.GraphResult{Nodes: []domain.IssueProjection{projection}},
		Reservations: []domain.ReservationSummary{{ID: "reservation-1", IssueID: issueID, AttemptID: resumeID, DisplayValue: "src"}},
	}
	service := &stubBoardService{board: board, detail: detail, searchPage: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: issueID, Title: hostile, Snippet: hostile}}}}
	handler := NewBoardHTTPHandler(service)
	for name, route := range map[string]string{"board": "/", "issue": "/issues/ISSUE-1", "search": "/search?q=sentinel"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d", name, rec.Code)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".html"), rec.Body.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBoardPromptContractETagAndRedaction(t *testing.T) {
	projectID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	reviewID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	targetID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	resumeID := "01ARZ3NDEKTSV4RRFFQ69G5FA4"
	now := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)

	makeFixtures := func() (domain.BoardResult, domain.IssueDetail) {
		req := domain.ReviewRequest{
			ID: reviewID, IssueID: issueID, TargetID: targetID, Status: domain.ReviewRequestStatusOpen,
			TargetIssueVersion: 3, TargetEventID: 17, Version: 1, CreatedAt: now,
		}
		board := boardResultFixture()
		board.ProjectID = projectID
		board.IssueDisplayIDs = map[string]string{issueID: "ISSUE-7"}
		board.IssueTitles = map[string]string{issueID: "Prompt contract"}
		board.ReviewRequests = []domain.ReviewRequest{req}
		board.ReviewStates = map[string]domain.BoardReviewState{
			reviewID: {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true},
		}
		detail := domain.IssueDetail{
			ProjectID: projectID,
			Issue:     domain.Issue{ID: issueID, DisplayID: "ISSUE-7", Title: "Prompt contract", Status: domain.StatusReview, Version: 3},
			OpenReview: &req,
			PromptContext: &domain.IssuePromptContext{
				IsClaimable: true,
				IsBlocked:   false,
				Review: &domain.IssuePromptReview{
					Request:         req,
					IssueDisplayID:  "ISSUE-7",
					IssueTitle:      "Prompt contract",
					TargetFreshness: domain.ReviewTargetFreshnessFresh,
					ReviewClaimable: true,
				},
				ResumeAttemptID: &resumeID,
			},
		}
		return board, detail
	}

	board, detail := makeFixtures()
	service := &stubBoardService{board: board, detail: detail}
	handler := NewBoardHTTPHandler(service)

	extractSeed := func(t *testing.T, body string) map[string]any {
		t.Helper()
		const startTag = `<template id="board-bootstrap">`
		const endTag = `</template>`
		start := strings.Index(body, startTag)
		if start < 0 {
			t.Fatalf("missing bootstrap template in HTML")
		}
		rest := body[start+len(startTag):]
		end := strings.Index(rest, endTag)
		if end < 0 {
			t.Fatalf("unterminated bootstrap template")
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(html.UnescapeString(rest[:end])), &env); err != nil {
			t.Fatalf("decode bootstrap seed: %v", err)
		}
		return env.Data
	}

	// Board seed vs API, GET vs HEAD, 304 when unchanged.
	pageRec := httptest.NewRecorder()
	handler.ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/", nil))
	apiRec := httptest.NewRecorder()
	handler.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/board", nil))
	headRec := httptest.NewRecorder()
	handler.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/api/board", nil))
	if pageRec.Code != 200 || apiRec.Code != 200 || headRec.Code != 200 {
		t.Fatalf("unexpected status codes: page=%d api=%d head=%d", pageRec.Code, apiRec.Code, headRec.Code)
	}
	if headRec.Body.Len() != 0 || headRec.Header().Get("Content-Length") != apiRec.Header().Get("Content-Length") {
		t.Fatalf("HEAD /api/board mismatch: len=%d CL=%s vs GET CL=%s", headRec.Body.Len(), headRec.Header().Get("Content-Length"), apiRec.Header().Get("Content-Length"))
	}
	etag := apiRec.Header().Get("ETag")
	if etag == "" || etag != pageRec.Header().Get("ETag") || etag != headRec.Header().Get("ETag") {
		t.Fatalf("board ETag mismatch: api=%q page=%q head=%q", etag, pageRec.Header().Get("ETag"), headRec.Header().Get("ETag"))
	}
	notModReq := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	notModReq.Header.Set("If-None-Match", etag)
	notModRec := httptest.NewRecorder()
	handler.ServeHTTP(notModRec, notModReq)
	if notModRec.Code != http.StatusNotModified {
		t.Fatalf("conditional GET /api/board status = %d, want 304", notModRec.Code)
	}
	var apiBoard map[string]any
	if err := json.Unmarshal(apiRec.Body.Bytes(), &apiBoard); err != nil {
		t.Fatal(err)
	}
	seedBoard := extractSeed(t, pageRec.Body.String())
	if !reflect.DeepEqual(seedBoard, apiBoard) {
		t.Fatalf("board seed != /api/board:\nseed=%#v\napi=%#v", seedBoard, apiBoard)
	}
	if apiBoard["project_id"] != projectID {
		t.Fatalf("board project_id = %#v, want %q", apiBoard["project_id"], projectID)
	}
	for _, forbidden := range []string{"lease_token", "lease_token_hash", "comparison_value", "checkpoint_content"} {
		if strings.Contains(apiRec.Body.String(), forbidden) {
			t.Fatalf("/api/board leaked forbidden field %q", forbidden)
		}
	}

	// Board ETag changes when project_id, freshness, claimability, or target_event_id changes.
	mutatedETag := func(mutate func(*domain.BoardResult)) string {
		b, _ := makeFixtures()
		mutate(&b)
		return semanticBoardETag(b)
	}
	for name, mutate := range map[string]func(*domain.BoardResult){
		"project_id":       func(b *domain.BoardResult) { b.ProjectID = "01ARZ3NDEKTSV4RRFFQ69G5FA9" },
		"target_freshness": func(b *domain.BoardResult) { b.ReviewStates[reviewID] = domain.BoardReviewState{TargetFreshness: domain.ReviewTargetFreshnessStale, ReviewClaimable: false} },
		"review_claimable": func(b *domain.BoardResult) { b.ReviewStates[reviewID] = domain.BoardReviewState{TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: false} },
		"target_event_id":  func(b *domain.BoardResult) { b.ReviewRequests[0].TargetEventID = 99 },
	} {
		if got := mutatedETag(mutate); got == etag {
			t.Fatalf("semanticBoardETag unchanged after mutating %s", name)
		}
	}

	// Missing review state defaults to unknown and false.
	missingStateBoard, _ := makeFixtures()
	missingStateBoard.ReviewStates = nil
	missingDTO := boardResponseFromDomain(missingStateBoard)
	if missingDTO.ReviewRequests[0].TargetFreshness != "unknown" || missingDTO.ReviewRequests[0].ReviewClaimable {
		t.Fatalf("missing ReviewStates produced %+v, want unknown/false", missingDTO.ReviewRequests[0])
	}

	// Issue detail seed vs API, GET vs HEAD, 304, legacy PascalCase OpenReview preserved.
	detailPageRec := httptest.NewRecorder()
	handler.ServeHTTP(detailPageRec, httptest.NewRequest(http.MethodGet, "/issues/ISSUE-7", nil))
	detailAPIRec := httptest.NewRecorder()
	handler.ServeHTTP(detailAPIRec, httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-7", nil))
	detailHeadRec := httptest.NewRecorder()
	handler.ServeHTTP(detailHeadRec, httptest.NewRequest(http.MethodHead, "/api/issues/ISSUE-7", nil))
	if detailPageRec.Code != 200 || detailAPIRec.Code != 200 || detailHeadRec.Code != 200 {
		t.Fatalf("detail status codes: page=%d api=%d head=%d", detailPageRec.Code, detailAPIRec.Code, detailHeadRec.Code)
	}
	if detailHeadRec.Body.Len() != 0 || detailHeadRec.Header().Get("Content-Length") != detailAPIRec.Header().Get("Content-Length") {
		t.Fatalf("HEAD /api/issues/ISSUE-7 mismatch")
	}
	detailETag := detailAPIRec.Header().Get("ETag")
	detailCondReq := httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-7", nil)
	detailCondReq.Header.Set("If-None-Match", detailETag)
	detailCondRec := httptest.NewRecorder()
	handler.ServeHTTP(detailCondRec, detailCondReq)
	if detailCondRec.Code != http.StatusNotModified {
		t.Fatalf("conditional GET /api/issues/ISSUE-7 status = %d, want 304", detailCondRec.Code)
	}
	var apiDetail map[string]any
	if err := json.Unmarshal(detailAPIRec.Body.Bytes(), &apiDetail); err != nil {
		t.Fatal(err)
	}
	seedDetail := extractSeed(t, detailPageRec.Body.String())
	if !reflect.DeepEqual(seedDetail, apiDetail) {
		t.Fatalf("detail seed != /api/issues/ISSUE-7")
	}
	if apiDetail["project_id"] != projectID || apiDetail["OpenReview"] == nil || apiDetail["prompt_context"] == nil {
		t.Fatalf("detail missing expected fields: %#v", apiDetail)
	}
	pc := apiDetail["prompt_context"].(map[string]any)
	rev := pc["review"].(map[string]any)
	if rev["target_event_id"] != float64(17) || rev["target_freshness"] != "fresh" || rev["review_claimable"] != true || pc["resume_attempt_id"] != resumeID {
		t.Fatalf("unexpected prompt_context: %#v", pc)
	}
	for _, forbidden := range []string{"lease_token", "lease_token_hash", "comparison_value", "checkpoint_content"} {
		if strings.Contains(detailAPIRec.Body.String(), forbidden) {
			t.Fatalf("/api/issues/ISSUE-7 leaked forbidden field %q", forbidden)
		}
	}

	// Detail ETag changes when prompt context fields mutate individually.
	for name, mutate := range map[string]func(*domain.IssueDetail){
		"project_id":        func(d *domain.IssueDetail) { d.ProjectID = "01ARZ3NDEKTSV4RRFFQ69G5FA9" },
		"is_claimable":      func(d *domain.IssueDetail) { d.PromptContext.IsClaimable = false },
		"is_blocked":        func(d *domain.IssueDetail) { d.PromptContext.IsBlocked = true },
		"target_freshness":  func(d *domain.IssueDetail) { d.PromptContext.Review.TargetFreshness = domain.ReviewTargetFreshnessStale },
		"review_claimable":  func(d *domain.IssueDetail) { d.PromptContext.Review.ReviewClaimable = false },
		"target_event_id":   func(d *domain.IssueDetail) { d.PromptContext.Review.Request.TargetEventID = 42 },
		"resume_attempt_id": func(d *domain.IssueDetail) { d.PromptContext.ResumeAttemptID = nil },
	} {
		_, d := makeFixtures()
		mutate(&d)
		_, nextETag, err := issueDetailJSON(d)
		if err != nil {
			t.Fatal(err)
		}
		if nextETag == detailETag {
			t.Fatalf("issueDetailJSON ETag unchanged after mutating %s", name)
		}
	}

	// Offline static HTML export remains unchanged (no scripts, no prompt_context, no bootstrap seed).
	staticHTML, err := renderBoardHTML(board)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"<script", "board-bootstrap", "prompt_context"} {
		if strings.Contains(staticHTML, forbidden) {
			t.Fatalf("offline static board HTML unexpectedly contains %q", forbidden)
		}
	}
}

func TestSearchBootstrapIncludesProjectID(t *testing.T) {
	projectID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
	extractSeed := func(t *testing.T, body string) map[string]any {
		t.Helper()
		const startTag = `<template id="board-bootstrap">`
		const endTag = `</template>`
		start := strings.Index(body, startTag)
		if start < 0 {
			t.Fatalf("missing bootstrap template in HTML")
		}
		rest := body[start+len(startTag):]
		end := strings.Index(rest, endTag)
		if end < 0 {
			t.Fatalf("unterminated bootstrap template")
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(html.UnescapeString(rest[:end])), &env); err != nil {
			t.Fatalf("decode bootstrap seed: %v", err)
		}
		return env.Data
	}

	boardWithProject := boardResultFixture()
	boardWithProject.ProjectID = projectID
	handler := NewBoardHTTPHandler(&stubBoardService{board: boardWithProject})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?q=alpha", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /search status = %d, want 200", rec.Code)
	}
	seed := extractSeed(t, rec.Body.String())
	if seed["project_id"] != projectID {
		t.Fatalf("search bootstrap project_id = %#v, want %q", seed["project_id"], projectID)
	}

	boardWithoutProject := boardResultFixture()
	boardWithoutProject.ProjectID = ""
	handlerNoProject := NewBoardHTTPHandler(&stubBoardService{board: boardWithoutProject})
	recNoProject := httptest.NewRecorder()
	handlerNoProject.ServeHTTP(recNoProject, httptest.NewRequest(http.MethodGet, "/search?q=alpha", nil))
	if recNoProject.Code != http.StatusOK {
		t.Fatalf("GET /search (no project) status = %d, want 200", recNoProject.Code)
	}
	seedNoProject := extractSeed(t, recNoProject.Body.String())
	if _, exists := seedNoProject["project_id"]; exists {
		t.Fatalf("search bootstrap unexpectedly included project_id: %#v", seedNoProject["project_id"])
	}
}

type stubIssueListBoardService struct {
	stubBoardService
	lastInput domain.ListIssuesInput
	page      domain.IssueList
	err       error
}

func (s *stubIssueListBoardService) ListIssues(_ context.Context, input domain.ListIssuesInput) (domain.IssueList, error) {
	s.lastInput = input
	if s.err != nil {
		return domain.IssueList{}, s.err
	}
	return s.page, nil
}

func TestBoardIssueListAPI(t *testing.T) {
	now := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	desc := "private description"
	ac := "private acceptance criteria"
	sess := "01ARZ3NDEKTSV4RRFFQ69G5FS0"
	next := "cursor-page-2"

	// 1. Service without BoardIssueListProvider returns 503; bare /api/issues and /issues stay 404.
	baseHandler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture()})
	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/api/issue-list", http.StatusServiceUnavailable},
		{http.MethodHead, "/api/issue-list", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/issues", http.StatusNotFound},
		{http.MethodGet, "/issues", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		baseHandler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Fatalf("%s %s without provider = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
		if tc.method == http.MethodHead && rec.Body.Len() != 0 {
			t.Fatalf("HEAD %s unexpectedly returned body", tc.path)
		}
	}

	// 2. Full provider: GET/HEAD parity, filters, 405, security headers, no private fields.
	svc := &stubIssueListBoardService{
		stubBoardService: stubBoardService{board: boardResultFixture()},
		page: domain.IssueList{
			Items: []domain.IssueProjection{
				{
					Issue: domain.Issue{
						ID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", DisplayID: "ISSUE-1", SequenceNo: 1,
						Type: domain.TypeTask, Title: "Done task", Description: &desc,
						AcceptanceCriteria: &ac, Status: domain.StatusDone, Priority: domain.PriorityHigh,
						Version: 2, CreatedBySessionID: &sess, ArchivedBySessionID: &sess,
						CreatedAt: now, UpdatedAt: now, ClosedAt: &now,
						Labels: []domain.Label{{ID: "01ARZ3NDEKTSV4RRFFQ69G5FL1", Name: "backend"}},
					},
					EffectiveStatus: domain.EffectiveStatusDone,
					IsClaimable:     false,
					IsBlocked:       false,
				},
			},
			NextCursor: &next,
			HasMore:    true,
		},
	}
	handler := NewBoardHTTPHandler(svc)

	query := "/api/issue-list?effective_status=done&effective_status=cancelled&priority=high&type=task&label=backend&is_claimable=false&is_blocked=false&include_archived=true&sort=sequence_desc&limit=50&cursor=prev"
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, query, nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body = %s", query, getRec.Code, getRec.Body.String())
	}
	if ct := getRec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if svc.lastInput.Sort != domain.IssueSortSequenceDesc || !svc.lastInput.IncludeArchived || svc.lastInput.Limit != 50 || svc.lastInput.Cursor != "prev" {
		t.Fatalf("unexpected parsed input: %+v", svc.lastInput)
	}
	if len(svc.lastInput.EffectiveStatuses) != 2 || len(svc.lastInput.Priorities) != 1 || len(svc.lastInput.Types) != 1 || len(svc.lastInput.Labels) != 1 {
		t.Fatalf("unexpected parsed slices: %+v", svc.lastInput)
	}
	body := getRec.Body.String()
	for _, forbidden := range []string{"description", "acceptance_criteria", "created_by_session_id", "archived_by_session_id", "lease_token", "comparison_value", "private description", "private acceptance criteria"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("/api/issue-list leaked forbidden field/value %q in %s", forbidden, body)
		}
	}
	var resp BoardIssueListResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasMore || resp.NextCursor == nil || *resp.NextCursor != next || len(resp.Items) != 1 || resp.Items[0].EffectiveStatus != "done" {
		t.Fatalf("unexpected response: %+v", resp)
	}

	headRec := httptest.NewRecorder()
	handler.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, query, nil))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 || headRec.Header().Get("Content-Length") != getRec.Header().Get("Content-Length") {
		t.Fatalf("HEAD /api/issue-list mismatch: code=%d len=%d CL=%s vs GET CL=%s", headRec.Code, headRec.Body.Len(), headRec.Header().Get("Content-Length"), getRec.Header().Get("Content-Length"))
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, "/api/issue-list", nil))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("%s /api/issue-list = (%d, Allow=%q), want (405, GET, HEAD)", method, rec.Code, rec.Header().Get("Allow"))
		}
	}

	// 3. Aligned boolean spellings succeed consistently.
	for _, tc := range []struct {
		query     string
		claimable bool
		blocked   bool
		archived  bool
	}{
		{"/api/issue-list?is_claimable=1&is_blocked=0&include_archived=1", true, false, true},
		{"/api/issue-list?is_claimable=TRUE&is_blocked=False&include_archived=0", true, false, false},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%s)", tc.query, rec.Code, rec.Body.String())
		}
		if svc.lastInput.IsClaimable == nil || *svc.lastInput.IsClaimable != tc.claimable {
			t.Fatalf("GET %s IsClaimable = %v, want %v", tc.query, svc.lastInput.IsClaimable, tc.claimable)
		}
		if svc.lastInput.IsBlocked == nil || *svc.lastInput.IsBlocked != tc.blocked {
			t.Fatalf("GET %s IsBlocked = %v, want %v", tc.query, svc.lastInput.IsBlocked, tc.blocked)
		}
		if svc.lastInput.IncludeArchived != tc.archived {
			t.Fatalf("GET %s IncludeArchived = %v, want %v", tc.query, svc.lastInput.IncludeArchived, tc.archived)
		}
	}

	// 4. Malformed query strings return 400 JSON error for both GET and HEAD.
	for _, malformed := range []string{
		"/api/issue-list?priority=%ZZ",
		"/api/issue-list?priority=high;type=task",
	} {
		getBad := httptest.NewRecorder()
		handler.ServeHTTP(getBad, httptest.NewRequest(http.MethodGet, malformed, nil))
		if getBad.Code != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d, want 400 (body=%s)", malformed, getBad.Code, getBad.Body.String())
		}
		if !strings.Contains(getBad.Body.String(), `"invalid query string"`) {
			t.Fatalf("GET %s body = %s, want invalid query string JSON error", malformed, getBad.Body.String())
		}
		headBad := httptest.NewRecorder()
		handler.ServeHTTP(headBad, httptest.NewRequest(http.MethodHead, malformed, nil))
		if headBad.Code != http.StatusBadRequest {
			t.Fatalf("HEAD %s status = %d, want 400", malformed, headBad.Code)
		}
		if headBad.Body.Len() != 0 || headBad.Header().Get("Content-Length") != getBad.Header().Get("Content-Length") {
			t.Fatalf("HEAD %s mismatch: len=%d CL=%s vs GET CL=%s", malformed, headBad.Body.Len(), headBad.Header().Get("Content-Length"), getBad.Header().Get("Content-Length"))
		}
	}

	// 5. Invalid queries return 400 JSON error without internals.
	for _, bad := range []string{
		"/api/issue-list?foo=bar",
		"/api/issue-list?effective_status=bogus",
		"/api/issue-list?priority=urgent",
		"/api/issue-list?type=story",
		"/api/issue-list?sort=random",
		"/api/issue-list?limit=-1",
		"/api/issue-list?limit=101",
		"/api/issue-list?limit=10&limit=20",
		"/api/issue-list?is_claimable=maybe",
		"/api/issue-list?is_claimable=t",
		"/api/issue-list?is_claimable=",
		"/api/issue-list?is_blocked=nope",
		"/api/issue-list?is_blocked=f",
		"/api/issue-list?include_archived=invalid",
		"/api/issue-list?include_archived=T",
		"/api/issue-list?effective_status=ready&effective_status=ready",
		"/api/issue-list?effective_status=",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d, want 400 (body=%s)", bad, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"error"`) {
			t.Fatalf("GET %s body missing JSON error: %s", bad, rec.Body.String())
		}
	}

	// 6. Bare /api/issues and /issues remain 404 even with provider attached.
	for _, path := range []string{"/api/issues", "/issues"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s with provider = %d, want 404", path, rec.Code)
		}
	}
}

func TestBoardHTTPReviewFreshnessLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	source := clock.NewFakeClock(now)
	dbPath := filepath.Join(t.TempDir(), "board-review-freshness.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatalf("migrations.Migrate: %v", err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatalf("ids.NewGenerator: %v", err)
	}
	issueRepo, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatalf("NewIssueRepository: %v", err)
	}
	commentRepo, err := sqlite.NewCommentRepository(db)
	if err != nil {
		t.Fatalf("NewCommentRepository: %v", err)
	}
	reviewRepo, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatalf("NewReviewRepository: %v", err)
	}
	snapshotRepo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository: %v", err)
	}

	issueService, err := application.NewIssueService(issueRepo, source, generator)
	if err != nil {
		t.Fatalf("NewIssueService: %v", err)
	}
	commentService, err := application.NewCommentService(commentRepo, source, generator)
	if err != nil {
		t.Fatalf("NewCommentService: %v", err)
	}
	reviewService, err := application.NewReviewService(reviewRepo, issueRepo, source, generator)
	if err != nil {
		t.Fatalf("NewReviewService: %v", err)
	}
	boardService, err := application.NewBoardService(snapshotRepo, snapshotRepo, source)
	if err != nil {
		t.Fatalf("NewBoardService: %v", err)
	}
	handler := NewBoardHTTPHandler(stubBoardServiceWithBoardService{boardService: boardService})

	latestEventID := func() int64 {
		t.Helper()
		var eventID int64
		if err := db.Read(ctx, func(ctx context.Context, tx sqlite.Queryer) error {
			return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&eventID)
		}); err != nil {
			t.Fatalf("read latest event id: %v", err)
		}
		return eventID
	}

	fetchBoard := func() (BoardResponse, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/board", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/board status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp BoardResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal /api/board: %v", err)
		}
		return resp, rec.Header().Get("ETag")
	}

	issue, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type:     domain.TypeTask,
		Title:    "Review target freshness lifecycle",
		Status:   domain.StatusReview,
		Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}

	created, err := reviewService.CreateReviewRequest(ctx, application.CreateReviewRequestInput{
		IssueID:            issue.ID,
		TargetIssueVersion: issue.Issue.Version,
		TargetEventID:      latestEventID(),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest: %v", err)
	}

	// 1. Fresh open review request.
	b1, e1 := fetchBoard()
	if len(b1.ReviewRequests) != 1 || b1.ReviewRequests[0].TargetFreshness != "fresh" || !b1.ReviewRequests[0].ReviewClaimable {
		t.Fatalf("step 1 fresh review = %+v", b1.ReviewRequests)
	}

	// 2. Priority-only update bumps issue version without invalidating freshness.
	updated, err := issueService.UpdateIssue(ctx, domain.UpdateIssueInput{
		IssueID:         issue.ID,
		ExpectedVersion: issue.Issue.Version,
		Changes: domain.IssuePatch{
			Priority: domain.OptionalValue[domain.Priority]{Set: true, Value: domain.PriorityHigh},
		},
	})
	if err != nil {
		t.Fatalf("UpdateIssue(priority): %v", err)
	}
	if updated.Issue.Version <= issue.Issue.Version {
		t.Fatalf("expected version bump on priority update: %d -> %d", issue.Issue.Version, updated.Issue.Version)
	}
	b2, e2 := fetchBoard()
	if len(b2.ReviewRequests) != 1 || b2.ReviewRequests[0].TargetFreshness != "fresh" || !b2.ReviewRequests[0].ReviewClaimable {
		t.Fatalf("step 2 priority-only update unexpectedly marked stale: %+v", b2.ReviewRequests)
	}
	if e2 != e1 {
		// Note: planning_graph node priority changed, so e2 may differ; freshness must stay fresh.
		_ = e2
	}

	// 3. Adding a comment leaves issue version unchanged but turns target_freshness stale.
	if _, err := commentService.AddComment(ctx, domain.AddCommentInput{
		IssueID: issue.ID,
		Content: "Substantive review note without version bump",
	}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	afterComment, err := issueService.GetIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if afterComment.Version != updated.Issue.Version {
		t.Fatalf("comment unexpectedly changed version: %d -> %d", updated.Issue.Version, afterComment.Version)
	}
	b3, e3 := fetchBoard()
	if len(b3.ReviewRequests) != 1 || b3.ReviewRequests[0].TargetFreshness != "stale" || b3.ReviewRequests[0].ReviewClaimable {
		t.Fatalf("step 3 stale-at-equal-version review = %+v", b3.ReviewRequests)
	}
	if e3 == e2 {
		t.Fatalf("ETag unchanged after review turned stale: %q", e3)
	}

	// 4. Replacing the stale request hides the superseded one and shows the fresh successor.
	replaced, err := reviewService.ReplaceReviewRequest(ctx, application.ReplaceReviewRequestInput{
		PredecessorRequestID:       created.Request.ID,
		PredecessorExpectedVersion: created.Request.Version,
		TargetIssueVersion:         afterComment.Version,
		TargetEventID:              latestEventID(),
		IdempotencyKey:             "replace-freshness-test",
	})
	if err != nil {
		t.Fatalf("ReplaceReviewRequest: %v", err)
	}
	b4, e4 := fetchBoard()
	if len(b4.ReviewRequests) != 1 || b4.ReviewRequests[0].ID != replaced.Successor.ID || b4.ReviewRequests[0].TargetFreshness != "fresh" || !b4.ReviewRequests[0].ReviewClaimable {
		t.Fatalf("step 4 replaced review = %+v, want successor %s fresh", b4.ReviewRequests, replaced.Successor.ID)
	}
	if e4 == e3 {
		t.Fatalf("ETag unchanged after replacing review: %q", e4)
	}

	// 5. Cancelling/closing the request removes it from open review_requests[].
	if _, err := reviewService.CancelReviewRequest(ctx, application.ReviewMutationInput{
		RequestID:       replaced.Successor.ID,
		ExpectedVersion: replaced.Successor.Version,
	}); err != nil {
		t.Fatalf("CancelReviewRequest: %v", err)
	}
	b5, e5 := fetchBoard()
	if len(b5.ReviewRequests) != 0 {
		t.Fatalf("step 5 closed review still listed: %+v", b5.ReviewRequests)
	}
	if e5 == e4 {
		t.Fatalf("ETag unchanged after closing review: %q", e5)
	}
}

type stubBoardServiceWithBoardService struct {
	boardService *application.BoardService
}

func (s stubBoardServiceWithBoardService) GetBoard(ctx context.Context) (domain.BoardResult, error) {
	return s.boardService.GetBoard(ctx)
}

func (s stubBoardServiceWithBoardService) GetIssueDetail(context.Context, string) (domain.IssueDetail, error) {
	return domain.IssueDetail{}, domain.NewError(domain.CodeIssueNotFound, "not implemented", false)
}

func (s stubBoardServiceWithBoardService) Search(context.Context, domain.SearchInput) (domain.SearchPage, error) {
	return domain.SearchPage{}, nil
}

type stubChangesBoardService struct {
	stubBoardService
	lastInput domain.GetChangesInput
	page      domain.ChangesPage
	err       error
}

func (s *stubChangesBoardService) GetChanges(_ context.Context, input domain.GetChangesInput) (domain.ChangesPage, error) {
	s.lastInput = input
	if s.err != nil {
		return domain.ChangesPage{}, s.err
	}
	return s.page, nil
}

func TestBoardChangesAPI(t *testing.T) {
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	sessionID := "01ARZ3NDEKTSV4RRFFQ69G5FS0"

	// 1. Service without BoardChangesProvider returns 503.
	baseHandler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture()})
	rec503 := httptest.NewRecorder()
	baseHandler.ServeHTTP(rec503, httptest.NewRequest(http.MethodGet, "/api/changes", nil))
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/changes without provider = %d, want 503", rec503.Code)
	}

	svc := &stubChangesBoardService{
		stubBoardService: stubBoardService{board: boardResultFixture()},
		page: domain.ChangesPage{
			Events: []domain.IssueEvent{
				{
					ID: 11, IssueID: &issueID, AttemptID: &attemptID, SessionID: &sessionID,
					EventType: "attempt_completed",
					Payload:   json.RawMessage(`{"target_issue_status":"review","secret_checkpoint":"DO_NOT_LEAK","lease_token":"tok"}`),
					CreatedAt: now,
				},
				{
					ID: 12, IssueID: &issueID, SessionID: &sessionID,
					EventType: "relation_added",
					Payload:   json.RawMessage(`{"relation_type":"blocks","description":"SECRET DESC"}`),
					CreatedAt: now,
				},
			},
			LatestEventID: 15,
			NextEventID:   12,
			HasMore:       true,
		},
	}
	handler := NewBoardHTTPHandler(svc)

	// 2. GET/HEAD parity, category mapping, and strict redaction.
	query := "/api/changes?since_event_id=10&limit=25&category=highlights"
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, query, nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body = %s", query, getRec.Code, getRec.Body.String())
	}
	if svc.lastInput.SinceEventID != 10 || svc.lastInput.Limit != 25 || len(svc.lastInput.EventTypes) == 0 {
		t.Fatalf("unexpected GetChanges input: %+v", svc.lastInput)
	}
	body := getRec.Body.String()
	for _, forbidden := range []string{"session_id", "payload", "lease_token", "DO_NOT_LEAK", "SECRET DESC", "comparison_value", sessionID} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("/api/changes leaked forbidden data %q in %s", forbidden, body)
		}
	}
	var resp BoardChangesResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Events) != 2 || !resp.HasMore || resp.CursorReset || resp.LatestEventID != 15 || resp.NextEventID != 12 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Events[0].Summary != "Attempt completed (to review)" || resp.Events[1].Summary != "Relation added (blocks)" {
		t.Fatalf("unexpected summaries: %+v", resp.Events)
	}

	headRec := httptest.NewRecorder()
	handler.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, query, nil))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 || headRec.Header().Get("Content-Length") != getRec.Header().Get("Content-Length") {
		t.Fatalf("HEAD /api/changes mismatch: code=%d len=%d CL=%s vs GET CL=%s", headRec.Code, headRec.Body.Len(), headRec.Header().Get("Content-Length"), getRec.Header().Get("Content-Length"))
	}

	// 3. 405 Method Not Allowed.
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/api/changes", nil))
	if postRec.Code != http.StatusMethodNotAllowed || postRec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST /api/changes = (%d, Allow=%q), want (405, GET, HEAD)", postRec.Code, postRec.Header().Get("Allow"))
	}

	// 4. Cursor expiration returns cursor_reset: true with empty events.
	resetRec := httptest.NewRecorder()
	handler.ServeHTTP(resetRec, httptest.NewRequest(http.MethodGet, "/api/changes?since_event_id=999", nil))
	if resetRec.Code != http.StatusOK {
		t.Fatalf("GET cursor reset status = %d", resetRec.Code)
	}
	var resetResp BoardChangesResponse
	if err := json.Unmarshal(resetRec.Body.Bytes(), &resetResp); err != nil {
		t.Fatal(err)
	}
	if !resetResp.CursorReset || len(resetResp.Events) != 0 || resetResp.HasMore || resetResp.LatestEventID != 15 {
		t.Fatalf("unexpected cursor_reset response: %+v", resetResp)
	}

	// 5. Invalid and malformed queries return 400 JSON error.
	for _, bad := range []string{
		"/api/changes?foo=bar",
		"/api/changes?since_event_id=-1",
		"/api/changes?since_event_id=abc",
		"/api/changes?since_event_id=1&since_event_id=2",
		"/api/changes?limit=-1",
		"/api/changes?limit=101",
		"/api/changes?category=bogus",
		"/api/changes?event_type=",
		"/api/changes?category=%ZZ",
		"/api/changes?category=all;limit=10",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Fatalf("GET %s = (%d, %s), want 400 JSON error", bad, rec.Code, rec.Body.String())
		}
	}
}

type stubHistoryBoardService struct {
	stubBoardService
	activityPage     domain.IssueActivity
	activityErr      error
	reservationsPage domain.ReservationList
	reservationsErr  error
	lastActivity     domain.GetIssueActivityInput
	lastReservations domain.ListResourceReservationsInput
}

func (s *stubHistoryBoardService) GetIssueActivity(_ context.Context, input domain.GetIssueActivityInput) (domain.IssueActivity, error) {
	s.lastActivity = input
	if s.activityErr != nil {
		return domain.IssueActivity{}, s.activityErr
	}
	return s.activityPage, nil
}

func (s *stubHistoryBoardService) ListReservations(_ context.Context, input domain.ListResourceReservationsInput) (domain.ReservationList, error) {
	s.lastReservations = input
	if s.reservationsErr != nil {
		return domain.ReservationList{}, s.reservationsErr
	}
	return s.reservationsPage, nil
}

func TestBoardIssueHistoryAPI(t *testing.T) {
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	resID := "01ARZ3NDEKTSV4RRFFQ69G5FR1"
	nextAct := "act-cursor-2"
	nextRes := "res-cursor-2"
	reason := domain.ReservationReleaseReasonCompleted

	// 1. Missing providers return 503.
	baseHandler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture()})
	for _, path := range []string{"/api/issues/ISSUE-1/activity", "/api/issues/ISSUE-1/reservations"} {
		rec := httptest.NewRecorder()
		baseHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET %s without provider = %d, want 503", path, rec.Code)
		}
	}

	svc := &stubHistoryBoardService{
		stubBoardService: stubBoardService{board: boardResultFixture()},
		activityPage: domain.IssueActivity{
			Items: []domain.ActivityItem{
				{
					EntityType: domain.ActivityEntityTypeComment,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FC1",
					IssueID:    issueID,
					OccurredAt: now,
					Comment:    &domain.Comment{Content: "Activity entry 1"},
				},
			},
			NextCursor: &nextAct,
			HasMore:    true,
		},
		reservationsPage: domain.ReservationList{
			Items: []domain.Reservation{
				{
					ID: resID, IssueID: issueID, AttemptID: attemptID,
					Kind: domain.ResourceKindFile, DisplayValue: "internal/foo.go",
					ComparisonValue: "SECRET_COMPARISON_VALUE",
					Status:          domain.ReservationStatusReleased,
					CreatedAt:       now, ReleasedAt: &now, ReleaseReason: &reason,
				},
			},
			NextCursor: &nextRes,
			HasMore:    true,
		},
	}
	handler := NewBoardHTTPHandler(svc)

	// 2. GET/HEAD parity and strict redaction on both routes.
	for _, tc := range []struct {
		path      string
		forbidden []string
	}{
		{"/api/issues/ISSUE-1/activity?limit=15&order=newest_first&cursor=prev", []string{"ComparisonValue", "comparison_value", "lease_token", "session_id"}},
		{"/api/issues/ISSUE-1/reservations?limit=15&status=released&cursor=prev", []string{"SECRET_COMPARISON_VALUE", "comparison_value", "lease_token", "session_id"}},
	} {
		getRec := httptest.NewRecorder()
		handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if getRec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, body = %s", tc.path, getRec.Code, getRec.Body.String())
		}
		for _, bad := range tc.forbidden {
			if strings.Contains(getRec.Body.String(), bad) {
				t.Fatalf("GET %s leaked %q in %s", tc.path, bad, getRec.Body.String())
			}
		}
		headRec := httptest.NewRecorder()
		handler.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, tc.path, nil))
		if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 || headRec.Header().Get("Content-Length") != getRec.Header().Get("Content-Length") {
			t.Fatalf("HEAD %s mismatch", tc.path)
		}
	}

	// 3. Method 405, unknown subresource 404, invalid queries 400.
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/api/issues/ISSUE-1/activity", nil))
	if postRec.Code != http.StatusMethodNotAllowed || postRec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST activity = (%d, %q), want (405, GET, HEAD)", postRec.Code, postRec.Header().Get("Allow"))
	}
	notFoundRec := httptest.NewRecorder()
	handler.ServeHTTP(notFoundRec, httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-1/unknown", nil))
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown subresource = %d, want 404", notFoundRec.Code)
	}
	for _, bad := range []string{
		"/api/issues/ISSUE-1/activity?limit=101",
		"/api/issues/ISSUE-1/activity?order=oldest_first",
		"/api/issues/ISSUE-1/activity?foo=bar",
		"/api/issues/ISSUE-1/activity?cursor=%ZZ",
		"/api/issues/ISSUE-1/reservations?limit=101",
		"/api/issues/ISSUE-1/reservations?status=bogus",
		"/api/issues/ISSUE-1/reservations?status=active&status=released",
		"/api/issues/ISSUE-1/reservations?status=all;limit=5",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Fatalf("GET %s = (%d, %s), want 400 JSON error", bad, rec.Code, rec.Body.String())
		}
	}

	// 4. Missing issue maps CodeIssueNotFound -> 404.
	svc.activityErr = domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
	svc.reservationsErr = domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
	for _, path := range []string{"/api/issues/ISSUE-999/activity", "/api/issues/ISSUE-999/reservations"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s missing issue = %d, want 404", path, rec.Code)
		}
	}
}

func TestBoardEnrichedFieldsProjectNameETagsAndRedaction(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	projectID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
	projectName := "Rhizome Demo"
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	resumeID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	reviewID := "01ARZ3NDEKTSV4RRFFQ69G5FA4"
	targetID := "01ARZ3NDEKTSV4RRFFQ69G5FA5"
	lastCheckpoint := now.Add(-2 * time.Minute)
	sessionID := "01ARZ3NDEKTSV4RRFFQ69G5FS0"

	makeFixtures := func() (domain.BoardResult, domain.IssueDetail) {
		pName := projectName
		rID := resumeID
		lc := lastCheckpoint
		rev := domain.ReviewRequest{
			ID: reviewID, IssueID: issueID, TargetID: targetID,
			TargetIssueVersion: 3, TargetEventID: 17,
			Purposes: []string{"implementation", "security"},
			Status:   domain.ReviewRequestStatusOpen,
			Version:  1, CreatedAt: now.Add(-time.Minute),
		}
		board := domain.BoardResult{
			ProjectID:    projectID,
			ProjectName:  &pName,
			GeneratedAt:  now,
			StatusCounts: []domain.EffectiveStatusCount{{EffectiveStatus: domain.EffectiveStatusReady, Count: 1}},
			ActiveAttempts: []domain.ActiveAttemptSummary{{
				AttemptID: attemptID, IssueID: issueID, IssueDisplayID: "ISSUE-1", IssueTitle: "Active",
				Kind: domain.AttemptKindWork, StartedAt: now.Add(-10 * time.Minute), LeaseExpiresAt: now.Add(10 * time.Minute),
				CheckpointCount: 2, LastCheckpointAt: &lc,
			}},
			AttemptGates:       []domain.AttemptGateProgress{},
			ActiveReservations: []domain.Reservation{},
			BlockedIssues:      []domain.IssueProjection{},
			ReviewRequests:     []domain.ReviewRequest{rev},
			ReviewStates: map[string]domain.BoardReviewState{
				reviewID: {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true},
			},
			EntryPointPrompts: []domain.BoardEntryPointPrompt{{
				IssueID: issueID, DisplayID: "ISSUE-1", IssueType: domain.TypeTask,
				IsClaimable: true, IsBlocked: false, ResumeAttemptID: &rID,
				Review: &domain.IssuePromptReview{
					Request: rev, IssueDisplayID: "ISSUE-1", IssueTitle: "Active",
					TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true,
				},
			}},
			PlanningGraph:   domain.GraphResult{Nodes: []domain.IssueProjection{}, Edges: []domain.GraphEdge{}, EntryPoints: []string{issueID}, BlockingNodes: []string{}},
			IssueDisplayIDs: map[string]string{issueID: "ISSUE-1"},
			IssueTitles:     map[string]string{issueID: "Active"},
		}
		state := domain.BoardReviewState{TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true}
		decision := domain.Decision{
			ID: "01ARZ3NDEKTSV4RRFFQ69G5FD1", IssueID: &issueID,
			Title: "Use snapshots", Summary: "single read tx", Content: "body",
			Status: domain.DecisionStatusActive, CreatedAt: now,
		}
		detail := domain.IssueDetail{
			ProjectID:       projectID,
			ProjectName:     &pName,
			Issue:           domain.Issue{ID: issueID, DisplayID: "ISSUE-1", SequenceNo: 1, Type: domain.TypeTask, Title: "Active", Status: domain.StatusReady, Priority: domain.PriorityMedium, Version: 1, CreatedAt: now, UpdatedAt: now},
			Graph:           domain.GraphResult{Nodes: []domain.IssueProjection{}, Edges: []domain.GraphEdge{}},
			Activity:        domain.IssueActivity{Items: []domain.ActivityItem{}},
			OpenReview:      &rev,
			OpenReviewState: &state,
			LatestDecision:  &decision,
			Decisions:       []domain.Decision{decision},
			Reservations:    []domain.ReservationSummary{},
		}
		return board, detail
	}

	board, detail := makeFixtures()
	handler := NewBoardHTTPHandler(&stubBoardService{board: board, detail: detail})

	// /api/board fields, purposes non-aliasing, 200/304 validator.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/board", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/board = %d", rec.Code)
	}
	boardETag := rec.Header().Get("ETag")
	var apiBoard BoardResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &apiBoard); err != nil {
		t.Fatal(err)
	}
	if apiBoard.ProjectName == nil || *apiBoard.ProjectName != projectName {
		t.Fatalf("apiBoard.ProjectName = %#v, want %q", apiBoard.ProjectName, projectName)
	}
	if apiBoard.ActiveAttempts[0].CheckpointCount != 2 || apiBoard.ActiveAttempts[0].LastCheckpointAt == nil || !apiBoard.ActiveAttempts[0].LastCheckpointAt.Equal(lastCheckpoint) {
		t.Fatalf("unexpected active attempt progress: %+v", apiBoard.ActiveAttempts[0])
	}
	if !reflect.DeepEqual(apiBoard.ReviewRequests[0].Purposes, []string{"implementation", "security"}) {
		t.Fatalf("unexpected review purposes: %+v", apiBoard.ReviewRequests[0].Purposes)
	}
	if len(apiBoard.EntryPointPrompts) != 1 || apiBoard.EntryPointPrompts[0].ResumeAttemptID == nil || *apiBoard.EntryPointPrompts[0].ResumeAttemptID != resumeID || apiBoard.EntryPointPrompts[0].Review == nil {
		t.Fatalf("unexpected entry_point_prompts: %+v", apiBoard.EntryPointPrompts)
	}
	condReq := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	condReq.Header.Set("If-None-Match", boardETag)
	condRec := httptest.NewRecorder()
	handler.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("conditional GET /api/board = %d, want 304", condRec.Code)
	}

	// Verify entry_point_prompts is always serialized as [] when empty, and unset project_name is omitted.
	emptyBoard, emptyDetail := makeFixtures()
	emptyBoard.ProjectName = nil
	emptyBoard.EntryPointPrompts = nil
	emptyJSON, err := json.Marshal(boardResponseFromDomain(emptyBoard))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(emptyJSON), `"entry_point_prompts":[]`) || strings.Contains(string(emptyJSON), `"project_name"`) {
		t.Fatalf("unexpected empty board JSON: %s", emptyJSON)
	}
	emptyDetail.ProjectName = nil
	emptyDetailJSON, _, err := issueDetailJSON(emptyDetail)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(emptyDetailJSON), `"project_name"`) {
		t.Fatalf("unset detail project_name leaked: %s", emptyDetailJSON)
	}

	// Verify /search bootstrap includes project_name only when non-empty.
	searchRec := httptest.NewRecorder()
	handler.ServeHTTP(searchRec, httptest.NewRequest(http.MethodGet, "/search", nil))
	if searchRec.Code != http.StatusOK {
		t.Fatalf("GET /search = %d", searchRec.Code)
	}
	if !strings.Contains(html.UnescapeString(searchRec.Body.String()), `"project_name":"Rhizome Demo"`) {
		t.Fatalf("/search bootstrap missing project_name")
	}
	blank := "   "
	emptyBoard.ProjectName = &blank
	blankSearchHTML, err := renderSearchPageAppHTML(emptyBoard, domain.SearchInput{}, domain.SearchPage{}, servedBoardSearchState{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html.UnescapeString(blankSearchHTML), `"project_name"`) {
		t.Fatalf("blank project_name leaked into /search bootstrap")
	}
	nilBoardETag := semanticBoardETag(func() domain.BoardResult { b := emptyBoard; b.ProjectName = nil; return b }())
	if blankBoardETag := semanticBoardETag(emptyBoard); blankBoardETag != nilBoardETag {
		t.Fatalf("blank project_name changed semanticBoardETag: got %q, want %q", blankBoardETag, nilBoardETag)
	}
	blankBoardJSON, err := json.Marshal(boardResponseFromDomain(emptyBoard))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blankBoardJSON), `"project_name"`) {
		t.Fatalf("blank project_name leaked into board JSON: %s", blankBoardJSON)
	}
	emptyDetail.ProjectName = &blank
	blankDetailJSON, blankDetailETag, err := issueDetailJSON(emptyDetail)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blankDetailJSON), `"project_name"`) {
		t.Fatalf("blank project_name leaked into issue detail JSON: %s", blankDetailJSON)
	}
	nilDetail := emptyDetail
	nilDetail.ProjectName = nil
	_, nilDetailETag, err := issueDetailJSON(nilDetail)
	if err != nil {
		t.Fatal(err)
	}
	if blankDetailETag != nilDetailETag {
		t.Fatalf("blank project_name changed issueDetail ETag: got %q, want %q", blankDetailETag, nilDetailETag)
	}

	// Semantic board ETag changes for every new field.
	for name, mutate := range map[string]func(*domain.BoardResult){
		"project_name": func(b *domain.BoardResult) {
			next := "Renamed Project"
			b.ProjectName = &next
		},
		"checkpoint_count": func(b *domain.BoardResult) {
			b.ActiveAttempts[0].CheckpointCount = 3
		},
		"last_checkpoint_at": func(b *domain.BoardResult) {
			next := lastCheckpoint.Add(time.Minute)
			b.ActiveAttempts[0].LastCheckpointAt = &next
		},
		"review_purposes": func(b *domain.BoardResult) {
			b.ReviewRequests[0].Purposes = []string{"implementation"}
		},
		"entry_point_claimable": func(b *domain.BoardResult) {
			b.EntryPointPrompts[0].IsClaimable = false
		},
		"entry_point_blocked": func(b *domain.BoardResult) {
			b.EntryPointPrompts[0].IsBlocked = true
		},
		"entry_point_resume": func(b *domain.BoardResult) {
			b.EntryPointPrompts[0].ResumeAttemptID = nil
		},
		"entry_point_review_purposes": func(b *domain.BoardResult) {
			b.EntryPointPrompts[0].Review.Request.Purposes = []string{"security"}
		},
		"entry_point_review_freshness": func(b *domain.BoardResult) {
			b.EntryPointPrompts[0].Review.TargetFreshness = domain.ReviewTargetFreshnessStale
		},
		"entry_point_review_claimable": func(b *domain.BoardResult) {
			b.EntryPointPrompts[0].Review.ReviewClaimable = false
		},
	} {
		b, _ := makeFixtures()
		mutate(&b)
		if got := semanticBoardETag(b); got == boardETag {
			t.Fatalf("semanticBoardETag unchanged after mutating %s", name)
		}
	}

	// Cloned purposes slice must not alias domain slice.
	clonedDTO := boardReviewRequestFromDomain(board.ReviewRequests[0], "ISSUE-1", "Active", board.ReviewStates[reviewID], true)
	clonedDTO.Purposes[0] = "MUTATED"
	if board.ReviewRequests[0].Purposes[0] != "implementation" {
		t.Fatal("boardReviewRequestFromDomain aliased Purposes slice")
	}

	// Issue detail ETag changes for project_name, OpenReviewState, and Decisions.
	_, baseDetailETag, err := issueDetailJSON(detail)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*domain.IssueDetail){
		"project_name": func(d *domain.IssueDetail) {
			next := "Other Project"
			d.ProjectName = &next
		},
		"open_review_state_freshness": func(d *domain.IssueDetail) {
			s := domain.BoardReviewState{TargetFreshness: domain.ReviewTargetFreshnessStale, ReviewClaimable: false}
			d.OpenReviewState = &s
		},
		"decisions": func(d *domain.IssueDetail) {
			d.Decisions = []domain.Decision{}
		},
	} {
		_, d := makeFixtures()
		mutate(&d)
		_, nextETag, err := issueDetailJSON(d)
		if err != nil {
			t.Fatal(err)
		}
		if nextETag == baseDetailETag {
			t.Fatalf("issueDetailJSON ETag unchanged after mutating %s", name)
		}
	}

	// /api/changes emits issue_display_id and issue_title while keeping strict redaction.
	changesSvc := &stubChangesBoardService{
		stubBoardService: stubBoardService{board: board},
		page: domain.ChangesPage{
			Events: []domain.IssueEvent{
				{ID: 1, IssueID: &issueID, SessionID: &sessionID, EventType: "status_changed", Payload: json.RawMessage(`{"to_status":"review","secret":"HIDE"}`), CreatedAt: now},
				{ID: 2, EventType: "project_updated", Payload: json.RawMessage(`{}`), CreatedAt: now},
			},
			IssueDisplayIDs: map[string]string{issueID: "ISSUE-1"},
			IssueTitles:     map[string]string{issueID: "Active Issue Title"},
			LatestEventID:   2,
			NextEventID:     2,
		},
	}
	changesRec := httptest.NewRecorder()
	NewBoardHTTPHandler(changesSvc).ServeHTTP(changesRec, httptest.NewRequest(http.MethodGet, "/api/changes", nil))
	if changesRec.Code != http.StatusOK {
		t.Fatalf("GET /api/changes = %d", changesRec.Code)
	}
	if strings.Contains(changesRec.Body.String(), "HIDE") || strings.Contains(changesRec.Body.String(), sessionID) {
		t.Fatalf("/api/changes leaked secret or session_id: %s", changesRec.Body.String())
	}
	var changesResp BoardChangesResponse
	if err := json.Unmarshal(changesRec.Body.Bytes(), &changesResp); err != nil {
		t.Fatal(err)
	}
	if changesResp.Events[0].IssueDisplayID == nil || *changesResp.Events[0].IssueDisplayID != "ISSUE-1" ||
		changesResp.Events[0].IssueTitle == nil || *changesResp.Events[0].IssueTitle != "Active Issue Title" {
		t.Fatalf("unexpected event metadata: %+v", changesResp.Events[0])
	}
	if changesResp.Events[1].IssueDisplayID != nil || changesResp.Events[1].IssueTitle != nil {
		t.Fatalf("project-level event unexpectedly had issue metadata: %+v", changesResp.Events[1])
	}
}

func TestBoardIssueActivityEntityTypeFilterAndEnrichedSummaries(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	sessionID := "01ARZ3NDEKTSV4RRFFQ69G5FS9"
	workerLabel := "worker-1"
	resultSummary := "implemented feature"
	failure := domain.FailureReasonTestsFailed
	interruption := domain.InterruptionReasonHandoff

	svc := &stubHistoryBoardService{
		stubBoardService: stubBoardService{board: boardResultFixture()},
		activityPage: domain.IssueActivity{
			Items: []domain.ActivityItem{
				{
					EntityType: domain.ActivityEntityTypeDecision,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FD1",
					IssueID:    issueID,
					OccurredAt: now,
					Decision:   &domain.Decision{Title: "Adopt SQLite", Summary: "single-file WAL"},
				},
				{
					EntityType: domain.ActivityEntityTypeDecision,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FD2",
					IssueID:    issueID,
					OccurredAt: now,
					Decision:   &domain.Decision{Title: "Same text", Summary: "Same text"},
				},
				{
					EntityType: domain.ActivityEntityTypeDecision,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FD3",
					IssueID:    issueID,
					OccurredAt: now,
					Decision:   &domain.Decision{Summary: "Summary only"},
				},
				{
					EntityType: domain.ActivityEntityTypeAttempt,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FA2",
					IssueID:    issueID,
					OccurredAt: now,
					Attempt: &domain.WorkAttempt{
						Kind: domain.AttemptKindWork, Status: domain.AttemptStatusCompleted,
						SessionID: &sessionID, AgentLabel: &workerLabel, ResultSummary: &resultSummary,
					},
				},
				{
					EntityType: domain.ActivityEntityTypeAttempt,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FA3",
					IssueID:    issueID,
					OccurredAt: now,
					Attempt: &domain.WorkAttempt{
						Kind: domain.AttemptKindReview, Status: domain.AttemptStatusActive,
						SessionID: &sessionID,
					},
				},
				{
					EntityType: domain.ActivityEntityTypeAttempt,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FA4",
					IssueID:    issueID,
					OccurredAt: now,
					Attempt: &domain.WorkAttempt{
						Kind: domain.AttemptKindWork, Status: domain.AttemptStatusFailed,
						FailureReasonCode: &failure,
					},
				},
				{
					EntityType: domain.ActivityEntityTypeAttempt,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FA5",
					IssueID:    issueID,
					OccurredAt: now,
					Attempt: &domain.WorkAttempt{
						Kind: domain.AttemptKindWork, Status: domain.AttemptStatusInterrupted,
						InterruptionReasonCode: &interruption,
					},
				},
				{
					EntityType: domain.ActivityEntityTypeReview,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FR1",
					IssueID:    issueID,
					OccurredAt: now,
					Review: &domain.ReviewRequest{
						Status: domain.ReviewRequestStatusOpen, TargetIssueVersion: 3,
						Purposes: []string{"implementation"},
					},
				},
				{
					EntityType: domain.ActivityEntityTypeReview,
					EntityID:   "01ARZ3NDEKTSV4RRFFQ69G5FR2",
					IssueID:    issueID,
					OccurredAt: now,
					Review: &domain.ReviewRequest{
						Status: domain.ReviewRequestStatusApproved, TargetIssueVersion: 2,
					},
				},
			},
		},
	}
	handler := NewBoardHTTPHandler(svc)

	// Valid repeatable entity_type mapping to ActivityCategory.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-1/activity?entity_type=decision&entity_type=attempt&entity_type=review&entity_type=attempt_note&entity_type=gate_evidence", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET activity with valid entity_type = %d, body = %s", rec.Code, rec.Body.String())
	}
	wantTypes := []domain.ActivityCategory{
		domain.ActivityCategoryDecisions,
		domain.ActivityCategoryAttempts,
		domain.ActivityCategoryReviews,
		domain.ActivityCategoryAttemptNotes,
		domain.ActivityCategoryGateEvidence,
	}
	if !reflect.DeepEqual(svc.lastActivity.Types, wantTypes) {
		t.Fatalf("mapped Types = %#v, want %#v", svc.lastActivity.Types, wantTypes)
	}
	if strings.Contains(rec.Body.String(), sessionID) || strings.Contains(rec.Body.String(), "session_id") {
		t.Fatalf("activity summary leaked session_id: %s", rec.Body.String())
	}
	var resp BoardIssueActivityResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	wantSummaries := []string{
		"Adopt SQLite — single-file WAL",
		"Same text",
		"Summary only",
		"work attempt (completed, worker-1): implemented feature",
		"review attempt (active)",
		"work attempt (failed): tests_failed",
		"work attempt (interrupted): handoff",
		"review open (v3, implementation)",
		"review approved (v2)",
	}
	for i, want := range wantSummaries {
		if resp.Items[i].Summary != want {
			t.Fatalf("summary[%d] = %q, want %q", i, resp.Items[i].Summary, want)
		}
	}

	// Reject empty, unknown, and duplicate entity_type values with 400 JSON.
	for _, bad := range []string{
		"/api/issues/ISSUE-1/activity?entity_type=",
		"/api/issues/ISSUE-1/activity?entity_type=bogus",
		"/api/issues/ISSUE-1/activity?entity_type=comments",
		"/api/issues/ISSUE-1/activity?entity_type=comment&entity_type=comment",
	} {
		badRec := httptest.NewRecorder()
		handler.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, bad, nil))
		if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), `"error"`) {
			t.Fatalf("GET %s = (%d, %s), want 400 JSON error", bad, badRec.Code, badRec.Body.String())
		}
	}
}

func TestBoardIssueListParentIssueIDFilter(t *testing.T) {
	svc := &stubIssueListBoardService{
		stubBoardService: stubBoardService{board: boardResultFixture()},
		page:             domain.IssueList{Items: []domain.IssueProjection{}},
	}
	handler := NewBoardHTTPHandler(svc)

	const ulid = "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"parent_issue_id=ISSUE-7", "ISSUE-7"},
		{"parent_issue_id=issue-12", "ISSUE-12"},
		{"parent_issue_id=" + ulid, ulid},
	} {
		svc.lastInput = domain.ListIssuesInput{}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/issue-list?"+tc.query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/issue-list?%s = %d, body = %s", tc.query, rec.Code, rec.Body.String())
		}
		if svc.lastInput.ParentIssueID == nil || *svc.lastInput.ParentIssueID != tc.want {
			t.Fatalf("parent_issue_id for %q = %v, want %q", tc.query, svc.lastInput.ParentIssueID, tc.want)
		}
	}

	for _, bad := range []string{
		"/api/issue-list?parent_issue_id=",
		"/api/issue-list?parent_issue_id=not-an-id",
		"/api/issue-list?parent_issue_id=ISSUE-1&parent_issue_id=ISSUE-2",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Fatalf("GET %s = (%d, %s), want 400 JSON error", bad, rec.Code, rec.Body.String())
		}
	}
}

type stubGraphBoardService struct {
	stubBoardService
	issues        map[string]domain.Issue
	projections   map[string]domain.IssueProjection
	listPages     []domain.IssueList
	listCalls     []domain.ListIssuesInput
	issueGraph    domain.GraphResult
	issueGraphErr error
	planningGraph domain.GraphResult
	planningErr   error
	lastIssueReq  domain.GetIssueGraphInput
	lastPlanReqs  []domain.GetPlanningGraphInput
	listErr       error
	getIssueErr   error
}

func (s *stubGraphBoardService) GetIssue(_ context.Context, identifier string) (domain.Issue, error) {
	if s.getIssueErr != nil {
		return domain.Issue{}, s.getIssueErr
	}
	if issue, ok := s.issues[identifier]; ok {
		return issue, nil
	}
	for _, issue := range s.issues {
		if strings.EqualFold(issue.DisplayID, identifier) {
			return issue, nil
		}
	}
	return domain.Issue{}, domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
}

func (s *stubGraphBoardService) GetIssueProjection(_ context.Context, identifier string) (domain.IssueProjection, error) {
	if proj, ok := s.projections[identifier]; ok {
		return proj, nil
	}
	for _, proj := range s.projections {
		if strings.EqualFold(proj.DisplayID, identifier) {
			return proj, nil
		}
	}
	return domain.IssueProjection{}, domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
}

func (s *stubGraphBoardService) ListIssues(_ context.Context, input domain.ListIssuesInput) (domain.IssueList, error) {
	s.listCalls = append(s.listCalls, input)
	if s.listErr != nil {
		return domain.IssueList{}, s.listErr
	}
	idx := len(s.listCalls) - 1
	if idx < len(s.listPages) {
		return s.listPages[idx], nil
	}
	return domain.IssueList{Items: []domain.IssueProjection{}}, nil
}

func (s *stubGraphBoardService) GetIssueGraph(_ context.Context, input domain.GetIssueGraphInput) (domain.GraphResult, error) {
	s.lastIssueReq = input
	if s.issueGraphErr != nil {
		return domain.GraphResult{}, s.issueGraphErr
	}
	return s.issueGraph, nil
}

func (s *stubGraphBoardService) GetPlanningGraph(_ context.Context, input domain.GetPlanningGraphInput) (domain.GraphResult, error) {
	s.lastPlanReqs = append(s.lastPlanReqs, input)
	if s.planningErr != nil {
		return domain.GraphResult{}, s.planningErr
	}
	return s.planningGraph, nil
}

func TestBoardGraphAPIContractAndScoping(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	desc := "SECRET_GRAPH_DESCRIPTION"
	ac := "SECRET_GRAPH_AC"
	sess := "01ARZ3NDEKTSV4RRFFQ69G5FS1"
	archivedAt := now

	epicID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	childOpenID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	childDoneID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	outsideID := "01ARZ3NDEKTSV4RRFFQ69G5FA4"
	archivedID := "01ARZ3NDEKTSV4RRFFQ69G5FA5"

	makeProj := func(id, display string, seq int64, typ domain.Type, status domain.Status, eff domain.EffectiveStatus, parent *string, claimable bool) domain.IssueProjection {
		return domain.IssueProjection{
			Issue: domain.Issue{
				ID: id, DisplayID: display, SequenceNo: seq, Type: typ, Title: display + " title",
				Description: &desc, AcceptanceCriteria: &ac, Status: status, Priority: domain.PriorityMedium,
				ParentID: parent, Version: 1, CreatedAt: now, UpdatedAt: now,
				CreatedBySessionID: &sess, ArchivedBySessionID: &sess,
			},
			EffectiveStatus: eff,
			IsClaimable:     claimable,
		}
	}

	epicProj := makeProj(epicID, "ISSUE-1", 1, domain.TypeEpic, domain.StatusDone, domain.EffectiveStatusDone, nil, false)
	childOpenProj := makeProj(childOpenID, "ISSUE-2", 2, domain.TypeTask, domain.StatusReady, domain.EffectiveStatusReady, &epicID, true)
	childDoneProj := makeProj(childDoneID, "ISSUE-3", 3, domain.TypeTask, domain.StatusDone, domain.EffectiveStatusDone, &epicID, false)
	outsideProj := makeProj(outsideID, "ISSUE-4", 4, domain.TypeTask, domain.StatusReady, domain.EffectiveStatusReady, nil, true)
	archivedIssue := domain.Issue{ID: archivedID, DisplayID: "ISSUE-5", Type: domain.TypeEpic, Status: domain.StatusDone, ArchivedAt: &archivedAt}

	// 1. 503 when BoardGraphProvider is not implemented.
	unavailHandler := NewBoardHTTPHandler(&stubBoardService{board: boardResultFixture()})
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := httptest.NewRecorder()
		unavailHandler.ServeHTTP(rec, httptest.NewRequest(method, "/api/graph", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s /api/graph without provider = %d, want 503", method, rec.Code)
		}
		if method == http.MethodHead && rec.Body.Len() != 0 {
			t.Fatalf("HEAD /api/graph 503 returned body")
		}
	}

	// 2. Method enforcement and security headers.
	svc := &stubGraphBoardService{
		stubBoardService: stubBoardService{board: boardResultFixture()},
		issues: map[string]domain.Issue{
			epicID:      epicProj.Issue,
			childOpenID: childOpenProj.Issue,
			childDoneID: childDoneProj.Issue,
			outsideID:   outsideProj.Issue,
			archivedID:  archivedIssue,
		},
		projections: map[string]domain.IssueProjection{
			epicID:      epicProj,
			childOpenID: childOpenProj,
			childDoneID: childDoneProj,
			outsideID:   outsideProj,
		},
		listPages: []domain.IssueList{
			{Items: []domain.IssueProjection{childOpenProj, childDoneProj}},
		},
		planningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{epicProj, childOpenProj, outsideProj},
			Edges: []domain.GraphEdge{
				{SourceIssueID: epicID, TargetIssueID: childOpenID, Type: "contains"},
				{SourceIssueID: childOpenID, TargetIssueID: outsideID, Type: "blocks"},
				{SourceIssueID: outsideID, TargetIssueID: childOpenID, Type: "related_to"},
				{SourceIssueID: outsideID, TargetIssueID: epicID, Type: "duplicates"},
			},
			EntryPoints: []string{childOpenID, outsideID},
			Summary:     domain.GraphSummary{NodeCount: 3, EdgeCount: 4, EntryPointCount: 2, BlockingNodeCount: 1},
		},
	}
	handler := NewBoardHTTPHandler(svc)

	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/api/graph", nil))
	if postRec.Code != http.StatusMethodNotAllowed || postRec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST /api/graph = (%d, Allow=%q), want 405 GET, HEAD", postRec.Code, postRec.Header().Get("Allow"))
	}

	// 3. Unscoped mode: defaults, filtering, recomputed summary, ETag/304, HEAD parity, redaction.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/graph?depth=2&max_nodes=50&include_hierarchy=false&relation_type=blocks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET unscoped /api/graph = %d, %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing security headers on /api/graph: %+v", rec.Header())
	}
	body := rec.Body.String()
	for _, forbidden := range []string{desc, ac, sess, "description", "acceptance_criteria", "created_by_session_id", "archived_by_session_id", "lease_token", "comparison_value", `"scope"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("unscoped /api/graph leaked %q: %s", forbidden, body)
		}
	}
	var unscoped BoardGraphAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &unscoped); err != nil {
		t.Fatal(err)
	}
	if len(unscoped.Edges) != 1 || unscoped.Edges[0].Type != "blocks" || unscoped.Summary.EdgeCount != 1 || unscoped.Summary.BlockingNodeCount != 1 {
		t.Fatalf("unexpected unscoped filtered response: %+v", unscoped)
	}
	if svc.lastPlanReqs[0].Depth == nil || *svc.lastPlanReqs[0].Depth != 2 || svc.lastPlanReqs[0].MaxNodes == nil || *svc.lastPlanReqs[0].MaxNodes != 50 || *svc.lastPlanReqs[0].IncludeRelated {
		t.Fatalf("unexpected GetPlanningGraph input: %+v", svc.lastPlanReqs[0])
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag header")
	}
	headRec := httptest.NewRecorder()
	handler.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/api/graph?depth=2&max_nodes=50&include_hierarchy=false&relation_type=blocks", nil))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 || headRec.Header().Get("ETag") != etag || headRec.Header().Get("Content-Length") != rec.Header().Get("Content-Length") {
		t.Fatalf("HEAD mismatch: code=%d len=%d etag=%q cl=%q", headRec.Code, headRec.Body.Len(), headRec.Header().Get("ETag"), headRec.Header().Get("Content-Length"))
	}
	notModReq := httptest.NewRequest(http.MethodGet, "/api/graph?depth=2&max_nodes=50&include_hierarchy=false&relation_type=blocks", nil)
	notModReq.Header.Set("If-None-Match", etag)
	notModRec := httptest.NewRecorder()
	handler.ServeHTTP(notModRec, notModReq)
	if notModRec.Code != http.StatusNotModified || notModRec.Body.Len() != 0 || notModRec.Header().Get("ETag") != etag {
		t.Fatalf("304 mismatch: code=%d len=%d etag=%q", notModRec.Code, notModRec.Body.Len(), notModRec.Header().Get("ETag"))
	}

	// Mutating graph changes ETag.
	svc.planningGraph.Edges = append(svc.planningGraph.Edges, domain.GraphEdge{SourceIssueID: childOpenID, TargetIssueID: epicID, Type: "blocks"})
	mutRec := httptest.NewRecorder()
	handler.ServeHTTP(mutRec, httptest.NewRequest(http.MethodGet, "/api/graph?depth=2&max_nodes=50&include_hierarchy=false&relation_type=blocks", nil))
	if mutRec.Header().Get("ETag") == etag {
		t.Fatalf("ETag did not change after graph mutation: %q", etag)
	}

	// Unscoped with relation_type=related_to sets IncludeRelated=true.
	svc.lastPlanReqs = nil
	relRec := httptest.NewRecorder()
	handler.ServeHTTP(relRec, httptest.NewRequest(http.MethodGet, "/api/graph?relation_type=related_to", nil))
	if relRec.Code != http.StatusOK || len(svc.lastPlanReqs) != 1 || !*svc.lastPlanReqs[0].IncludeRelated {
		t.Fatalf("unscoped related_to request failed: code=%d reqs=%+v", relRec.Code, svc.lastPlanReqs)
	}

	// 4. Epic mode: retain done epic root when include_terminal=false, omit done child,
	// synthesize contains edges, count cross-boundary edges, filter relation types.
	svc.listCalls = nil
	svc.issueGraph = domain.GraphResult{Nodes: []domain.IssueProjection{epicProj, childOpenProj}, Edges: nil}
	epicRec := httptest.NewRecorder()
	handler.ServeHTTP(epicRec, httptest.NewRequest(http.MethodGet, "/api/graph?epic=issue-1&relation_type=blocks", nil))
	if epicRec.Code != http.StatusOK {
		t.Fatalf("GET epic graph = %d, %s", epicRec.Code, epicRec.Body.String())
	}
	var epicResp BoardGraphAPIResponse
	if err := json.Unmarshal(epicRec.Body.Bytes(), &epicResp); err != nil {
		t.Fatal(err)
	}
	if epicResp.Scope == nil || epicResp.Scope.Kind != "epic" || epicResp.Scope.RootID != epicID || epicResp.Scope.RootDisplayID != "ISSUE-1" {
		t.Fatalf("unexpected epic scope: %+v", epicResp.Scope)
	}
	if len(epicResp.Nodes) != 2 || epicResp.Nodes[0].ID != epicID || epicResp.Nodes[1].ID != childOpenID {
		t.Fatalf("unexpected epic nodes (want done root + open child): %+v", epicResp.Nodes)
	}
	wantEpicEdges := []domain.GraphEdge{
		{SourceIssueID: childOpenID, TargetIssueID: epicID, Type: "blocks"},
		{SourceIssueID: epicID, TargetIssueID: childOpenID, Type: "contains"},
	}
	if !reflect.DeepEqual(epicResp.Edges, wantEpicEdges) {
		t.Fatalf("epic edges = %+v, want %+v", epicResp.Edges, wantEpicEdges)
	}
	// Cross-boundary counts: childOpen->outside (blocks) is outgoing; childOpen->epic (blocks) is intra;
	// related_to and duplicates are filtered out by relation_type=blocks.
	if epicResp.Scope.CrossBoundaryIncoming != 0 || epicResp.Scope.CrossBoundaryOutgoing != 1 {
		t.Fatalf("unexpected epic cross-boundary counts: %+v", epicResp.Scope)
	}

	// Epic mode with include_terminal=true and max_nodes=2 truncates with node_limit.
	svc.listCalls = nil
	truncRec := httptest.NewRecorder()
	handler.ServeHTTP(truncRec, httptest.NewRequest(http.MethodGet, "/api/graph?epic=ISSUE-1&include_terminal=true&max_nodes=2&include_hierarchy=false", nil))
	if truncRec.Code != http.StatusOK {
		t.Fatalf("GET truncated epic graph = %d, %s", truncRec.Code, truncRec.Body.String())
	}
	var truncResp BoardGraphAPIResponse
	if err := json.Unmarshal(truncRec.Body.Bytes(), &truncResp); err != nil {
		t.Fatal(err)
	}
	if !truncResp.Truncated || truncResp.TruncationReason == nil || *truncResp.TruncationReason != "node_limit" || truncResp.RetainedNodeCount != 2 {
		t.Fatalf("expected truncated node_limit response, got %+v", truncResp)
	}
	for _, e := range truncResp.Edges {
		if e.Type == "contains" {
			t.Fatalf("include_hierarchy=false returned contains edge: %+v", truncResp.Edges)
		}
	}

	// 5. Root mode.
	rootReason := "node_limit"
	svc.issueGraph = domain.GraphResult{
		Nodes:            []domain.IssueProjection{childOpenProj},
		Edges:            []domain.GraphEdge{},
		Truncated:        true,
		TruncationReason: &rootReason,
	}
	rootRec := httptest.NewRecorder()
	handler.ServeHTTP(rootRec, httptest.NewRequest(http.MethodGet, "/api/graph?root=ISSUE-2&depth=1&max_nodes=10&include_terminal=1&include_hierarchy=0&relation_type=blocks&relation_type=related_to", nil))
	if rootRec.Code != http.StatusOK {
		t.Fatalf("GET root graph = %d, %s", rootRec.Code, rootRec.Body.String())
	}
	var rootResp BoardGraphAPIResponse
	if err := json.Unmarshal(rootRec.Body.Bytes(), &rootResp); err != nil {
		t.Fatal(err)
	}
	if rootResp.Scope == nil || rootResp.Scope.Kind != "graph" || rootResp.Scope.CrossBoundaryIncoming != 1 || rootResp.Scope.CrossBoundaryOutgoing != 2 {
		t.Fatalf("unexpected root scope (contains excluded; blocks x2 outgoing + related_to x1 incoming): %+v", rootResp.Scope)
	}
	if !rootResp.Truncated || rootResp.TruncationReason == nil || *rootResp.TruncationReason != "node_limit" {
		t.Fatalf("unexpected root truncation: %+v", rootResp)
	}

	// 6. Error mapping: non-epic 400, archived 400, missing 404, invalid/duplicate/unknown/mutual-exclusion 400.
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"epic=ISSUE-2", http.StatusBadRequest},
		{"epic=ISSUE-5", http.StatusBadRequest},
		{"root=ISSUE-5", http.StatusBadRequest},
		{"epic=ISSUE-999", http.StatusNotFound},
		{"root=ISSUE-999", http.StatusNotFound},
		{"epic=ISSUE-1&root=ISSUE-2", http.StatusBadRequest},
		{"epic=", http.StatusBadRequest},
		{"root=bad-id", http.StatusBadRequest},
		{"epic=ISSUE-1&epic=ISSUE-1", http.StatusBadRequest},
		{"root=ISSUE-1&root=ISSUE-2", http.StatusBadRequest},
		{"depth=-1", http.StatusBadRequest},
		{"depth=6", http.StatusBadRequest},
		{"depth=abc", http.StatusBadRequest},
		{"depth=1&depth=2", http.StatusBadRequest},
		{"max_nodes=0", http.StatusBadRequest},
		{"max_nodes=501", http.StatusBadRequest},
		{"max_nodes=10&max_nodes=20", http.StatusBadRequest},
		{"include_terminal=maybe", http.StatusBadRequest},
		{"include_hierarchy=maybe", http.StatusBadRequest},
		{"relation_type=", http.StatusBadRequest},
		{"relation_type=contains", http.StatusBadRequest},
		{"relation_type=blocks&relation_type=blocks", http.StatusBadRequest},
		{"unknown=1", http.StatusBadRequest},
		{"depth=1;max_nodes=5", http.StatusBadRequest},
	} {
		errRec := httptest.NewRecorder()
		handler.ServeHTTP(errRec, httptest.NewRequest(http.MethodGet, "/api/graph?"+tc.query, nil))
		if errRec.Code != tc.want || !strings.Contains(errRec.Body.String(), `"error"`) {
			t.Fatalf("GET /api/graph?%s = (%d, %s), want %d JSON error", tc.query, errRec.Code, errRec.Body.String(), tc.want)
		}
	}
}

type stubFilteredSearchBoardService struct {
	stubBoardService
	lastSearch domain.SearchInput
	details    map[string]domain.IssueDetail
	searchErr  error
}

func (s *stubFilteredSearchBoardService) GetIssueDetail(_ context.Context, identifier string) (domain.IssueDetail, error) {
	if detail, ok := s.details[identifier]; ok {
		return detail, nil
	}
	for _, detail := range s.details {
		if strings.EqualFold(detail.Issue.DisplayID, identifier) {
			return detail, nil
		}
	}
	return domain.IssueDetail{}, domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
}

func (s *stubFilteredSearchBoardService) Search(_ context.Context, input domain.SearchInput) (domain.SearchPage, error) {
	s.lastSearch = input
	if s.searchErr != nil {
		return domain.SearchPage{}, s.searchErr
	}
	return s.searchPage, nil
}

func TestBoardSearchFilterParityAndDirectMatchFiltering(t *testing.T) {
	epicID := "01ARZ3NDEKTSV4RRFFQ69G5FE1"
	otherEpicID := "01ARZ3NDEKTSV4RRFFQ69G5FE2"
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	desc := "direct issue body"
	childDetail := domain.IssueDetail{
		Issue: domain.Issue{
			ID: issueID, DisplayID: "ISSUE-7", Type: domain.TypeTask, Title: "Target task",
			Description: &desc, Status: domain.StatusReady, ParentID: &epicID,
			Labels: []domain.Label{{Name: "Backend"}},
		},
	}
	epicDetail := domain.IssueDetail{
		Issue: domain.Issue{ID: epicID, DisplayID: "ISSUE-1", Type: domain.TypeEpic, Title: "Epic One", Status: domain.StatusOpen},
	}
	otherEpicDetail := domain.IssueDetail{
		Issue: domain.Issue{ID: otherEpicID, DisplayID: "ISSUE-2", Type: domain.TypeEpic, Title: "Epic Two", Status: domain.StatusOpen},
	}
	svc := &stubFilteredSearchBoardService{
		stubBoardService: stubBoardService{board: boardResultFixture()},
		details: map[string]domain.IssueDetail{
			issueID:     childDetail,
			epicID:      epicDetail,
			otherEpicID: otherEpicDetail,
		},
	}
	handler := NewBoardHTTPHandler(svc)

	// 1. All supported filters including all entity_type values parse cleanly and reach bootstrap JSON.
	fullQuery := "q=alpha&epic_id=issue-1&issue_id=issue-7&status=ready&status=review&label=Backend&label=api&include_archived=1" +
		"&entity_type=issue&entity_type=comment&entity_type=decision&entity_type=review&entity_type=attempt_note&entity_type=workflow_policy&entity_type=gate_evidence&entity_type=reservation"
	apiRec := httptest.NewRecorder()
	handler.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/search?"+fullQuery, nil))
	if apiRec.Code != http.StatusOK {
		t.Fatalf("GET /api/search full filters = %d, %s", apiRec.Code, apiRec.Body.String())
	}
	if svc.lastSearch.EpicID == nil || *svc.lastSearch.EpicID != "ISSUE-1" || svc.lastSearch.IssueID == nil || *svc.lastSearch.IssueID != "ISSUE-7" || !svc.lastSearch.IncludeArchived {
		t.Fatalf("unexpected parsed search filters: %+v", svc.lastSearch)
	}
	if len(svc.lastSearch.Statuses) != 2 || len(svc.lastSearch.Labels) != 2 || len(svc.lastSearch.EntityTypes) != 8 {
		t.Fatalf("unexpected slice filters: statuses=%v labels=%v types=%v", svc.lastSearch.Statuses, svc.lastSearch.Labels, svc.lastSearch.EntityTypes)
	}

	// Blank entity_type= compatibility on /search + bootstrap carries statuses/labels/epic_id/issue_id.
	pageRec := httptest.NewRecorder()
	handler.ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/search?q=&entity_type=&epic_id=ISSUE-1&issue_id=ISSUE-7&status=ready&label=Backend", nil))
	if pageRec.Code != http.StatusOK {
		t.Fatalf("GET /search = %d", pageRec.Code)
	}
	unescaped := html.UnescapeString(pageRec.Body.String())
	for _, want := range []string{`"statuses":["ready"]`, `"labels":["Backend"]`, `"epic_id":"ISSUE-1"`, `"issue_id":"ISSUE-7"`} {
		if !strings.Contains(unescaped, want) {
			t.Fatalf("/search bootstrap missing %s", want)
		}
	}

	// 2. Direct match filtering (epic_id via display ID fallback, epic_id via ULID, issue_id, status, label).
	svc.searchPage = domain.SearchPage{Results: []domain.SearchResult{}}
	for _, tc := range []struct {
		name      string
		query     string
		wantCount int
	}{
		{"matching epic display id", "q=ISSUE-7&epic_id=ISSUE-1", 1},
		{"matching epic ulid", "q=ISSUE-7&epic_id=" + epicID, 1},
		{"mismatched epic display id", "q=ISSUE-7&epic_id=ISSUE-2", 0},
		{"matching issue id", "q=ISSUE-7&issue_id=issue-7", 1},
		{"mismatched issue id", "q=ISSUE-7&issue_id=ISSUE-2", 0},
		{"matching status", "q=ISSUE-7&status=ready", 1},
		{"mismatched status", "q=ISSUE-7&status=done", 0},
		{"matching label case-insensitive", "q=ISSUE-7&label=backend", 1},
		{"mismatched label", "q=ISSUE-7&label=frontend", 0},
		{"excluded entity type", "q=ISSUE-7&entity_type=comment", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRecorder()
			handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/search?"+tc.query, nil))
			if r.Code != http.StatusOK {
				t.Fatalf("status = %d, %s", r.Code, r.Body.String())
			}
			var resp struct {
				Results []map[string]any `json:"results"`
			}
			if err := json.Unmarshal(r.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if len(resp.Results) != tc.wantCount {
				t.Fatalf("results len = %d, want %d (body=%s)", len(resp.Results), tc.wantCount, r.Body.String())
			}
		})
	}

	// Direct match deduplication when FTS also returns the same issue.
	svc.searchPage = domain.SearchPage{Results: []domain.SearchResult{
		{EntityType: domain.SearchEntityTypeIssue, EntityID: issueID, IssueID: strPtr("ISSUE-7"), Title: "Target task", Snippet: "fts snippet"},
	}}
	dedupRec := httptest.NewRecorder()
	handler.ServeHTTP(dedupRec, httptest.NewRequest(http.MethodGet, "/api/search?q=ISSUE-7&epic_id=ISSUE-1&status=ready&label=backend", nil))
	var dedupResp struct {
		Results []struct {
			EntityID string `json:"entity_id"`
			Snippet  string `json:"snippet"`
		} `json:"results"`
	}
	if err := json.Unmarshal(dedupRec.Body.Bytes(), &dedupResp); err != nil {
		t.Fatal(err)
	}
	if len(dedupResp.Results) != 1 || dedupResp.Results[0].EntityID != issueID || dedupResp.Results[0].Snippet != "fts snippet" {
		t.Fatalf("unexpected dedup result: %+v", dedupResp.Results)
	}

	// 3. Missing epic_id/issue_id returns 404 JSON.
	svc.searchErr = domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
	notFoundRec := httptest.NewRecorder()
	handler.ServeHTTP(notFoundRec, httptest.NewRequest(http.MethodGet, "/api/search?q=alpha&epic_id=ISSUE-999", nil))
	if notFoundRec.Code != http.StatusNotFound || !strings.Contains(notFoundRec.Body.String(), `"error":"issue not found"`) {
		t.Fatalf("404 response = (%d, %s)", notFoundRec.Code, notFoundRec.Body.String())
	}
	svc.searchErr = nil

	// 4. Invalid, duplicate, unknown, and malformed params return 400 JSON.
	for _, bad := range []string{
		"/api/search",
		"/api/search?q=",
		"/api/search?q=a&q=b",
		"/api/search?q=alpha&epic_id=",
		"/api/search?q=alpha&epic_id=bad-id",
		"/api/search?q=alpha&epic_id=ISSUE-1&epic_id=ISSUE-2",
		"/api/search?q=alpha&issue_id=",
		"/api/search?q=alpha&issue_id=bad-id",
		"/api/search?q=alpha&issue_id=ISSUE-1&issue_id=ISSUE-2",
		"/api/search?q=alpha&status=",
		"/api/search?q=alpha&status=bogus",
		"/api/search?q=alpha&status=ready&status=ready",
		"/api/search?q=alpha&label=",
		"/api/search?q=alpha&label=Backend&label=backend",
		"/api/search?q=alpha&entity_type=bogus",
		"/api/search?q=alpha&entity_type=issue&entity_type=issue",
		"/api/search?q=alpha&include_archived=maybe",
		"/api/search?q=alpha&limit=101",
		"/api/search?q=alpha&snippet_length=1001",
		"/api/search?q=alpha&unknown=1",
		"/api/search?q=alpha;limit=5",
	} {
		badRec := httptest.NewRecorder()
		handler.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, bad, nil))
		if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), `"error"`) {
			t.Fatalf("GET %s = (%d, %s), want 400 JSON error", bad, badRec.Code, badRec.Body.String())
		}
	}
}
