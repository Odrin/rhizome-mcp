package cli

import (
	"encoding/json"
	"html/template"
	"strings"

	"rhizome-mcp/internal/domain"
)

type boardBootstrap struct {
	Version int     `json:"v"`
	Page    string  `json:"page"`
	ETag    *string `json:"etag"`
	Data    any     `json:"data"`
}

type boardAppShell struct {
	Title, Page, Endpoint, Route, BoardETag, Bootstrap string
	Style, AppStyle                                    template.CSS
	AppScript                                          template.JS
	View                                               any
}

func renderBoardAppShell(page string, data any, etag *string, view any, title string, style template.CSS, endpoint, route, boardETag string) (string, error) {
	payload, err := json.Marshal(boardBootstrap{Version: 1, Page: page, ETag: etag, Data: data})
	if err != nil {
		return "", err
	}
	return renderBoardTemplate("boardAppShell", boardAppShell{
		Title: title, Page: page, Endpoint: endpoint, Route: route, BoardETag: boardETag,
		Bootstrap: string(payload), Style: style,
		AppStyle:  template.CSS(boardAppStyle),
		AppScript: template.JS(boardAppScript), View: view,
	})
}

func renderServedBoardAppHTML(result domain.BoardResult, etag string) (string, error) {
	if etag == "" {
		etag = semanticBoardETag(result)
	}
	view := newBoardServedPageViewModelWithETag(result, servedBoardSearchState{}, etag)
	return renderBoardAppShell("board", boardResponseFromDomain(result), &etag, view, view.Title, view.Style, "/api/board", "/", etag)
}

func renderIssueDetailAppHTML(detail domain.IssueDetail) (string, error) {
	payload, etag, err := issueDetailJSON(detail)
	if err != nil {
		return "", err
	}
	view := newIssueDetailPageViewModel(detail)
	return renderBoardAppShell("issue", json.RawMessage(payload), &etag, view, view.Title, view.Style, view.BoardEndpoint, view.BoardRoute, "")
}

func renderSearchPageAppHTML(result domain.BoardResult, input domain.SearchInput, page domain.SearchPage, state servedBoardSearchState, etag string) (string, error) {
	if etag == "" {
		etag = semanticBoardETag(result)
	}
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
	statuses := input.Statuses
	if statuses == nil {
		statuses = []domain.Status{}
	}
	labels := input.Labels
	if labels == nil {
		labels = []string{}
	}
	data := map[string]any{
		"query":            state.Query,
		"entity_types":     types,
		"statuses":         statuses,
		"labels":           labels,
		"include_archived": input.IncludeArchived,
		"limit":            input.Limit,
		"snippet_length":   input.SnippetLength,
		"cursor":           input.Cursor,
		"state":            kind,
		"message":          state.StatusMessage,
		"results":          output["results"],
		"next_cursor":      output["next_cursor"],
		"has_more":         output["has_more"],
	}
	if input.EpicID != nil {
		data["epic_id"] = *input.EpicID
	}
	if input.IssueID != nil {
		data["issue_id"] = *input.IssueID
	}
	if result.ProjectID != "" {
		data["project_id"] = result.ProjectID
	}
	if result.ProjectName != nil && strings.TrimSpace(*result.ProjectName) != "" {
		data["project_name"] = *result.ProjectName
	}
	return renderBoardAppShell("search", data, nil, view, view.Title, view.Style, "/api/board", "/search", etag)
}
