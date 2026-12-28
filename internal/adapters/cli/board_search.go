package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"rhizome-mcp/internal/domain"
)

// formatBoardSearchQuery converts a user's Board search string into a safe
// SQLite FTS5 query while preserving explicit double-quoted phrases. Unquoted
// tokens are quoted individually so punctuation (such as ISSUE-372,
// multi-project, file paths, or version strings) never triggers FTS5 syntax
// errors, and space-separated terms use FTS5's implicit AND semantics.
func formatBoardSearchQuery(raw string) string {
	var parts []string
	var current strings.Builder
	i := 0
	for i < len(raw) {
		r, size := utf8.DecodeRuneInString(raw[i:])
		if unicode.IsSpace(r) {
			i += size
			continue
		}
		if r == '"' {
			i += size
			current.Reset()
			for i < len(raw) {
				ch, chSize := utf8.DecodeRuneInString(raw[i:])
				if ch == '"' {
					i += chSize
					if i < len(raw) && raw[i] == '"' {
						current.WriteByte('"')
						i++
						continue
					}
					break
				}
				current.WriteRune(ch)
				i += chSize
			}
			if phrase := strings.TrimSpace(current.String()); phrase != "" {
				parts = append(parts, quoteFTS5Term(phrase))
			}
			continue
		}
		current.Reset()
		for i < len(raw) {
			ch, chSize := utf8.DecodeRuneInString(raw[i:])
			if unicode.IsSpace(ch) || ch == '"' {
				break
			}
			current.WriteRune(ch)
			i += chSize
		}
		if token := current.String(); token != "" {
			parts = append(parts, quoteFTS5Term(token))
		}
	}
	return strings.Join(parts, " ")
}

func quoteFTS5Term(term string) string {
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

func executeBoardSearch(ctx context.Context, boardService BoardHTTPService, input domain.SearchInput) (domain.SearchPage, error) {
	rawQuery := strings.TrimSpace(input.Query)
	if rawQuery == "" {
		return domain.SearchPage{Results: []domain.SearchResult{}}, nil
	}
	normalized, err := input.Validate()
	if err != nil {
		return domain.SearchPage{}, err
	}

	var directMatch *domain.SearchResult
	if boardSearchAllowsIssues(normalized.EntityTypes) {
		directMatch, err = lookupDirectBoardSearchIssue(ctx, boardService, rawQuery, normalized)
		if err != nil {
			return domain.SearchPage{}, err
		}
	}

	ftsQuery := formatBoardSearchQuery(rawQuery)
	if ftsQuery == "" {
		if directMatch != nil && normalized.Cursor == "" {
			return domain.SearchPage{Results: []domain.SearchResult{*directMatch}}, nil
		}
		return domain.SearchPage{Results: []domain.SearchResult{}}, nil
	}

	if directMatch != nil && normalized.Cursor == "" && normalized.Limit == 1 {
		return domain.SearchPage{Results: []domain.SearchResult{*directMatch}}, nil
	}

	ftsInput := input
	ftsInput.Query = ftsQuery
	if directMatch != nil && normalized.Cursor == "" {
		ftsInput.Limit = normalized.Limit - 1
	}

	page, err := boardService.Search(ctx, ftsInput)
	if err != nil {
		return domain.SearchPage{}, err
	}
	if directMatch != nil {
		if normalized.Cursor == "" {
			return mergeDirectBoardSearchMatch(page, *directMatch), nil
		}
		return excludeDirectBoardSearchMatch(page, directMatch.EntityID), nil
	}
	return page, nil
}

func boardSearchAllowsIssues(entityTypes []domain.SearchEntityType) bool {
	return len(entityTypes) == 0 || slices.Contains(entityTypes, domain.SearchEntityTypeIssue)
}

func lookupDirectBoardSearchIssue(ctx context.Context, boardService BoardHTTPService, rawQuery string, input domain.SearchInput) (*domain.SearchResult, error) {
	identifier, err := domain.ParseIssueIdentifier(rawQuery)
	if err != nil {
		return nil, nil
	}
	detail, err := boardService.GetIssueDetail(ctx, identifier.Value)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) && (domainErr.Code == domain.CodeIssueNotFound || domainErr.Code == domain.CodeInvalidArgument) {
			return nil, nil
		}
		return nil, err
	}
	issueID := strings.TrimSpace(detail.Issue.ID)
	displayID := strings.TrimSpace(detail.Issue.DisplayID)
	if issueID == "" && displayID == "" {
		return nil, nil
	}
	switch identifier.Kind {
	case domain.IssueIdentifierDisplayID:
		if displayID != "" && !strings.EqualFold(displayID, identifier.Value) {
			return nil, nil
		}
	case domain.IssueIdentifierInternalID:
		if issueID != "" && issueID != identifier.Value {
			return nil, nil
		}
	}
	if !input.IncludeArchived && detail.Issue.ArchivedAt != nil {
		return nil, nil
	}
	if input.IssueID != nil {
		filterIdent, err := domain.ParseIssueIdentifier(*input.IssueID)
		if err != nil {
			return nil, nil
		}
		switch filterIdent.Kind {
		case domain.IssueIdentifierInternalID:
			if detail.Issue.ID != filterIdent.Value {
				return nil, nil
			}
		case domain.IssueIdentifierDisplayID:
			if !strings.EqualFold(detail.Issue.DisplayID, filterIdent.Value) {
				return nil, nil
			}
		}
	}
	if input.EpicID != nil {
		if detail.Issue.ParentID == nil || strings.TrimSpace(*detail.Issue.ParentID) == "" {
			return nil, nil
		}
		parentID := *detail.Issue.ParentID
		epicIdent, err := domain.ParseIssueIdentifier(*input.EpicID)
		if err != nil {
			return nil, nil
		}
		if epicIdent.Kind == domain.IssueIdentifierInternalID {
			if parentID != epicIdent.Value {
				return nil, nil
			}
		} else {
			matched := false
			resolvedInGraph := false
			for _, node := range detail.Graph.Nodes {
				if node.ID == parentID {
					resolvedInGraph = true
					matched = strings.EqualFold(node.DisplayID, epicIdent.Value)
					break
				}
			}
			if !resolvedInGraph {
				epicDetail, err := boardService.GetIssueDetail(ctx, epicIdent.Value)
				if err != nil {
					var domainErr *domain.Error
					if errors.As(err, &domainErr) && domainErr.Code == domain.CodeIssueNotFound {
						return nil, nil
					}
					return nil, err
				}
				matched = parentID == epicDetail.Issue.ID
			}
			if !matched {
				return nil, nil
			}
		}
	}
	if len(input.Statuses) > 0 && !slices.Contains(input.Statuses, detail.Issue.Status) {
		return nil, nil
	}
	if len(input.Labels) > 0 {
		matchedLabel := false
		for _, want := range input.Labels {
			for _, have := range detail.Issue.Labels {
				if strings.EqualFold(have.Name, want) {
					matchedLabel = true
					break
				}
			}
			if matchedLabel {
				break
			}
		}
		if !matchedLabel {
			return nil, nil
		}
	}
	if displayID == "" {
		displayID = issueID
	}
	if issueID == "" {
		issueID = displayID
	}
	title := strings.TrimSpace(detail.Issue.Title)
	if title == "" {
		title = displayID
	}
	return &domain.SearchResult{
		EntityType:     domain.SearchEntityTypeIssue,
		EntityID:       issueID,
		IssueID:        &displayID,
		IssueDisplayID: strings.TrimSpace(detail.Issue.DisplayID),
		Title:          title,
		Snippet:        buildDirectIssueSnippet(detail, displayID, input.SnippetLength),
		Score:          0,
	}, nil
}

func mergeDirectBoardSearchMatch(page domain.SearchPage, direct domain.SearchResult) domain.SearchPage {
	merged := make([]domain.SearchResult, 0, len(page.Results)+1)
	merged = append(merged, direct)
	for _, item := range page.Results {
		if item.EntityType == domain.SearchEntityTypeIssue && item.EntityID == direct.EntityID {
			if strings.TrimSpace(item.Snippet) != "" {
				merged[0].Snippet = item.Snippet
			}
			continue
		}
		merged = append(merged, item)
	}
	page.Results = merged
	return page
}

func excludeDirectBoardSearchMatch(page domain.SearchPage, entityID string) domain.SearchPage {
	filtered := make([]domain.SearchResult, 0, len(page.Results))
	for _, item := range page.Results {
		if item.EntityType == domain.SearchEntityTypeIssue && item.EntityID == entityID {
			continue
		}
		filtered = append(filtered, item)
	}
	page.Results = filtered
	return page
}

func buildDirectIssueSnippet(detail domain.IssueDetail, displayID string, maxRunes int) string {
	var text string
	if detail.Issue.Description != nil {
		text = strings.Join(strings.Fields(*detail.Issue.Description), " ")
	}
	if text == "" {
		text = displayID + " · " + string(EffectiveStatusForIssue(detail))
	}
	return truncateRunes(text, maxRunes)
}

func truncateRunes(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes])
}
