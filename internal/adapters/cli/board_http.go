package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"rhizome-mcp/internal/domain"
	projectruntime "rhizome-mcp/internal/runtime"
)

const boardHTTPContentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; script-src 'unsafe-inline'; font-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'"

// BoardHTTPService exposes the board and issue-detail reads used by the served board HTTP adapter.
type BoardHTTPService interface {
	GetBoard(context.Context) (domain.BoardResult, error)
	GetIssueDetail(context.Context, string) (domain.IssueDetail, error)
	Search(context.Context, domain.SearchInput) (domain.SearchPage, error)
}

// BoardWatermarkProvider is optionally implemented by board services that expose
// a lightweight board watermark for change-detection streams.
type BoardWatermarkProvider interface {
	GetBoardWatermark(context.Context) (string, error)
}

// BoardIssueListProvider is optionally implemented by board services that expose
// a bounded, read-only paginated issue registry over IssueService.ListIssues.
type BoardIssueListProvider interface {
	ListIssues(context.Context, domain.ListIssuesInput) (domain.IssueList, error)
}

// BoardChangesProvider is optionally implemented by board services that expose
// a bounded, read-only redacted project change feed over SearchService.GetChanges.
type BoardChangesProvider interface {
	GetChanges(context.Context, domain.GetChangesInput) (domain.ChangesPage, error)
}

// BoardIssueActivityProvider is optionally implemented by board services that
// expose cursor-paginated issue activity history.
type BoardIssueActivityProvider interface {
	GetIssueActivity(context.Context, domain.GetIssueActivityInput) (domain.IssueActivity, error)
}

// BoardIssueReservationsProvider is optionally implemented by board services
// that expose cursor-paginated issue reservation history.
type BoardIssueReservationsProvider interface {
	ListReservations(context.Context, domain.ListResourceReservationsInput) (domain.ReservationList, error)
}

// BoardGraphProvider is optionally implemented by board services that expose
// bounded, read-only graph projections for GET/HEAD /api/graph.
type BoardGraphProvider interface {
	GetIssue(context.Context, string) (domain.Issue, error)
	GetIssueProjection(context.Context, string) (domain.IssueProjection, error)
	ListIssues(context.Context, domain.ListIssuesInput) (domain.IssueList, error)
	GetIssueGraph(context.Context, domain.GetIssueGraphInput) (domain.GraphResult, error)
	GetPlanningGraph(context.Context, domain.GetPlanningGraphInput) (domain.GraphResult, error)
}

const (
	defaultBoardSSEPollInterval      = 500 * time.Millisecond
	defaultBoardSSEKeepaliveInterval = 15 * time.Second
	boardSSERetryMS                  = 2000
)

type boardHTTPOptions struct {
	pollInterval      time.Duration
	keepaliveInterval time.Duration
}

func defaultBoardHTTPOptions() boardHTTPOptions {
	return boardHTTPOptions{
		pollInterval:      defaultBoardSSEPollInterval,
		keepaliveInterval: defaultBoardSSEKeepaliveInterval,
	}
}

// NewBoardHTTPHandler serves the board as an interactive loopback-only page and JSON API.
func NewBoardHTTPHandler(boardService BoardHTTPService) http.Handler {
	return newBoardHTTPHandlerWithOptions(boardService, defaultBoardHTTPOptions())
}

func newBoardHTTPHandlerWithOptions(boardService BoardHTTPService, opts boardHTTPOptions) http.Handler {
	if boardService == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			setBoardHTTPHeaders(w)
			includeBody := request == nil || request.Method != http.MethodHead
			writeBoardHTTPResponse(w, http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte("service unavailable"), includeBody)
		})
	}
	sseHub := newBoardSSEHub(boardService, opts.pollInterval)
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		setBoardHTTPHeaders(w)
		if request == nil {
			writeBoardHTTPResponse(w, http.StatusBadRequest, "text/plain; charset=utf-8", []byte("bad request"), true)
			return
		}
		if request.Method == http.MethodHead {
			w = headResponseWriter{ResponseWriter: w}
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeBoardHTTPResponse(w, http.StatusMethodNotAllowed, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusMethodNotAllowed)), true)
			return
		}
		path := "/"
		if request.URL != nil && request.URL.Path != "" {
			path = request.URL.Path
		}
		escapedPath := "/"
		if request.URL != nil && request.URL.EscapedPath() != "" {
			escapedPath = request.URL.EscapedPath()
		}
		rawSegments := strings.Split(strings.TrimPrefix(escapedPath, "/"), "/")
		decodeSegment := func(index int) (string, bool) {
			if index < 0 || index >= len(rawSegments) {
				return "", false
			}
			value, err := url.PathUnescape(rawSegments[index])
			if err != nil || value == "" || strings.ContainsAny(value, `/\`) {
				return "", false
			}
			return value, true
		}
		first, firstOK := decodeSegment(0)
		second, secondOK := decodeSegment(1)
		switch {
		case escapedPath == "/" || (path == "/" && firstOK && first == ""):
			serveBoardPage(w, request.Method, boardService, request.Context(), combinedIfNoneMatch(request.Header))
		case firstOK && first == "api" && secondOK && second == "board" && len(rawSegments) == 2:
			serveBoardAPI(w, request.Method, boardService, request.Context(), combinedIfNoneMatch(request.Header))
		case firstOK && first == "api" && secondOK && second == "events" && len(rawSegments) == 2:
			serveBoardEventsSSE(w, request, boardService, sseHub, opts)
		case firstOK && first == "api" && secondOK && second == "search" && len(rawSegments) == 2:
			serveSearchAPI(w, request.Method, boardService, request.Context(), request.URL)
		case firstOK && first == "api" && secondOK && second == "issue-list" && len(rawSegments) == 2:
			serveIssueListAPI(w, request.Method, boardService, request.Context(), request.URL)
		case firstOK && first == "api" && secondOK && second == "graph" && len(rawSegments) == 2:
			serveGraphAPI(w, request.Method, boardService, request.Context(), request.URL, combinedIfNoneMatch(request.Header))
		case firstOK && first == "api" && secondOK && second == "changes" && len(rawSegments) == 2:
			serveChangesAPI(w, request.Method, boardService, request.Context(), request.URL)
		case firstOK && first == "search" && len(rawSegments) == 1:
			serveSearchPage(w, request.Method, boardService, request.Context(), request.URL)
		case firstOK && first == "issues":
			serveIssueDetailPage(w, request.Method, boardService, request.Context(), request.URL.EscapedPath())
		case firstOK && first == "api" && secondOK && second == "issues" && len(rawSegments) == 4:
			identifier, idOK := decodeSegment(2)
			subresource, subOK := decodeSegment(3)
			if idOK && subOK && subresource == "activity" {
				serveIssueActivityAPI(w, request.Method, boardService, request.Context(), identifier, request.URL)
			} else if idOK && subOK && subresource == "reservations" {
				serveIssueReservationsAPI(w, request.Method, boardService, request.Context(), identifier, request.URL)
			} else {
				writeBoardHTTPResponse(w, http.StatusNotFound, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusNotFound)), true)
			}
		case firstOK && first == "api" && secondOK && second == "issues":
			serveIssueDetailAPI(w, request.Method, boardService, request.Context(), combinedIfNoneMatch(request.Header), request.URL.EscapedPath())
		default:
			writeBoardHTTPResponse(w, http.StatusNotFound, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusNotFound)), true)
		}
	})
}

type headResponseWriter struct {
	http.ResponseWriter
}

func (w headResponseWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func serveBoardPage(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, ifNoneMatch string) {
	result, err := boardService.GetBoard(ctx)
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
		return
	}
	etag := semanticBoardETag(result)
	if etagMatches(ifNoneMatch, etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Board-ETag", etag)
		writeBoardHTTPResponse(w, http.StatusNotModified, "text/html; charset=utf-8", nil, false)
		return
	}
	body, err := renderServedBoardAppHTML(result, etag)
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Board-ETag", etag)
	if method == http.MethodHead {
		writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), false)
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), true)
}

func serveIssueDetailPage(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, path string) {
	identifier, statusCode, err := parseIssueDetailRoute(path)
	if err != nil {
		writeBoardHTTPResponse(w, statusCode, "text/plain; charset=utf-8", []byte(err.Error()), true)
		return
	}
	result, err := boardService.GetIssueDetail(ctx, identifier)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) {
			switch domainErr.Code {
			case domain.CodeIssueNotFound:
				writeBoardHTTPResponse(w, http.StatusNotFound, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusNotFound)), true)
				return
			case domain.CodeInvalidArgument:
				writeBoardHTTPResponse(w, http.StatusBadRequest, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusBadRequest)), true)
				return
			}
		}
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
		return
	}
	body, err := renderIssueDetailAppHTML(result)
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
		return
	}
	if method == http.MethodHead {
		writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), false)
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), true)
}

func serveSearchPage(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, requestURL *url.URL) {
	result, err := boardService.GetBoard(ctx)
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
		return
	}
	etag := semanticBoardETag(result)
	w.Header().Set("X-Board-ETag", etag)
	state := servedBoardSearchState{}
	input, err := parseBoardSearchRequest(requestURL)
	var page domain.SearchPage
	render := func() (string, error) {
		return renderSearchPageAppHTML(result, input, page, state, etag)
	}
	if err != nil {
		state.Invalid = true
		state.StatusMessage = buildBoardSearchStatusMessage(state.Query, 0, false, true, false)
		body, err := render()
		if err != nil {
			writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
			return
		}
		if method == http.MethodHead {
			writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), false)
			return
		}
		writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), true)
		return
	}
	state.Query = strings.TrimSpace(input.Query)
	if len(input.EntityTypes) > 0 {
		state.EntityType = string(input.EntityTypes[0])
	}
	if state.Query == "" {
		state.StatusMessage = buildBoardSearchStatusMessage(state.Query, 0, false, false, false)
		body, err := render()
		if err != nil {
			writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
			return
		}
		if method == http.MethodHead {
			writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), false)
			return
		}
		writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), true)
		return
	}
	page, err = executeBoardSearch(ctx, boardService, input)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) {
			if domainErr.Code == domain.CodeInvalidArgument {
				state.Invalid = true
				state.StatusMessage = strings.TrimSpace(domainErr.Message)
				if state.StatusMessage == "" {
					state.StatusMessage = buildBoardSearchStatusMessage(state.Query, 0, false, true, false)
				}
			} else {
				state.Error = true
				state.StatusMessage = buildBoardSearchStatusMessage(state.Query, 0, false, false, true)
			}
		} else {
			state.Error = true
			state.StatusMessage = buildBoardSearchStatusMessage(state.Query, 0, false, false, true)
		}
		body, err := render()
		if err != nil {
			writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
			return
		}
		if method == http.MethodHead {
			writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), false)
			return
		}
		writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), true)
		return
	}
	state.Results = page.Results
	state.HasMore = page.HasMore
	state.StatusMessage = buildBoardSearchStatusMessage(state.Query, len(state.Results), state.HasMore, false, false)
	body, err := render()
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
		return
	}
	if method == http.MethodHead {
		writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), false)
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "text/html; charset=utf-8", []byte(body), true)
}

func writeSearchJSONError(w http.ResponseWriter, method string, statusCode int, message string) {
	payload, err := json.Marshal(map[string]string{"error": message})
	if err != nil {
		payload = []byte(`{"error":"invalid search request"}`)
	}
	writeBoardHTTPResponse(w, statusCode, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func serveSearchAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, requestURL *url.URL) {
	input, err := parseBoardSearchRequest(requestURL)
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "invalid search request"
		}
		writeSearchJSONError(w, method, http.StatusBadRequest, message)
		return
	}
	if strings.TrimSpace(input.Query) == "" {
		writeSearchJSONError(w, method, http.StatusBadRequest, "query is required")
		return
	}
	page, err := executeBoardSearch(ctx, boardService, input)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) {
			switch domainErr.Code {
			case domain.CodeIssueNotFound:
				writeSearchJSONError(w, method, http.StatusNotFound, "issue not found")
				return
			case domain.CodeInvalidArgument:
				message := strings.TrimSpace(domainErr.Message)
				if message == "" {
					message = "invalid search request"
				}
				writeSearchJSONError(w, method, http.StatusBadRequest, message)
				return
			}
		}
		writeSearchJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	payload, err := json.Marshal(boardSearchResponseFromDomain(page))
	if err != nil {
		writeSearchJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func serveIssueDetailAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, ifNoneMatch string, path string) {
	identifier, statusCode, err := parseIssueDetailRoute(path)
	if err != nil {
		writeBoardHTTPResponse(w, statusCode, "text/plain; charset=utf-8", []byte(err.Error()), true)
		return
	}
	result, err := boardService.GetIssueDetail(ctx, identifier)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) {
			switch domainErr.Code {
			case domain.CodeIssueNotFound:
				writeBoardHTTPResponse(w, http.StatusNotFound, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusNotFound)), true)
				return
			case domain.CodeInvalidArgument:
				writeBoardHTTPResponse(w, http.StatusBadRequest, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusBadRequest)), true)
				return
			}
		}
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte(http.StatusText(http.StatusInternalServerError)), true)
		return
	}
	payload, etag, err := issueDetailJSON(result)
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "application/json; charset=utf-8", []byte(`{"error":"internal server error"}`), true)
		return
	}
	if etagMatches(ifNoneMatch, etag) {
		w.Header().Set("ETag", etag)
		writeBoardHTTPResponse(w, http.StatusNotModified, "application/json; charset=utf-8", nil, false)
		return
	}
	w.Header().Set("ETag", etag)
	if method == http.MethodHead {
		writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, false)
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, true)
}

type issueDetailPromptContext struct {
	IsClaimable     bool                `json:"is_claimable"`
	IsBlocked       bool                `json:"is_blocked"`
	Review          *BoardReviewRequest `json:"review"`
	ResumeAttemptID *string             `json:"resume_attempt_id"`
}

type issueDetailResponse struct {
	ProjectID   string  `json:"project_id,omitempty"`
	ProjectName *string `json:"project_name,omitempty"`
	domain.IssueDetail
	EffectiveStatus string                    `json:"effective_status"`
	PromptContext   *issueDetailPromptContext `json:"prompt_context,omitempty"`
}

func issueDetailPromptContextFromDomain(promptContext *domain.IssuePromptContext) *issueDetailPromptContext {
	if promptContext == nil {
		return nil
	}
	var review *BoardReviewRequest
	if promptContext.Review != nil {
		state := domain.BoardReviewState{
			TargetFreshness: promptContext.Review.TargetFreshness,
			ReviewClaimable: promptContext.Review.ReviewClaimable,
		}
		dto := boardReviewRequestFromDomain(
			promptContext.Review.Request,
			promptContext.Review.IssueDisplayID,
			promptContext.Review.IssueTitle,
			state,
			true,
		)
		review = &dto
	}
	return &issueDetailPromptContext{
		IsClaimable:     promptContext.IsClaimable,
		IsBlocked:       promptContext.IsBlocked,
		Review:          review,
		ResumeAttemptID: copyOptionalString(promptContext.ResumeAttemptID),
	}
}

func issueDetailJSON(detail domain.IssueDetail) ([]byte, string, error) {
	payload, err := json.Marshal(issueDetailResponse{
		ProjectID:       detail.ProjectID,
		ProjectName:     copyOptionalNonBlankString(detail.ProjectName),
		IssueDetail:     detail,
		EffectiveStatus: string(domain.ResolveIssueDetailEffectiveStatus(detail)),
		PromptContext:   issueDetailPromptContextFromDomain(detail.PromptContext),
	})
	if err != nil {
		return nil, "", err
	}
	return payload, semanticETag(payload), nil
}

func parseIssueDetailRoute(path string) (string, int, error) {
	escapedPath := path
	if escapedPath == "" {
		return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
	}
	rawSegments := strings.Split(strings.TrimPrefix(escapedPath, "/"), "/")
	if len(rawSegments) < 1 {
		return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
	}
	first, err := url.PathUnescape(rawSegments[0])
	if err != nil || strings.ContainsAny(first, `/\`) {
		return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
	}
	identifierSegment := ""
	switch first {
	case "issues":
		if len(rawSegments) != 2 {
			if len(rawSegments) == 1 {
				return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
			}
			return "", http.StatusBadRequest, errors.New(http.StatusText(http.StatusBadRequest))
		}
		identifierSegment = rawSegments[1]
	case "api":
		if len(rawSegments) < 2 {
			return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
		}
		second, err := url.PathUnescape(rawSegments[1])
		if err != nil || strings.ContainsAny(second, `/\`) || second != "issues" {
			return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
		}
		if len(rawSegments) == 2 {
			return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
		}
		if len(rawSegments) != 3 {
			return "", http.StatusBadRequest, errors.New(http.StatusText(http.StatusBadRequest))
		}
		identifierSegment = rawSegments[2]
	default:
		return "", http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound))
	}
	if identifierSegment == "" {
		return "", http.StatusBadRequest, errors.New(http.StatusText(http.StatusBadRequest))
	}
	identifier, err := url.PathUnescape(identifierSegment)
	if err != nil || identifier == "" || strings.ContainsAny(identifier, `/\`) {
		return "", http.StatusBadRequest, errors.New(http.StatusText(http.StatusBadRequest))
	}
	return identifier, http.StatusOK, nil
}

func parseBoardSearchRequest(requestURL *url.URL) (domain.SearchInput, error) {
	input := domain.SearchInput{}
	if requestURL == nil {
		return input, nil
	}
	values, err := url.ParseQuery(requestURL.RawQuery)
	if err != nil {
		return domain.SearchInput{}, fmt.Errorf("invalid query string")
	}
	for key := range values {
		switch key {
		case "q", "entity_type", "limit", "cursor", "snippet_length", "include_archived",
			"epic_id", "issue_id", "status", "label":
			continue
		default:
			return domain.SearchInput{}, fmt.Errorf("unsupported parameter: %s", key)
		}
	}

	singleValue := func(key string) (string, bool, error) {
		raw, exists := values[key]
		if !exists {
			return "", false, nil
		}
		if len(raw) > 1 {
			return "", false, fmt.Errorf("duplicate parameter: %s", key)
		}
		return strings.TrimSpace(raw[0]), true, nil
	}

	if raw, ok, err := singleValue("q"); err != nil {
		return domain.SearchInput{}, err
	} else if ok && raw != "" {
		input.Query = raw
	}

	seenEntityTypes := make(map[domain.SearchEntityType]struct{})
	for _, raw := range values["entity_type"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		entityType := domain.SearchEntityType(trimmed)
		if !entityType.Valid() {
			return domain.SearchInput{}, fmt.Errorf("invalid entity_type: %s", trimmed)
		}
		if _, exists := seenEntityTypes[entityType]; exists {
			return domain.SearchInput{}, fmt.Errorf("duplicate parameter: entity_type")
		}
		seenEntityTypes[entityType] = struct{}{}
		input.EntityTypes = append(input.EntityTypes, entityType)
	}

	seenStatuses := make(map[domain.Status]struct{})
	for _, raw := range values["status"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return domain.SearchInput{}, fmt.Errorf("invalid status")
		}
		status := domain.Status(trimmed)
		if !status.Valid() {
			return domain.SearchInput{}, fmt.Errorf("invalid status: %s", trimmed)
		}
		if _, exists := seenStatuses[status]; exists {
			return domain.SearchInput{}, fmt.Errorf("duplicate parameter: status")
		}
		seenStatuses[status] = struct{}{}
		input.Statuses = append(input.Statuses, status)
	}

	seenLabels := make(map[string]struct{})
	for _, raw := range values["label"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return domain.SearchInput{}, fmt.Errorf("invalid label")
		}
		display, _, err := domain.NormalizeLabelName(trimmed)
		if err != nil {
			return domain.SearchInput{}, fmt.Errorf("invalid label")
		}
		key := strings.ToLower(display)
		if _, exists := seenLabels[key]; exists {
			return domain.SearchInput{}, fmt.Errorf("duplicate parameter: label")
		}
		seenLabels[key] = struct{}{}
		input.Labels = append(input.Labels, display)
	}

	if raw, ok, err := singleValue("epic_id"); err != nil {
		return domain.SearchInput{}, err
	} else if ok {
		if raw == "" {
			return domain.SearchInput{}, fmt.Errorf("invalid epic_id")
		}
		identifier, err := domain.ParseIssueIdentifier(raw)
		if err != nil {
			return domain.SearchInput{}, fmt.Errorf("invalid epic_id")
		}
		input.EpicID = &identifier.Value
	}
	if raw, ok, err := singleValue("issue_id"); err != nil {
		return domain.SearchInput{}, err
	} else if ok {
		if raw == "" {
			return domain.SearchInput{}, fmt.Errorf("invalid issue_id")
		}
		identifier, err := domain.ParseIssueIdentifier(raw)
		if err != nil {
			return domain.SearchInput{}, fmt.Errorf("invalid issue_id")
		}
		input.IssueID = &identifier.Value
	}
	if raw, ok, err := singleValue("limit"); err != nil {
		return domain.SearchInput{}, err
	} else if ok && raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > domain.MaxSearchResults {
			return domain.SearchInput{}, fmt.Errorf("invalid limit")
		}
		input.Limit = parsed
	}
	if raw, ok, err := singleValue("cursor"); err != nil {
		return domain.SearchInput{}, err
	} else if ok {
		input.Cursor = raw
	}
	if raw, ok, err := singleValue("snippet_length"); err != nil {
		return domain.SearchInput{}, err
	} else if ok && raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > domain.MaxSearchSnippetRunes {
			return domain.SearchInput{}, fmt.Errorf("invalid snippet_length")
		}
		input.SnippetLength = parsed
	}
	if raw, ok, err := singleValue("include_archived"); err != nil {
		return domain.SearchInput{}, err
	} else if ok && raw != "" {
		parsed, valid := parseBoardIssueListBool(raw)
		if !valid {
			return domain.SearchInput{}, fmt.Errorf("invalid include_archived")
		}
		input.IncludeArchived = parsed
	}

	validationInput := input
	if strings.TrimSpace(validationInput.Query) == "" {
		validationInput.Query = "placeholder"
	}
	if _, err := validationInput.Validate(); err != nil {
		return domain.SearchInput{}, err
	}
	return input, nil
}

func boardSearchResponseFromDomain(page domain.SearchPage) map[string]any {
	results := make([]map[string]any, len(page.Results))
	for index, item := range page.Results {
		result := map[string]any{
			"entity_type": string(item.EntityType),
			"entity_id":   item.EntityID,
			"title":       item.Title,
			"snippet":     item.Snippet,
			"score":       item.Score,
		}
		if item.IssueID != nil && !item.IssueOwnerMissing {
			result["issue_id"] = *item.IssueID
		}
		if item.IssueID != nil && !item.IssueOwnerMissing && item.IssueDisplayID != "" {
			result["issue_display_id"] = item.IssueDisplayID
		}
		results[index] = result
	}
	response := map[string]any{"results": results}
	if page.NextCursor != nil {
		response["next_cursor"] = *page.NextCursor
	} else {
		response["next_cursor"] = nil
	}
	response["has_more"] = page.HasMore
	return response
}

func serveBoardAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, ifNoneMatch string) {
	result, err := boardService.GetBoard(ctx)
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "application/json; charset=utf-8", []byte(`{"error":"internal server error"}`), true)
		return
	}
	etag := semanticBoardETag(result)
	if etagMatches(ifNoneMatch, etag) {
		w.Header().Set("ETag", etag)
		writeBoardHTTPResponse(w, http.StatusNotModified, "application/json; charset=utf-8", nil, false)
		return
	}
	payload, err := json.MarshalIndent(boardResponseFromDomain(result), "", "  ")
	if err != nil {
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "application/json; charset=utf-8", []byte(`{"error":"internal server error"}`), true)
		return
	}
	w.Header().Set("ETag", etag)
	if method == http.MethodHead {
		writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, false)
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, true)
}

func boardETagReviewRequestFromDTO(dto BoardReviewRequest) boardETagReviewRequest {
	var purposes []string
	if len(dto.Purposes) > 0 {
		purposes = slices.Clone(dto.Purposes)
	}
	return boardETagReviewRequest{
		ID:                 dto.ID,
		IssueID:            dto.IssueID,
		IssueDisplayID:     dto.IssueDisplayID,
		IssueTitle:         dto.IssueTitle,
		Status:             dto.Status,
		TargetIssueVersion: dto.TargetIssueVersion,
		TargetEventID:      dto.TargetEventID,
		TargetFreshness:    dto.TargetFreshness,
		ReviewClaimable:    dto.ReviewClaimable,
		Purposes:           purposes,
		CreatedAt:          dto.CreatedAt,
	}
}

func semanticBoardETag(result domain.BoardResult) string {
	entryPointPrompts := boardEntryPointPromptsFromDomain(result.EntryPointPrompts)
	etagPrompts := make([]boardETagEntryPointPrompt, 0, len(entryPointPrompts))
	for _, prompt := range entryPointPrompts {
		var review *boardETagReviewRequest
		if prompt.Review != nil {
			r := boardETagReviewRequestFromDTO(*prompt.Review)
			review = &r
		}
		etagPrompts = append(etagPrompts, boardETagEntryPointPrompt{
			IssueID:         prompt.IssueID,
			DisplayID:       prompt.DisplayID,
			IssueType:       prompt.IssueType,
			IsClaimable:     prompt.IsClaimable,
			IsBlocked:       prompt.IsBlocked,
			ResumeAttemptID: copyOptionalString(prompt.ResumeAttemptID),
			Review:          review,
		})
	}
	payload := boardETagPayload{ProjectID: result.ProjectID, ProjectName: copyOptionalNonBlankString(result.ProjectName), StatusCounts: make([]boardETagStatusCount, len(result.StatusCounts)), ActiveAttempts: make([]boardETagActiveAttempt, len(result.ActiveAttempts)), AttemptGates: boardAttemptGatesFromDomain(result.AttemptGates), ActiveReservations: make([]boardETagReservation, len(result.ActiveReservations)), BlockedIssues: make([]IssueSummary, len(result.BlockedIssues)), ReviewRequests: make([]boardETagReviewRequest, len(result.ReviewRequests)), EntryPointPrompts: etagPrompts, PlanningGraph: boardETagGraph{Nodes: make([]IssueSummary, len(result.PlanningGraph.Nodes)), Edges: result.PlanningGraph.Edges, EntryPoints: result.PlanningGraph.EntryPoints, BlockingNodes: result.PlanningGraph.BlockingNodes, Summary: result.PlanningGraph.Summary, Truncated: result.PlanningGraph.Truncated, RetainedNodeCount: len(result.PlanningGraph.Nodes), TruncationReason: boardTruncationReason(result.PlanningGraph.TruncationReason)}, Truncation: BoardTruncation{BlockedIssues: result.Truncation.BlockedIssues, ActiveAttempts: result.Truncation.ActiveAttempts, ActiveReservations: result.Truncation.ActiveReservations, ReviewRequests: result.Truncation.ReviewRequests}}
	for index, item := range result.StatusCounts {
		payload.StatusCounts[index] = boardETagStatusCount{EffectiveStatus: string(item.EffectiveStatus), Count: item.Count}
	}
	for index, item := range result.ActiveAttempts {
		payload.ActiveAttempts[index] = boardETagActiveAttempt{AttemptID: item.AttemptID, IssueID: item.IssueID, IssueDisplayID: item.IssueDisplayID, IssueTitle: item.IssueTitle, Kind: string(item.Kind), SessionID: copyOptionalString(item.SessionID), SessionLabel: copyOptionalString(item.SessionLabel), StartedAt: item.StartedAt.UTC(), LeaseExpiresAt: item.LeaseExpiresAt.UTC(), CheckpointCount: item.CheckpointCount, LastCheckpointAt: copyOptionalTimeUTC(item.LastCheckpointAt)}
	}
	issueDisplayIDs := boardIssueDisplayIDMapping(result)
	issueDisplayIDByAttempt := boardAttemptIssueDisplayIDMap(result.ActiveAttempts)
	for index, item := range result.ActiveReservations {
		payload.ActiveReservations[index] = boardETagReservation{
			ID:             item.ID,
			IssueID:        item.IssueID,
			IssueDisplayID: boardReservationIssueDisplayID(issueDisplayIDs, issueDisplayIDByAttempt, item),
			AttemptID:      item.AttemptID,
			Kind:           string(item.Kind),
			DisplayValue:   item.DisplayValue,
			Status:         string(item.Status),
			Version:        item.Version,
		}
	}
	for index, item := range result.BlockedIssues {
		payload.BlockedIssues[index] = issueFromDomainProjection(item)
	}
	for index, item := range result.ReviewRequests {
		state, hasState := result.ReviewStates[item.ID]
		dto := boardReviewRequestFromDomain(item, issueDisplayIDs[item.IssueID], result.IssueTitles[item.IssueID], state, hasState)
		payload.ReviewRequests[index] = boardETagReviewRequestFromDTO(dto)
	}
	for index, item := range result.PlanningGraph.Nodes {
		payload.PlanningGraph.Nodes[index] = issueFromDomainProjection(item)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return semanticETag(nil)
	}
	return semanticETag(body)
}

func semanticETag(payload []byte) string {
	if len(payload) == 0 {
		return fmt.Sprintf("\"%x\"", sha256.Sum256(nil))
	}
	sum := sha256.Sum256(payload)
	return fmt.Sprintf("\"%x\"", sum)
}

func combinedIfNoneMatch(header http.Header) string {
	values := header.Values("If-None-Match")
	return strings.Join(values, ",")
}

func etagMatches(candidate string, actual string) bool {
	if candidate == "" || actual == "" {
		return false
	}
	candidate = strings.Trim(candidate, " \t")
	if candidate == "*" {
		return true
	}
	actual = strings.TrimSpace(actual)
	matched := false
	for {
		candidate = strings.Trim(candidate, " \t")
		if candidate == "" {
			return matched
		}
		if candidate[0] == ',' {
			candidate = strings.Trim(candidate[1:], " \t")
			continue
		}
		if strings.HasPrefix(candidate, "W/") {
			candidate = candidate[2:]
		}
		if !strings.HasPrefix(candidate, `"`) {
			return false
		}
		end := strings.IndexByte(candidate[1:], '"')
		if end < 0 {
			return false
		}
		end += 2
		entityTag := candidate[:end]
		for i := 1; i < len(entityTag)-1; i++ {
			if entityTag[i] < 0x21 || entityTag[i] == 0x7f {
				return false
			}
		}
		matched = matched || entityTag == actual
		candidate = strings.Trim(candidate[end:], " \t")
		if candidate == "" {
			return matched
		}
		if candidate[0] != ',' {
			return false
		}
		candidate = strings.Trim(candidate[1:], " \t")
	}
}

type boardETagPayload struct {
	ProjectID          string                      `json:"project_id,omitempty"`
	ProjectName        *string                     `json:"project_name,omitempty"`
	StatusCounts       []boardETagStatusCount      `json:"status_counts"`
	ActiveAttempts     []boardETagActiveAttempt    `json:"active_attempts"`
	AttemptGates       []BoardAttemptGates         `json:"attempt_gates"`
	ActiveReservations []boardETagReservation      `json:"active_reservations"`
	BlockedIssues      []IssueSummary              `json:"blocked_issues"`
	ReviewRequests     []boardETagReviewRequest    `json:"review_requests"`
	EntryPointPrompts  []boardETagEntryPointPrompt `json:"entry_point_prompts"`
	PlanningGraph      boardETagGraph              `json:"planning_graph"`
	Truncation         BoardTruncation             `json:"truncation"`
}

type boardETagEntryPointPrompt struct {
	IssueID         string                  `json:"issue_id"`
	DisplayID       string                  `json:"display_id"`
	IssueType       string                  `json:"issue_type"`
	IsClaimable     bool                    `json:"is_claimable"`
	IsBlocked       bool                    `json:"is_blocked"`
	ResumeAttemptID *string                 `json:"resume_attempt_id,omitempty"`
	Review          *boardETagReviewRequest `json:"review,omitempty"`
}

type boardETagReservation struct {
	ID             string `json:"id"`
	IssueID        string `json:"issue_id"`
	IssueDisplayID string `json:"issue_display_id,omitempty"`
	AttemptID      string `json:"attempt_id"`
	Kind           string `json:"kind"`
	DisplayValue   string `json:"display_value"`
	Status         string `json:"status"`
	Version        int64  `json:"version"`
}

type boardETagStatusCount struct {
	EffectiveStatus string `json:"effective_status"`
	Count           int64  `json:"count"`
}

type boardETagActiveAttempt struct {
	AttemptID        string     `json:"attempt_id"`
	IssueID          string     `json:"issue_id"`
	IssueDisplayID   string     `json:"issue_display_id"`
	IssueTitle       string     `json:"issue_title"`
	Kind             string     `json:"kind"`
	SessionID        *string    `json:"session_id,omitempty"`
	SessionLabel     *string    `json:"session_label,omitempty"`
	StartedAt        time.Time  `json:"started_at"`
	LeaseExpiresAt   time.Time  `json:"lease_expires_at"`
	CheckpointCount  int        `json:"checkpoint_count"`
	LastCheckpointAt *time.Time `json:"last_checkpoint_at,omitempty"`
}

type boardETagReviewRequest struct {
	IssueTitle         string    `json:"issue_title,omitempty"`
	ID                 string    `json:"id"`
	IssueID            string    `json:"issue_id"`
	IssueDisplayID     string    `json:"issue_display_id"`
	Status             string    `json:"status"`
	TargetIssueVersion int64     `json:"target_issue_version"`
	TargetEventID      int64     `json:"target_event_id"`
	TargetFreshness    string    `json:"target_freshness"`
	ReviewClaimable    bool      `json:"review_claimable"`
	Purposes           []string  `json:"purposes,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}

type boardETagGraph struct {
	TruncationReason  *string             `json:"truncation_reason,omitempty"`
	Nodes             []IssueSummary      `json:"nodes"`
	Edges             []domain.GraphEdge  `json:"edges"`
	EntryPoints       []string            `json:"entry_points"`
	BlockingNodes     []string            `json:"blocking_nodes"`
	Summary           domain.GraphSummary `json:"summary"`
	Truncated         bool                `json:"truncated"`
	RetainedNodeCount int                 `json:"retained_node_count"`
}

func setBoardHTTPHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", boardHTTPContentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
}

func writeBoardHTTPResponse(w http.ResponseWriter, statusCode int, contentType string, body []byte, includeBody bool) {
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if len(body) > 0 {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.WriteHeader(statusCode)
	if includeBody && len(body) > 0 {
		_, _ = w.Write(body)
	}
}

type boardSSEWatermarkPayload struct {
	Watermark string `json:"watermark"`
}

func resolveBoardHTTPWatermark(ctx context.Context, boardService BoardHTTPService) (string, error) {
	if provider, ok := boardService.(BoardWatermarkProvider); ok {
		return provider.GetBoardWatermark(ctx)
	}
	result, err := boardService.GetBoard(ctx)
	if err != nil {
		return "", err
	}
	return strings.Trim(semanticBoardETag(result), `"`), nil
}

func formatSSEWatermarkEvent(eventName string, watermark string) string {
	payload, _ := json.Marshal(boardSSEWatermarkPayload{Watermark: watermark})
	return fmt.Sprintf("event: %s\ndata: %s\n\n", eventName, payload)
}

func writeAndFlushSSE(w http.ResponseWriter, controller *http.ResponseController, frame string) error {
	if _, err := w.Write([]byte(frame)); err != nil {
		return err
	}
	if err := controller.Flush(); err != nil {
		return err
	}
	return nil
}

type boardSSEUpdate struct {
	watermark string
	err       error
}

type boardSSEHub struct {
	boardService BoardHTTPService
	pollInterval time.Duration

	mu           sync.Mutex
	subscribers  map[chan boardSSEUpdate]struct{}
	pollerCancel context.CancelFunc
}

func newBoardSSEHub(boardService BoardHTTPService, pollInterval time.Duration) *boardSSEHub {
	if pollInterval <= 0 {
		pollInterval = defaultBoardSSEPollInterval
	}
	return &boardSSEHub{
		boardService: boardService,
		pollInterval: pollInterval,
		subscribers:  make(map[chan boardSSEUpdate]struct{}),
	}
}

func (hub *boardSSEHub) subscribe() (chan boardSSEUpdate, func()) {
	ch := make(chan boardSSEUpdate, 1)
	hub.mu.Lock()
	hub.subscribers[ch] = struct{}{}
	if hub.pollerCancel == nil {
		pollerCtx, cancel := context.WithCancel(context.Background())
		hub.pollerCancel = cancel
		go hub.run(pollerCtx)
	}
	hub.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			hub.mu.Lock()
			delete(hub.subscribers, ch)
			if len(hub.subscribers) == 0 && hub.pollerCancel != nil {
				cancel := hub.pollerCancel
				hub.pollerCancel = nil
				cancel()
			}
			hub.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

func (hub *boardSSEHub) run(ctx context.Context) {
	ticker := time.NewTicker(hub.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			watermark, err := resolveBoardHTTPWatermark(ctx, hub.boardService)
			if ctx.Err() != nil {
				return
			}
			hub.broadcast(boardSSEUpdate{watermark: watermark, err: err})
		}
	}
}

func (hub *boardSSEHub) broadcast(update boardSSEUpdate) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for ch := range hub.subscribers {
		select {
		case ch <- update:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- update:
			default:
			}
		}
	}
}

func serveBoardEventsSSE(w http.ResponseWriter, request *http.Request, boardService BoardHTTPService, hub *boardSSEHub, opts boardHTTPOptions) {
	if request.Method == http.MethodHead {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		return
	}

	keepaliveInterval := opts.keepaliveInterval
	if keepaliveInterval <= 0 {
		keepaliveInterval = defaultBoardSSEKeepaliveInterval
	}

	ctx := request.Context()
	shutdownCh := projectruntime.ServerShutdownDone(ctx)
	select {
	case <-ctx.Done():
		return
	case <-shutdownCh:
		return
	default:
	}

	currentWatermark, err := resolveBoardHTTPWatermark(ctx, boardService)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-shutdownCh:
			return
		default:
		}
		writeBoardHTTPResponse(w, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte("internal error"), true)
		return
	}

	initialFrame := formatSSEWatermarkEvent("ready", currentWatermark)
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if err := writeAndFlushSSE(w, controller, fmt.Sprintf("retry: %d\n\n%s", boardSSERetryMS, initialFrame)); err != nil {
		return
	}

	updates, unsubscribe := hub.subscribe()
	defer unsubscribe()
	keepaliveTicker := time.NewTicker(keepaliveInterval)
	defer keepaliveTicker.Stop()
	pollFailed := false

	for {
		select {
		case <-ctx.Done():
			return
		case <-shutdownCh:
			return
		case <-keepaliveTicker.C:
			if err := writeAndFlushSSE(w, controller, ": keepalive\n\n"); err != nil {
				return
			}
		case update := <-updates:
			if update.err != nil {
				if !pollFailed {
					if err := writeAndFlushSSE(w, controller, "event: board_error\ndata: {}\n\n"); err != nil {
						return
					}
					pollFailed = true
				}
				continue
			}
			nextWatermark := update.watermark
			if pollFailed {
				if err := writeAndFlushSSE(w, controller, formatSSEWatermarkEvent("ready", nextWatermark)); err != nil {
					return
				}
				currentWatermark = nextWatermark
				pollFailed = false
				keepaliveTicker.Reset(keepaliveInterval)
				continue
			}
			if nextWatermark == currentWatermark {
				continue
			}
			if err := writeAndFlushSSE(w, controller, formatSSEWatermarkEvent("board_changed", nextWatermark)); err != nil {
				return
			}
			currentWatermark = nextWatermark
			keepaliveTicker.Reset(keepaliveInterval)
		}
	}
}
