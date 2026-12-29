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
	defaultBoardHistoryLimit = 20
	maxBoardHistoryLimit     = 100
)

// BoardIssueActivityItem is the redacted projection of one issue activity row
// returned by GET /api/issues/{id}/activity. It omits comparison values, lease
// tokens, and session IDs.
type BoardIssueActivityItem struct {
	EntityType string    `json:"entity_type"`
	EntityID   string    `json:"entity_id"`
	IssueID    string    `json:"issue_id"`
	Summary    string    `json:"summary"`
	OccurredAt time.Time `json:"occurred_at"`
}

// BoardIssueActivityResponse is the JSON payload returned by
// GET /api/issues/{id}/activity.
type BoardIssueActivityResponse struct {
	Items      []BoardIssueActivityItem `json:"items"`
	NextCursor *string                  `json:"next_cursor"`
	HasMore    bool                     `json:"has_more"`
}

// BoardIssueReservationItem is the redacted projection of one reservation row
// returned by GET /api/issues/{id}/reservations. It omits comparison_value,
// lease tokens, and session IDs.
type BoardIssueReservationItem struct {
	ID            string     `json:"id"`
	IssueID       string     `json:"issue_id"`
	AttemptID     string     `json:"attempt_id"`
	Kind          string     `json:"kind"`
	DisplayValue  string     `json:"display_value"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	ReleasedAt    *time.Time `json:"released_at,omitempty"`
	ReleaseReason *string    `json:"release_reason,omitempty"`
}

// BoardIssueReservationsResponse is the JSON payload returned by
// GET /api/issues/{id}/reservations.
type BoardIssueReservationsResponse struct {
	Items      []BoardIssueReservationItem `json:"items"`
	NextCursor *string                     `json:"next_cursor"`
	HasMore    bool                        `json:"has_more"`
}

func summarizeActivityItem(item domain.ActivityItem) string {
	firstNonEmpty := func(values ...*string) string {
		for _, v := range values {
			if v != nil && strings.TrimSpace(*v) != "" {
				return strings.TrimSpace(*v)
			}
		}
		return ""
	}
	switch item.EntityType {
	case domain.ActivityEntityTypeComment:
		if item.Comment != nil && strings.TrimSpace(item.Comment.Content) != "" {
			return strings.TrimSpace(item.Comment.Content)
		}
	case domain.ActivityEntityTypeDecision:
		if item.Decision != nil {
			title := strings.TrimSpace(item.Decision.Title)
			summary := strings.TrimSpace(item.Decision.Summary)
			switch {
			case title != "" && summary != "" && title != summary:
				return title + " — " + summary
			case title != "":
				return title
			case summary != "":
				return summary
			}
		}
	case domain.ActivityEntityTypeAttempt:
		if item.Attempt != nil {
			kind := strings.TrimSpace(string(item.Attempt.Kind))
			status := strings.TrimSpace(string(item.Attempt.Status))
			header := "attempt"
			if kind != "" {
				header = kind + " attempt"
			}
			meta := make([]string, 0, 2)
			if status != "" {
				meta = append(meta, status)
			}
			if label := firstNonEmpty(item.Attempt.AgentLabel); label != "" {
				meta = append(meta, label)
			}
			if len(meta) > 0 {
				header += " (" + strings.Join(meta, ", ") + ")"
			}
			var failure *string
			if item.Attempt.FailureReasonCode != nil {
				s := strings.TrimSpace(string(*item.Attempt.FailureReasonCode))
				failure = &s
			}
			var interruption *string
			if item.Attempt.InterruptionReasonCode != nil {
				s := strings.TrimSpace(string(*item.Attempt.InterruptionReasonCode))
				interruption = &s
			}
			if detail := firstNonEmpty(item.Attempt.ResultSummary, failure, interruption); detail != "" {
				return header + ": " + detail
			}
			return header
		}
	case domain.ActivityEntityTypeReview:
		if item.Review != nil {
			status := strings.TrimSpace(string(item.Review.Status))
			header := "review"
			if status != "" {
				header = "review " + status
			}
			meta := make([]string, 0, 2)
			if item.Review.TargetIssueVersion > 0 {
				meta = append(meta, fmt.Sprintf("v%d", item.Review.TargetIssueVersion))
			}
			purposes := make([]string, 0, len(item.Review.Purposes))
			for _, purpose := range item.Review.Purposes {
				if trimmed := strings.TrimSpace(purpose); trimmed != "" {
					purposes = append(purposes, trimmed)
				}
			}
			if len(purposes) > 0 {
				meta = append(meta, strings.Join(purposes, ", "))
			}
			if len(meta) > 0 {
				return header + " (" + strings.Join(meta, ", ") + ")"
			}
			return header
		}
	case domain.ActivityEntityTypeEvent:
		if item.Event != nil && strings.TrimSpace(item.Event.EventType) != "" {
			return strings.TrimSpace(item.Event.EventType)
		}
	case domain.ActivityEntityTypeArtifact:
		if item.Artifact != nil {
			if s := firstNonEmpty(item.Artifact.Title); s != "" {
				return s
			}
			if strings.TrimSpace(item.Artifact.URI) != "" {
				return strings.TrimSpace(item.Artifact.URI)
			}
		}
	case domain.ActivityEntityTypeAttemptNote:
		if item.AttemptNote != nil && strings.TrimSpace(item.AttemptNote.Content) != "" {
			return strings.TrimSpace(item.AttemptNote.Content)
		}
	case domain.ActivityEntityTypeReservation:
		if item.Reservation != nil && strings.TrimSpace(item.Reservation.DisplayValue) != "" {
			return strings.TrimSpace(item.Reservation.DisplayValue)
		}
	case domain.ActivityEntityTypeGateEvidence:
		if item.GateEvidence != nil {
			if strings.TrimSpace(item.GateEvidence.Summary) != "" {
				return strings.TrimSpace(item.GateEvidence.Summary)
			}
			if strings.TrimSpace(item.GateEvidence.Key) != "" {
				return strings.TrimSpace(item.GateEvidence.Key)
			}
		}
	}
	return string(item.EntityType)
}

func boardHistoryJSONError(w http.ResponseWriter, method string, statusCode int, message string) {
	payload, err := json.Marshal(map[string]string{"error": message})
	if err != nil {
		payload = []byte(`{"error":"invalid history request"}`)
	}
	writeBoardHTTPResponse(w, statusCode, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func activityCategoryForEntityType(entityType domain.ActivityEntityType) (domain.ActivityCategory, bool) {
	switch entityType {
	case domain.ActivityEntityTypeComment:
		return domain.ActivityCategoryComments, true
	case domain.ActivityEntityTypeDecision:
		return domain.ActivityCategoryDecisions, true
	case domain.ActivityEntityTypeReview:
		return domain.ActivityCategoryReviews, true
	case domain.ActivityEntityTypeAttempt:
		return domain.ActivityCategoryAttempts, true
	case domain.ActivityEntityTypeAttemptNote:
		return domain.ActivityCategoryAttemptNotes, true
	case domain.ActivityEntityTypeEvent:
		return domain.ActivityCategoryEvents, true
	case domain.ActivityEntityTypeArtifact:
		return domain.ActivityCategoryArtifacts, true
	case domain.ActivityEntityTypeGateEvidence:
		return domain.ActivityCategoryGateEvidence, true
	case domain.ActivityEntityTypeReservation:
		return domain.ActivityCategoryReservations, true
	default:
		return "", false
	}
}

func parseIssueActivityRequest(identifier string, requestURL *url.URL) (domain.GetIssueActivityInput, error) {
	input := domain.GetIssueActivityInput{
		IssueID: identifier,
		Limit:   defaultBoardHistoryLimit,
		Order:   domain.ActivityOrderNewestFirst,
	}
	if requestURL == nil {
		return input.Validate()
	}
	values, err := url.ParseQuery(requestURL.RawQuery)
	if err != nil {
		return domain.GetIssueActivityInput{}, fmt.Errorf("invalid query string")
	}
	for key := range values {
		switch key {
		case "cursor", "limit", "order", "entity_type":
			continue
		default:
			return domain.GetIssueActivityInput{}, fmt.Errorf("unsupported parameter: %s", key)
		}
	}
	if rawValues, exists := values["entity_type"]; exists {
		seen := make(map[domain.ActivityEntityType]struct{}, len(rawValues))
		types := make([]domain.ActivityCategory, 0, len(rawValues))
		for _, raw := range rawValues {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return domain.GetIssueActivityInput{}, fmt.Errorf("invalid entity_type")
			}
			entityType := domain.ActivityEntityType(trimmed)
			category, ok := activityCategoryForEntityType(entityType)
			if !ok {
				return domain.GetIssueActivityInput{}, fmt.Errorf("invalid entity_type: %s", trimmed)
			}
			if _, dup := seen[entityType]; dup {
				return domain.GetIssueActivityInput{}, fmt.Errorf("duplicate entity_type: %s", trimmed)
			}
			seen[entityType] = struct{}{}
			types = append(types, category)
		}
		input.Types = types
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
	if raw, ok, err := singleValue("cursor"); err != nil {
		return domain.GetIssueActivityInput{}, err
	} else if ok {
		input.Cursor = raw
	}
	if raw, ok, err := singleValue("limit"); err != nil {
		return domain.GetIssueActivityInput{}, err
	} else if ok {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > maxBoardHistoryLimit {
			return domain.GetIssueActivityInput{}, fmt.Errorf("invalid limit")
		}
		if parsed == 0 {
			input.Limit = defaultBoardHistoryLimit
		} else {
			input.Limit = parsed
		}
	}
	if raw, ok, err := singleValue("order"); err != nil {
		return domain.GetIssueActivityInput{}, err
	} else if ok {
		if raw != string(domain.ActivityOrderNewestFirst) {
			return domain.GetIssueActivityInput{}, fmt.Errorf("invalid order")
		}
		input.Order = domain.ActivityOrderNewestFirst
	}
	return input.Validate()
}

func parseIssueReservationsRequest(identifier string, requestURL *url.URL) (domain.ListResourceReservationsInput, error) {
	id := identifier
	input := domain.ListResourceReservationsInput{
		IssueID: &id,
		Limit:   defaultBoardHistoryLimit,
	}
	if requestURL == nil {
		return input.Validate()
	}
	values, err := url.ParseQuery(requestURL.RawQuery)
	if err != nil {
		return domain.ListResourceReservationsInput{}, fmt.Errorf("invalid query string")
	}
	for key := range values {
		switch key {
		case "cursor", "limit", "status":
			continue
		default:
			return domain.ListResourceReservationsInput{}, fmt.Errorf("unsupported parameter: %s", key)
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
	if raw, ok, err := singleValue("cursor"); err != nil {
		return domain.ListResourceReservationsInput{}, err
	} else if ok {
		input.Cursor = raw
	}
	if raw, ok, err := singleValue("limit"); err != nil {
		return domain.ListResourceReservationsInput{}, err
	} else if ok {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > maxBoardHistoryLimit {
			return domain.ListResourceReservationsInput{}, fmt.Errorf("invalid limit")
		}
		if parsed == 0 {
			input.Limit = defaultBoardHistoryLimit
		} else {
			input.Limit = parsed
		}
	}
	if raw, ok, err := singleValue("status"); err != nil {
		return domain.ListResourceReservationsInput{}, err
	} else if ok {
		switch strings.ToLower(raw) {
		case "", "all":
			input.Active = nil
		case "active":
			active := true
			input.Active = &active
		case "released":
			active := false
			input.Active = &active
		default:
			return domain.ListResourceReservationsInput{}, fmt.Errorf("invalid status")
		}
	}
	return input.Validate()
}

func writeHistoryDomainError(w http.ResponseWriter, method string, err error) {
	var domainErr *domain.Error
	if errors.As(err, &domainErr) {
		switch domainErr.Code {
		case domain.CodeIssueNotFound:
			boardHistoryJSONError(w, method, http.StatusNotFound, "issue not found")
			return
		case domain.CodeInvalidArgument:
			message := strings.TrimSpace(domainErr.Message)
			if message == "" {
				message = "invalid history request"
			}
			boardHistoryJSONError(w, method, http.StatusBadRequest, message)
			return
		}
	}
	boardHistoryJSONError(w, method, http.StatusInternalServerError, "internal server error")
}

func serveIssueActivityAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, identifier string, requestURL *url.URL) {
	provider, ok := boardService.(BoardIssueActivityProvider)
	if !ok {
		boardHistoryJSONError(w, method, http.StatusServiceUnavailable, "issue activity unavailable")
		return
	}
	input, err := parseIssueActivityRequest(identifier, requestURL)
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "invalid activity request"
		}
		boardHistoryJSONError(w, method, http.StatusBadRequest, message)
		return
	}
	page, err := provider.GetIssueActivity(ctx, input)
	if err != nil {
		writeHistoryDomainError(w, method, err)
		return
	}
	items := make([]BoardIssueActivityItem, len(page.Items))
	for i, item := range page.Items {
		items[i] = BoardIssueActivityItem{
			EntityType: string(item.EntityType),
			EntityID:   item.EntityID,
			IssueID:    item.IssueID,
			Summary:    summarizeActivityItem(item),
			OccurredAt: item.OccurredAt.UTC(),
		}
	}
	payload, err := json.Marshal(BoardIssueActivityResponse{
		Items:      items,
		NextCursor: copyOptionalString(page.NextCursor),
		HasMore:    page.HasMore,
	})
	if err != nil {
		boardHistoryJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func serveIssueReservationsAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, identifier string, requestURL *url.URL) {
	provider, ok := boardService.(BoardIssueReservationsProvider)
	if !ok {
		boardHistoryJSONError(w, method, http.StatusServiceUnavailable, "issue reservations unavailable")
		return
	}
	input, err := parseIssueReservationsRequest(identifier, requestURL)
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "invalid reservations request"
		}
		boardHistoryJSONError(w, method, http.StatusBadRequest, message)
		return
	}
	page, err := provider.ListReservations(ctx, input)
	if err != nil {
		writeHistoryDomainError(w, method, err)
		return
	}
	items := make([]BoardIssueReservationItem, len(page.Items))
	for i, item := range page.Items {
		var releasedAt *time.Time
		if item.ReleasedAt != nil {
			t := item.ReleasedAt.UTC()
			releasedAt = &t
		}
		var releaseReason *string
		if item.ReleaseReason != nil {
			r := string(*item.ReleaseReason)
			releaseReason = &r
		}
		items[i] = BoardIssueReservationItem{
			ID:            item.ID,
			IssueID:       item.IssueID,
			AttemptID:     item.AttemptID,
			Kind:          string(item.Kind),
			DisplayValue:  item.DisplayValue,
			Status:        string(item.Status),
			CreatedAt:     item.CreatedAt.UTC(),
			ReleasedAt:    releasedAt,
			ReleaseReason: releaseReason,
		}
	}
	payload, err := json.Marshal(BoardIssueReservationsResponse{
		Items:      items,
		NextCursor: copyOptionalString(page.NextCursor),
		HasMore:    page.HasMore,
	})
	if err != nil {
		boardHistoryJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, method != http.MethodHead)
}
