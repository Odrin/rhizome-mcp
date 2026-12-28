package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"rhizome-mcp/internal/domain"
)

// BoardIssueListItem is the bounded, read-only issue registry projection
// returned by GET /api/issue-list. It deliberately omits body fields
// (description, acceptance_criteria), session IDs, lease tokens, and
// comparison values.
type BoardIssueListItem struct {
	ID                     string     `json:"id"`
	DisplayID              string     `json:"display_id"`
	SequenceNo             int64      `json:"sequence_no"`
	Type                   string     `json:"type"`
	Title                  string     `json:"title"`
	Status                 string     `json:"status"`
	EffectiveStatus        string     `json:"effective_status"`
	Priority               string     `json:"priority"`
	ParentIssueID          *string    `json:"parent_issue_id,omitempty"`
	BlockedReason          *string    `json:"blocked_reason,omitempty"`
	Version                int64      `json:"version"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
	ClosedAt               *time.Time `json:"closed_at,omitempty"`
	ArchivedAt             *time.Time `json:"archived_at,omitempty"`
	Labels                 []string   `json:"labels"`
	UnresolvedBlockerCount int64      `json:"unresolved_blocker_count"`
	IsBlocked              bool       `json:"is_blocked"`
	IsClaimable            bool       `json:"is_claimable"`
	ActiveAttemptID        *string    `json:"active_attempt_id,omitempty"`
}

// BoardIssueListResponse is the JSON payload returned by GET /api/issue-list.
type BoardIssueListResponse struct {
	Items      []BoardIssueListItem `json:"items"`
	NextCursor *string              `json:"next_cursor"`
	HasMore    bool                 `json:"has_more"`
}

func boardIssueListItemFromDomain(projection domain.IssueProjection) BoardIssueListItem {
	labels := make([]string, len(projection.Issue.Labels))
	for j, label := range projection.Issue.Labels {
		labels[j] = label.Name
	}
	var closedAt, archivedAt *time.Time
	if projection.Issue.ClosedAt != nil {
		t := projection.Issue.ClosedAt.UTC()
		closedAt = &t
	}
	if projection.Issue.ArchivedAt != nil {
		t := projection.Issue.ArchivedAt.UTC()
		archivedAt = &t
	}
	return BoardIssueListItem{
		ID:                     projection.Issue.ID,
		DisplayID:              projection.Issue.DisplayID,
		SequenceNo:             projection.Issue.SequenceNo,
		Type:                   string(projection.Issue.Type),
		Title:                  projection.Issue.Title,
		Status:                 string(projection.Issue.Status),
		EffectiveStatus:        string(projection.EffectiveStatus),
		Priority:               string(projection.Issue.Priority),
		ParentIssueID:          copyOptionalString(projection.Issue.ParentID),
		BlockedReason:          copyOptionalString(projection.Issue.BlockedReason),
		Version:                projection.Issue.Version,
		CreatedAt:              projection.Issue.CreatedAt.UTC(),
		UpdatedAt:              projection.Issue.UpdatedAt.UTC(),
		ClosedAt:               closedAt,
		ArchivedAt:             archivedAt,
		Labels:                 labels,
		UnresolvedBlockerCount: projection.UnresolvedBlockerCount,
		IsBlocked:              projection.IsBlocked,
		IsClaimable:            projection.IsClaimable,
		ActiveAttemptID:        copyOptionalString(projection.ActiveAttemptID),
	}
}

func boardIssueListResponseFromDomain(page domain.IssueList) BoardIssueListResponse {
	items := make([]BoardIssueListItem, len(page.Items))
	for i, projection := range page.Items {
		items[i] = boardIssueListItemFromDomain(projection)
	}
	var nextCursor *string
	if page.NextCursor != nil {
		value := *page.NextCursor
		nextCursor = &value
	}
	return BoardIssueListResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    page.HasMore,
	}
}

func parseBoardIssueListBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}

func parseBoardIssueListRequest(requestURL *url.URL) (domain.ListIssuesInput, error) {
	input := domain.ListIssuesInput{}
	if requestURL == nil {
		return input.Validate()
	}
	values, err := url.ParseQuery(requestURL.RawQuery)
	if err != nil {
		return domain.ListIssuesInput{}, fmt.Errorf("invalid query string")
	}
	for key := range values {
		switch key {
		case "effective_status", "priority", "type", "label",
			"parent_issue_id",
			"is_claimable", "is_blocked", "include_archived",
			"sort", "limit", "cursor":
			continue
		default:
			return domain.ListIssuesInput{}, fmt.Errorf("unsupported parameter: %s", key)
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

	for _, raw := range values["effective_status"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid effective_status")
		}
		input.EffectiveStatuses = append(input.EffectiveStatuses, domain.EffectiveStatus(trimmed))
	}
	for _, raw := range values["priority"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid priority")
		}
		input.Priorities = append(input.Priorities, domain.Priority(trimmed))
	}
	for _, raw := range values["type"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid type")
		}
		input.Types = append(input.Types, domain.Type(trimmed))
	}
	for _, raw := range values["label"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid label")
		}
		input.Labels = append(input.Labels, trimmed)
	}

	if raw, ok, err := singleValue("parent_issue_id"); err != nil {
		return domain.ListIssuesInput{}, err
	} else if ok {
		if raw == "" {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid parent_issue_id")
		}
		identifier, err := domain.ParseIssueIdentifier(raw)
		if err != nil {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid parent_issue_id")
		}
		input.ParentIssueID = &identifier.Value
	}
	if raw, ok, err := singleValue("is_claimable"); err != nil {
		return domain.ListIssuesInput{}, err
	} else if ok {
		parsed, valid := parseBoardIssueListBool(raw)
		if !valid {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid is_claimable")
		}
		input.IsClaimable = &parsed
	}
	if raw, ok, err := singleValue("is_blocked"); err != nil {
		return domain.ListIssuesInput{}, err
	} else if ok {
		parsed, valid := parseBoardIssueListBool(raw)
		if !valid {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid is_blocked")
		}
		input.IsBlocked = &parsed
	}
	if raw, ok, err := singleValue("include_archived"); err != nil {
		return domain.ListIssuesInput{}, err
	} else if ok {
		parsed, valid := parseBoardIssueListBool(raw)
		if !valid {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid include_archived")
		}
		input.IncludeArchived = parsed
	}
	if raw, ok, err := singleValue("sort"); err != nil {
		return domain.ListIssuesInput{}, err
	} else if ok {
		sortOrder, err := domain.ParseIssueSortOrder(raw)
		if err != nil {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid sort")
		}
		input.Sort = sortOrder
	}
	if raw, ok, err := singleValue("limit"); err != nil {
		return domain.ListIssuesInput{}, err
	} else if ok {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > domain.MaxCollectionLimit {
			return domain.ListIssuesInput{}, fmt.Errorf("invalid limit")
		}
		input.Limit = parsed
	}
	if raw, ok, err := singleValue("cursor"); err != nil {
		return domain.ListIssuesInput{}, err
	} else if ok {
		input.Cursor = raw
	}

	return input.Validate()
}

func writeIssueListJSONError(w http.ResponseWriter, method string, statusCode int, message string) {
	payload, err := json.Marshal(map[string]string{"error": message})
	if err != nil {
		payload = []byte(`{"error":"invalid issue list request"}`)
	}
	writeBoardHTTPResponse(w, statusCode, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func serveIssueListAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, requestURL *url.URL) {
	provider, ok := boardService.(BoardIssueListProvider)
	if !ok {
		writeIssueListJSONError(w, method, http.StatusServiceUnavailable, "issue list unavailable")
		return
	}
	input, err := parseBoardIssueListRequest(requestURL)
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "invalid issue list request"
		}
		writeIssueListJSONError(w, method, http.StatusBadRequest, message)
		return
	}
	page, err := provider.ListIssues(ctx, input)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) && domainErr.Code == domain.CodeInvalidArgument {
			message := strings.TrimSpace(domainErr.Message)
			if message == "" {
				message = "invalid issue list request"
			}
			writeIssueListJSONError(w, method, http.StatusBadRequest, message)
			return
		}
		writeIssueListJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	payload, err := json.Marshal(boardIssueListResponseFromDomain(page))
	if err != nil {
		writeIssueListJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, method != http.MethodHead)
}
