package domain

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
)

// See docs/02 §17 for the full workflow policy and gate evaluation contract
// this file, workflow_gate.go, and workflow_gate_fuzz_test.go implement.

const (
	// MaxPolicyRequirements bounds the requirement count on one policy.
	MaxPolicyRequirements = 50
	// MaxPolicyLabelsAll bounds the labels_all entry count on one selector.
	MaxPolicyLabelsAll = 20
	// MaxPolicyKeyRunes bounds a requirement key, evidence_key, or purpose.
	MaxPolicyKeyRunes = 128
)

// PolicyStatus identifies whether a workflow policy currently contributes
// requirements.
type PolicyStatus string

const (
	PolicyStatusActive   PolicyStatus = "active"
	PolicyStatusArchived PolicyStatus = "archived"
)

// Valid reports whether status is a known policy status.
func (status PolicyStatus) Valid() bool {
	switch status {
	case PolicyStatusActive, PolicyStatusArchived:
		return true
	default:
		return false
	}
}

// RequirementKind identifies the closed set of requirement payload shapes a
// policy requirement can carry.
type RequirementKind string

const (
	RequirementKindIssueFieldNonblank RequirementKind = "issue_field_nonblank"
	RequirementKindAttemptEvidence    RequirementKind = "attempt_evidence"
	RequirementKindReviewApproval     RequirementKind = "review_approval"
)

// Valid reports whether kind is one of the three supported requirement kinds.
func (kind RequirementKind) Valid() bool {
	switch kind {
	case RequirementKindIssueFieldNonblank, RequirementKindAttemptEvidence, RequirementKindReviewApproval:
		return true
	default:
		return false
	}
}

// appliesAt reports whether kind is evaluated at the given enforcement point.
// Applicability is fixed by kind (docs/02 §17.4); it is not independently
// configurable per policy or per requirement.
func (kind RequirementKind) appliesAt(point EnforcementPoint) bool {
	switch kind {
	case RequirementKindIssueFieldNonblank:
		return point == EnforcementPointClaimWork || point == EnforcementPointCompleteWorkToReview || point == EnforcementPointCompleteWorkToDone
	case RequirementKindAttemptEvidence:
		return point == EnforcementPointCompleteWorkToReview || point == EnforcementPointCompleteWorkToDone
	case RequirementKindReviewApproval:
		return point == EnforcementPointCompleteWorkToDone || point == EnforcementPointApproveReview
	default:
		return false
	}
}

// PolicySelector determines which executable issues a policy's requirements
// apply to. An empty IssueTypes matches every executable type (task, bug);
// epic is never a valid selector member since epics are never executable
// targets. Every LabelsAll value must be present on the issue
// (case-insensitive, matching label-name normalization, §10); an empty
// LabelsAll applies no label constraint. There is no labels_any, override,
// priority, or exclusion.
type PolicySelector struct {
	IssueTypes []Type
	LabelsAll  []string
}

// Matches reports whether the selector matches an issue of issueType
// carrying issueLabels (caller-spelling display names; matched
// case-insensitively via ASCII fold, consistent with label storage).
func (selector PolicySelector) Matches(issueType Type, issueLabels []string) bool {
	if issueType == TypeEpic {
		return false
	}
	if len(selector.IssueTypes) > 0 && !slices.Contains(selector.IssueTypes, issueType) {
		return false
	}
	if len(selector.LabelsAll) == 0 {
		return true
	}
	folded := foldIssueLabels(issueLabels)
	return selector.matchesFoldedLabels(folded)
}

func foldIssueLabels(issueLabels []string) map[string]struct{} {
	folded := make(map[string]struct{}, len(issueLabels))
	for _, label := range issueLabels {
		folded[asciiLower(strings.TrimSpace(label))] = struct{}{}
	}
	return folded
}

func (selector PolicySelector) matchesFoldedLabels(folded map[string]struct{}) bool {
	for _, required := range selector.LabelsAll {
		if _, ok := folded[asciiLower(strings.TrimSpace(required))]; !ok {
			return false
		}
	}
	return true
}

// PolicySelectorInput is caller-supplied selector input before validation.
type PolicySelectorInput struct {
	IssueTypes []Type
	LabelsAll  []string
}

// Validate validates and normalizes a selector: issue types must be
// executable (task or bug, never epic), with no duplicates; labels_all
// entries are validated, ASCII-folded for comparison, deduplicated by fold,
// and bounded at MaxPolicyLabelsAll.
func (input PolicySelectorInput) Validate() (PolicySelector, error) {
	types, err := CopyBounded("selector.issue_types", input.IssueTypes, len(executableTypes))
	if err != nil {
		return PolicySelector{}, err
	}
	seenTypes := make(map[Type]struct{}, len(types))
	for _, issueType := range types {
		if issueType == TypeEpic || !issueType.Valid() {
			return PolicySelector{}, validationError("selector.issue_types", "UNSUPPORTED_TYPE", "must be task or bug, never epic")
		}
		if _, exists := seenTypes[issueType]; exists {
			return PolicySelector{}, validationError("selector.issue_types", "DUPLICATE", "must not contain duplicate values")
		}
		seenTypes[issueType] = struct{}{}
	}

	rawLabels, err := CopyBounded("selector.labels_all", input.LabelsAll, MaxPolicyLabelsAll)
	if err != nil {
		return PolicySelector{}, err
	}
	labels := make([]string, 0, len(rawLabels))
	seenLabels := make(map[string]struct{}, len(rawLabels))
	for _, name := range rawLabels {
		display, folded, err := NormalizeLabelName(name)
		if err != nil {
			return PolicySelector{}, err
		}
		if _, exists := seenLabels[folded]; exists {
			return PolicySelector{}, validationError("selector.labels_all", "DUPLICATE", "must not contain duplicate names")
		}
		seenLabels[folded] = struct{}{}
		labels = append(labels, display)
	}
	sort.Strings(labels)

	return PolicySelector{IssueTypes: types, LabelsAll: labels}, nil
}

var executableTypes = []Type{TypeTask, TypeBug}

// PolicyRequirementInput is caller-supplied requirement input before
// validation and before a policy ID is assigned.
type PolicyRequirementInput struct {
	Key         string
	Kind        RequirementKind
	Field       string
	EvidenceKey string
	Purpose     string
	// AllowNotApplicable is attempt_evidence-only (ISSUE-171): when true, a
	// submitted evidence record for this requirement's evidence_key may use
	// result=not_applicable instead of satisfied. Defaults to false (not
	// accepted) for every other kind and when unset.
	AllowNotApplicable bool
}

// PolicyRequirement is one validated, policy-owned requirement. PolicyID is
// the owning policy's ULID, assigned when the requirement is persisted.
type PolicyRequirement struct {
	PolicyID           string
	Key                string
	Kind               RequirementKind
	Field              string
	EvidenceKey        string
	Purpose            string
	AllowNotApplicable bool
}

func (input PolicyRequirementInput) validate() (PolicyRequirement, error) {
	if err := ValidateText("key", input.Key, MaxPolicyKeyRunes); err != nil {
		return PolicyRequirement{}, err
	}
	key := strings.TrimSpace(input.Key)
	if key == "" {
		return PolicyRequirement{}, validationError("key", "REQUIRED", "must not be blank")
	}
	if !input.Kind.Valid() {
		return PolicyRequirement{}, invalidEnum("kind", string(input.Kind))
	}

	result := PolicyRequirement{Key: key, Kind: input.Kind}
	switch input.Kind {
	case RequirementKindIssueFieldNonblank:
		if input.Field != "acceptance_criteria" {
			return PolicyRequirement{}, validationError("field", "UNSUPPORTED_FIELD", "only 'acceptance_criteria' is supported")
		}
		if input.EvidenceKey != "" || input.Purpose != "" {
			return PolicyRequirement{}, validationError("kind", "UNEXPECTED_FIELD", "issue_field_nonblank must not set evidence_key or purpose")
		}
		if input.AllowNotApplicable {
			return PolicyRequirement{}, validationError("kind", "UNEXPECTED_FIELD", "issue_field_nonblank must not set allow_not_applicable")
		}
		result.Field = input.Field
	case RequirementKindAttemptEvidence:
		if input.Field != "" || input.Purpose != "" {
			return PolicyRequirement{}, validationError("kind", "UNEXPECTED_FIELD", "attempt_evidence must not set field or purpose")
		}
		if err := ValidateText("evidence_key", input.EvidenceKey, MaxPolicyKeyRunes); err != nil {
			return PolicyRequirement{}, err
		}
		evidenceKey := strings.TrimSpace(input.EvidenceKey)
		if evidenceKey == "" {
			return PolicyRequirement{}, validationError("evidence_key", "REQUIRED", "must not be blank")
		}
		result.EvidenceKey = evidenceKey
		result.AllowNotApplicable = input.AllowNotApplicable
	case RequirementKindReviewApproval:
		if input.Field != "" || input.EvidenceKey != "" {
			return PolicyRequirement{}, validationError("kind", "UNEXPECTED_FIELD", "review_approval must not set field or evidence_key")
		}
		if input.AllowNotApplicable {
			return PolicyRequirement{}, validationError("kind", "UNEXPECTED_FIELD", "review_approval must not set allow_not_applicable")
		}
		if err := ValidateText("purpose", input.Purpose, MaxPolicyKeyRunes); err != nil {
			return PolicyRequirement{}, err
		}
		purpose := strings.TrimSpace(input.Purpose)
		if purpose == "" {
			return PolicyRequirement{}, validationError("purpose", "REQUIRED", "must not be blank")
		}
		result.Purpose = purpose
	}
	return result, nil
}

// WorkflowPolicyInput is caller-supplied policy input before validation and
// before an ID is assigned.
type WorkflowPolicyInput struct {
	Selector     PolicySelectorInput
	Requirements []PolicyRequirementInput
}

// ValidatedWorkflowPolicyInput is a WorkflowPolicyInput that has passed
// Validate: a normalized selector plus policy-ID-less requirements, ready to
// be assigned an ID and persisted.
type ValidatedWorkflowPolicyInput struct {
	Selector     PolicySelector
	Requirements []PolicyRequirementInput
}

// Validate validates a policy's selector and every requirement, rejecting
// unsupported fields or kinds, duplicate keys, epic selectors, bad labels,
// invalid purposes, and limit violations with stable details. It does not
// assign a policy ID or requirement PolicyID: those are assigned by the
// caller (the persistence layer) once validation succeeds.
func (input WorkflowPolicyInput) Validate() (ValidatedWorkflowPolicyInput, error) {
	selector, err := input.Selector.Validate()
	if err != nil {
		return ValidatedWorkflowPolicyInput{}, err
	}
	requirements, err := CopyBounded("requirements", input.Requirements, MaxPolicyRequirements)
	if err != nil {
		return ValidatedWorkflowPolicyInput{}, err
	}
	seenKeys := make(map[string]struct{}, len(requirements))
	validated := make([]PolicyRequirementInput, 0, len(requirements))
	for _, requirement := range requirements {
		normalized, err := requirement.validate()
		if err != nil {
			return ValidatedWorkflowPolicyInput{}, err
		}
		if _, exists := seenKeys[normalized.Key]; exists {
			return ValidatedWorkflowPolicyInput{}, validationError("requirements", "DUPLICATE_KEY", "must not contain duplicate keys")
		}
		seenKeys[normalized.Key] = struct{}{}
		validated = append(validated, PolicyRequirementInput{
			Key: normalized.Key, Kind: normalized.Kind, Field: normalized.Field,
			EvidenceKey: normalized.EvidenceKey, Purpose: normalized.Purpose, AllowNotApplicable: normalized.AllowNotApplicable,
		})
	}
	return ValidatedWorkflowPolicyInput{Selector: selector, Requirements: validated}, nil
}

type canonicalWorkflowPolicySelector struct {
	IssueTypes []Type   `json:"issue_types"`
	LabelsAll  []string `json:"labels_all"`
}

type canonicalWorkflowPolicyRequirement struct {
	Key                string          `json:"key"`
	Kind               RequirementKind `json:"kind"`
	Field              string          `json:"field"`
	EvidenceKey        string          `json:"evidence_key"`
	Purpose            string          `json:"purpose"`
	AllowNotApplicable bool            `json:"allow_not_applicable"`
}

func canonicalWorkflowPolicyPayload(input ValidatedWorkflowPolicyInput) (canonicalWorkflowPolicySelector, []canonicalWorkflowPolicyRequirement) {
	issueTypes := input.Selector.IssueTypes
	if issueTypes == nil {
		issueTypes = []Type{}
	}
	labelsAll := input.Selector.LabelsAll
	if labelsAll == nil {
		labelsAll = []string{}
	}
	requirements := make([]canonicalWorkflowPolicyRequirement, len(input.Requirements))
	for i, req := range input.Requirements {
		requirements[i] = canonicalWorkflowPolicyRequirement{
			Key:                req.Key,
			Kind:               req.Kind,
			Field:              req.Field,
			EvidenceKey:        req.EvidenceKey,
			Purpose:            req.Purpose,
			AllowNotApplicable: req.AllowNotApplicable,
		}
	}
	return canonicalWorkflowPolicySelector{
		IssueTypes: issueTypes,
		LabelsAll:  labelsAll,
	}, requirements
}

// CanonicalCreateWorkflowPolicyRequest returns deterministic JSON for a
// validated policy creation request, used to derive its idempotency request hash.
func CanonicalCreateWorkflowPolicyRequest(input ValidatedWorkflowPolicyInput) ([]byte, error) {
	selector, requirements := canonicalWorkflowPolicyPayload(input)
	request := struct {
		Selector     canonicalWorkflowPolicySelector      `json:"selector"`
		Requirements []canonicalWorkflowPolicyRequirement `json:"requirements"`
	}{
		Selector:     selector,
		Requirements: requirements,
	}
	return json.Marshal(request)
}

// CanonicalUpdateWorkflowPolicyRequest returns deterministic JSON for a
// validated policy update request, used to derive its idempotency request hash.
func CanonicalUpdateWorkflowPolicyRequest(policyID string, expectedVersion int64, input ValidatedWorkflowPolicyInput) ([]byte, error) {
	selector, requirements := canonicalWorkflowPolicyPayload(input)
	request := struct {
		PolicyID        string                               `json:"policy_id"`
		ExpectedVersion int64                                `json:"expected_version"`
		Selector        canonicalWorkflowPolicySelector      `json:"selector"`
		Requirements    []canonicalWorkflowPolicyRequirement `json:"requirements"`
	}{
		PolicyID:        policyID,
		ExpectedVersion: expectedVersion,
		Selector:        selector,
		Requirements:    requirements,
	}
	return json.Marshal(request)
}

// CanonicalArchiveWorkflowPolicyRequest returns deterministic JSON for a
// policy archive request, used to derive its idempotency request hash.
func CanonicalArchiveWorkflowPolicyRequest(policyID string, expectedVersion int64) ([]byte, error) {
	request := struct {
		PolicyID        string `json:"policy_id"`
		ExpectedVersion int64  `json:"expected_version"`
	}{
		PolicyID:        policyID,
		ExpectedVersion: expectedVersion,
	}
	return json.Marshal(request)
}

// WorkflowPolicy is one persisted, ID-bearing policy: a matching selector
// plus its ordered, owned requirements.
type WorkflowPolicy struct {
	ID           string
	Selector     PolicySelector
	Status       PolicyStatus
	Version      int64
	Requirements []PolicyRequirement
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// CloneWorkflowPolicy returns a policy with no shared slice data.
func CloneWorkflowPolicy(policy WorkflowPolicy) WorkflowPolicy {
	policy.Selector.IssueTypes = slices.Clone(policy.Selector.IssueTypes)
	policy.Selector.LabelsAll = slices.Clone(policy.Selector.LabelsAll)
	policy.Requirements = slices.Clone(policy.Requirements)
	return policy
}

// MatchWorkflowPolicies computes the effective requirement set for an issue
// per docs/02 §17.3: every active policy whose selector matches contributes
// its requirements; the result is the union of all matching policies'
// requirements, ordered by policy ID then key, and deduplicated only when
// both policy ID and key are identical. It performs no storage reads;
// policies must already be materialized by the caller.
func MatchWorkflowPolicies(policies []WorkflowPolicy, issueType Type, issueLabels []string) []PolicyRequirement {
	if issueType == TypeEpic {
		return []PolicyRequirement{}
	}
	var folded map[string]struct{}
	foldedComputed := false
	matched := make([]PolicyRequirement, 0)
	for _, policy := range policies {
		if policy.Status != PolicyStatusActive {
			continue
		}
		if len(policy.Selector.IssueTypes) > 0 && !slices.Contains(policy.Selector.IssueTypes, issueType) {
			continue
		}
		if len(policy.Selector.LabelsAll) > 0 {
			if !foldedComputed {
				folded = foldIssueLabels(issueLabels)
				foldedComputed = true
			}
			if !policy.Selector.matchesFoldedLabels(folded) {
				continue
			}
		}
		matched = append(matched, policy.Requirements...)
	}
	slices.SortFunc(matched, func(a, b PolicyRequirement) int {
		if a.PolicyID != b.PolicyID {
			if a.PolicyID < b.PolicyID {
				return -1
			}
			return 1
		}
		if a.Key != b.Key {
			if a.Key < b.Key {
				return -1
			}
			return 1
		}
		return 0
	})
	deduped := matched[:0:0]
	for index, requirement := range matched {
		if index > 0 && requirement.PolicyID == matched[index-1].PolicyID && requirement.Key == matched[index-1].Key {
			continue
		}
		deduped = append(deduped, requirement)
	}
	return deduped
}

// WorkflowPolicyList is one deterministic, cursor-paginated policy page.
type WorkflowPolicyList struct {
	Items      []WorkflowPolicy
	NextCursor *string
	HasMore    bool
}

// CloneWorkflowPolicyList returns a page with no shared slice or pointer data.
func CloneWorkflowPolicyList(list WorkflowPolicyList) WorkflowPolicyList {
	items := list.Items
	list.Items = make([]WorkflowPolicy, len(items))
	for index, item := range items {
		list.Items[index] = CloneWorkflowPolicy(item)
	}
	list.NextCursor = copyOptionalString(list.NextCursor)
	return list
}

// MaxWorkflowPolicyListLimit is the maximum page size for ListWorkflowPolicies.
const MaxWorkflowPolicyListLimit = 100

// ListWorkflowPoliciesInput requests one deterministic paginated policy page,
// optionally filtered by status.
type ListWorkflowPoliciesInput struct {
	Status *PolicyStatus
	Limit  int
	Cursor string
}

// Validate validates and defensively copies a list request. Limit defaults
// to 50 and cannot exceed MaxWorkflowPolicyListLimit.
func (input ListWorkflowPoliciesInput) Validate() (ListWorkflowPoliciesInput, error) {
	if input.Status != nil && !input.Status.Valid() {
		return ListWorkflowPoliciesInput{}, invalidEnum("status", string(*input.Status))
	}
	if input.Limit < 0 || input.Limit > MaxWorkflowPolicyListLimit {
		return ListWorkflowPoliciesInput{}, validationError("limit", "OUT_OF_RANGE", "must be 0 (default) or between 1 and 100")
	}
	if err := ValidateText("cursor", input.Cursor, 4096); err != nil {
		return ListWorkflowPoliciesInput{}, err
	}
	limit := input.Limit
	if limit == 0 {
		limit = 50
	}
	var status *PolicyStatus
	if input.Status != nil {
		value := *input.Status
		status = &value
	}
	return ListWorkflowPoliciesInput{Status: status, Limit: limit, Cursor: input.Cursor}, nil
}
