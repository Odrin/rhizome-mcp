package domain

import "time"

// EffectiveStatusCount is one bounded aggregate count of issues in a single
// effective status. There is one row per possible effective status, so the
// result set size is fixed regardless of backlog size.
type EffectiveStatusCount struct {
	EffectiveStatus EffectiveStatus `json:"effective_status"`
	Count           int64           `json:"count"`
}

// ActiveAttemptSummary is one bounded, project-wide active (leased) attempt
// projection used for read-only status displays.
type ActiveAttemptSummary struct {
	AttemptID        string      `json:"attempt_id"`
	IssueID          string      `json:"issue_id"`
	IssueDisplayID   string      `json:"issue_display_id"`
	IssueTitle       string      `json:"issue_title"`
	Kind             AttemptKind `json:"kind"`
	SessionID        *string     `json:"session_id,omitempty"`
	SessionLabel     *string     `json:"session_label,omitempty"`
	StartedAt        time.Time   `json:"started_at"`
	LeaseExpiresAt   time.Time   `json:"lease_expires_at"`
	CheckpointCount  int         `json:"checkpoint_count"`
	LastCheckpointAt *time.Time  `json:"last_checkpoint_at,omitempty"`
}

// ActiveAttemptList is one bounded page of active attempts. HasMore reports
// that the query was cut at its limit, mirroring domain.IssueList and
// domain.ReservationList.
type ActiveAttemptList struct {
	Items   []ActiveAttemptSummary
	HasMore bool
}

// BoardTruncation reports, per bounded board collection, whether the query
// that loaded it was cut at MaxBoardCollectionLimit. AttemptGates is one row
// per active attempt, so it shares ActiveAttempts' flag.
type BoardTruncation struct {
	BlockedIssues      bool `json:"blocked_issues"`
	ActiveAttempts     bool `json:"active_attempts"`
	ActiveReservations bool `json:"active_reservations"`
	ReviewRequests     bool `json:"review_requests"`
}

// Any reports whether any bounded board collection was cut.
func (truncation BoardTruncation) Any() bool {
	return truncation.BlockedIssues || truncation.ActiveAttempts ||
		truncation.ActiveReservations || truncation.ReviewRequests
}

// AttemptGateProgress is one active attempt's workflow-gate progress row.
// The summary is the same compact projection get_work_context carries
// (ISSUE-175 AC2): the gate the attempt holder will actually hit, evaluated
// against the attempt's frozen claim-time snapshot when one exists. One row
// per active attempt, so the collection shares ActiveAttempts' bound.
type AttemptGateProgress struct {
	AttemptID      string                 `json:"attempt_id"`
	IssueID        string                 `json:"issue_id"`
	IssueDisplayID string                 `json:"issue_display_id"`
	Gates          WorkContextGateSummary `json:"gates"`
}

// ReviewTargetFreshness describes whether a frozen review target still matches
// the reviewed issue's current state.
type ReviewTargetFreshness string

const (
	ReviewTargetFreshnessFresh   ReviewTargetFreshness = "fresh"
	ReviewTargetFreshnessStale   ReviewTargetFreshness = "stale"
	ReviewTargetFreshnessUnknown ReviewTargetFreshness = "unknown"
)

// Valid reports whether f is a supported review target freshness value.
func (f ReviewTargetFreshness) Valid() bool {
	switch f {
	case ReviewTargetFreshnessFresh, ReviewTargetFreshnessStale, ReviewTargetFreshnessUnknown:
		return true
	default:
		return false
	}
}

// BoardReviewState holds computed freshness and claimability for one review
// request projected on the board.
type BoardReviewState struct {
	TargetFreshness ReviewTargetFreshness `json:"target_freshness"`
	ReviewClaimable bool                  `json:"review_claimable"`
}

// BoardEntryPointPrompt holds safe, server-computed prompt eligibility for one
// planning-graph entry point. It never contains checkpoint bodies, lease
// tokens, or token hashes.
type BoardEntryPointPrompt struct {
	IssueID         string             `json:"issue_id"`
	DisplayID       string             `json:"display_id"`
	IssueType       Type               `json:"issue_type"`
	IsClaimable     bool               `json:"is_claimable"`
	IsBlocked       bool               `json:"is_blocked"`
	ResumeAttemptID *string            `json:"resume_attempt_id,omitempty"`
	Review          *IssuePromptReview `json:"-"`
}

// BoardResult is the bounded read-only project status board aggregate: issue
// counts by effective status, currently leased attempts, active resource
// reservations, blocked issues, open review requests, and the planning
// graph. Every field is already bounded by the collaborating services and
// repositories that produced it.
//
// ActiveReservations is grouped under ActiveAttempts by AttemptID at the
// view layer rather than carrying its own owner/session/lease-expiry
// projection. Its owning attempt is active but can fall outside the bounded
// ActiveAttempts page.
//
// Truncation reports which bounded collections were cut at
// MaxBoardCollectionLimit. Each flag means "first MaxBoardCollectionLimit
// shown; more exist", not a total.
type BoardResult struct {
	ProjectID          string                      `json:"project_id,omitempty"`
	ProjectName        *string                     `json:"project_name,omitempty"`
	GeneratedAt        time.Time                   `json:"generated_at"`
	StatusCounts       []EffectiveStatusCount      `json:"status_counts"`
	ActiveAttempts     []ActiveAttemptSummary      `json:"active_attempts"`
	AttemptGates       []AttemptGateProgress       `json:"attempt_gates"`
	ActiveReservations []Reservation               `json:"active_reservations"`
	BlockedIssues      []IssueProjection           `json:"blocked_issues"`
	ReviewRequests     []ReviewRequest             `json:"review_requests"`
	ReviewStates       map[string]BoardReviewState `json:"review_states,omitempty"`
	EntryPointPrompts  []BoardEntryPointPrompt     `json:"entry_point_prompts,omitempty"`
	PlanningGraph      GraphResult                 `json:"planning_graph"`
	Truncation         BoardTruncation             `json:"truncation"`
	IssueDisplayIDs    map[string]string           `json:"-"`
	IssueTitles        map[string]string           `json:"-"`
}

// FilterReservationsByActiveAttempts drops any reservation whose owning
// attempt is not in activeAttempts. resource_reservations.status='active'
// alone is not sufficient: active attempts additionally require
// lease_expires_at > now, so an attempt whose lease has expired before sweep
// still owns active rows.
func FilterReservationsByActiveAttempts(reservations []Reservation, activeAttempts []ActiveAttemptSummary) []Reservation {
	attemptIDs := make(map[string]struct{}, len(activeAttempts))
	for _, attempt := range activeAttempts {
		attemptIDs[attempt.AttemptID] = struct{}{}
	}
	filtered := make([]Reservation, 0, len(reservations))
	for _, reservation := range reservations {
		if _, ok := attemptIDs[reservation.AttemptID]; ok {
			filtered = append(filtered, reservation)
		}
	}
	return filtered
}
