package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/domain"
)

type createIssueInput struct {
	Type                string   `json:"type"`
	Title               string   `json:"title"`
	Description         *string  `json:"description,omitempty"`
	AcceptanceCriteria  *string  `json:"acceptance_criteria,omitempty"`
	Status              string   `json:"status,omitempty"`
	Priority            string   `json:"priority,omitempty"`
	ParentIssueID       *string  `json:"parent_issue_id,omitempty"`
	BlockedReason       *string  `json:"blocked_reason,omitempty"`
	Labels              []string `json:"labels,omitempty"`
	CreateMissingLabels bool     `json:"create_missing_labels,omitempty"`
	IdempotencyKey      *string  `json:"idempotency_key,omitempty"`
	View                string   `json:"view,omitempty"`
}

type updateIssueInput struct {
	IssueID             string     `json:"issue_id"`
	ExpectedVersion     int64      `json:"expected_version"`
	Changes             patchInput `json:"changes"`
	CreateMissingLabels bool       `json:"create_missing_labels,omitempty"`
	IdempotencyKey      *string    `json:"idempotency_key,omitempty"`
	View                string     `json:"view,omitempty"`
}

type getIssueInput struct {
	IssueID string                     `json:"issue_id"`
	View    string                     `json:"view,omitempty"`
	Include []string                   `json:"include,omitempty"`
	Limits  map[string]json.RawMessage `json:"limits,omitempty"`
}

type getIssueActivityInput struct {
	IssueID string   `json:"issue_id"`
	Types   []string `json:"types,omitempty"`
	Limit   int      `json:"limit,omitempty"`
	Cursor  *string  `json:"cursor,omitempty"`
	Order   string   `json:"order,omitempty"`
}

type searchInput struct {
	Query           string   `json:"query"`
	EntityTypes     []string `json:"entity_types,omitempty"`
	IssueID         *string  `json:"issue_id,omitempty"`
	EpicID          *string  `json:"epic_id,omitempty"`
	Statuses        []string `json:"statuses,omitempty"`
	Labels          []string `json:"labels,omitempty"`
	IncludeArchived bool     `json:"include_archived,omitempty"`
	Limit           int      `json:"limit,omitempty"`
	Cursor          *string  `json:"cursor,omitempty"`
	SnippetLength   int      `json:"snippet_length,omitempty"`
}

type getChangesInput struct {
	SinceEventID int64    `json:"since_event_id"`
	IssueID      *string  `json:"issue_id,omitempty"`
	EventTypes   []string `json:"event_types,omitempty"`
	Limit        int      `json:"limit,omitempty"`
}

type listIssuesInput struct {
	Types             []string `json:"types,omitempty"`
	Statuses          []string `json:"statuses,omitempty"`
	EffectiveStatuses []string `json:"effective_statuses,omitempty"`
	Priorities        []string `json:"priorities,omitempty"`
	Labels            []string `json:"labels,omitempty"`
	ParentIssueID     *string  `json:"parent_issue_id,omitempty"`
	IsBlocked         *bool    `json:"is_blocked,omitempty"`
	IsClaimable       *bool    `json:"is_claimable,omitempty"`
	IncludeArchived   bool     `json:"include_archived,omitempty"`
	Limit             int      `json:"limit,omitempty"`
	Cursor            *string  `json:"cursor,omitempty"`
	Sort              *string  `json:"sort,omitempty"`
	View              string   `json:"view,omitempty"`
}

type archiveIssueInput struct {
	IssueID         string  `json:"issue_id"`
	ExpectedVersion int64   `json:"expected_version"`
	IdempotencyKey  *string `json:"idempotency_key,omitempty"`
	View            string  `json:"view,omitempty"`
}

type unarchiveIssueInput struct {
	IssueID         string  `json:"issue_id"`
	ExpectedVersion int64   `json:"expected_version"`
	IdempotencyKey  *string `json:"idempotency_key,omitempty"`
	View            string  `json:"view,omitempty"`
}

type addCommentInput struct {
	IssueID        string  `json:"issue_id"`
	Content        string  `json:"content"`
	IdempotencyKey *string `json:"idempotency_key,omitempty"`
}

type recordDecisionInput struct {
	IssueID      *string `json:"issue_id,omitempty"`
	Title        string  `json:"title"`
	Summary      string  `json:"summary"`
	Content      string  `json:"content"`
	Status       string  `json:"status,omitempty"`
	SupersedesID *string `json:"supersedes_id,omitempty"`
}

type listDecisionsInput struct {
	IssueID *string `json:"issue_id,omitempty"`
	Limit   int     `json:"limit,omitempty"`
	Cursor  *string `json:"cursor,omitempty"`
}

type manageIssueRelationInput struct {
	Action         string  `json:"action"`
	SourceIssueID  string  `json:"source_issue_id"`
	TargetIssueID  string  `json:"target_issue_id"`
	RelationType   string  `json:"relation_type"`
	IdempotencyKey *string `json:"idempotency_key,omitempty"`
}

type getIssueGraphInput struct {
	RootIssueID      string   `json:"root_issue_id"`
	Depth            *int     `json:"depth,omitempty"`
	Direction        string   `json:"direction,omitempty"`
	RelationTypes    []string `json:"relation_types,omitempty"`
	IncludeHierarchy *bool    `json:"include_hierarchy,omitempty"`
	IncludeTerminal  *bool    `json:"include_terminal,omitempty"`
	MaxNodes         *int     `json:"max_nodes,omitempty"`
	View             string   `json:"view,omitempty"`
}

type getPlanningGraphInput struct {
	RootIssueID    *string `json:"root_issue_id,omitempty"`
	Depth          *int    `json:"depth,omitempty"`
	MaxNodes       *int    `json:"max_nodes,omitempty"`
	IncludeReview  *bool   `json:"include_review,omitempty"`
	IncludeRelated *bool   `json:"include_related,omitempty"`
	// include_terminal defaults to true, preserving the response shape callers
	// already depend on; the board opts out so finished work cannot crowd
	// claimable work out of the node budget.
	IncludeTerminal *bool `json:"include_terminal,omitempty"`
}

type issuePlanInput struct {
	Issues                []planIssueInput    `json:"issues"`
	Relations             []planRelationInput `json:"relations"`
	Decisions             []planDecisionInput `json:"decisions"`
	IncludeNormalizedPlan bool                `json:"include_normalized_plan,omitempty"`
}

type applyIssuePlanInput struct {
	Issues         []planIssueInput    `json:"issues"`
	Relations      []planRelationInput `json:"relations"`
	Decisions      []planDecisionInput `json:"decisions"`
	IdempotencyKey string              `json:"idempotency_key"`
}

type planIssueInput struct {
	Ref                 string   `json:"ref,omitempty"`
	Type                string   `json:"type"`
	Title               string   `json:"title"`
	Description         *string  `json:"description,omitempty"`
	AcceptanceCriteria  *string  `json:"acceptance_criteria,omitempty"`
	Status              string   `json:"status,omitempty"`
	Priority            string   `json:"priority,omitempty"`
	ParentRef           *string  `json:"parent_ref,omitempty"`
	BlockedReason       *string  `json:"blocked_reason,omitempty"`
	Labels              []string `json:"labels,omitempty"`
	CreateMissingLabels bool     `json:"create_missing_labels,omitempty"`
}
type planRelationInput struct {
	SourceRef string `json:"source_ref"`
	TargetRef string `json:"target_ref"`
	Type      string `json:"type"`
}
type planDecisionInput struct {
	IssueRef *string `json:"issue_ref,omitempty"`
	Title    string  `json:"title"`
	Summary  string  `json:"summary"`
	Content  string  `json:"content"`
	Status   string  `json:"status,omitempty"`
}

// patchInput records field presence independently from a null value.
type patchInput struct {
	Title              optionalString
	Description        optionalNullableString
	AcceptanceCriteria optionalNullableString
	Type               optionalString
	Priority           optionalString
	Status             optionalString
	ParentIssueID      optionalNullableString
	BlockedReason      optionalNullableString
	Labels             optionalStrings
}

type optionalString struct {
	set   bool
	value string
}

type optionalNullableString struct {
	set   bool
	value *string
}

type optionalStrings struct {
	set   bool
	value []string
}

func unmarshalNullableString(raw json.RawMessage, destination *optionalNullableString) error {
	destination.set, destination.value = true, nil
	if bytes.Equal(raw, []byte("null")) {
		return nil
	}
	return json.Unmarshal(raw, &destination.value)
}

type issueCompactProjectionDTO struct {
	ID         string    `json:"id"`
	DisplayID  string    `json:"display_id"`
	SequenceNo int64     `json:"sequence_no"`
	Type       string    `json:"type"`
	Title      string    `json:"title"`
	Version    int64     `json:"version"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type issueStandardProjectionDTO struct {
	ID            string              `json:"id"`
	DisplayID     string              `json:"display_id"`
	SequenceNo    int64               `json:"sequence_no"`
	Type          string              `json:"type"`
	Title         string              `json:"title"`
	Version       int64               `json:"version"`
	UpdatedAt     time.Time           `json:"updated_at"`
	Status        string              `json:"status"`
	Priority      string              `json:"priority"`
	ParentIssueID *string             `json:"parent_issue_id"`
	BlockedReason *string             `json:"blocked_reason"`
	CreatedAt     time.Time           `json:"created_at"`
	ClosedAt      *time.Time          `json:"closed_at"`
	ArchivedAt    *time.Time          `json:"archived_at"`
	Labels        []labelReferenceDTO `json:"labels"`
}

type issueDTO struct {
	ID                 string     `json:"id"`
	DisplayID          string     `json:"display_id"`
	SequenceNo         int64      `json:"sequence_no"`
	Type               string     `json:"type"`
	Title              string     `json:"title"`
	Description        *string    `json:"description"`
	AcceptanceCriteria *string    `json:"acceptance_criteria"`
	Status             string     `json:"status"`
	Priority           string     `json:"priority"`
	ParentIssueID      *string    `json:"parent_issue_id"`
	BlockedReason      *string    `json:"blocked_reason"`
	Version            int64      `json:"version"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	ClosedAt           *time.Time `json:"closed_at"`
	ArchivedAt         *time.Time `json:"archived_at"`
	Labels             []labelDTO `json:"labels"`
}

type commentDTO struct {
	ID                 string     `json:"id"`
	IssueID            string     `json:"issue_id"`
	Content            string     `json:"content"`
	CreatedBySessionID *string    `json:"created_by_session_id"`
	AuthorLabel        *string    `json:"author_label"`
	CreatedAt          time.Time  `json:"created_at"`
	EditedAt           *time.Time `json:"edited_at"`
}

type issueEventDTO struct {
	ID        int64           `json:"id"`
	IssueID   *string         `json:"issue_id"`
	EventType string          `json:"event_type"`
	SessionID *string         `json:"session_id"`
	AttemptID *string         `json:"attempt_id"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

type activityItemDTO struct {
	EntityType  string                  `json:"entity_type"`
	EntityID    string                  `json:"entity_id"`
	IssueID     string                  `json:"issue_id"`
	OccurredAt  time.Time               `json:"occurred_at"`
	Comment     *activityCommentDTO     `json:"comment,omitempty"`
	Decision    *activityDecisionDTO    `json:"decision,omitempty"`
	Review      *activityReviewDTO      `json:"review,omitempty"`
	Attempt     *activityAttemptDTO     `json:"attempt,omitempty"`
	AttemptNote *activityAttemptNoteDTO `json:"attempt_note,omitempty"`
	Event       *activityEventDTO       `json:"event,omitempty"`
	Artifact    *activityArtifactDTO    `json:"artifact,omitempty"`
}

type activityCommentDTO struct {
	Content            string     `json:"content"`
	CreatedBySessionID *string    `json:"created_by_session_id"`
	AuthorLabel        *string    `json:"author_label"`
	EditedAt           *time.Time `json:"edited_at"`
}

type activityDecisionDTO struct {
	Title              string  `json:"title"`
	Summary            string  `json:"summary"`
	Content            string  `json:"content"`
	Status             string  `json:"status"`
	SupersedesID       *string `json:"supersedes_id"`
	CreatedBySessionID *string `json:"created_by_session_id"`
}

type activityReviewDTO struct {
	TargetIssueVersion int64      `json:"target_issue_version"`
	TargetEventID      int64      `json:"target_event_id"`
	ArtifactIDs        []string   `json:"artifact_ids"`
	Status             string     `json:"status"`
	SupersedesID       *string    `json:"supersedes_id,omitempty"`
	ActiveAttemptID    *string    `json:"active_attempt_id,omitempty"`
	Claimable          bool       `json:"claimable"`
	Version            int64      `json:"version"`
	ResolvedAt         *time.Time `json:"resolved_at,omitempty"`
}

type activityAttemptDTO struct {
	Kind                   string     `json:"kind"`
	Status                 string     `json:"status"`
	IssueVersionAtStart    int64      `json:"issue_version_at_start"`
	ContextEventIDAtStart  int64      `json:"context_event_id_at_start"`
	LeaseExpiresAt         time.Time  `json:"lease_expires_at"`
	LastHeartbeatAt        time.Time  `json:"last_heartbeat_at"`
	FinishedAt             *time.Time `json:"finished_at"`
	ResultSummary          *string    `json:"result_summary"`
	NextSteps              []string   `json:"next_steps"`
	Verification           []string   `json:"verification"`
	FailureReasonCode      *string    `json:"failure_reason_code"`
	InterruptionReasonCode *string    `json:"interruption_reason_code"`
	ReasonDetails          *string    `json:"reason_details"`
}

type activityAttemptNoteDTO struct {
	AttemptID string   `json:"attempt_id"`
	Kind      string   `json:"kind"`
	Content   string   `json:"content"`
	NextSteps []string `json:"next_steps"`
	Important bool     `json:"important"`
}

type activityEventDTO struct {
	EventType string          `json:"event_type"`
	SessionID *string         `json:"session_id"`
	AttemptID *string         `json:"attempt_id"`
	Payload   json.RawMessage `json:"payload"`
}

type activityArtifactDTO struct {
	AttemptID *string         `json:"attempt_id"`
	Type      string          `json:"type"`
	URI       string          `json:"uri"`
	Title     *string         `json:"title"`
	Metadata  json.RawMessage `json:"metadata"`
}

type issueActivityOutput struct {
	Items      []activityItemDTO `json:"items"`
	NextCursor *string           `json:"next_cursor"`
	HasMore    bool              `json:"has_more"`
}

type searchResultDTO struct {
	EntityType string  `json:"entity_type"`
	EntityID   string  `json:"entity_id"`
	IssueID    *string `json:"issue_id"`
	Title      string  `json:"title"`
	Snippet    string  `json:"snippet"`
	Score      float64 `json:"score"`
}

type searchOutput struct {
	Results    []searchResultDTO `json:"results"`
	NextCursor *string           `json:"next_cursor"`
	HasMore    bool              `json:"has_more"`
}

type changesOutput struct {
	Events        []issueEventDTO `json:"events"`
	LatestEventID int64           `json:"latest_event_id"`
	HasMore       bool            `json:"has_more"`
	NextEventID   int64           `json:"next_event_id"`
}

type addCommentOutput struct {
	Comment commentDTO `json:"comment"`
}

type recordDecisionDecisionDTO struct {
	ID                 string    `json:"id"`
	IssueID            *string   `json:"issue_id"`
	Title              string    `json:"title"`
	Summary            string    `json:"summary"`
	Content            string    `json:"content"`
	Status             string    `json:"status"`
	SupersedesID       *string   `json:"supersedes_id"`
	CreatedBySessionID *string   `json:"created_by_session_id"`
	CreatedAt          time.Time `json:"created_at"`
}

type recordDecisionOutput struct {
	Decision             recordDecisionDecisionDTO `json:"decision"`
	SupersededDecisionID *string                   `json:"superseded_decision_id"`
}

type decisionListOutput struct {
	Items      []recordDecisionDecisionDTO `json:"items"`
	NextCursor *string                     `json:"next_cursor"`
	HasMore    bool                        `json:"has_more"`
}

type updateIssueOutput struct {
	Issue         issueDTO `json:"issue"`
	ChangedFields []string `json:"changed_fields"`
}

type createIssueCompactOutput struct {
	ID         string `json:"id"`
	DisplayID  string `json:"display_id"`
	SequenceNo int64  `json:"sequence_no"`
	Type       string `json:"type"`
	Status     string `json:"status"`
	Priority   string `json:"priority"`
	Version    int64  `json:"version"`
}

type archiveIssueCompactOutput struct {
	ID        string `json:"id"`
	DisplayID string `json:"display_id"`
	Status    string `json:"status"`
	Version   int64  `json:"version"`
}

type unarchiveIssueCompactOutput struct {
	ID        string `json:"id"`
	DisplayID string `json:"display_id"`
	Status    string `json:"status"`
	Version   int64  `json:"version"`
}

type updateIssueCompactOutput struct {
	Issue         updateIssueCompactIssueDTO `json:"issue"`
	ChangedFields []string                   `json:"changed_fields"`
}

type updateIssueCompactIssueDTO struct {
	ID        string `json:"id"`
	DisplayID string `json:"display_id"`
	Status    string `json:"status"`
	Version   int64  `json:"version"`
}

// issueListItemDTO is the list_issues "full" projection: the complete issue
// record plus every computed field. It is returned unchanged from today's
// behavior when a caller passes view: "full", and is also reused (unchanged)
// by claim_issue, manage_issue_relation, and the graph tools.
type issueListItemDTO struct {
	issueDTO
	EffectiveStatus        string  `json:"effective_status"`
	UnresolvedBlockerCount int64   `json:"unresolved_blocker_count"`
	IsBlocked              bool    `json:"is_blocked"`
	IsClaimable            bool    `json:"is_claimable"`
	ActiveAttemptID        *string `json:"active_attempt_id"`
}

// issueListItemCompactDTO is the list_issues "compact" projection: the
// default, and the projection returned when view is omitted entirely. It
// intentionally contains only identifiers, title, type, status, effective
// status, priority, claimability, blocker count, labels, version, and the
// update timestamp, per ISSUE-63's minimal field contract. Description and
// acceptance_criteria (unbounded free text) are never present in this shape,
// which is what keeps list_issues response size predictable regardless of
// backlog size or issue body length.
//
// version is included so the natural list -> mutate flow (update_issue,
// archive_issue, and every other expected_version precondition) needs no
// interposed get_issue call just to learn the version. parent_issue_id,
// blocked_reason, created_at, closed_at, archived_at, and active_attempt_id
// remain deliberately excluded: none of them are needed to decide what to
// work on next from a list view (get_work_context or view: "full" cover
// them). Callers that need any of these fields pass view: "full".
type issueListItemCompactDTO struct {
	ID                     string     `json:"id"`
	DisplayID              string     `json:"display_id"`
	SequenceNo             int64      `json:"sequence_no"`
	Type                   string     `json:"type"`
	Title                  string     `json:"title"`
	Status                 string     `json:"status"`
	EffectiveStatus        string     `json:"effective_status"`
	Priority               string     `json:"priority"`
	IsBlocked              bool       `json:"is_blocked"`
	IsClaimable            bool       `json:"is_claimable"`
	UnresolvedBlockerCount int64      `json:"unresolved_blocker_count"`
	Labels                 []labelDTO `json:"labels"`
	Version                int64      `json:"version"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

func issueListItemCompactDTOFromDomain(item domain.IssueProjection) issueListItemCompactDTO {
	labels := make([]labelDTO, len(item.Issue.Labels))
	for i, label := range item.Issue.Labels {
		labels[i] = labelDTOFromDomain(label)
	}
	return issueListItemCompactDTO{
		ID:                     item.Issue.ID,
		DisplayID:              item.Issue.DisplayID,
		SequenceNo:             item.Issue.SequenceNo,
		Type:                   string(item.Issue.Type),
		Title:                  item.Issue.Title,
		Status:                 string(item.Issue.Status),
		EffectiveStatus:        string(item.EffectiveStatus),
		Priority:               string(item.Issue.Priority),
		IsBlocked:              item.IsBlocked,
		IsClaimable:            item.IsClaimable,
		UnresolvedBlockerCount: item.UnresolvedBlockerCount,
		Labels:                 labels,
		Version:                item.Issue.Version,
		UpdatedAt:              item.Issue.UpdatedAt,
	}
}

// issueListOutput is the list_issues response shape for view: "full" —
// byte-identical to the pre-ISSUE-63 default response shape.
type issueListOutput struct {
	Items       []issueListItemDTO `json:"items"`
	NextCursor  *string            `json:"next_cursor"`
	HasMore     bool               `json:"has_more"`
	NextActions []string           `json:"next_actions"`
}

// issueListCompactOutput is the list_issues response shape for the default
// (and view: "compact") projection. Same envelope as issueListOutput; only
// the item shape differs.
type issueListCompactOutput struct {
	Items       []issueListItemCompactDTO `json:"items"`
	NextCursor  *string                   `json:"next_cursor"`
	HasMore     bool                      `json:"has_more"`
	NextActions []string                  `json:"next_actions"`
}

type relationDTO struct {
	ID            string    `json:"id,omitempty"`
	SourceIssueID string    `json:"source_issue_id"`
	TargetIssueID string    `json:"target_issue_id"`
	Type          string    `json:"type"`
	CreatedAt     time.Time `json:"created_at,omitempty"`
}

type relationAffectedIssueDTO struct {
	ID                     string `json:"id"`
	DisplayID              string `json:"display_id"`
	Version                int64  `json:"version"`
	Status                 string `json:"status"`
	EffectiveStatus        string `json:"effective_status"`
	UnresolvedBlockerCount int64  `json:"unresolved_blocker_count"`
	IsBlocked              bool   `json:"is_blocked"`
	IsClaimable            bool   `json:"is_claimable"`
}

type manageIssueRelationOutput struct {
	Relation       relationDTO                `json:"relation"`
	AffectedIssues []relationAffectedIssueDTO `json:"affected_issues"`
	Changed        bool                       `json:"changed"`
}

type graphEdgeDTO struct {
	SourceIssueID string `json:"source_issue_id"`
	TargetIssueID string `json:"target_issue_id"`
	Type          string `json:"type"`
}

type graphSummaryDTO struct {
	NodeCount         int `json:"node_count"`
	EdgeCount         int `json:"edge_count"`
	EntryPointCount   int `json:"entry_point_count"`
	BlockingNodeCount int `json:"blocking_node_count"`
}

type graphNodeDTO struct {
	ID                     string `json:"id"`
	DisplayID              string `json:"display_id"`
	SequenceNo             int64  `json:"sequence_no"`
	Type                   string `json:"type"`
	Title                  string `json:"title"`
	Status                 string `json:"status"`
	EffectiveStatus        string `json:"effective_status"`
	Priority               string `json:"priority"`
	UnresolvedBlockerCount int64  `json:"unresolved_blocker_count"`
	IsBlocked              bool   `json:"is_blocked"`
	IsClaimable            bool   `json:"is_claimable"`
}

type graphOutput struct {
	RootIssueID      *string         `json:"root_issue_id,omitempty"`
	Nodes            []graphNodeDTO  `json:"nodes"`
	Edges            []graphEdgeDTO  `json:"edges"`
	EntryPoints      []string        `json:"entry_points"`
	BlockingNodes    []string        `json:"blocking_nodes,omitempty"`
	Summary          graphSummaryDTO `json:"summary"`
	Warnings         []string        `json:"warnings,omitempty"`
	Truncated        bool            `json:"truncated"`
	TruncationReason *string         `json:"truncation_reason,omitempty"`
	NextActions      []string        `json:"next_actions"`
}

type planSummaryDTO struct {
	IssueCount           int `json:"issue_count"`
	RelationCount        int `json:"relation_count"`
	DecisionCount        int `json:"decision_count"`
	LabelAssignmentCount int `json:"label_assignment_count"`
}
type normalizedPlanDTO struct {
	Issues    []planIssueInput    `json:"issues"`
	Relations []planRelationInput `json:"relations"`
	Decisions []planDecisionInput `json:"decisions"`
}
type planValidationOutput struct {
	Valid                bool               `json:"valid"`
	Errors               []domain.Detail    `json:"errors"`
	Warnings             []string           `json:"warnings"`
	Summary              planSummaryDTO     `json:"summary"`
	PlanFingerprint      string             `json:"plan_fingerprint"`
	NormalizationChanged bool               `json:"normalization_changed"`
	NormalizedPlan       *normalizedPlanDTO `json:"normalized_plan,omitempty"`
	NextActions          []string           `json:"next_actions"`
}
type createdPlanIssueDTO struct {
	Ref   string   `json:"ref,omitempty"`
	Issue issueDTO `json:"issue"`
}
type decisionDTO struct {
	ID        string    `json:"id"`
	IssueID   *string   `json:"issue_id,omitempty"`
	Title     string    `json:"title"`
	Summary   string    `json:"summary"`
	Content   string    `json:"content"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}
type applyIssuePlanOutput struct {
	CreatedIssues    []createdPlanIssueDTO `json:"created_issues"`
	CreatedRelations []relationDTO         `json:"created_relations"`
	CreatedDecisions []decisionDTO         `json:"created_decisions"`
	LatestEventID    int64                 `json:"latest_event_id"`
	NextActions      []string              `json:"next_actions"`
}

func planValidationOutputFromDomain(value domain.PlanValidation, input domain.IssuePlan, includeNormalizedPlan bool) (planValidationOutput, error) {
	inputJSON, err := json.Marshal(input)
	if err != nil {
		return planValidationOutput{}, err
	}
	normalizedJSON, err := json.Marshal(value.NormalizedPlan)
	if err != nil {
		return planValidationOutput{}, err
	}
	fingerprint := sha256.Sum256(normalizedJSON)
	result := planValidationOutput{
		Valid: value.Valid, Errors: append([]domain.Detail{}, value.Errors...), Warnings: append([]string{}, value.Warnings...),
		Summary:              planSummaryDTO{IssueCount: value.Summary.IssueCount, RelationCount: value.Summary.RelationCount, DecisionCount: value.Summary.DecisionCount, LabelAssignmentCount: value.Summary.LabelAssignmentCount},
		PlanFingerprint:      fmt.Sprintf("%x", fingerprint),
		NormalizationChanged: !bytes.Equal(inputJSON, normalizedJSON),
	}
	if includeNormalizedPlan {
		plan := issuePlanInputFromDomain(value.NormalizedPlan)
		result.NormalizedPlan = &normalizedPlanDTO{Issues: plan.Issues, Relations: plan.Relations, Decisions: plan.Decisions}
	}
	return result, nil
}
func issuePlanInputFromDomain(value domain.IssuePlan) issuePlanInput {
	result := issuePlanInput{Issues: make([]planIssueInput, len(value.Issues)), Relations: make([]planRelationInput, len(value.Relations)), Decisions: make([]planDecisionInput, len(value.Decisions))}
	for i, issue := range value.Issues {
		result.Issues[i] = planIssueInput{Ref: issue.Ref, Type: string(issue.Type), Title: issue.Title, Description: issue.Description, AcceptanceCriteria: issue.AcceptanceCriteria, Status: string(issue.Status), Priority: string(issue.Priority), ParentRef: issue.ParentRef, BlockedReason: issue.BlockedReason, Labels: issue.Labels, CreateMissingLabels: issue.CreateMissingLabels}
	}
	for i, relation := range value.Relations {
		result.Relations[i] = planRelationInput{SourceRef: relation.SourceRef, TargetRef: relation.TargetRef, Type: string(relation.Type)}
	}
	for i, decision := range value.Decisions {
		result.Decisions[i] = planDecisionInput{IssueRef: decision.IssueRef, Title: decision.Title, Summary: decision.Summary, Content: decision.Content, Status: decision.Status}
	}
	return result
}
func applyIssuePlanOutputFromApplication(value application.ApplyIssuePlanResult) applyIssuePlanOutput {
	result := applyIssuePlanOutput{CreatedIssues: make([]createdPlanIssueDTO, len(value.CreatedIssues)), CreatedRelations: make([]relationDTO, len(value.CreatedRelations)), CreatedDecisions: make([]decisionDTO, len(value.CreatedDecisions)), LatestEventID: value.LatestEventID}
	for i, issue := range value.CreatedIssues {
		result.CreatedIssues[i] = createdPlanIssueDTO{Ref: issue.Ref, Issue: issueDTOFromDomain(issue.Issue)}
	}
	for i, relation := range value.CreatedRelations {
		result.CreatedRelations[i] = relationDTOFromDomain(relation)
	}
	for i, decision := range value.CreatedDecisions {
		result.CreatedDecisions[i] = decisionDTO{ID: decision.ID, IssueID: decision.IssueID, Title: decision.Title, Summary: decision.Summary, Content: decision.Content, Status: decision.Status, CreatedAt: decision.CreatedAt}
	}
	return result
}

func issueCompactProjectionDTOFromDomain(issue domain.Issue) issueCompactProjectionDTO {
	return issueCompactProjectionDTO{
		ID: issue.ID, DisplayID: issue.DisplayID, SequenceNo: issue.SequenceNo,
		Type: string(issue.Type), Title: issue.Title, Version: issue.Version, UpdatedAt: issue.UpdatedAt,
	}
}

func createIssueCompactOutputFromDomain(issue domain.Issue) createIssueCompactOutput {
	return createIssueCompactOutput{ID: issue.ID, DisplayID: issue.DisplayID, SequenceNo: issue.SequenceNo,
		Type: string(issue.Type), Status: string(issue.Status), Priority: string(issue.Priority), Version: issue.Version}
}

func archiveIssueCompactOutputFromDomain(issue domain.Issue) archiveIssueCompactOutput {
	return archiveIssueCompactOutput{ID: issue.ID, DisplayID: issue.DisplayID, Status: string(issue.Status), Version: issue.Version}
}

func unarchiveIssueCompactOutputFromDomain(issue domain.Issue) unarchiveIssueCompactOutput {
	return unarchiveIssueCompactOutput{ID: issue.ID, DisplayID: issue.DisplayID, Status: string(issue.Status), Version: issue.Version}
}

func updateIssueCompactOutputFromDomain(issue domain.Issue, changedFields []string) updateIssueCompactOutput {
	return updateIssueCompactOutput{Issue: updateIssueCompactIssueDTO{ID: issue.ID, DisplayID: issue.DisplayID, Status: string(issue.Status), Version: issue.Version}, ChangedFields: append([]string(nil), changedFields...)}
}

func issueStandardProjectionDTOFromDomain(issue domain.Issue) issueStandardProjectionDTO {
	labels := make([]labelReferenceDTO, len(issue.Labels))
	for i, label := range issue.Labels {
		labels[i] = labelReferenceDTOFromDomain(label)
	}
	return issueStandardProjectionDTO{
		ID: issue.ID, DisplayID: issue.DisplayID, SequenceNo: issue.SequenceNo,
		Type: string(issue.Type), Title: issue.Title, Version: issue.Version, UpdatedAt: issue.UpdatedAt,
		Status: string(issue.Status), Priority: string(issue.Priority), ParentIssueID: issue.ParentID,
		BlockedReason: issue.BlockedReason, CreatedAt: issue.CreatedAt, ClosedAt: issue.ClosedAt,
		ArchivedAt: issue.ArchivedAt, Labels: labels,
	}
}

func issueDTOFromDomain(issue domain.Issue) issueDTO {
	labels := make([]labelDTO, len(issue.Labels))
	for i, label := range issue.Labels {
		labels[i] = labelDTOFromDomain(label)
	}
	return issueDTO{
		ID: issue.ID, DisplayID: issue.DisplayID, SequenceNo: issue.SequenceNo, Type: string(issue.Type),
		Title: issue.Title, Description: issue.Description, AcceptanceCriteria: issue.AcceptanceCriteria,
		Status: string(issue.Status), Priority: string(issue.Priority), ParentIssueID: issue.ParentID,
		BlockedReason: issue.BlockedReason, Version: issue.Version, CreatedAt: issue.CreatedAt,
		UpdatedAt: issue.UpdatedAt, ClosedAt: issue.ClosedAt, ArchivedAt: issue.ArchivedAt, Labels: labels,
	}
}

func commentDTOFromDomain(comment domain.Comment) commentDTO {
	return commentDTO{
		ID: comment.ID, IssueID: comment.IssueID, Content: comment.Content,
		CreatedBySessionID: copyString(comment.CreatedBySessionID), AuthorLabel: copyString(comment.AuthorLabel),
		CreatedAt: comment.CreatedAt, EditedAt: copyTime(comment.EditedAt),
	}
}

func recordDecisionDTOFromDomain(decision domain.Decision) recordDecisionDecisionDTO {
	return recordDecisionDecisionDTO{
		ID: decision.ID, IssueID: copyString(decision.IssueID), Title: decision.Title, Summary: decision.Summary,
		Content: decision.Content, Status: string(decision.Status), SupersedesID: copyString(decision.SupersedesID),
		CreatedBySessionID: copyString(decision.CreatedBySessionID), CreatedAt: decision.CreatedAt,
	}
}

func decisionListOutputFromDomain(list domain.DecisionList) decisionListOutput {
	items := make([]recordDecisionDecisionDTO, len(list.Items))
	for index, item := range list.Items {
		items[index] = recordDecisionDTOFromDomain(item)
	}
	return decisionListOutput{Items: items, NextCursor: copyString(list.NextCursor), HasMore: list.HasMore}
}

func relationDTOFromDomain(relation domain.IssueRelation) relationDTO {
	return relationDTO{
		ID: relation.ID, SourceIssueID: relation.SourceIssueID, TargetIssueID: relation.TargetIssueID,
		Type: string(relation.Type), CreatedAt: relation.CreatedAt,
	}
}

func getIssueActivityInputToDomain(input getIssueActivityInput) domain.GetIssueActivityInput {
	types := make([]domain.ActivityCategory, len(input.Types))
	for index, value := range input.Types {
		types[index] = domain.ActivityCategory(value)
	}
	cursor := ""
	if input.Cursor != nil {
		cursor = *input.Cursor
	}
	return domain.GetIssueActivityInput{
		IssueID: input.IssueID,
		Types:   types,
		Limit:   input.Limit,
		Cursor:  cursor,
		Order:   domain.ActivityOrder(input.Order),
	}
}

func issueEventDTOFromDomain(event domain.IssueEvent) issueEventDTO {
	return issueEventDTO{
		ID:        event.ID,
		IssueID:   copyString(event.IssueID),
		EventType: event.EventType,
		SessionID: copyString(event.SessionID),
		AttemptID: copyString(event.AttemptID),
		Payload:   append(json.RawMessage(nil), event.Payload...),
		CreatedAt: event.CreatedAt,
	}
}

func searchOutputFromDomain(page domain.SearchPage) searchOutput {
	results := make([]searchResultDTO, len(page.Results))
	for index, result := range page.Results {
		results[index] = searchResultDTO{
			EntityType: string(result.EntityType), EntityID: result.EntityID, IssueID: copyString(result.IssueID),
			Title: result.Title, Snippet: result.Snippet, Score: result.Score,
		}
	}
	return searchOutput{Results: results, NextCursor: copyString(page.NextCursor), HasMore: page.HasMore}
}

func changesOutputFromDomain(page domain.ChangesPage) changesOutput {
	events := make([]issueEventDTO, len(page.Events))
	for index, event := range page.Events {
		events[index] = issueEventDTOFromDomain(event)
	}
	return changesOutput{
		Events: events, LatestEventID: page.LatestEventID, HasMore: page.HasMore, NextEventID: page.NextEventID,
	}
}

func activityItemDTOFromDomain(item domain.ActivityItem) activityItemDTO {
	result := activityItemDTO{
		EntityType: string(item.EntityType),
		EntityID:   item.EntityID,
		IssueID:    item.IssueID,
		OccurredAt: item.OccurredAt,
	}
	if item.Comment != nil {
		comment := activityCommentDTO{
			Content: item.Comment.Content, CreatedBySessionID: copyString(item.Comment.CreatedBySessionID),
			AuthorLabel: copyString(item.Comment.AuthorLabel), EditedAt: copyTime(item.Comment.EditedAt),
		}
		result.Comment = &comment
	} else if item.Decision != nil {
		decision := activityDecisionDTO{
			Title: item.Decision.Title, Summary: item.Decision.Summary, Content: item.Decision.Content,
			Status: string(item.Decision.Status), SupersedesID: copyString(item.Decision.SupersedesID),
			CreatedBySessionID: copyString(item.Decision.CreatedBySessionID),
		}
		result.Decision = &decision
	} else if item.Review != nil {
		review := activityReviewDTO{
			TargetIssueVersion: item.Review.TargetIssueVersion, TargetEventID: item.Review.TargetEventID,
			ArtifactIDs: append([]string{}, item.Review.ArtifactIDs...), Status: string(item.Review.Status),
			SupersedesID: copyString(item.Review.SupersedesID), ActiveAttemptID: copyString(item.Review.ActiveAttemptID),
			Claimable: item.ReviewClaimable, Version: item.Review.Version,
			ResolvedAt: copyTime(item.Review.ResolvedAt),
		}
		result.Review = &review
	} else if item.Attempt != nil {
		attempt := activityAttemptDTO{
			Kind: string(item.Attempt.Kind), Status: string(item.Attempt.Status), IssueVersionAtStart: item.Attempt.IssueVersionAtStart,
			ContextEventIDAtStart: item.Attempt.ContextEventIDAtStart, LeaseExpiresAt: item.Attempt.LeaseExpiresAt,
			LastHeartbeatAt: item.Attempt.LastHeartbeatAt, FinishedAt: copyTime(item.Attempt.FinishedAt),
			ResultSummary: copyString(item.Attempt.ResultSummary), NextSteps: append([]string{}, item.Attempt.NextSteps...),
			Verification: append([]string{}, item.Attempt.Verification...), FailureReasonCode: stringPointer(item.Attempt.FailureReasonCode),
			InterruptionReasonCode: stringPointer(item.Attempt.InterruptionReasonCode), ReasonDetails: copyString(item.Attempt.ReasonDetails),
		}
		result.Attempt = &attempt
	} else if item.AttemptNote != nil {
		note := activityAttemptNoteDTO{
			AttemptID: item.AttemptNote.AttemptID, Kind: string(item.AttemptNote.Kind), Content: item.AttemptNote.Content,
			NextSteps: append([]string{}, item.AttemptNote.NextSteps...), Important: item.AttemptNote.Important,
		}
		result.AttemptNote = &note
	} else if item.Event != nil {
		event := activityEventDTO{
			EventType: item.Event.EventType, SessionID: copyString(item.Event.SessionID),
			AttemptID: copyString(item.Event.AttemptID), Payload: append(json.RawMessage(nil), item.Event.Payload...),
		}
		result.Event = &event
	} else if item.Artifact != nil {
		artifact := activityArtifactDTO{
			AttemptID: copyString(item.Artifact.AttemptID), Type: string(item.Artifact.Type), URI: item.Artifact.URI,
			Title: copyString(item.Artifact.Title), Metadata: append(json.RawMessage(nil), item.Artifact.Metadata...),
		}
		result.Artifact = &artifact
	}
	return result
}

func issueActivityOutputFromDomain(activity domain.IssueActivity) issueActivityOutput {
	items := make([]activityItemDTO, len(activity.Items))
	for index, item := range activity.Items {
		items[index] = activityItemDTOFromDomain(item)
	}
	return issueActivityOutput{Items: items, NextCursor: copyString(activity.NextCursor), HasMore: activity.HasMore}
}

func relationAffectedIssueDTOFromDomain(item domain.IssueProjection) relationAffectedIssueDTO {
	return relationAffectedIssueDTO{
		ID:                     item.Issue.ID,
		DisplayID:              item.Issue.DisplayID,
		Version:                item.Issue.Version,
		Status:                 string(item.Issue.Status),
		EffectiveStatus:        string(item.EffectiveStatus),
		UnresolvedBlockerCount: item.UnresolvedBlockerCount,
		IsBlocked:              item.IsBlocked,
		IsClaimable:            item.IsClaimable,
	}
}

func graphNodeDTOFromDomain(item domain.IssueProjection) graphNodeDTO {
	return graphNodeDTO{
		ID:                     item.Issue.ID,
		DisplayID:              item.Issue.DisplayID,
		SequenceNo:             item.Issue.SequenceNo,
		Type:                   string(item.Issue.Type),
		Title:                  item.Issue.Title,
		Status:                 string(item.Issue.Status),
		EffectiveStatus:        string(item.EffectiveStatus),
		Priority:               string(item.Issue.Priority),
		UnresolvedBlockerCount: item.UnresolvedBlockerCount,
		IsBlocked:              item.IsBlocked,
		IsClaimable:            item.IsClaimable,
	}
}

func graphOutputFromDomain(graph domain.GraphResult) graphOutput {
	nodes := make([]graphNodeDTO, len(graph.Nodes))
	for index, node := range graph.Nodes {
		nodes[index] = graphNodeDTOFromDomain(node)
	}
	edges := make([]graphEdgeDTO, len(graph.Edges))
	for index, edge := range graph.Edges {
		edges[index] = graphEdgeDTO{SourceIssueID: edge.SourceIssueID, TargetIssueID: edge.TargetIssueID, Type: edge.Type}
	}
	return graphOutput{
		RootIssueID: graph.RootIssueID, Nodes: nodes, Edges: edges,
		EntryPoints: append([]string{}, graph.EntryPoints...), BlockingNodes: append([]string{}, graph.BlockingNodes...),
		Summary: graphSummaryDTO{NodeCount: graph.Summary.NodeCount, EdgeCount: graph.Summary.EdgeCount,
			EntryPointCount: graph.Summary.EntryPointCount, BlockingNodeCount: graph.Summary.BlockingNodeCount},
		Warnings: append([]string{}, graph.Warnings...), Truncated: graph.Truncated, TruncationReason: graph.TruncationReason,
	}
}

// --- ISSUE-174: workflow policy and gate DTOs ---
