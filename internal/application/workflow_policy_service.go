package application

import (
	"context"
	"crypto/sha256"
	"strings"

	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

type WorkflowPolicyService struct {
	repository ports.WorkflowPolicyRepository
	clock      clock.Clock
	ids        IDGenerator
}

func NewWorkflowPolicyService(repository ports.WorkflowPolicyRepository, source clock.Clock, generator IDGenerator) (*WorkflowPolicyService, error) {
	if repository == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "workflow policy repository is required", false)
	}
	if source == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "workflow policy clock is required", false)
	}
	if generator == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "workflow policy ID generator is required", false)
	}
	return &WorkflowPolicyService{repository: repository, clock: source, ids: generator}, nil
}

func (service *WorkflowPolicyService) CreatePolicy(ctx context.Context, input domain.WorkflowPolicyInput, sessionID *string, idempotencyKey string) (domain.WorkflowPolicy, error) {
	validated, err := input.Validate()
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	copiedSession, err := copyOptionalSessionID(sessionID)
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	normalizedKey, err := normalizePolicyIdempotencyKey(idempotencyKey)
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	var requestHash []byte
	if normalizedKey != "" {
		canonical, err := domain.CanonicalCreateWorkflowPolicyRequest(validated)
		if err != nil {
			return domain.WorkflowPolicy{}, domain.WrapError(err, domain.CodeStorageFailure, "cannot encode create workflow policy request", false)
		}
		sum := sha256.Sum256(canonical)
		requestHash = append([]byte(nil), sum[:]...)
	}

	id, err := service.ids.New()
	if err != nil {
		return domain.WorkflowPolicy{}, domain.WrapError(err, domain.CodeIDGeneration, "cannot generate policy identifier", false)
	}
	if _, err := ids.ParseStrict(id); err != nil {
		return domain.WorkflowPolicy{}, domain.WrapError(err, domain.CodeIDGeneration, "cannot generate policy identifier", false)
	}

	return service.repository.CreatePolicy(ctx, ports.CreateWorkflowPolicyCommand{
		ID:             id,
		Input:          input,
		SessionID:      copiedSession,
		CreatedAt:      service.clock.Now().UTC(),
		IdempotencyKey: normalizedKey,
		RequestHash:    requestHash,
	})
}

func (service *WorkflowPolicyService) GetPolicy(ctx context.Context, policyID string) (domain.WorkflowPolicy, error) {
	policy, err := service.repository.GetPolicy(ctx, ports.GetWorkflowPolicyCommand{PolicyID: policyID})
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	return domain.CloneWorkflowPolicy(policy), nil
}

func (service *WorkflowPolicyService) ListPolicies(ctx context.Context, input domain.ListWorkflowPoliciesInput) (domain.WorkflowPolicyList, error) {
	normalized, err := input.Validate()
	if err != nil {
		return domain.WorkflowPolicyList{}, err
	}
	result, err := service.repository.ListPolicies(ctx, ports.ListWorkflowPoliciesCommand{Input: normalized})
	if err != nil {
		return domain.WorkflowPolicyList{}, err
	}
	return domain.CloneWorkflowPolicyList(result), nil
}

func (service *WorkflowPolicyService) UpdatePolicy(ctx context.Context, policyID string, expectedVersion int64, input domain.WorkflowPolicyInput, sessionID *string, idempotencyKey string) (domain.WorkflowPolicy, error) {
	if err := validatePolicyMutationTarget(policyID, expectedVersion); err != nil {
		return domain.WorkflowPolicy{}, err
	}
	validated, err := input.Validate()
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	copiedSession, err := copyOptionalSessionID(sessionID)
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	normalizedKey, err := normalizePolicyIdempotencyKey(idempotencyKey)
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	var requestHash []byte
	if normalizedKey != "" {
		canonical, err := domain.CanonicalUpdateWorkflowPolicyRequest(policyID, expectedVersion, validated)
		if err != nil {
			return domain.WorkflowPolicy{}, domain.WrapError(err, domain.CodeStorageFailure, "cannot encode update workflow policy request", false)
		}
		sum := sha256.Sum256(canonical)
		requestHash = append([]byte(nil), sum[:]...)
	}

	return service.repository.UpdatePolicy(ctx, ports.UpdateWorkflowPolicyCommand{
		PolicyID:        policyID,
		ExpectedVersion: expectedVersion,
		Input:           input,
		SessionID:       copiedSession,
		UpdatedAt:       service.clock.Now().UTC(),
		IdempotencyKey:  normalizedKey,
		RequestHash:     requestHash,
	})
}

func (service *WorkflowPolicyService) ArchivePolicy(ctx context.Context, policyID string, expectedVersion int64, sessionID *string, idempotencyKey string) (domain.WorkflowPolicy, error) {
	if err := validatePolicyMutationTarget(policyID, expectedVersion); err != nil {
		return domain.WorkflowPolicy{}, err
	}
	copiedSession, err := copyOptionalSessionID(sessionID)
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	normalizedKey, err := normalizePolicyIdempotencyKey(idempotencyKey)
	if err != nil {
		return domain.WorkflowPolicy{}, err
	}
	var requestHash []byte
	if normalizedKey != "" {
		canonical, err := domain.CanonicalArchiveWorkflowPolicyRequest(policyID, expectedVersion)
		if err != nil {
			return domain.WorkflowPolicy{}, domain.WrapError(err, domain.CodeStorageFailure, "cannot encode archive workflow policy request", false)
		}
		sum := sha256.Sum256(canonical)
		requestHash = append([]byte(nil), sum[:]...)
	}

	return service.repository.ArchivePolicy(ctx, ports.ArchiveWorkflowPolicyCommand{
		PolicyID:        policyID,
		ExpectedVersion: expectedVersion,
		SessionID:       copiedSession,
		ArchivedAt:      service.clock.Now().UTC(),
		IdempotencyKey:  normalizedKey,
		RequestHash:     requestHash,
	})
}

func normalizePolicyIdempotencyKey(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if err := domain.ValidateText("idempotency_key", raw, domain.MaxIdempotencyKeyRunes); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", domain.NewError(domain.CodeInvalidArgument, "idempotency_key is invalid", false,
			domain.Detail{Field: "idempotency_key", Code: "REQUIRED", Message: "must not be blank"})
	}
	return trimmed, nil
}

func validatePolicyMutationTarget(policyID string, expectedVersion int64) error {
	if _, err := ids.ParseStrict(policyID); err != nil {
		return domain.NewError(domain.CodeInvalidArgument, "policy_id must be a canonical ULID", false,
			domain.Detail{Field: "policy_id", Code: "INVALID_ULID", Message: "must be a canonical ULID"})
	}
	if expectedVersion < 1 {
		return domain.NewError(domain.CodeInvalidArgument, "expected_version must be at least 1", false,
			domain.Detail{Field: "expected_version", Code: "OUT_OF_RANGE", Message: "must be at least 1"})
	}
	return nil
}

// IssueGateSummary returns the issue's compact gate summary -- the same
// projection get_work_context carries -- for the board and issue-detail
// surfaces (ISSUE-175 AC2). It accepts either public identifier form.
func (service *WorkflowPolicyService) IssueGateSummary(ctx context.Context, issueID string) (domain.WorkContextGateSummary, error) {
	identifier, err := domain.ParseIssueIdentifier(issueID)
	if err != nil {
		return domain.WorkContextGateSummary{}, err
	}
	return service.repository.LoadIssueGateSummary(ctx, ports.IssueGateSummaryCommand{
		Identifier: identifier,
		Now:        service.clock.Now().UTC(),
	})
}

// GateDiagnosticEvaluation carries the result of a gate diagnostic evaluation.
type GateDiagnosticEvaluation struct {
	Evaluation     domain.GateEvaluation
	Requirements   []domain.PolicyRequirement
	SourcePolicies []domain.SourcePolicyRef
	SnapshotFound  bool
}

// EvaluateGatesInput is the application-level request for a gate diagnostic.
// It exists so presentation adapters can ask for one without importing
// internal/ports: a storage-contract change must not reach DTO code
// (ISSUE-203).
type EvaluateGatesInput struct {
	IssueID          string
	EnforcementPoint domain.EnforcementPoint
	AttemptID        *string
	ReviewTargetID   *string
}

func (service *WorkflowPolicyService) EvaluateGates(ctx context.Context, input EvaluateGatesInput) (GateDiagnosticEvaluation, error) {
	identifier, err := domain.ParseIssueIdentifier(input.IssueID)
	if err != nil {
		return GateDiagnosticEvaluation{}, err
	}
	command := ports.GateDiagnosticCommand{
		Identifier: identifier,
		Point:      input.EnforcementPoint,
		AttemptID:  input.AttemptID,
		TargetID:   input.ReviewTargetID,
	}
	diagnostic, err := service.repository.LoadGateDiagnostic(ctx, command)
	if err != nil {
		return GateDiagnosticEvaluation{}, err
	}

	evaluation, err := domain.EvaluateGate(input.EnforcementPoint, diagnostic.Requirements, diagnostic.Evidence)
	if err != nil {
		return GateDiagnosticEvaluation{}, err
	}

	return GateDiagnosticEvaluation{
		Evaluation:     domain.CloneGateEvaluation(evaluation),
		Requirements:   diagnostic.Requirements,
		SourcePolicies: diagnostic.SourcePolicies,
		SnapshotFound:  diagnostic.SnapshotFound,
	}, nil
}
