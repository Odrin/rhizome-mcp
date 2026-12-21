package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rhizome-mcp/internal/domain"
)

type captureBoardService struct {
	stubBoardService
	searchCalls int
	boardCalls  int
}

type issuePathCapture struct {
	stubBoardService
	identifier string
}

func (s *issuePathCapture) GetIssueDetail(_ context.Context, identifier string) (domain.IssueDetail, error) {
	s.identifier = identifier
	return s.detail, nil
}

type noFlushWriter struct{ header http.Header }

func (w *noFlushWriter) Header() http.Header { return w.header }
func (w *noFlushWriter) WriteHeader(int)     {}
func (w *noFlushWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func TestBoardHTTPEdgeCases(t *testing.T) {
	t.Run("head errors never include a body", func(t *testing.T) {
		service := &stubBoardService{err: errors.New("unavailable")}
		for _, path := range []string{"/missing", "/", "/issues/", "/api/board", "/api/issues/ISSUE-1"} {
			recorder := httptest.NewRecorder()
			NewBoardHTTPHandler(service).ServeHTTP(recorder, httptest.NewRequest(http.MethodHead, path, nil))
			if recorder.Body.Len() != 0 || recorder.Code < 400 {
				t.Fatalf("HEAD %s: status=%d body=%q", path, recorder.Code, recorder.Body.String())
			}
		}
	})
	t.Run("repeated if-none-match fields match for GET and HEAD", func(t *testing.T) {
		service := &stubBoardService{board: boardResultFixture(), detail: domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1", Title: "Initial title"}}}
		handler := NewBoardHTTPHandler(service)
		for _, tc := range []struct {
			name string
			path string
		}{
			{name: "html", path: "/"},
			{name: "board", path: "/api/board"},
			{name: "issue", path: "/api/issues/ISSUE-1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				initial := httptest.NewRecorder()
				handler.ServeHTTP(initial, httptest.NewRequest(http.MethodGet, tc.path, nil))
				etag := initial.Header().Get("ETag")
				if etag == "" {
					t.Fatal("expected initial etag")
				}
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					recorder := httptest.NewRecorder()
					request := httptest.NewRequest(method, tc.path, nil)
					request.Header.Add("If-None-Match", `"non-matching"`)
					request.Header.Add("If-None-Match", `,,"other,withcomma",`)
					request.Header.Add("If-None-Match", fmt.Sprintf("W/%s", etag))
					handler.ServeHTTP(recorder, request)
					if recorder.Code != http.StatusNotModified {
						t.Fatalf("%s %s status = %d, want 304", method, tc.path, recorder.Code)
					}
					if recorder.Body.Len() != 0 {
						t.Fatalf("%s %s unexpected body %q", method, tc.path, recorder.Body.String())
					}
				}
			})
		}
	})
	t.Run("successful and error HEAD responses match GET representation lengths", func(t *testing.T) {
		service := &stubBoardService{board: boardResultFixture(), detail: domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1", Title: "Initial title"}}, searchPage: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: "issue-1", Title: "Alpha", Snippet: "match"}}}}
		handler := NewBoardHTTPHandler(service)
		for _, path := range []string{"/", "/search?q=alpha", "/issues/ISSUE-1", "/api/board", "/api/search?q=alpha", "/api/issues/ISSUE-1", "/missing", "/api/missing", "/api/search"} {
			getRecorder := httptest.NewRecorder()
			handler.ServeHTTP(getRecorder, httptest.NewRequest(http.MethodGet, path, nil))
			headRecorder := httptest.NewRecorder()
			handler.ServeHTTP(headRecorder, httptest.NewRequest(http.MethodHead, path, nil))
			if getRecorder.Code != headRecorder.Code {
				t.Fatalf("%s status GET=%d HEAD=%d", path, getRecorder.Code, headRecorder.Code)
			}
			if getRecorder.Header().Get("Content-Type") != headRecorder.Header().Get("Content-Type") {
				t.Fatalf("%s content type GET=%q HEAD=%q", path, getRecorder.Header().Get("Content-Type"), headRecorder.Header().Get("Content-Type"))
			}
			if headRecorder.Body.Len() != 0 {
				t.Fatalf("HEAD %s unexpectedly wrote body %q", path, headRecorder.Body.String())
			}
			getLength := getRecorder.Header().Get("Content-Length")
			headLength := headRecorder.Header().Get("Content-Length")
			if getRecorder.Code == http.StatusNotModified || getRecorder.Code == http.StatusNoContent {
				if headLength != "" {
					t.Fatalf("%s HEAD unexpectedly set Content-Length %q", path, headLength)
				}
			} else if getLength == "" || headLength != getLength {
				t.Fatalf("%s Content-Length GET=%q HEAD=%q", path, getLength, headLength)
			}
		}
	})
	t.Run("issue path is decoded once", func(t *testing.T) {
		service := &issuePathCapture{}
		recorder := httptest.NewRecorder()
		NewBoardHTTPHandler(service).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/issues/%2549SSUE-1", nil))
		if service.identifier != "%49SSUE-1" {
			t.Fatalf("identifier = %q, want once-decoded value", service.identifier)
		}
	})
	t.Run("if-none-match lists and malformed values", func(t *testing.T) {
		for _, tc := range []struct {
			candidate string
			want      bool
		}{
			{`"other", W/"abc"`, true},
			{`"other,abc"`, false},
			{`,"other,abc",, W/"abc",`, true},
			{`,,,"abc",,`, true},
			{`, , "other", , "abc" , ,`, true},
			{`abc`, false},
			{`""abc""`, false},
			{`W/ "abc"`, false},
			{"w/\t\"abc\"", false},
			{`w/"abc"`, false},
			{`W/"bad tag", "abc"`, false},
			{"\"bad\x7ftag\", \"abc\"", false},
			{"\"bad\ttag\", \"abc\"", false},
			{"\"\x80\", \"abc\"", true},
			{"\v\"abc\"", false},
			{"\"abc\"\u00a0", false},
			{`*`, true},
			{`*, ,`, false},
			{`,*`, false},
			{`*, garbage`, false},
			{`*, "abc"`, false},
			{`"abc", *`, false},
		} {
			if got := etagMatches(tc.candidate, `"abc"`); got != tc.want {
				t.Errorf("etagMatches(%q) = %v, want %v", tc.candidate, got, tc.want)
			}
		}
	})
	t.Run("wildcard must be the entire combined field", func(t *testing.T) {
		service := &stubBoardService{board: boardResultFixture(), detail: domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1", Title: "Initial title"}}}
		handler := NewBoardHTTPHandler(service)
		cases := []struct {
			fields []string
			want   int
		}{
			{[]string{" \t* \t"}, http.StatusNotModified},
			{[]string{"*, ,"}, http.StatusOK},
			{[]string{",*"}, http.StatusOK},
			{[]string{"*", ""}, http.StatusOK},
		}
		for _, path := range []string{"/", "/api/board", "/api/issues/ISSUE-1"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				for _, tc := range cases {
					recorder := httptest.NewRecorder()
					request := httptest.NewRequest(method, path, nil)
					for _, field := range tc.fields {
						request.Header.Add("If-None-Match", field)
					}
					handler.ServeHTTP(recorder, request)
					if recorder.Code != tc.want {
						t.Errorf("%s %s If-None-Match %q: status = %d, want %d", method, path, tc.fields, recorder.Code, tc.want)
					}
					if method == http.MethodHead && recorder.Body.Len() != 0 {
						t.Errorf("HEAD %s unexpectedly wrote a body", path)
					}
				}
			}
		}
	})
	t.Run("malformed weak and opaque tags do not match either endpoint", func(t *testing.T) {
		service := &stubBoardService{board: boardResultFixture(), detail: domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1", Title: "Initial title"}}}
		handler := NewBoardHTTPHandler(service)
		for _, path := range []string{"/", "/api/board", "/api/issues/ISSUE-1"} {
			initial := httptest.NewRecorder()
			handler.ServeHTTP(initial, httptest.NewRequest(http.MethodGet, path, nil))
			etag := initial.Header().Get("ETag")
			for _, candidate := range []string{"w/" + etag, `W/"bad tag", ` + etag} {
				recorder := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.Header.Set("If-None-Match", candidate)
				handler.ServeHTTP(recorder, request)
				if recorder.Code != http.StatusOK {
					t.Errorf("%s If-None-Match %q: status = %d, want 200", path, candidate, recorder.Code)
				}
			}
		}
	})
	t.Run("SSE cannot ignore unsupported flushing", func(t *testing.T) {
		w := &noFlushWriter{header: make(http.Header)}
		if err := writeAndFlushSSE(w, http.NewResponseController(w), "data: test\n\n"); !errors.Is(err, http.ErrNotSupported) {
			t.Fatalf("writeAndFlushSSE error = %v, want ErrNotSupported", err)
		}
	})
}

func (s *captureBoardService) GetBoard(context.Context) (domain.BoardResult, error) {
	s.boardCalls++
	return s.stubBoardService.GetBoard(context.Background())
}

func (s *captureBoardService) Search(ctx context.Context, input domain.SearchInput) (domain.SearchPage, error) {
	s.searchCalls++
	return s.stubBoardService.Search(ctx, input)
}

func TestBoardHTTPHandlerCoversHeadAndConditionalRequestBranches(t *testing.T) {
	service := &stubBoardService{board: boardResultFixture(), detail: domain.IssueDetail{Issue: domain.Issue{ID: "issue-1", DisplayID: "ISSUE-1", Title: "Initial title"}}, searchPage: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: "issue-1", Title: "Alpha", Snippet: "match"}}}}
	handler := NewBoardHTTPHandler(service)

	t.Run("board page head has no body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodHead, "/", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("body length = %d, want 0", recorder.Body.Len())
		}
		if !strings.Contains(recorder.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("content type = %q", recorder.Header().Get("Content-Type"))
		}
	})

	t.Run("detail api head returns etag and no body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodHead, "/api/issues/ISSUE-1", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("body length = %d, want 0", recorder.Body.Len())
		}
		if recorder.Header().Get("ETag") == "" {
			t.Fatal("expected etag header")
		}
	})

	t.Run("search api and search page head are bodyless", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			path string
		}{
			{name: "page", path: "/search?q=alpha"},
			{name: "api", path: "/api/search?q=alpha"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodHead, tc.path, nil)
				handler.ServeHTTP(recorder, request)
				if recorder.Code != http.StatusOK {
					t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
				}
				if recorder.Body.Len() != 0 {
					t.Fatalf("body length = %d, want 0", recorder.Body.Len())
				}
			})
		}
	})

	t.Run("etag matching handles wildcard quoted and weak values", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			ifNone   string
			wantCode int
			wantBody bool
			path     string
		}{
			{name: "html-wildcard", path: "/", ifNone: "*", wantCode: http.StatusNotModified, wantBody: false},
			{name: "html-quoted", path: "/", ifNone: "quoted", wantCode: http.StatusNotModified, wantBody: false},
			{name: "html-weak", path: "/", ifNone: "weak", wantCode: http.StatusNotModified, wantBody: false},
			{name: "html-non-match", path: "/", ifNone: "non-match", wantCode: http.StatusOK, wantBody: true},
			{name: "wildcard", path: "/api/board", ifNone: "*", wantCode: http.StatusNotModified, wantBody: false},
			{name: "quoted", path: "/api/board", ifNone: "quoted", wantCode: http.StatusNotModified, wantBody: false},
			{name: "weak", path: "/api/issues/ISSUE-1", ifNone: "weak", wantCode: http.StatusNotModified, wantBody: false},
			{name: "non-match", path: "/api/issues/ISSUE-1", ifNone: "non-match", wantCode: http.StatusOK, wantBody: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var etag string
				if tc.path == "/api/board" || tc.path == "/" {
					recorder := httptest.NewRecorder()
					request := httptest.NewRequest(http.MethodGet, tc.path, nil)
					handler.ServeHTTP(recorder, request)
					etag = recorder.Header().Get("ETag")
					if etag == "" {
						t.Fatal("expected initial etag")
					}
					switch tc.name {
					case "quoted", "html-quoted":
						tc.ifNone = etag
					case "html-weak":
						tc.ifNone = fmt.Sprintf("W/%s", etag)
					case "html-non-match":
						tc.ifNone = `"different"`
					}
				} else {
					recorder := httptest.NewRecorder()
					request := httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-1", nil)
					handler.ServeHTTP(recorder, request)
					etag = recorder.Header().Get("ETag")
					if etag == "" {
						t.Fatal("expected initial etag")
					}
					switch tc.name {
					case "weak":
						tc.ifNone = fmt.Sprintf("W/%s", etag)
					case "non-match":
						tc.ifNone = "\"different\""
					}
				}
				recorder := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, tc.path, nil)
				request.Header.Set("If-None-Match", tc.ifNone)
				handler.ServeHTTP(recorder, request)
				if recorder.Code != tc.wantCode {
					t.Fatalf("status = %d, want %d", recorder.Code, tc.wantCode)
				}
				if recorder.Body.Len() == 0 && tc.wantBody {
					t.Fatal("expected response body")
				}
				if recorder.Body.Len() != 0 && !tc.wantBody {
					t.Fatalf("expected empty body, got %q", recorder.Body.String())
				}
			})
		}
	})
}

func TestBoardHTTPHandlerRendersSearchPageStatesAndEscapesResults(t *testing.T) {
	service := &captureBoardService{stubBoardService: stubBoardService{board: boardResultFixture(), searchPage: domain.SearchPage{Results: []domain.SearchResult{{EntityType: domain.SearchEntityTypeIssue, EntityID: "issue-1", IssueID: stringPtr("ISSUE-1"), Title: "<strong>Alpha</strong>", Snippet: "match <script>alert(1)</script>", Score: 2.5}}}}}
	handler := NewBoardHTTPHandler(service)

	t.Run("empty query shows the initial prompt", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/search", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if !strings.Contains(recorder.Body.String(), "Enter a search query to find issues, comments, decisions, reviews, and attempt notes.") {
			t.Fatalf("body = %q", recorder.Body.String())
		}
	})

	t.Run("escaped results and query values render in the page", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/search?q=alpha&entity_type=issue", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		body := recorder.Body.String()
		if !strings.Contains(body, `value="alpha"`) {
			t.Fatalf("body missing query value: %s", body)
		}
		if !strings.Contains(body, "&lt;strong&gt;Alpha&lt;/strong&gt;") {
			t.Fatalf("body missing escaped title: %s", body)
		}
		if !strings.Contains(body, "match &lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Fatalf("body missing escaped snippet: %s", body)
		}
		if !strings.Contains(body, `href="/issues/ISSUE-1"`) {
			t.Fatalf("body missing issue link: %s", body)
		}
		if service.searchCalls != 1 {
			t.Fatalf("search calls = %d, want 1", service.searchCalls)
		}
	})

	t.Run("invalid search requests show the invalid state without calling search", func(t *testing.T) {
		service.searchCalls = 0
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/search?q=alpha&unsupported=1", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		body := recorder.Body.String()
		if !strings.Contains(body, "Invalid search query.") {
			t.Fatalf("body = %q", body)
		}
		if service.searchCalls != 0 {
			t.Fatalf("search calls = %d, want 0", service.searchCalls)
		}
	})

	t.Run("service errors render the unavailable state", func(t *testing.T) {
		service.searchCalls = 0
		service.stubBoardService.searchErr = errors.New("boom")
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/search?q=alpha", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		body := recorder.Body.String()
		if !strings.Contains(body, "Search temporarily unavailable.") {
			t.Fatalf("body = %q", body)
		}
	})
}

func TestBoardHTTPHandlerRejectsMalformedPathsAndInvalidSearchRequests(t *testing.T) {
	service := &captureBoardService{stubBoardService: stubBoardService{board: boardResultFixture()}}
	handler := NewBoardHTTPHandler(service)

	for _, tc := range []struct {
		name       string
		method     string
		path       string
		wantStatus int
	}{
		{name: "unsupported method on issue api", method: http.MethodPost, path: "/api/issues/ISSUE-1", wantStatus: http.StatusMethodNotAllowed},
		{name: "unsupported method on search api", method: http.MethodPost, path: "/api/search?q=alpha", wantStatus: http.StatusMethodNotAllowed},
		{name: "extra issue path segment", method: http.MethodGet, path: "/issues/ISSUE-1/extra", wantStatus: http.StatusBadRequest},
		{name: "missing issue identifier", method: http.MethodGet, path: "/issues/", wantStatus: http.StatusBadRequest},
		{name: "unknown route", method: http.MethodGet, path: "/api/missing", wantStatus: http.StatusNotFound},
		{name: "invalid search limit", method: http.MethodGet, path: "/api/search?q=alpha&limit=9000", wantStatus: http.StatusBadRequest},
		{name: "invalid search param", method: http.MethodGet, path: "/api/search?q=alpha&unsupported=1", wantStatus: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service.searchCalls = 0
			service.boardCalls = 0
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(tc.method, tc.path, nil)
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.wantStatus)
			}
			if tc.method == http.MethodPost && tc.path == "/api/issues/ISSUE-1" {
				if service.boardCalls != 0 || service.searchCalls != 0 {
					t.Fatalf("expected no service calls on method rejection, got board=%d search=%d", service.boardCalls, service.searchCalls)
				}
			}
			if tc.path == "/api/search?q=alpha&limit=9000" || tc.path == "/api/search?q=alpha&unsupported=1" {
				if service.searchCalls != 0 {
					t.Fatalf("expected no search calls for invalid search input, got %d", service.searchCalls)
				}
			}
			if tc.path == "/issues/ISSUE-1/extra" || tc.path == "/issues/" {
				if service.boardCalls != 0 {
					t.Fatalf("expected no service calls for malformed issue path, got %d", service.boardCalls)
				}
			}
		})
	}
}

func TestBoardHTTPHandlerMapsServiceErrorsToPublicResponses(t *testing.T) {
	service := &captureBoardService{stubBoardService: stubBoardService{board: boardResultFixture()}}
	handler := NewBoardHTTPHandler(service)

	t.Run("issue detail service errors become 500", func(t *testing.T) {
		service.stubBoardService.err = errors.New("boom")
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/issues/ISSUE-1", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusInternalServerError)
		}
		if !strings.Contains(recorder.Body.String(), http.StatusText(http.StatusInternalServerError)) {
			t.Fatalf("body = %q", recorder.Body.String())
		}
	})

	t.Run("search page service errors become 500", func(t *testing.T) {
		service.stubBoardService.err = errors.New("boom")
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/search?q=alpha", nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusInternalServerError)
		}
	})
}
