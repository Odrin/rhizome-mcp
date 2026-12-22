package mcp

import (
	"encoding/json"
	"time"

	"rhizome-mcp/internal/domain"
)

type getWorkContextInput struct {
	IssueID string                  `json:"issue_id"`
	Include []string                `json:"include,omitempty"`
	Limits  *workContextLimitsInput `json:"limits,omitempty"`
	// DesiredResources is a caller-supplied set to diagnose against active
	// reservations elsewhere in the project -- not resources being acquired
	// (ISSUE-181). Drives both the default-context conflict warning and,
	// with reservation_conflicts requested, the bounded conflict rows.
	DesiredResources []resourceInput `json:"desired_resources,omitempty"`
}

type workContextLimitsInput struct {
	RelatedIssueSummaries       *int `json:"related_issue_summaries,omitempty"`
	RecentComments              *int `json:"recent_comments,omitempty"`
	RecentAttemptNotes          *int `json:"recent_attempt_notes,omitempty"`
	DecisionContent             *int `json:"decision_content,omitempty"`
	AttemptHistory              *int `json:"attempt_history,omitempty"`
	Artifacts                   *int `json:"artifacts,omitempty"`
	ChangesSincePreviousAttempt *int `json:"changes_since_previous_attempt,omitempty"`
	ResourceReservations        *int `json:"resource_reservations,omitempty"`
	ReservationConflicts        *int `json:"reservation_conflicts,omitempty"`
}

type resourceInput struct {
	Kind      string `json:"kind"`
	Path      string `json:"path,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
}

func resourcesFromInput(inputs []resourceInput) []domain.Resource {
	if inputs == nil {
		return nil
	}
	resources := make([]domain.Resource, len(inputs))
	for index, item := range inputs {
		resources[index] = domain.Resource{Kind: domain.ResourceKind(item.Kind), Path: item.Path, Namespace: item.Namespace, Name: item.Name}
	}
	return resources
}

type claimIssueInput struct {
	IssueID        string          `json:"issue_id"`
	LeaseSeconds   *int            `json:"lease_seconds,omitempty"`
	Resources      []resourceInput `json:"resources,omitempty"`
	IdempotencyKey *string         `json:"idempotency_key,omitempty"`
	View           string          `json:"view,omitempty"`
}

type reserveResourcesInput struct {
	AttemptID      string          `json:"attempt_id"`
	LeaseToken     string          `json:"lease_token"`
	Resources      []resourceInput `json:"resources"`
	IdempotencyKey *string         `json:"idempotency_key,omitempty"`
}

type releaseResourcesInput struct {
	AttemptID      string   `json:"attempt_id"`
	LeaseToken     string   `json:"lease_token"`
	ReservationIDs []string `json:"reservation_ids,omitempty"`
	IdempotencyKey *string  `json:"idempotency_key,omitempty"`
}

type listResourceReservationsInput struct {
	IssueID   *string `json:"issue_id,omitempty"`
	AttemptID *string `json:"attempt_id,omitempty"`
	Kind      *string `json:"kind,omitempty"`
	Active    *bool   `json:"active,omitempty"`
	Limit     int     `json:"limit,omitempty"`
	Cursor    *string `json:"cursor,omitempty"`
}

type getResourceReservationInput struct {
	ReservationID string `json:"reservation_id"`
	View          string `json:"view,omitempty"`
}

type renewAttemptInput struct {
	AttemptID    string `json:"attempt_id"`
	LeaseToken   string `json:"lease_token"`
	LeaseSeconds *int   `json:"lease_seconds,omitempty"`
}

type artifactInput struct {
	Type     string          `json:"type"`
	URI      string          `json:"uri"`
	Title    *string         `json:"title,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

type saveAttemptNoteInput struct {
	AttemptID      string          `json:"attempt_id"`
	LeaseToken     string          `json:"lease_token"`
	Kind           string          `json:"kind"`
	Content        string          `json:"content"`
	NextSteps      []string        `json:"next_steps,omitempty"`
	Important      bool            `json:"important,omitempty"`
	Artifacts      []artifactInput `json:"artifacts,omitempty"`
	IdempotencyKey *string         `json:"idempotency_key,omitempty"`
}

type finishAttemptInput struct {
	AttemptID              string                `json:"attempt_id"`
	LeaseToken             string                `json:"lease_token"`
	Outcome                string                `json:"outcome"`
	ResultSummary          string                `json:"result_summary"`
	NextSteps              []string              `json:"next_steps,omitempty"`
	Verification           []string              `json:"verification,omitempty"`
	TargetIssueStatus      *string               `json:"target_issue_status,omitempty"`
	BlockedReason          *string               `json:"blocked_reason,omitempty"`
	ReviewOutcome          *string               `json:"review_outcome,omitempty"`
	FailureReasonCode      *string               `json:"failure_reason_code,omitempty"`
	InterruptionReasonCode *string               `json:"interruption_reason_code,omitempty"`
	ReasonDetails          *string               `json:"reason_details,omitempty"`
	AcknowledgedChanges    *acknowledgementInput `json:"acknowledged_changes,omitempty"`
	Artifacts              []artifactInput       `json:"artifacts,omitempty"`
	IdempotencyKey         *string               `json:"idempotency_key,omitempty"`
	View                   string                `json:"view,omitempty"`
}

type claimIssueCompactOutput struct {
	Issue        claimIssueCompactIssueDTO   `json:"issue"`
	Attempt      claimIssueCompactAttemptDTO `json:"attempt"`
	Reservations []reservationDTO            `json:"reservations,omitempty"`
	LeaseToken   string                      `json:"lease_token"`
}

type claimIssueCompactIssueDTO struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Version int64  `json:"version"`
}

type claimIssueCompactAttemptDTO struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

type finishAttemptCompactOutput struct {
	Attempt       finishAttemptCompactAttemptDTO    `json:"attempt"`
	Issue         finishAttemptCompactIssueDTO      `json:"issue"`
	Warnings      []string                          `json:"warnings"`
	LatestEventID int64                             `json:"latest_event_id"`
	Artifacts     []finishAttemptCompactArtifactDTO `json:"artifacts"`
	NextActions   []string                          `json:"next_actions"`
}

type finishAttemptCompactAttemptDTO struct {
	ID                  string `json:"id"`
	IssueID             string `json:"issue_id"`
	Kind                string `json:"kind"`
	Status              string `json:"status"`
	IssueVersionAtStart int64  `json:"issue_version_at_start"`
}

type finishAttemptCompactIssueDTO struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Version int64  `json:"version"`
}

type finishAttemptCompactArtifactDTO struct {
	ID    string  `json:"id"`
	Type  string  `json:"type"`
	URI   string  `json:"uri"`
	Title *string `json:"title"`
}

type attemptDTO struct {
	ID                     string     `json:"id"`
	IssueID                string     `json:"issue_id"`
	Kind                   string     `json:"kind"`
	Status                 string     `json:"status"`
	IssueVersionAtStart    int64      `json:"issue_version_at_start"`
	ContextEventIDAtStart  int64      `json:"context_event_id_at_start"`
	LeaseExpiresAt         time.Time  `json:"lease_expires_at"`
	StartedAt              time.Time  `json:"started_at"`
	LastHeartbeatAt        time.Time  `json:"last_heartbeat_at"`
	FinishedAt             *time.Time `json:"finished_at"`
	ResultSummary          *string    `json:"result_summary"`
	NextSteps              []string   `json:"next_steps"`
	Verification           []string   `json:"verification"`
	FailureReasonCode      *string    `json:"failure_reason_code"`
	InterruptionReasonCode *string    `json:"interruption_reason_code"`
	ReasonDetails          *string    `json:"reason_details"`
}

type finishAttemptOutput struct {
	Attempt       attemptDTO    `json:"attempt"`
	Issue         issueDTO      `json:"issue"`
	Warnings      []string      `json:"warnings"`
	LatestEventID int64         `json:"latest_event_id"`
	Artifacts     []artifactDTO `json:"artifacts"`
	NextActions   []string      `json:"next_actions"`
}

type emptyWorkContextDTO struct{}

type workContextIssueDTO struct {
	ID                     string  `json:"id"`
	DisplayID              string  `json:"display_id"`
	Title                  string  `json:"title"`
	Description            *string `json:"description"`
	AcceptanceCriteria     *string `json:"acceptance_criteria"`
	EffectiveStatus        string  `json:"effective_status"`
	UnresolvedBlockerCount int64   `json:"unresolved_blocker_count"`
	IsBlocked              bool    `json:"is_blocked"`
}

type workContextDecisionSummaryDTO struct {
	ID                 string    `json:"id"`
	Title              string    `json:"title"`
	Summary            string    `json:"summary"`
	Content            *string   `json:"content,omitempty"`
	Status             string    `json:"status"`
	SupersedesID       *string   `json:"supersedes_id,omitempty"`
	CreatedBySessionID *string   `json:"created_by_session_id,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}

type workContextReviewOutcomeDTO struct {
	ID        string    `json:"id"`
	AttemptID string    `json:"attempt_id"`
	Outcome   string    `json:"outcome"`
	Reason    *string   `json:"reason,omitempty"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
}

type workContextReviewDTO struct {
	ID                 string                       `json:"id"`
	Status             string                       `json:"status"`
	TargetIssueVersion int64                        `json:"target_issue_version"`
	TargetEventID      int64                        `json:"target_event_id"`
	ArtifactIDs        []string                     `json:"artifact_ids"`
	Outcome            *workContextReviewOutcomeDTO `json:"outcome,omitempty"`
	Reason             *string                      `json:"reason,omitempty"`
	FollowUpID         *string                      `json:"follow_up_id,omitempty"`
	Claimable          bool                         `json:"claimable"`
	CreatedAt          time.Time                    `json:"created_at"`
	ResolvedAt         *time.Time                   `json:"resolved_at"`
}

type workContextAttemptSummaryDTO struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status"`
	FinishedAt    *time.Time `json:"finished_at"`
	ResultSummary *string    `json:"result_summary"`
	NextSteps     []string   `json:"next_steps"`
}

type workContextOutput struct {
	Issue                       workContextIssueDTO             `json:"issue"`
	Blockers                    []workContextIssueDTO           `json:"blockers"`
	Decisions                   []workContextDecisionSummaryDTO `json:"decisions"`
	Reviews                     []workContextReviewDTO          `json:"reviews"`
	PreviousAttempt             *workContextAttemptSummaryDTO   `json:"previous_attempt"`
	Checkpoint                  *attemptNoteDTO                 `json:"checkpoint"`
	Warnings                    []string                        `json:"warnings"`
	ParentEpic                  *workContextIssueDTO            `json:"parent_epic"`
	Relations                   []relationDTO                   `json:"relations"`
	RelatedIssueSummaries       []workContextIssueDTO           `json:"related_issue_summaries"`
	RecentComments              []commentDTO                    `json:"recent_comments"`
	RecentAttemptNotes          []attemptNoteDTO                `json:"recent_attempt_notes"`
	AttemptHistory              []attemptDTO                    `json:"attempt_history"`
	Artifacts                   []artifactDTO                   `json:"artifacts"`
	ProjectInstructions         *string                         `json:"project_instructions"`
	ChangesSincePreviousAttempt []issueEventDTO                 `json:"changes_since_previous_attempt"`
	ActiveReservationCount      int64                           `json:"active_reservation_count"`
	Gates                       workContextGatesDTO             `json:"gates"`
	ResourceReservations        []reservationDTO                `json:"resource_reservations"`
	ConflictCount               int64                           `json:"conflict_count"`
	ReservationConflicts        []reservationConflictDTO        `json:"reservation_conflicts"`
	Truncated                   bool                            `json:"truncated"`
	TruncatedSections           []string                        `json:"truncated_sections"`
	NextActions                 []string                        `json:"next_actions"`
}

// workContextGatesDTO is the always-present compact gate summary: which
// enforcement point was evaluated, where its requirements came from, and what
// is still missing. It carries requirement keys and counts, never policy or
// evidence bodies -- those stay behind get_workflow_policy and evaluate_gates.
type workContextGatesDTO struct {
	EnforcementPoint    string                           `json:"enforcement_point"`
	SnapshotFingerprint *string                          `json:"snapshot_fingerprint"`
	RequirementCount    int64                            `json:"requirement_count"`
	SatisfiedCount      int64                            `json:"satisfied_count"`
	Passed              bool                             `json:"passed"`
	Unmet               []workContextUnmetRequirementDTO `json:"unmet"`
	NextActions         []string                         `json:"next_actions"`
}

// workContextUnmetRequirementDTO reports one failing requirement using the
// same key and reason the WORKFLOW_GATE_UNSATISFIED error carries, so context
// and rejection name a requirement identically.
type workContextUnmetRequirementDTO struct {
	PolicyID       string `json:"policy_id"`
	RequirementKey string `json:"requirement_key"`
	Reason         string `json:"reason"`
}

func workContextGatesDTOFromDomain(summary domain.WorkContextGateSummary) workContextGatesDTO {
	unmet := make([]workContextUnmetRequirementDTO, len(summary.Unmet))
	for index, requirement := range summary.Unmet {
		unmet[index] = workContextUnmetRequirementDTO{
			PolicyID:       requirement.PolicyID,
			RequirementKey: requirement.RequirementKey,
			Reason:         requirement.Reason,
		}
	}
	nextActions := summary.NextActions
	if nextActions == nil {
		nextActions = []string{}
	}
	return workContextGatesDTO{
		EnforcementPoint:    string(summary.Point),
		SnapshotFingerprint: summary.SnapshotFingerprint,
		RequirementCount:    summary.RequirementCount,
		SatisfiedCount:      summary.SatisfiedCount,
		Passed:              len(summary.Unmet) == 0,
		Unmet:               unmet,
		NextActions:         nextActions,
	}
}

// reservationConflictDTO is the bounded, secret-free projection of one
// caller-supplied desired resource's conflict with an active reservation
// elsewhere in the project (ISSUE-181's reservation_conflicts section).
// Never includes a lease token.
type reservationConflictDTO struct {
	DesiredIndex        int            `json:"desired_index"`
	DesiredKind         string         `json:"desired_kind"`
	DesiredDisplayValue string         `json:"desired_display_value"`
	Existing            reservationDTO `json:"existing"`
	IssueDisplayID      string         `json:"issue_display_id"`
	IssueTitle          string         `json:"issue_title"`
	SessionLabel        *string        `json:"session_label,omitempty"`
	LeaseExpiresAt      time.Time      `json:"lease_expires_at"`
}

func reservationConflictDTOFromDomain(conflict domain.ReservationConflict) reservationConflictDTO {
	return reservationConflictDTO{
		DesiredIndex: conflict.DesiredIndex, DesiredKind: string(conflict.DesiredKind), DesiredDisplayValue: conflict.DesiredDisplayValue,
		Existing: reservationDTOFromDomain(conflict.Existing, false), IssueDisplayID: conflict.IssueDisplayID, IssueTitle: conflict.IssueTitle,
		SessionLabel: conflict.SessionLabel, LeaseExpiresAt: conflict.LeaseExpiresAt,
	}
}

func reservationConflictDTOsFromDomain(conflicts []domain.ReservationConflict) []reservationConflictDTO {
	items := make([]reservationConflictDTO, len(conflicts))
	for index, conflict := range conflicts {
		items[index] = reservationConflictDTOFromDomain(conflict)
	}
	return items
}

type claimIssueOutput struct {
	Issue              issueListItemDTO    `json:"issue"`
	Attempt            attemptDTO          `json:"attempt"`
	Reservations       []reservationDTO    `json:"reservations,omitempty"`
	LeaseToken         string              `json:"lease_token"`
	LeaseExpiresAt     time.Time           `json:"lease_expires_at"`
	MinimalWorkContext emptyWorkContextDTO `json:"minimal_work_context"`
	Warnings           []string            `json:"warnings"`
	NextActions        []string            `json:"next_actions"`
}

// reservationDTO is the reservation shape shared by claim_issue's optional
// resources, reserve_resources, release_resources, and
// list_resource_reservations items (always this compact shape), plus
// get_resource_reservation (compact or full, ISSUE-180's locked API).
// ComparisonValue and Version -- the normalized overlap key and the
// optimistic-concurrency counter, neither useful outside a full single-item
// lookup -- are populated only in the full form; their omitempty tags mean
// they are absent from JSON entirely in the compact form, matching
// schemaReservation's optional (not required) properties.
type reservationDTO struct {
	ID              string     `json:"id"`
	IssueID         string     `json:"issue_id"`
	AttemptID       string     `json:"attempt_id"`
	Kind            string     `json:"kind"`
	DisplayValue    string     `json:"display_value"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	ReleasedAt      *time.Time `json:"released_at,omitempty"`
	ReleaseReason   *string    `json:"release_reason,omitempty"`
	ComparisonValue string     `json:"comparison_value,omitempty"`
	Version         int64      `json:"version,omitempty"`
}

func reservationDTOFromDomain(reservation domain.Reservation, full bool) reservationDTO {
	dto := reservationDTO{
		ID: reservation.ID, IssueID: reservation.IssueID, AttemptID: reservation.AttemptID,
		Kind: string(reservation.Kind), DisplayValue: reservation.DisplayValue, Status: string(reservation.Status),
		CreatedAt: reservation.CreatedAt, ReleasedAt: copyTime(reservation.ReleasedAt),
		ReleaseReason: stringPointer(reservation.ReleaseReason),
	}
	if full {
		dto.ComparisonValue = reservation.ComparisonValue
		dto.Version = reservation.Version
	}
	return dto
}

func reservationDTOsFromDomain(reservations []domain.Reservation) []reservationDTO {
	items := make([]reservationDTO, len(reservations))
	for index, reservation := range reservations {
		items[index] = reservationDTOFromDomain(reservation, false)
	}
	return items
}

type reserveResourcesOutput struct {
	Reservations []reservationDTO `json:"reservations"`
	NextActions  []string         `json:"next_actions"`
}

type releaseResourcesOutput struct {
	Reservations []reservationDTO `json:"reservations"`
	NextActions  []string         `json:"next_actions"`
}

type reservationListOutput struct {
	Items       []reservationDTO `json:"items"`
	NextCursor  *string          `json:"next_cursor"`
	HasMore     bool             `json:"has_more"`
	NextActions []string         `json:"next_actions"`
}

type renewAttemptOutput struct {
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	ServerTime     time.Time `json:"server_time"`
	NextActions    []string  `json:"next_actions"`
}

type attemptNoteDTO struct {
	ID        string    `json:"id"`
	AttemptID string    `json:"attempt_id"`
	Kind      string    `json:"kind"`
	Content   string    `json:"content"`
	NextSteps []string  `json:"next_steps"`
	Important bool      `json:"important"`
	CreatedAt time.Time `json:"created_at"`
}

type artifactDTO struct {
	ID        string          `json:"id"`
	IssueID   string          `json:"issue_id"`
	AttemptID *string         `json:"attempt_id"`
	Type      string          `json:"type"`
	URI       string          `json:"uri"`
	Title     *string         `json:"title"`
	Metadata  json.RawMessage `json:"metadata"`
	CreatedAt time.Time       `json:"created_at"`
}

type saveAttemptNoteOutput struct {
	AttemptNote attemptNoteDTO `json:"attempt_note"`
	Artifacts   []artifactDTO  `json:"artifacts"`
	NextActions []string       `json:"next_actions"`
}

func claimIssueCompactOutputFromDomain(issue domain.Issue, attempt domain.WorkAttempt, reservations []domain.Reservation, leaseToken string) claimIssueCompactOutput {
	var reservationDTOs []reservationDTO
	if len(reservations) > 0 {
		reservationDTOs = reservationDTOsFromDomain(reservations)
	}
	return claimIssueCompactOutput{
		Issue:        claimIssueCompactIssueDTO{ID: issue.ID, Status: string(issue.Status), Version: issue.Version},
		Attempt:      claimIssueCompactAttemptDTO{ID: attempt.ID, Kind: string(attempt.Kind), LeaseExpiresAt: attempt.LeaseExpiresAt},
		Reservations: reservationDTOs, LeaseToken: leaseToken,
	}
}

func finishAttemptCompactOutputFromDomain(attempt domain.WorkAttempt, issue domain.Issue, warnings []string, latestEventID int64, artifacts []domain.Artifact, nextActions []string) finishAttemptCompactOutput {
	compactArtifacts := make([]finishAttemptCompactArtifactDTO, len(artifacts))
	for index, artifact := range artifacts {
		compactArtifacts[index] = finishAttemptCompactArtifactDTO{ID: artifact.ID, Type: string(artifact.Type), URI: artifact.URI, Title: copyString(artifact.Title)}
	}
	return finishAttemptCompactOutput{Attempt: finishAttemptCompactAttemptDTO{ID: attempt.ID, IssueID: attempt.IssueID, Kind: string(attempt.Kind), Status: string(attempt.Status), IssueVersionAtStart: attempt.IssueVersionAtStart}, Issue: finishAttemptCompactIssueDTO{ID: issue.ID, Status: string(issue.Status), Version: issue.Version}, Warnings: append([]string(nil), warnings...), LatestEventID: latestEventID, Artifacts: compactArtifacts, NextActions: append([]string(nil), nextActions...)}
}

func attemptDTOFromDomain(attempt domain.WorkAttempt) attemptDTO {
	nextSteps := append([]string{}, attempt.NextSteps...)
	verification := append([]string{}, attempt.Verification...)
	finishedAt := copyTime(attempt.FinishedAt)
	resultSummary := copyString(attempt.ResultSummary)
	reasonDetails := copyString(attempt.ReasonDetails)
	return attemptDTO{ID: attempt.ID, IssueID: attempt.IssueID, Kind: string(attempt.Kind), Status: string(attempt.Status),
		IssueVersionAtStart: attempt.IssueVersionAtStart, ContextEventIDAtStart: attempt.ContextEventIDAtStart,
		LeaseExpiresAt: attempt.LeaseExpiresAt, StartedAt: attempt.StartedAt, LastHeartbeatAt: attempt.LastHeartbeatAt,
		FinishedAt: finishedAt, ResultSummary: resultSummary, NextSteps: nextSteps, Verification: verification,
		FailureReasonCode: stringPointer(attempt.FailureReasonCode), InterruptionReasonCode: stringPointer(attempt.InterruptionReasonCode),
		ReasonDetails: reasonDetails}
}

func attemptNoteDTOFromDomain(note domain.AttemptNote) attemptNoteDTO {
	return attemptNoteDTO{
		ID: note.ID, AttemptID: note.AttemptID, Kind: string(note.Kind), Content: note.Content,
		NextSteps: append([]string(nil), note.NextSteps...), Important: note.Important, CreatedAt: note.CreatedAt,
	}
}

func artifactDTOFromDomain(artifact domain.Artifact) artifactDTO {
	return artifactDTO{
		ID: artifact.ID, IssueID: artifact.IssueID, AttemptID: copyString(artifact.AttemptID),
		Type: string(artifact.Type), URI: artifact.URI, Title: copyString(artifact.Title),
		Metadata: append(json.RawMessage(nil), artifact.Metadata...), CreatedAt: artifact.CreatedAt,
	}
}

func workContextOutputFromDomain(value domain.WorkContext) workContextOutput {
	decisionContent := make(map[string]domain.Decision, len(value.DecisionContent))
	for _, decision := range value.DecisionContent {
		decisionContent[decision.ID] = decision
	}
	result := workContextOutput{
		Issue:                       workContextIssueDTOFromDomain(value.Issue),
		Blockers:                    make([]workContextIssueDTO, len(value.Blockers)),
		Decisions:                   make([]workContextDecisionSummaryDTO, len(value.Decisions)),
		Reviews:                     make([]workContextReviewDTO, len(value.Reviews)),
		Warnings:                    make([]string, len(value.Warnings)),
		ParentEpic:                  workContextIssueDTOFromDomainPointer(value.ParentEpic),
		Relations:                   make([]relationDTO, len(value.Relations)),
		RelatedIssueSummaries:       make([]workContextIssueDTO, 0, len(value.RelatedIssueSummaries)),
		RecentComments:              make([]commentDTO, len(value.RecentComments)),
		RecentAttemptNotes:          make([]attemptNoteDTO, len(value.RecentAttemptNotes)),
		AttemptHistory:              make([]attemptDTO, len(value.AttemptHistory)),
		Artifacts:                   make([]artifactDTO, len(value.Artifacts)),
		ChangesSincePreviousAttempt: make([]issueEventDTO, len(value.ChangesSincePreviousAttempt)),
		ActiveReservationCount:      value.ActiveReservationCount,
		Gates:                       workContextGatesDTOFromDomain(value.Gates),
		ResourceReservations:        reservationDTOsFromDomain(value.ResourceReservations),
		ConflictCount:               value.ConflictCount,
		ReservationConflicts:        reservationConflictDTOsFromDomain(value.ReservationConflicts),
		Truncated:                   value.Truncated,
		TruncatedSections:           make([]string, len(value.TruncatedSections)),
	}
	for index, blocker := range value.Blockers {
		result.Blockers[index] = workContextIssueDTOFromDomain(blocker)
	}
	for index, decision := range value.Decisions {
		result.Decisions[index] = workContextDecisionSummaryDTOFromDomain(decision, decisionContent[decision.ID])
	}
	for index, review := range value.Reviews {
		result.Reviews[index] = workContextReviewDTOFromDomain(review)
	}
	copy(result.Warnings, value.Warnings)
	for index, relation := range value.Relations {
		result.Relations[index] = relationDTOFromDomain(relation)
	}
	for _, issue := range value.RelatedIssueSummaries {
		if value.ParentEpic != nil && issue.ID == value.ParentEpic.ID {
			continue
		}
		result.RelatedIssueSummaries = append(result.RelatedIssueSummaries, workContextIssueDTOFromDomain(issue))
	}
	for index, comment := range value.RecentComments {
		result.RecentComments[index] = commentDTOFromDomain(comment)
	}
	for index, note := range value.RecentAttemptNotes {
		noteDTO := attemptNoteDTOFromDomain(note)
		result.RecentAttemptNotes[index] = noteDTO
	}
	for index, attempt := range value.AttemptHistory {
		result.AttemptHistory[index] = attemptDTOFromDomain(attempt)
	}
	for index, artifact := range value.Artifacts {
		result.Artifacts[index] = artifactDTOFromDomain(artifact)
	}
	for index, event := range value.ChangesSincePreviousAttempt {
		result.ChangesSincePreviousAttempt[index] = issueEventDTOFromDomain(event)
	}
	for index, include := range value.TruncatedSections {
		result.TruncatedSections[index] = string(include)
	}
	if value.PreviousAttempt != nil {
		result.PreviousAttempt = workContextAttemptSummaryDTOFromDomain(value.PreviousAttempt)
	}
	if value.Checkpoint != nil {
		checkpoint := attemptNoteDTOFromDomain(*value.Checkpoint)
		result.Checkpoint = &checkpoint
	}
	result.ProjectInstructions = copyString(value.ProjectInstructions)
	return result
}

func workContextIssueDTOFromDomain(value domain.WorkContextIssue) workContextIssueDTO {
	return workContextIssueDTO{
		ID:                     value.ID,
		DisplayID:              value.DisplayID,
		Title:                  value.Title,
		Description:            copyString(value.Description),
		AcceptanceCriteria:     copyString(value.AcceptanceCriteria),
		EffectiveStatus:        string(value.EffectiveStatus),
		UnresolvedBlockerCount: value.UnresolvedBlockerCount,
		IsBlocked:              value.IsBlocked,
	}
}

func workContextIssueDTOFromDomainPointer(value *domain.WorkContextIssue) *workContextIssueDTO {
	if value == nil {
		return nil
	}
	issue := workContextIssueDTOFromDomain(*value)
	return &issue
}

func workContextDecisionSummaryDTOFromDomain(value domain.WorkContextDecisionSummary, detail domain.Decision) workContextDecisionSummaryDTO {
	result := workContextDecisionSummaryDTO{
		ID:        value.ID,
		Title:     value.Title,
		Summary:   value.Summary,
		Status:    string(value.Status),
		CreatedAt: value.CreatedAt,
	}
	if detail.ID != "" {
		result.Content = &detail.Content
		result.SupersedesID = copyString(detail.SupersedesID)
		result.CreatedBySessionID = copyString(detail.CreatedBySessionID)
	}
	return result
}

func workContextReviewDTOFromDomain(value domain.WorkContextReview) workContextReviewDTO {
	result := workContextReviewDTO{
		ID:                 value.ID,
		Status:             string(value.Status),
		TargetIssueVersion: value.TargetIssueVersion,
		TargetEventID:      value.TargetEventID,
		ArtifactIDs:        append([]string(nil), value.ArtifactIDs...),
		Reason:             copyString(value.Reason),
		FollowUpID:         copyString(value.FollowUpID),
		Claimable:          value.Claimable,
		CreatedAt:          value.CreatedAt,
		ResolvedAt:         copyTime(value.ResolvedAt),
	}
	if value.Outcome != nil {
		result.Outcome = &workContextReviewOutcomeDTO{
			ID:        value.Outcome.ID,
			AttemptID: value.Outcome.AttemptID,
			Outcome:   string(value.Outcome.Outcome),
			Reason:    copyString(value.Outcome.Reason),
			Version:   value.Outcome.Version,
			CreatedAt: value.Outcome.CreatedAt,
		}
	}
	return result
}

func workContextAttemptSummaryDTOFromDomain(value *domain.WorkContextAttemptSummary) *workContextAttemptSummaryDTO {
	if value == nil {
		return nil
	}
	result := workContextAttemptSummaryDTO{
		ID:            value.ID,
		Kind:          string(value.Kind),
		Status:        string(value.Status),
		FinishedAt:    copyTime(value.FinishedAt),
		ResultSummary: copyString(value.ResultSummary),
		NextSteps:     append([]string(nil), value.NextSteps...),
	}
	return &result
}
