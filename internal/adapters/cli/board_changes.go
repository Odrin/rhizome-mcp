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

const (
	defaultBoardChangesLimit = 50
	maxBoardChangesLimit     = 100
)

// BoardChangeEvent is the strictly redacted projection of one issue_events
// row returned by GET /api/changes. It omits raw payloads, session IDs, lease
// tokens, checkpoint contents, comments, descriptions, and comparison values.
type BoardChangeEvent struct {
	ID             int64     `json:"id"`
	Category       string    `json:"category"`
	EventType      string    `json:"event_type"`
	IssueID        *string   `json:"issue_id,omitempty"`
	IssueDisplayID *string   `json:"issue_display_id,omitempty"`
	IssueTitle     *string   `json:"issue_title,omitempty"`
	AttemptID      *string   `json:"attempt_id,omitempty"`
	Summary        string    `json:"summary"`
	CreatedAt      time.Time `json:"created_at"`
}

// BoardChangesResponse is the JSON payload returned by GET /api/changes.
type BoardChangesResponse struct {
	Events        []BoardChangeEvent `json:"events"`
	LatestEventID int64              `json:"latest_event_id"`
	NextEventID   int64              `json:"next_event_id"`
	HasMore       bool               `json:"has_more"`
	CursorReset   bool               `json:"cursor_reset"`
}

var boardChangeCategoryEventTypes = map[string][]string{
	"highlights": {
		"attempt_completed",
		"attempt_failed",
		"attempt_interrupted",
		"status_changed",
		"relation_added",
		"review_requested",
		"review_approved",
		"review_changes_requested",
		"review_superseded",
		"review_cancelled",
	},
	"attempt": {
		"attempt_completed",
		"attempt_failed",
		"attempt_interrupted",
		"attempt_cancelled",
	},
	"blocker": {
		"status_changed",
		"relation_added",
		"relation_removed",
	},
	"review": {
		"review_requested",
		"review_approved",
		"review_changes_requested",
		"review_superseded",
		"review_cancelled",
		"review_claimed",
	},
}

func boardChangeCategoryForEventType(eventType string) string {
	switch eventType {
	case "attempt_started", "attempt_completed", "attempt_failed", "attempt_interrupted", "attempt_cancelled":
		return "attempt"
	case "status_changed", "relation_added", "relation_removed":
		return "blocker"
	case "review_requested", "review_claimed", "review_approved", "review_changes_requested", "review_superseded", "review_cancelled":
		return "review"
	default:
		return "other"
	}
}

func sanitizeChangeCode(raw any) string {
	str, ok := raw.(string)
	if !ok {
		return ""
	}
	trimmed := strings.TrimSpace(str)
	if trimmed == "" || len(trimmed) > 32 {
		return ""
	}
	for _, r := range trimmed {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return ""
		}
	}
	return trimmed
}

func summarizeBoardChangeEvent(event domain.IssueEvent) string {
	var fields map[string]any
	if len(event.Payload) > 0 {
		_ = json.Unmarshal(event.Payload, &fields)
	}
	pick := func(keys ...string) string {
		for _, key := range keys {
			if code := sanitizeChangeCode(fields[key]); code != "" {
				return code
			}
		}
		return ""
	}

	switch event.EventType {
	case "attempt_completed":
		if target := pick("target_issue_status", "to_status", "status"); target != "" {
			return fmt.Sprintf("Attempt completed (to %s)", target)
		}
		return "Attempt completed"
	case "attempt_failed":
		if reason := pick("failure_reason_code"); reason != "" {
			return fmt.Sprintf("Attempt failed (%s)", reason)
		}
		return "Attempt failed"
	case "attempt_interrupted":
		if reason := pick("interruption_reason_code"); reason != "" {
			return fmt.Sprintf("Attempt interrupted (%s)", reason)
		}
		return "Attempt interrupted"
	case "attempt_cancelled":
		return "Attempt cancelled"
	case "attempt_started":
		return "Attempt started"
	case "status_changed":
		if to := pick("to_status", "status", "new_status"); to != "" {
			return fmt.Sprintf("Status changed to %s", to)
		}
		return "Status changed"
	case "relation_added":
		if rel := pick("relation_type", "type"); rel != "" {
			return fmt.Sprintf("Relation added (%s)", rel)
		}
		return "Relation added"
	case "relation_removed":
		if rel := pick("relation_type", "type"); rel != "" {
			return fmt.Sprintf("Relation removed (%s)", rel)
		}
		return "Relation removed"
	case "review_requested":
		return "Review requested"
	case "review_claimed":
		return "Review claimed"
	case "review_approved":
		return "Review approved"
	case "review_changes_requested":
		return "Review changes requested"
	case "review_superseded":
		return "Review superseded"
	case "review_cancelled":
		return "Review cancelled"
	case "issue_created":
		return "Issue created"
	case "issue_updated":
		return "Issue updated"
	case "issue_archived":
		return "Issue archived"
	case "issue_unarchived":
		return "Issue restored from archive"
	case "labels_changed":
		return "Labels changed"
	case "comment_added":
		return "Comment added"
	case "comment_updated":
		return "Comment updated"
	case "decision_recorded":
		return "Decision recorded"
	case "reservation_reserved":
		return "Resource reserved"
	case "reservation_released":
		return "Resource released"
	default:
		label := strings.ReplaceAll(strings.TrimSpace(event.EventType), "_", " ")
		if label == "" {
			return "Project event"
		}
		return strings.ToUpper(label[:1]) + label[1:]
	}
}

func boardChangeEventFromDomain(event domain.IssueEvent) BoardChangeEvent {
	return BoardChangeEvent{
		ID:        event.ID,
		Category:  boardChangeCategoryForEventType(event.EventType),
		EventType: event.EventType,
		IssueID:   copyOptionalString(event.IssueID),
		AttemptID: copyOptionalString(event.AttemptID),
		Summary:   summarizeBoardChangeEvent(event),
		CreatedAt: event.CreatedAt.UTC(),
	}
}

func parseBoardChangesRequest(requestURL *url.URL) (domain.GetChangesInput, error) {
	input := domain.GetChangesInput{Limit: defaultBoardChangesLimit}
	if requestURL == nil {
		return input.Validate()
	}
	values, err := url.ParseQuery(requestURL.RawQuery)
	if err != nil {
		return domain.GetChangesInput{}, fmt.Errorf("invalid query string")
	}
	for key := range values {
		switch key {
		case "since_event_id", "limit", "category", "event_type":
			continue
		default:
			return domain.GetChangesInput{}, fmt.Errorf("unsupported parameter: %s", key)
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

	if raw, ok, err := singleValue("since_event_id"); err != nil {
		return domain.GetChangesInput{}, err
	} else if ok {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			return domain.GetChangesInput{}, fmt.Errorf("invalid since_event_id")
		}
		input.SinceEventID = parsed
	}

	if raw, ok, err := singleValue("limit"); err != nil {
		return domain.GetChangesInput{}, err
	} else if ok {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > maxBoardChangesLimit {
			return domain.GetChangesInput{}, fmt.Errorf("invalid limit")
		}
		if parsed == 0 {
			input.Limit = defaultBoardChangesLimit
		} else {
			input.Limit = parsed
		}
	}

	var eventTypes []string
	for _, raw := range values["event_type"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return domain.GetChangesInput{}, fmt.Errorf("invalid event_type")
		}
		eventTypes = append(eventTypes, trimmed)
	}

	if raw, ok, err := singleValue("category"); err != nil {
		return domain.GetChangesInput{}, err
	} else if ok {
		category := strings.ToLower(raw)
		switch category {
		case "", "all":
			// No category filter.
		case "highlights", "attempt", "blocker", "review":
			if len(eventTypes) == 0 {
				eventTypes = append(eventTypes, boardChangeCategoryEventTypes[category]...)
			}
		default:
			return domain.GetChangesInput{}, fmt.Errorf("invalid category")
		}
	}
	input.EventTypes = eventTypes

	return input.Validate()
}

func writeChangesJSONError(w http.ResponseWriter, method string, statusCode int, message string) {
	payload, err := json.Marshal(map[string]string{"error": message})
	if err != nil {
		payload = []byte(`{"error":"invalid changes request"}`)
	}
	writeBoardHTTPResponse(w, statusCode, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func serveChangesAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, requestURL *url.URL) {
	provider, ok := boardService.(BoardChangesProvider)
	if !ok {
		writeChangesJSONError(w, method, http.StatusServiceUnavailable, "changes feed unavailable")
		return
	}
	input, err := parseBoardChangesRequest(requestURL)
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "invalid changes request"
		}
		writeChangesJSONError(w, method, http.StatusBadRequest, message)
		return
	}
	page, err := provider.GetChanges(ctx, input)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) && domainErr.Code == domain.CodeInvalidArgument {
			message := strings.TrimSpace(domainErr.Message)
			if message == "" {
				message = "invalid changes request"
			}
			writeChangesJSONError(w, method, http.StatusBadRequest, message)
			return
		}
		writeChangesJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	if input.SinceEventID > page.LatestEventID {
		payload, err := json.Marshal(BoardChangesResponse{
			Events:        []BoardChangeEvent{},
			LatestEventID: page.LatestEventID,
			NextEventID:   page.LatestEventID,
			HasMore:       false,
			CursorReset:   true,
		})
		if err != nil {
			writeChangesJSONError(w, method, http.StatusInternalServerError, "internal server error")
			return
		}
		writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, method != http.MethodHead)
		return
	}
	events := make([]BoardChangeEvent, len(page.Events))
	for i, event := range page.Events {
		ev := boardChangeEventFromDomain(event)
		if ev.IssueID != nil {
			if displayID := strings.TrimSpace(page.IssueDisplayIDs[*ev.IssueID]); displayID != "" {
				ev.IssueDisplayID = &displayID
			}
			if title, ok := page.IssueTitles[*ev.IssueID]; ok && strings.TrimSpace(title) != "" {
				t := title
				ev.IssueTitle = &t
			}
		}
		events[i] = ev
	}
	nextEventID := page.NextEventID
	if !page.HasMore && len(events) > 0 {
		nextEventID = events[len(events)-1].ID
	}
	payload, err := json.Marshal(BoardChangesResponse{
		Events:        events,
		LatestEventID: page.LatestEventID,
		NextEventID:   nextEventID,
		HasMore:       page.HasMore,
		CursorReset:   false,
	})
	if err != nil {
		writeChangesJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, method != http.MethodHead)
}
