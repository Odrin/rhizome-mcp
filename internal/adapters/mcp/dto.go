package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"rhizome-mcp/internal/domain"
)

type exportProjectInput struct {
	Delivery string `json:"delivery,omitempty"`
}

type validateImportInput struct {
	Document  *string `json:"document,omitempty"`
	SourceURI *string `json:"source_uri,omitempty"`
}

type applyImportInput struct {
	Document  *string `json:"document,omitempty"`
	SourceURI *string `json:"source_uri,omitempty"`
}

type exportArtifactOutput struct {
	Format      string `json:"format"`
	Version     int    `json:"version"`
	ExportedAt  string `json:"exported_at"`
	ByteCount   int    `json:"byte_count"`
	SHA256      string `json:"sha256"`
	ArtifactURI string `json:"artifact_uri"`
}

type getProjectInput struct {
	IncludeInstructions bool `json:"include_instructions,omitempty"`
}

type openProjectInput struct {
	ProjectRoot *string `json:"project_root,omitempty"`
	ProjectID   *string `json:"project_id,omitempty"`
}

type listLabelsInput struct {
	Query  *string `json:"query,omitempty"`
	Limit  int     `json:"limit,omitempty"`
	Cursor *string `json:"cursor,omitempty"`
}

type createAgentSessionInput struct {
	ClientName    string  `json:"client_name"`
	ClientVersion *string `json:"client_version,omitempty"`
	AgentLabel    *string `json:"agent_label,omitempty"`
	Model         *string `json:"model,omitempty"`
	InstanceKey   *string `json:"instance_key,omitempty"`
}

type endAgentSessionInput struct {
	AgentSessionHandle string `json:"agent_session_handle"`
}

func (input applyIssuePlanInput) domainPlan() domain.IssuePlan {
	return issuePlanInput{Issues: input.Issues, Relations: input.Relations, Decisions: input.Decisions}.domainPlan()
}

func (input issuePlanInput) domainPlan() domain.IssuePlan {
	plan := domain.IssuePlan{
		Issues:    make([]domain.PlannedIssue, len(input.Issues)),
		Relations: make([]domain.PlannedRelation, len(input.Relations)),
		Decisions: make([]domain.PlannedDecision, len(input.Decisions)),
	}
	for i, issue := range input.Issues {
		plan.Issues[i] = domain.PlannedIssue{Ref: issue.Ref, Type: domain.Type(issue.Type), Title: issue.Title,
			Description: issue.Description, AcceptanceCriteria: issue.AcceptanceCriteria, Status: domain.Status(issue.Status),
			Priority: domain.Priority(issue.Priority), ParentRef: issue.ParentRef, BlockedReason: issue.BlockedReason,
			Labels: issue.Labels, CreateMissingLabels: issue.CreateMissingLabels}
	}
	for i, relation := range input.Relations {
		plan.Relations[i] = domain.PlannedRelation{SourceRef: relation.SourceRef, TargetRef: relation.TargetRef, Type: domain.RelationType(relation.Type)}
	}
	for i, decision := range input.Decisions {
		plan.Decisions[i] = domain.PlannedDecision{IssueRef: decision.IssueRef, Title: decision.Title, Summary: decision.Summary, Content: decision.Content, Status: decision.Status}
	}
	return plan
}

func (input *patchInput) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for name, raw := range fields {
		switch name {
		case "title":
			input.Title.set, input.Title.value = true, ""
			if err := json.Unmarshal(raw, &input.Title.value); err != nil {
				return fmt.Errorf("title: %w", err)
			}
		case "description":
			if err := unmarshalNullableString(raw, &input.Description); err != nil {
				return fmt.Errorf("description: %w", err)
			}
		case "acceptance_criteria":
			if err := unmarshalNullableString(raw, &input.AcceptanceCriteria); err != nil {
				return fmt.Errorf("acceptance_criteria: %w", err)
			}
		case "type":
			input.Type.set, input.Type.value = true, ""
			if err := json.Unmarshal(raw, &input.Type.value); err != nil {
				return fmt.Errorf("type: %w", err)
			}
		case "priority":
			input.Priority.set, input.Priority.value = true, ""
			if err := json.Unmarshal(raw, &input.Priority.value); err != nil {
				return fmt.Errorf("priority: %w", err)
			}
		case "status":
			input.Status.set, input.Status.value = true, ""
			if err := json.Unmarshal(raw, &input.Status.value); err != nil {
				return fmt.Errorf("status: %w", err)
			}
		case "parent_issue_id":
			if err := unmarshalNullableString(raw, &input.ParentIssueID); err != nil {
				return fmt.Errorf("parent_issue_id: %w", err)
			}
		case "blocked_reason":
			if err := unmarshalNullableString(raw, &input.BlockedReason); err != nil {
				return fmt.Errorf("blocked_reason: %w", err)
			}
		case "labels":
			input.Labels.set, input.Labels.value = true, nil
			if bytes.Equal(raw, []byte("null")) {
				continue
			}
			if err := json.Unmarshal(raw, &input.Labels.value); err != nil {
				return fmt.Errorf("labels: %w", err)
			}
		default:
			return fmt.Errorf("unknown patch field %q", name)
		}
	}
	return nil
}

func (input patchInput) domainPatch() domain.IssuePatch {
	return domain.IssuePatch{
		Title:              domain.OptionalValue[string]{Set: input.Title.set, Value: input.Title.value},
		Description:        domain.OptionalString{Set: input.Description.set, Value: input.Description.value},
		AcceptanceCriteria: domain.OptionalString{Set: input.AcceptanceCriteria.set, Value: input.AcceptanceCriteria.value},
		Type:               domain.OptionalValue[domain.Type]{Set: input.Type.set, Value: domain.Type(input.Type.value)},
		Priority:           domain.OptionalValue[domain.Priority]{Set: input.Priority.set, Value: domain.Priority(input.Priority.value)},
		Status:             domain.OptionalValue[domain.Status]{Set: input.Status.set, Value: domain.Status(input.Status.value)},
		ParentID:           domain.OptionalString{Set: input.ParentIssueID.set, Value: input.ParentIssueID.value},
		BlockedReason:      domain.OptionalString{Set: input.BlockedReason.set, Value: input.BlockedReason.value},
		Labels:             domain.OptionalValue[[]string]{Set: input.Labels.set, Value: input.Labels.value},
	}
}

type errorOutput struct {
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	Details   []domain.Detail `json:"details"`
	Retryable bool            `json:"retryable"`
}

// sessionDTO mirrors domain.AgentSession for the get_project output. The field
// is typed (rather than `any`) because an untyped field generates the boolean
// schema `true`, which some MCP clients reject when validating tools/list.
type sessionDTO struct {
	ID            string     `json:"id"`
	ClientName    string     `json:"client_name"`
	ClientVersion *string    `json:"client_version"`
	AgentLabel    *string    `json:"agent_label"`
	Model         *string    `json:"model"`
	InstanceKey   *string    `json:"instance_key"`
	StartedAt     time.Time  `json:"started_at"`
	LastSeenAt    time.Time  `json:"last_seen_at"`
	EndedAt       *time.Time `json:"ended_at"`
}

type createAgentSessionOutput struct {
	Session            sessionDTO `json:"session"`
	AgentSessionHandle string     `json:"agent_session_handle"`
}

type endAgentSessionOutput struct {
	Session sessionDTO `json:"session"`
}

type projectOutput struct {
	ProjectRef    string      `json:"project_ref"`
	Project       projectDTO  `json:"project"`
	Session       *sessionDTO `json:"session"`
	AppVersion    string      `json:"app_version"`
	SchemaVersion int         `json:"schema_version"`
	ConfigVersion int         `json:"config_version"`
	// ToolProfile is the active MCP tool exposure profile (full, agent,
	// read-only, or migration), or "custom" when a free-form toolset
	// selection decides the catalog instead. It is client-facing
	// diagnostic metadata, not an authorization boundary: every tool still
	// enforces its own domain-level validation regardless of what a client
	// can see here.
	ToolProfile string `json:"tool_profile"`
	// Toolsets lists the advertised capability groups, always including
	// core, when ToolProfile is "custom" (a `serve --toolsets` selection);
	// absent in profile mode.
	Toolsets               []string       `json:"toolsets,omitempty"`
	Limits                 limitsDTO      `json:"limits"`
	SupportedIssueTypes    []string       `json:"supported_issue_types"`
	SupportedStatuses      []string       `json:"supported_statuses"`
	SupportedRelationTypes []string       `json:"supported_relation_types"`
	SupportedPriorities    []string       `json:"supported_priorities"`
	LatestEventID          int64          `json:"latest_event_id"`
	Guides                 []guideLinkDTO `json:"guides"`
	NextActions            []string       `json:"next_actions"`
}

type guideLinkDTO struct {
	URI         string `json:"uri"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type projectDTO struct {
	ID              string    `json:"id"`
	Name            *string   `json:"name"`
	Instructions    *string   `json:"instructions"`
	NextIssueNumber int64     `json:"next_issue_number"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type limitsDTO struct {
	DefaultIssueListLimit int `json:"default_issue_list_limit"`
	DefaultLabelListLimit int `json:"default_label_list_limit"`
	MaxCollectionLimit    int `json:"max_collection_limit"`
}

type labelDTO struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	NormalizedName string    `json:"normalized_name"`
	Description    *string   `json:"description"`
	CreatedAt      time.Time `json:"created_at"`
}

type labelReferenceDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type labelListOutput struct {
	Items      []labelDTO `json:"items"`
	NextCursor *string    `json:"next_cursor"`
	HasMore    bool       `json:"has_more"`
}

func projectOutputFor(projectRef string, project projectDTO, session *sessionDTO, appVersion string, schemaVersion int, configVersion int, toolProfile string, toolsets []string, latestEventID int64) projectOutput {
	return projectOutput{
		ProjectRef:             projectRef,
		Project:                project,
		Session:                session,
		AppVersion:             appVersion,
		SchemaVersion:          schemaVersion,
		ConfigVersion:          configVersion,
		ToolProfile:            toolProfile,
		Toolsets:               toolsets,
		Limits:                 limitsDTO{DefaultIssueListLimit: domain.DefaultIssueListLimit, DefaultLabelListLimit: domain.DefaultLabelListLimit, MaxCollectionLimit: domain.MaxCollectionLimit},
		SupportedIssueTypes:    domain.IssueTypeNames(),
		SupportedStatuses:      domain.StatusNames(),
		SupportedRelationTypes: domain.RelationTypeNames(),
		SupportedPriorities:    domain.PriorityNames(),
		LatestEventID:          latestEventID,
		Guides:                 guideLinks(),
		NextActions:            []string{"Retain project_ref and pass it to later project-scoped calls; read rhizome://guides/agent-workflow."},
	}
}

func projectDTOFromDomain(project domain.Project, includeInstructions bool) projectDTO {
	instructions := project.Instructions
	if !includeInstructions {
		instructions = nil
	}
	return projectDTO{
		ID: project.ID, Name: project.Name, Instructions: instructions, NextIssueNumber: project.NextIssueNumber,
		CreatedAt: project.CreatedAt, UpdatedAt: project.UpdatedAt,
	}
}

func labelDTOFromDomain(label domain.Label) labelDTO {
	return labelDTO{
		ID: label.ID, Name: label.Name, NormalizedName: label.NormalizedName,
		Description: label.Description, CreatedAt: label.CreatedAt,
	}
}

func labelReferenceDTOFromDomain(label domain.Label) labelReferenceDTO {
	return labelReferenceDTO{ID: label.ID, Name: label.Name}
}

func sessionDTOFromDomain(session domain.AgentSession) sessionDTO {
	return sessionDTO{
		ID:            session.ID,
		ClientName:    session.ClientName,
		ClientVersion: copyString(session.ClientVersion),
		AgentLabel:    copyString(session.AgentLabel),
		Model:         copyString(session.Model),
		InstanceKey:   copyString(session.InstanceKey),
		StartedAt:     session.StartedAt,
		LastSeenAt:    session.LastSeenAt,
		EndedAt:       session.EndedAt,
	}
}

func stringPointer[T ~string](value *T) *string {
	if value == nil {
		return nil
	}
	result := string(*value)
	return &result
}

func copyString(value *string) *string {
	if value == nil {
		return nil
	}
	result := *value
	return &result
}

func copyTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	result := *value
	return &result
}
