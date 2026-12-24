package cli

import (
	"encoding/json"
	"html/template"

	"rhizome-mcp/internal/domain"
)

// enabledRoutes enables client preview views incrementally.
var enabledRoutes = map[string]bool{"board": true, "issue": true, "search": true}

func useBoardPreview(page string, routes map[string]bool) bool {
	return previewEnabled && routes[page]
}

type boardBootstrap struct {
	Version int     `json:"v"`
	Page    string  `json:"page"`
	ETag    *string `json:"etag"`
	Data    any     `json:"data"`
}

type boardPreviewShell struct {
	Title, Page, Endpoint, Route, BoardETag, Bootstrap string
	Style, AppStyle                                    template.CSS
	AppScript                                          template.JS
	View                                               any
}

func renderBoardPreview(page string, data any, etag *string, view any, title string, style template.CSS, endpoint, route, boardETag string) (string, error) {
	payload, err := json.Marshal(boardBootstrap{Version: 1, Page: page, ETag: etag, Data: data})
	if err != nil {
		return "", err
	}
	return renderBoardTemplate("boardPreviewShell", boardPreviewShell{
		Title: title, Page: page, Endpoint: endpoint, Route: route, BoardETag: boardETag,
		Bootstrap: string(payload), Style: style,
		AppStyle:  template.CSS(boardPreviewStyle),
		AppScript: template.JS(boardPreviewScript), View: view,
	})
}

func renderBoardPreviewBoard(result domain.BoardResult, etag string) (string, error) {
	view := newBoardServedPageViewModelWithETag(result, servedBoardSearchState{}, etag)
	return renderBoardPreview("board", boardResponseFromDomain(result), &etag, view, view.Title, view.Style, "/api/board", "/", etag)
}

func renderBoardPreviewIssue(detail domain.IssueDetail) (string, error) {
	payload, etag, err := issueDetailJSON(detail)
	if err != nil {
		return "", err
	}
	view := newIssueDetailPageViewModel(detail)
	return renderBoardPreview("issue", json.RawMessage(payload), &etag, view, view.Title, view.Style, view.BoardEndpoint, view.BoardRoute, "")
}

func renderBoardPreviewSearch(result domain.BoardResult, input domain.SearchInput, page domain.SearchPage, state servedBoardSearchState, etag string) (string, error) {
	view := newBoardServedPageViewModelWithETag(result, state, etag)
	output := boardSearchResponseFromDomain(page)
	kind := "success"
	if state.Invalid {
		kind = "invalid"
	} else if state.Error {
		kind = "error"
	} else if state.Query == "" {
		kind = "initial"
	}
	types := input.EntityTypes
	if types == nil {
		types = []domain.SearchEntityType{}
	}
	data := map[string]any{"query": state.Query, "entity_types": types, "include_archived": input.IncludeArchived, "limit": input.Limit, "snippet_length": input.SnippetLength, "cursor": input.Cursor, "state": kind, "message": state.StatusMessage, "results": output["results"], "next_cursor": output["next_cursor"], "has_more": output["has_more"]}
	return renderBoardPreview("search", data, nil, view, view.Title, view.Style, "/api/board", "/search", etag)
}
