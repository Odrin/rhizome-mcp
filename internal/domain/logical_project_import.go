package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"rhizome-mcp/internal/ids"
)

const (
	// CodeUnsupportedFormatVersion identifies unsupported logical project format or version.
	CodeUnsupportedFormatVersion = "UNSUPPORTED_FORMAT_VERSION"
	// CodeUnsupportedField identifies an unknown JSON object field in a v1 logical project document.
	CodeUnsupportedField = "UNSUPPORTED_FIELD"
	// MaxLogicalProjectImportBytes bounds the encoded document on both export and import.
	MaxLogicalProjectImportBytes = 10 << 20
	// MaxLogicalProjectJSONDepth is the maximum accepted JSON nesting depth.
	// The root container counts as depth 1.
	MaxLogicalProjectJSONDepth = 64
	// MaxSQLiteArtifactMetadataDepth is the actual nesting limit of the
	// modernc.org/sqlite json_valid function used by this repository.
	// The root container counts as depth 1.
	MaxSQLiteArtifactMetadataDepth = 1000
)

// LogicalProjectImportPlan is the parsed and validated logical project import plan.
type LogicalProjectImportPlan struct {
	Document       LogicalProjectDocument
	DryRun         LogicalProjectImportDryRun
	DestinationIDs LogicalProjectImportDestinationIDs
}

// LogicalProjectImportDestinationIDs maps every source (document-local) ID
// to the destination ID it will be persisted under, one map per entity
// type. It is built by the caller (application.ProjectService, using its
// own injected ID generator) before the import runs, rather than minted by
// the repository inside its write transaction -- see ISSUE-196: a
// generator constructed inside a retried DB.Write callback mints a
// different ID on every retry, and a real-clock generator ignores whatever
// clock the caller injected. An empty map for an entity type with a
// nonempty document.<Entities> is a caller error; the repository does not
// generate missing IDs.
type LogicalProjectImportDestinationIDs struct {
	IssueIDs       map[string]string
	LabelIDs       map[string]string
	RelationIDs    map[string]string
	CommentIDs     map[string]string
	DecisionIDs    map[string]string
	AttemptIDs     map[string]string
	AttemptNoteIDs map[string]string
	ArtifactIDs    map[string]string

	// Version 2 review entities; empty for a version 1 document.
	ReviewTargetIDs  map[string]string
	ReviewRequestIDs map[string]string
	ReviewOutcomeIDs map[string]string

	// ReservationIDs maps the extensions["reservations"] records; empty
	// when that namespace is absent.
	ReservationIDs map[string]string

	// Gates namespace records with their own identifiers (ISSUE-175);
	// empty when extensions["gates"] is absent. Snapshots are keyed by
	// their owning attempt/target and need no IDs of their own, and both
	// event tables use autoincrement rowids like issue_events.
	WorkflowPolicyIDs map[string]string
	GateEvidenceIDs   map[string]string
	ReviewApprovalIDs map[string]string
}

// NewLogicalProjectImportDestinationIDs builds one destination ID for every
// entity in document, using generate to mint each one, keyed by the
// entity's source (document-local) ID.
func NewLogicalProjectImportDestinationIDs(document LogicalProjectDocument, generate func() (string, error)) (LogicalProjectImportDestinationIDs, error) {
	issueIDs, err := logicalDestinationIDs(document.Issues, func(item LogicalIssue) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	labelIDs, err := logicalDestinationIDs(document.Labels, func(item LogicalLabel) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	relationIDs, err := logicalDestinationIDs(document.Relations, func(item LogicalRelation) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	commentIDs, err := logicalDestinationIDs(document.Comments, func(item LogicalComment) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	decisionIDs, err := logicalDestinationIDs(document.Decisions, func(item LogicalDecision) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	attemptIDs, err := logicalDestinationIDs(document.Attempts, func(item LogicalAttempt) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	attemptNoteIDs, err := logicalDestinationIDs(document.AttemptNotes, func(item LogicalAttemptNote) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	artifactIDs, err := logicalDestinationIDs(document.Artifacts, func(item LogicalArtifact) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	reviewTargetIDs, err := logicalDestinationIDs(document.ReviewTargets, func(item LogicalReviewTarget) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	reviewRequestIDs, err := logicalDestinationIDs(document.ReviewRequests, func(item LogicalReviewRequest) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	reviewOutcomeIDs := make(map[string]string, len(document.ReviewOutcomes))
	for _, outcome := range document.ReviewOutcomes {
		// Native resolutions share their attempt's identity. Historical
		// outcomes with an independent ID must remain independent.
		if outcome.ID == outcome.AttemptID {
			reviewOutcomeIDs[outcome.ID] = attemptIDs[outcome.AttemptID]
			continue
		}
		id, err := generate()
		if err != nil {
			return LogicalProjectImportDestinationIDs{}, err
		}
		reviewOutcomeIDs[outcome.ID] = id
	}
	// Reservations live in the extensions namespace rather than in a
	// top-level array, so they are decoded here instead of ranged over
	// directly. A malformed namespace is not diagnosed here -- parsing has
	// already validated it by the time a caller mints destination IDs from
	// a plan's document -- so a decode failure surfaces as the same error
	// the parse pass would have raised.
	reservations, err := document.DecodeReservationsExtension()
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	reservationIDs, err := logicalDestinationIDs(reservations, func(item LogicalReservation) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	gates, err := document.DecodeGatesExtension()
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	workflowPolicyIDs, err := logicalDestinationIDs(gates.Policies, func(item LogicalWorkflowPolicy) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	gateEvidenceIDs, err := logicalDestinationIDs(gates.Evidence, func(item LogicalGateEvidence) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	reviewApprovalIDs, err := logicalDestinationIDs(gates.ReviewApprovals, func(item LogicalReviewApproval) string { return item.ID }, generate)
	if err != nil {
		return LogicalProjectImportDestinationIDs{}, err
	}
	return LogicalProjectImportDestinationIDs{
		IssueIDs: issueIDs, LabelIDs: labelIDs, RelationIDs: relationIDs, CommentIDs: commentIDs,
		DecisionIDs: decisionIDs, AttemptIDs: attemptIDs, AttemptNoteIDs: attemptNoteIDs, ArtifactIDs: artifactIDs,
		ReviewTargetIDs: reviewTargetIDs, ReviewRequestIDs: reviewRequestIDs, ReviewOutcomeIDs: reviewOutcomeIDs,
		ReservationIDs:    reservationIDs,
		WorkflowPolicyIDs: workflowPolicyIDs, GateEvidenceIDs: gateEvidenceIDs, ReviewApprovalIDs: reviewApprovalIDs,
	}, nil
}

// logicalDestinationIDs mints one destination ID per item via generate,
// keyed by each item's source ID as extracted by id.
func logicalDestinationIDs[T any](items []T, id func(T) string, generate func() (string, error)) (map[string]string, error) {
	destIDs := make(map[string]string, len(items))
	for _, item := range items {
		destID, err := generate()
		if err != nil {
			return nil, err
		}
		destIDs[id(item)] = destID
	}
	return destIDs, nil
}

// LogicalProjectImportDryRun captures deterministic dry-run state for import validation.
type LogicalProjectImportDryRun struct {
	Counts    LogicalProjectImportCounts     `json:"counts"`
	Conflicts []LogicalProjectImportConflict `json:"conflicts"`
	Writes    LogicalProjectImportWrites     `json:"writes"`
}

// LogicalProjectImportApplyResult captures deterministic apply state for a logical import.
type LogicalProjectImportApplyResult struct {
	Counts        LogicalProjectImportCounts     `json:"counts"`
	Conflicts     []LogicalProjectImportConflict `json:"conflicts"`
	LatestEventID int64                          `json:"latest_event_id"`
}

// LogicalProjectImportCounts summarizes the import surface by entity type.
type LogicalProjectImportCounts struct {
	Project      int `json:"project"`
	Issues       int `json:"issues"`
	Labels       int `json:"labels"`
	IssueLabels  int `json:"issue_labels"`
	Relations    int `json:"relations"`
	Comments     int `json:"comments"`
	Decisions    int `json:"decisions"`
	Attempts     int `json:"attempts"`
	AttemptNotes int `json:"attempt_notes"`
	Artifacts    int `json:"artifacts"`
	Events       int `json:"events"`

	// Version 2 only; zero for a version 1 document.
	ReviewTargets  int `json:"review_targets"`
	ReviewRequests int `json:"review_requests"`
	ReviewOutcomes int `json:"review_outcomes"`
	ReviewEvents   int `json:"review_events"`

	// Reservations is the extensions["reservations"] namespace's record
	// count; zero for a version 1 document or a v2 document that carries
	// no reservations namespace.
	Reservations int `json:"reservations"`

	// Gates namespace record counts (extensions["gates"], ISSUE-175); all
	// zero for a version 1 document or a v2 document without the namespace.
	WorkflowPolicies          int `json:"workflow_policies"`
	WorkflowPolicyEvents      int `json:"workflow_policy_events"`
	AttemptGateSnapshots      int `json:"attempt_gate_snapshots"`
	ReviewTargetGateSnapshots int `json:"review_target_gate_snapshots"`
	GateEvidence              int `json:"gate_evidence"`
	GateEvidenceEvents        int `json:"gate_evidence_events"`
	ReviewApprovals           int `json:"review_approvals"`
}

// LogicalProjectImportConflict is one deterministic dry-run conflict.
type LogicalProjectImportConflict struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

// LogicalProjectImportWrites summarizes write-side effects for dry-run results.
type LogicalProjectImportWrites struct {
	Count int `json:"count"`
}

// ValidateLogicalProjectSize checks the UTF-8 document, not its transport envelope.
func ValidateLogicalProjectSize(field string, size int) error {
	if size > MaxLogicalProjectImportBytes {
		return NewError(
			CodeLimitExceeded,
			fmt.Sprintf("document exceeds the maximum size of %d bytes", MaxLogicalProjectImportBytes),
			false,
			Detail{Field: field, Code: "MAX_BYTES", Message: fmt.Sprintf("maximum %d", MaxLogicalProjectImportBytes)},
		)
	}
	return nil
}

// ParseLogicalProjectImportPlan validates a logical project document and returns a deterministic dry run.
func ParseLogicalProjectImportPlan(document []byte) (LogicalProjectImportPlan, error) {
	plan := LogicalProjectImportPlan{}
	if err := ValidateLogicalProjectSize("$.document", len(document)); err != nil {
		return plan, err
	}
	if len(bytes.TrimSpace(document)) == 0 {
		return plan, invalidArgumentPath("$.document", "EMPTY_DOCUMENT", "document is required")
	}
	if !utf8.Valid(document) {
		return plan, invalidArgumentPath("$.document", "INVALID_UTF8", "must contain valid UTF-8")
	}
	if err := validateLogicalProjectJSONBounds(document); err != nil {
		return plan, err
	}
	if err := validateLogicalProjectDocumentStructure(document); err != nil {
		return plan, err
	}
	var parsed LogicalProjectDocument
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&parsed); err != nil {
		return plan, decodeError(err, "$.document")
	}
	if err := validateLogicalProjectDocumentSemantics(&parsed); err != nil {
		return plan, err
	}
	// Safe to decode unchecked: the semantic pass above has already
	// decoded and fully validated the namespaces, so these cannot fail.
	reservations, err := parsed.DecodeReservationsExtension()
	if err != nil {
		return plan, err
	}
	gates, err := parsed.DecodeGatesExtension()
	if err != nil {
		return plan, err
	}
	plan.Document = parsed
	plan.DryRun = LogicalProjectImportDryRun{
		Counts: LogicalProjectImportCounts{
			Project:      1,
			Issues:       len(parsed.Issues),
			Labels:       len(parsed.Labels),
			IssueLabels:  len(parsed.IssueLabels),
			Relations:    len(parsed.Relations),
			Comments:     len(parsed.Comments),
			Decisions:    len(parsed.Decisions),
			Attempts:     len(parsed.Attempts),
			AttemptNotes: len(parsed.AttemptNotes),
			Artifacts:    len(parsed.Artifacts),
			Events:       len(parsed.Events),

			ReviewTargets:  len(parsed.ReviewTargets),
			ReviewRequests: len(parsed.ReviewRequests),
			ReviewOutcomes: len(parsed.ReviewOutcomes),
			ReviewEvents:   len(parsed.ReviewEvents),

			Reservations: len(reservations),

			WorkflowPolicies:          len(gates.Policies),
			WorkflowPolicyEvents:      len(gates.PolicyEvents),
			AttemptGateSnapshots:      len(gates.AttemptSnapshots),
			ReviewTargetGateSnapshots: len(gates.ReviewTargetSnapshots),
			GateEvidence:              len(gates.Evidence),
			GateEvidenceEvents:        len(gates.EvidenceEvents),
			ReviewApprovals:           len(gates.ReviewApprovals),
		},
		Conflicts: nil,
		Writes:    LogicalProjectImportWrites{Count: 0},
	}
	return plan, nil
}

// supportedLogicalProjectVersions lists every interchange format version
// this importer accepts. Each entry is the version's own top-level key
// table (validators plus which of those keys are required), selected
// before the full structural pass runs -- see peekLogicalProjectVersion.
// v1's table is frozen: it must never change. v2 = v1 plus the review
// workflow entities and a reserved "extensions" map, all optional (see
// docs/07 §7 for the compatibility policy this pins: an absent v2 array on
// import means empty, not unset; new sections within v2 are added here,
// coordinated across whichever epics need them, rather than any one of them
// silently redefining v2 or forcing a version bump). v3 retains the v2
// table and changes only the artifact-metadata wire representation. v4 adds
// durable review staleness and keeps the v3 artifact representation.
var supportedLogicalProjectVersions = map[int]func() (map[string]validatorFunc, []string){
	1: logicalProjectDocumentKeysV1,
	2: logicalProjectDocumentKeysV2,
	3: logicalProjectDocumentKeysV3,
	4: logicalProjectDocumentKeysV4,
}

type logicalJSONPathComponent struct {
	base    string
	key     string
	index   int
	isIndex bool
}

func appendLogicalJSONKey(path []logicalJSONPathComponent, key string) []logicalJSONPathComponent {
	return append(path, logicalJSONPathComponent{key: key})
}

func appendLogicalJSONArrayIndex(path []logicalJSONPathComponent, index int) []logicalJSONPathComponent {
	return append(path, logicalJSONPathComponent{index: index, isIndex: true})
}

func renderLogicalJSONPath(path []logicalJSONPathComponent) string {
	if len(path) == 0 {
		return "$"
	}
	var builder strings.Builder
	builder.WriteByte('$')
	for _, component := range path {
		if component.base != "" {
			builder.Reset()
			builder.WriteString(component.base)
		} else if component.isIndex {
			fmt.Fprintf(&builder, "[%d]", component.index)
		} else {
			builder.WriteByte('.')
			builder.WriteString(component.key)
		}
	}
	return builder.String()
}

// validateLogicalProjectJSONBounds performs the bounded syntax, duplicate-key,
// and nesting prepass before version peeking or decoding the complete document.
// It keeps path components and only renders a JSON path when an error occurs.
func validateLogicalProjectJSONBounds(document []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.UseNumber()
	if err := scanLogicalJSONValue(decoder, nil, 1); err != nil {
		return err
	}
	token, err := decoder.Token()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return decodeError(err, "$.document")
	}
	_ = token
	return invalidArgumentPath("$.document", "TRAILING_DATA", "contains trailing JSON data")
}

func scanLogicalJSONValue(decoder *json.Decoder, path []logicalJSONPathComponent, depth int) error {
	token, err := decoder.Token()
	if err != nil {
		pathText := renderLogicalJSONPath(path)
		return decodeError(err, pathText)
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return nil
	}
	switch delim {
	case '{':
		if depth > MaxLogicalProjectJSONDepth {
			return invalidArgumentPath("$.document", "MAX_DEPTH", "JSON nesting exceeds the maximum depth")
		}
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return decodeError(err, renderLogicalJSONPath(path))
			}
			key, ok := keyToken.(string)
			if !ok {
				return invalidArgumentPath(renderLogicalJSONPath(path), "INVALID_JSON_TYPE", "expected an object key")
			}
			if _, exists := seen[key]; exists {
				duplicatePath := appendLogicalJSONKey(path, key)
				return invalidArgumentPath(renderLogicalJSONPath(duplicatePath), "DUPLICATE_KEY", "duplicate JSON object key")
			}
			seen[key] = struct{}{}
			childPath := appendLogicalJSONKey(path, key)
			if err := scanLogicalJSONValue(decoder, childPath, depth+1); err != nil {
				return err
			}
		}
		if _, err := decoder.Token(); err != nil {
			return decodeError(err, renderLogicalJSONPath(path))
		}
	case '[':
		if depth > MaxLogicalProjectJSONDepth {
			return invalidArgumentPath("$.document", "MAX_DEPTH", "JSON nesting exceeds the maximum depth")
		}
		index := 0
		for decoder.More() {
			childPath := appendLogicalJSONArrayIndex(path, index)
			if err := scanLogicalJSONValue(decoder, childPath, depth+1); err != nil {
				return err
			}
			index++
		}
		if _, err := decoder.Token(); err != nil {
			return decodeError(err, renderLogicalJSONPath(path))
		}
	default:
		return invalidArgumentPath(renderLogicalJSONPath(path), "INVALID_JSON_TYPE", "unexpected JSON delimiter")
	}
	return nil
}

func logicalProjectDocumentKeysV1() (map[string]validatorFunc, []string) {
	validators := map[string]validatorFunc{
		"format":        validateAnyJSONValue,
		"version":       validateAnyJSONValue,
		"exported_at":   validateAnyJSONValue,
		"project":       validateLogicalProjectProjectObject,
		"issues":        validateLogicalIssueArray,
		"labels":        validateLogicalLabelArray,
		"issue_labels":  validateLogicalIssueLabelArray,
		"relations":     validateLogicalRelationArray,
		"comments":      validateLogicalCommentArray,
		"decisions":     validateLogicalDecisionArray,
		"attempts":      validateLogicalAttemptArray,
		"attempt_notes": validateLogicalAttemptNoteArray,
		"artifacts":     validateLogicalArtifactArray,
		"events":        validateLogicalEventArray,
	}
	required := []string{"format", "version", "exported_at", "project", "issues", "labels", "issue_labels", "relations", "comments", "decisions", "attempts", "attempt_notes", "artifacts", "events"}
	return validators, required
}

func logicalProjectDocumentKeysV2() (map[string]validatorFunc, []string) {
	validators, required := logicalProjectDocumentKeysV1()
	// v2 events carry the unified event log's "source" tag. v1's frozen
	// validator keeps rejecting that key, so a v1 document cannot smuggle
	// one in -- the per-version table is exactly the mechanism for this.
	validators["events"] = validateLogicalEventArrayV2
	// v2 issue records carry the source issue version (ISSUE-230). Same
	// mechanism, same reason: v1's frozen validator keeps rejecting the key.
	validators["issues"] = validateLogicalIssueArrayV2
	validators["review_targets"] = validateLogicalReviewTargetArray
	validators["review_requests"] = validateLogicalReviewRequestArray
	validators["review_outcomes"] = validateLogicalReviewOutcomeArray
	validators["review_events"] = validateLogicalReviewEventArray
	validators["extensions"] = validateLogicalExtensionsObject
	// Deliberately not added to required: every v2 addition is optional: an
	// absent key means empty/no extensions, not a malformed document.
	return validators, required
}

func logicalProjectDocumentKeysV3() (map[string]validatorFunc, []string) {
	validators, required := logicalProjectDocumentKeysV2()
	validators["artifacts"] = validateLogicalArtifactArrayV3
	return validators, required
}

func logicalProjectDocumentKeysV4() (map[string]validatorFunc, []string) {
	validators, required := logicalProjectDocumentKeysV3()
	validators["review_requests"] = validateLogicalReviewRequestArrayV4
	return validators, required
}

// peekLogicalProjectVersion extracts just the top-level "version" field
// from an otherwise-unvalidated document, so the full structural pass can
// select the right key table before it starts. This intentionally
// tolerates unknown top-level fields and a missing/malformed everything
// else at this stage -- the structural pass that follows still validates
// them properly; a genuinely malformed document surfaces the same error
// either way, just from whichever pass reaches it first.
func peekLogicalProjectVersion(document []byte) (int, error) {
	var header struct {
		Version *json.Number `json:"version"`
	}
	// Decode, not Unmarshal: Decode reads exactly one JSON value and leaves
	// whatever follows it alone, whereas Unmarshal rejects trailing data
	// itself. Using Unmarshal here made the structural pass's precise
	// TRAILING_DATA error unreachable, degrading it to a generic
	// malformed-JSON error from this peek.
	if err := json.NewDecoder(bytes.NewReader(document)).Decode(&header); err != nil {
		return 0, decodeError(err, "$")
	}
	if header.Version == nil {
		return 0, invalidArgumentPath("$.version", "REQUIRED", "is required")
	}
	version, err := header.Version.Int64()
	if err != nil {
		return 0, unsupportedFormatVersionError("$.version")
	}
	if _, supported := supportedLogicalProjectVersions[int(version)]; !supported {
		return 0, unsupportedFormatVersionError("$.version")
	}
	return int(version), nil
}

func validateLogicalProjectDocumentStructure(document []byte) error {
	version, err := peekLogicalProjectVersion(document)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.UseNumber()
	if err := validateTopLevelLogicalProjectDocument(decoder, version); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != nil {
		if err == io.EOF {
			return nil
		}
		return decodeError(err, "$.document")
	}
	return invalidArgumentPath("$.document", "TRAILING_DATA", "contains trailing JSON data")
}

func validateTopLevelLogicalProjectDocument(decoder *json.Decoder, version int) error {
	keys := supportedLogicalProjectVersions[version]
	validators, required := keys()
	return validateObject(decoder, "$", validators, required)
}

func validateLogicalProjectProjectObject(decoder *json.Decoder, path string) error {
	return validateObject(decoder, path, map[string]validatorFunc{
		"id":           validateAnyJSONValue,
		"name":         validateAnyJSONValue,
		"instructions": validateAnyJSONValue,
		"created_at":   validateAnyJSONValue,
		"updated_at":   validateAnyJSONValue,
	}, []string{"id", "name", "instructions", "created_at", "updated_at"})
}

func validateLogicalIssueArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":                    validateAnyJSONValue,
			"type":                  validateAnyJSONValue,
			"title":                 validateAnyJSONValue,
			"description":           validateAnyJSONValue,
			"acceptance_criteria":   validateAnyJSONValue,
			"status":                validateAnyJSONValue,
			"priority":              validateAnyJSONValue,
			"parent_id":             validateAnyJSONValue,
			"blocked_reason":        validateAnyJSONValue,
			"created_by_session_id": validateAnyJSONValue,
			"created_at":            validateAnyJSONValue,
			"updated_at":            validateAnyJSONValue,
			"closed_at":             validateAnyJSONValue,
		}, []string{"id", "type", "title", "description", "acceptance_criteria", "status", "priority", "parent_id", "blocked_reason", "created_by_session_id", "created_at", "updated_at", "closed_at"})
	})
}

func validateLogicalIssueArrayV2(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":                    validateAnyJSONValue,
			"type":                  validateAnyJSONValue,
			"title":                 validateAnyJSONValue,
			"description":           validateAnyJSONValue,
			"acceptance_criteria":   validateAnyJSONValue,
			"status":                validateAnyJSONValue,
			"priority":              validateAnyJSONValue,
			"parent_id":             validateAnyJSONValue,
			"blocked_reason":        validateAnyJSONValue,
			"created_by_session_id": validateAnyJSONValue,
			"created_at":            validateAnyJSONValue,
			"updated_at":            validateAnyJSONValue,
			"closed_at":             validateAnyJSONValue,
			"version":               validateAnyJSONValue,
		}, []string{"id", "type", "title", "description", "acceptance_criteria", "status", "priority", "parent_id", "blocked_reason", "created_by_session_id", "created_at", "updated_at", "closed_at"})
	})
}

func validateLogicalLabelArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":          validateAnyJSONValue,
			"name":        validateAnyJSONValue,
			"description": validateAnyJSONValue,
			"created_at":  validateAnyJSONValue,
		}, []string{"id", "name", "description", "created_at"})
	})
}

func validateLogicalIssueLabelArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"issue_id": validateAnyJSONValue,
			"label_id": validateAnyJSONValue,
		}, []string{"issue_id", "label_id"})
	})
}

func validateLogicalRelationArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":                    validateAnyJSONValue,
			"source_issue_id":       validateAnyJSONValue,
			"target_issue_id":       validateAnyJSONValue,
			"type":                  validateAnyJSONValue,
			"created_by_session_id": validateAnyJSONValue,
			"created_at":            validateAnyJSONValue,
		}, []string{"id", "source_issue_id", "target_issue_id", "type", "created_by_session_id", "created_at"})
	})
}

func validateLogicalCommentArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":                    validateAnyJSONValue,
			"issue_id":              validateAnyJSONValue,
			"content":               validateAnyJSONValue,
			"created_by_session_id": validateAnyJSONValue,
			"author_label":          validateAnyJSONValue,
			"created_at":            validateAnyJSONValue,
			"edited_at":             validateAnyJSONValue,
		}, []string{"id", "issue_id", "content", "created_by_session_id", "author_label", "created_at", "edited_at"})
	})
}

func validateLogicalDecisionArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":                    validateAnyJSONValue,
			"issue_id":              validateAnyJSONValue,
			"title":                 validateAnyJSONValue,
			"summary":               validateAnyJSONValue,
			"content":               validateAnyJSONValue,
			"status":                validateAnyJSONValue,
			"supersedes_id":         validateAnyJSONValue,
			"created_by_session_id": validateAnyJSONValue,
			"created_at":            validateAnyJSONValue,
		}, []string{"id", "issue_id", "title", "summary", "content", "status", "supersedes_id", "created_by_session_id", "created_at"})
	})
}

func validateLogicalAttemptArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":                        validateAnyJSONValue,
			"issue_id":                  validateAnyJSONValue,
			"session_id":                validateAnyJSONValue,
			"agent_label":               validateAnyJSONValue,
			"kind":                      validateAnyJSONValue,
			"status":                    validateAnyJSONValue,
			"issue_version_at_start":    validateAnyJSONValue,
			"context_event_id_at_start": validateAnyJSONValue,
			"lease_expires_at":          validateAnyJSONValue,
			"started_at":                validateAnyJSONValue,
			"last_heartbeat_at":         validateAnyJSONValue,
			"finished_at":               validateAnyJSONValue,
			"result_summary":            validateAnyJSONValue,
			"next_steps": func(decoder *json.Decoder, fieldPath string) error {
				return validateLogicalNonblankStringArray(decoder, fieldPath, MaxAttemptNoteNextStepRunes)
			},
			"verification": func(decoder *json.Decoder, fieldPath string) error {
				return validateLogicalNonblankStringArray(decoder, fieldPath, MaxVerificationRunes)
			},
			"failure_reason_code":      validateAnyJSONValue,
			"interruption_reason_code": validateAnyJSONValue,
			"reason_details":           validateAnyJSONValue,
		}, []string{"id", "issue_id", "session_id", "agent_label", "kind", "status", "issue_version_at_start", "context_event_id_at_start", "lease_expires_at", "started_at", "last_heartbeat_at", "finished_at", "result_summary", "next_steps", "verification", "failure_reason_code", "interruption_reason_code", "reason_details"})
	})
}

func validateLogicalAttemptNoteArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":         validateAnyJSONValue,
			"attempt_id": validateAnyJSONValue,
			"kind":       validateAnyJSONValue,
			"content":    validateAnyJSONValue,
			"next_steps": func(decoder *json.Decoder, fieldPath string) error {
				return validateLogicalNonblankStringArray(decoder, fieldPath, MaxAttemptNoteNextStepRunes)
			},
			"important":  validateAnyJSONValue,
			"created_at": validateAnyJSONValue,
		}, []string{"id", "attempt_id", "kind", "content", "next_steps", "important", "created_at"})
	})
}

func validateLogicalArtifactArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":         validateAnyJSONValue,
			"issue_id":   validateAnyJSONValue,
			"attempt_id": validateAnyJSONValue,
			"type":       validateAnyJSONValue,
			"uri":        validateAnyJSONValue,
			"title":      validateAnyJSONValue,
			"metadata":   validateAnyJSONValue,
			"created_at": validateAnyJSONValue,
		}, []string{"id", "issue_id", "attempt_id", "type", "uri", "title", "metadata", "created_at"})
	})
}

func validateLogicalArtifactArrayV3(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":         validateAnyJSONValue,
			"issue_id":   validateAnyJSONValue,
			"attempt_id": validateAnyJSONValue,
			"type":       validateAnyJSONValue,
			"uri":        validateAnyJSONValue,
			"title":      validateAnyJSONValue,
			"metadata":   validateLogicalV3ArtifactMetadata,
			"created_at": validateAnyJSONValue,
		}, []string{"id", "issue_id", "attempt_id", "type", "uri", "title", "metadata", "created_at"})
	})
}

func validateLogicalV3ArtifactMetadata(decoder *json.Decoder, path string) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, path)
	}
	switch token.(type) {
	case nil, string:
		return nil
	default:
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "v3 artifact metadata must be a JSON string or null")
	}
}

func validateLogicalEventArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"source_id":  validateAnyJSONValue,
			"issue_id":   validateAnyJSONValue,
			"event_type": validateAnyJSONValue,
			"session_id": validateAnyJSONValue,
			"attempt_id": validateAnyJSONValue,
			"payload":    validateAnyJSONValue,
			"created_at": validateAnyJSONValue,
		}, []string{"source_id", "issue_id", "event_type", "session_id", "attempt_id", "payload", "created_at"})
	})
}

// validateLogicalEventArrayV2 is validateLogicalEventArray plus the optional
// "source" key. Optional rather than required, matching every other v2
// addition: an absent source means "issue", not a malformed document, so a
// hand-built v2 document need not tag events it has no opinion about.
func validateLogicalEventArrayV2(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"source_id":  validateAnyJSONValue,
			"issue_id":   validateAnyJSONValue,
			"event_type": validateAnyJSONValue,
			"session_id": validateAnyJSONValue,
			"attempt_id": validateAnyJSONValue,
			"payload":    validateAnyJSONValue,
			"created_at": validateAnyJSONValue,
			"source":     validateAnyJSONValue,
		}, []string{"source_id", "issue_id", "event_type", "session_id", "attempt_id", "payload", "created_at"})
	})
}

func validateLogicalReviewTargetArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":              validateAnyJSONValue,
			"issue_id":        validateAnyJSONValue,
			"issue_version":   validateAnyJSONValue,
			"latest_event_id": validateAnyJSONValue,
			"artifact_ids":    validateAnyJSONValue,
			// Optional (ISSUE-175): absent means the [implementation]
			// compatibility default, so pre-gates v2 documents stay valid.
			"purposes":   validateAnyJSONValue,
			"created_at": validateAnyJSONValue,
		}, []string{"id", "issue_id", "issue_version", "latest_event_id", "artifact_ids", "created_at"})
	})
}

func validateLogicalReviewRequestArray(decoder *json.Decoder, path string) error {
	return validateLogicalReviewRequestArrayWithStaleness(decoder, path, false)
}

func validateLogicalReviewRequestArrayV4(decoder *json.Decoder, path string) error {
	return validateLogicalReviewRequestArrayWithStaleness(decoder, path, true)
}

func validateLogicalReviewRequestArrayWithStaleness(decoder *json.Decoder, path string, allowStaleness bool) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		validators := map[string]validatorFunc{
			"id":                   validateAnyJSONValue,
			"target_id":            validateAnyJSONValue,
			"issue_id":             validateAnyJSONValue,
			"target_issue_version": validateAnyJSONValue,
			"target_event_id":      validateAnyJSONValue,
			"artifact_ids":         validateAnyJSONValue,
			// Optional (ISSUE-175): absent means the [implementation]
			// compatibility default, so pre-gates v2 documents stay valid.
			"purposes":      validateAnyJSONValue,
			"status":        validateAnyJSONValue,
			"supersedes_id": validateAnyJSONValue,
			"created_at":    validateAnyJSONValue,
			"resolved_at":   validateAnyJSONValue,
		}
		if allowStaleness {
			validators["known_stale"] = validateLogicalBoolean
			validators["approval_stale"] = validateLogicalBoolean
		}
		return validateObject(decoder, indexPath, validators, []string{"id", "target_id", "issue_id", "target_issue_version", "target_event_id", "artifact_ids", "status", "supersedes_id", "created_at", "resolved_at"})
	})
}

func validateLogicalBoolean(decoder *json.Decoder, path string) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, path)
	}
	if _, ok := token.(bool); !ok {
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "expected a boolean")
	}
	return nil
}

func validateLogicalReviewOutcomeArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"id":         validateAnyJSONValue,
			"request_id": validateAnyJSONValue,
			"attempt_id": validateAnyJSONValue,
			"outcome":    validateAnyJSONValue,
			"reason":     validateAnyJSONValue,
			"created_at": validateAnyJSONValue,
		}, []string{"id", "request_id", "attempt_id", "outcome", "reason", "created_at"})
	})
}

func validateLogicalReviewEventArray(decoder *json.Decoder, path string) error {
	return validateArray(decoder, path, func(decoder *json.Decoder, indexPath string) error {
		return validateObject(decoder, indexPath, map[string]validatorFunc{
			"source_id":  validateAnyJSONValue,
			"request_id": validateAnyJSONValue,
			"target_id":  validateAnyJSONValue,
			"attempt_id": validateAnyJSONValue,
			"event_type": validateAnyJSONValue,
			"payload":    validateAnyJSONValue,
			"created_at": validateAnyJSONValue,
		}, []string{"source_id", "request_id", "target_id", "attempt_id", "event_type", "payload", "created_at"})
	})
}

// validateLogicalExtensionsObject validates the reserved top-level
// "extensions" map (version 2): it must be a JSON object, but its
// namespaced values are intentionally not shape-checked here -- each
// namespace (gates, reservations, ...) owns and validates its own value
// shape; this only pins that "extensions" itself is an object, not an
// array or scalar.
func validateLogicalExtensionsObject(decoder *json.Decoder, path string) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, path)
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "expected an object")
	}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return decodeError(err, path)
		}
		key, ok := keyToken.(string)
		if !ok {
			return invalidArgumentPath(path, "INVALID_JSON_TYPE", "expected an object key")
		}
		if err := validateAnyJSONValue(decoder, joinPath(path, key)); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return decodeError(err, path)
	}
	return nil
}

type validatorFunc func(*json.Decoder, string) error

func validateObject(decoder *json.Decoder, path string, validators map[string]validatorFunc, required []string) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, path)
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "expected an object")
	}
	seen := make(map[string]struct{}, len(validators))
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return decodeError(err, path)
		}
		key, ok := token.(string)
		if !ok {
			return invalidArgumentPath(path, "INVALID_JSON_TYPE", "expected an object key")
		}
		if _, exists := seen[key]; exists {
			return invalidArgumentPath(joinPath(path, key), "DUPLICATE_KEY", "duplicate JSON object key")
		}
		seen[key] = struct{}{}
		validator, found := validators[key]
		if !found {
			return unsupportedFieldError(joinPath(path, key))
		}
		if err := validator(decoder, joinPath(path, key)); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return decodeError(err, path)
	}
	for _, key := range required {
		if _, exists := seen[key]; !exists {
			return invalidArgumentPath(joinPath(path, key), "REQUIRED", "is required")
		}
	}
	return nil
}

func validateArray(decoder *json.Decoder, path string, itemValidator func(*json.Decoder, string) error) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, path)
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '[' {
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "expected an array")
	}
	index := 0
	for decoder.More() {
		itemPath := fmt.Sprintf("%s[%d]", path, index)
		if err := itemValidator(decoder, itemPath); err != nil {
			return err
		}
		index++
	}
	if _, err := decoder.Token(); err != nil {
		return decodeError(err, path)
	}
	return nil
}

func validateLogicalNonblankStringArray(decoder *json.Decoder, path string, maxRunes int) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, path)
	}
	if token == nil {
		return nil
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '[' {
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "expected an array")
	}
	index := 0
	for decoder.More() {
		itemPath := fmt.Sprintf("%s[%d]", path, index)
		itemToken, err := decoder.Token()
		if err != nil {
			return decodeError(err, itemPath)
		}
		switch value := itemToken.(type) {
		case string:
			if strings.TrimSpace(value) == "" {
				return invalidArgumentPath(itemPath, "REQUIRED", "items must be nonblank")
			}
			if err := ValidateText(itemPath, value, maxRunes); err != nil {
				return err
			}
		case nil:
			return invalidArgumentPath(itemPath, "REQUIRED", "items must be nonblank")
		default:
			return invalidArgumentPath(itemPath, "INVALID_JSON_TYPE", "must be a string")
		}
		index++
	}
	if _, err := decoder.Token(); err != nil {
		return decodeError(err, path)
	}
	return nil
}

func validateAnyJSONValue(decoder *json.Decoder, path string) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, path)
	}
	switch value := token.(type) {
	case json.Delim:
		if value == '{' {
			return validateArbitraryObject(decoder, path)
		}
		if value == '[' {
			return validateArbitraryArray(decoder, path)
		}
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "unexpected JSON delimiter")
	case string, bool, json.Number, nil:
		return nil
	default:
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "unexpected JSON value")
	}
}

func validateAnyJSONValuePath(decoder *json.Decoder, path []logicalJSONPathComponent) error {
	token, err := decoder.Token()
	if err != nil {
		return decodeError(err, renderLogicalJSONPath(path))
	}
	switch value := token.(type) {
	case json.Delim:
		if value == '{' {
			return validateArbitraryObjectPath(decoder, path)
		}
		if value == '[' {
			return validateArbitraryArrayPath(decoder, path)
		}
		return invalidArgumentPath(renderLogicalJSONPath(path), "INVALID_JSON_TYPE", "unexpected JSON delimiter")
	case string, bool, json.Number, nil:
		return nil
	default:
		return invalidArgumentPath(renderLogicalJSONPath(path), "INVALID_JSON_TYPE", "unexpected JSON value")
	}
}

func validateArbitraryObject(decoder *json.Decoder, path string) error {
	root := []logicalJSONPathComponent{{base: path}}
	return validateArbitraryObjectPath(decoder, root)
}

func validateArbitraryObjectPath(decoder *json.Decoder, path []logicalJSONPathComponent) error {
	seen := make(map[string]struct{})
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return decodeError(err, renderLogicalJSONPath(path))
		}
		key, ok := token.(string)
		if !ok {
			return invalidArgumentPath(renderLogicalJSONPath(path), "INVALID_JSON_TYPE", "expected an object key")
		}
		if _, exists := seen[key]; exists {
			duplicatePath := appendLogicalJSONKey(path, key)
			return invalidArgumentPath(renderLogicalJSONPath(duplicatePath), "DUPLICATE_KEY", "duplicate JSON object key")
		}
		seen[key] = struct{}{}
		childPath := appendLogicalJSONKey(path, key)
		if err := validateAnyJSONValuePath(decoder, childPath); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return decodeError(err, renderLogicalJSONPath(path))
	}
	return nil
}

func validateArbitraryArray(decoder *json.Decoder, path string) error {
	root := []logicalJSONPathComponent{{base: path}}
	return validateArbitraryArrayPath(decoder, root)
}

func validateArbitraryArrayPath(decoder *json.Decoder, path []logicalJSONPathComponent) error {
	index := 0
	for decoder.More() {
		childPath := appendLogicalJSONArrayIndex(path, index)
		if err := validateAnyJSONValuePath(decoder, childPath); err != nil {
			return err
		}
		index++
	}
	if _, err := decoder.Token(); err != nil {
		return decodeError(err, renderLogicalJSONPath(path))
	}
	return nil
}

func validateLogicalProjectDocumentSemantics(document *LogicalProjectDocument) error {
	if document.Format != "rhizome-logical-project" {
		return unsupportedFormatVersionError("$.format")
	}
	if _, supported := supportedLogicalProjectVersions[document.Version]; !supported {
		return unsupportedFormatVersionError("$.version")
	}
	if err := requireNonEmptyString("$.exported_at", document.ExportedAt); err != nil {
		return err
	}
	if err := validateUTCTimestamp("$.exported_at", document.ExportedAt); err != nil {
		return err
	}
	if err := requireNonEmptyString("$.project.id", document.Project.ID); err != nil {
		return err
	}
	if err := validateCanonicalULID("$.project.id", document.Project.ID); err != nil {
		return err
	}
	if err := validateUTCTimestamp("$.project.created_at", document.Project.CreatedAt); err != nil {
		return err
	}
	if err := validateUTCTimestamp("$.project.updated_at", document.Project.UpdatedAt); err != nil {
		return err
	}
	if document.Project.Name != nil {
		if err := ValidateText("$.project.name", *document.Project.Name, -1); err != nil {
			return err
		}
	}
	if document.Project.Instructions != nil {
		if err := ValidateText("$.project.instructions", *document.Project.Instructions, -1); err != nil {
			return err
		}
	}

	seenIDs := make(map[string]string)
	issueIDs := make(map[string]struct{})
	issueTypes := make(map[string]string)
	issueVersions := make(map[string]int64)
	labelIDs := make(map[string]struct{})
	relationIDs := make(map[string]struct{})
	commentIDs := make(map[string]struct{})
	decisionIDs := make(map[string]struct{})
	attemptIDs := make(map[string]struct{})
	attemptIssueIDs := make(map[string]string)
	completedReviewIssues := make(map[string]string)
	attemptNoteIDs := make(map[string]struct{})
	artifactIDs := make(map[string]struct{})
	artifactIssueIDs := make(map[string]string)
	for index, issue := range document.Issues {
		path := fmt.Sprintf("$.issues[%d]", index)
		if err := requireNonEmptyString(path+".id", issue.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", issue.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[issue.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[issue.ID] = "issue"
		issueIDs[issue.ID] = struct{}{}
		issueTypes[issue.ID] = issue.Type
		if err := requireNonEmptyString(path+".type", issue.Type); err != nil {
			return err
		}
		if _, err := ParseType(issue.Type); err != nil {
			return invalidArgumentPath(path+".type", "INVALID_ENUM", err.Error())
		}
		if err := requireNonEmptyString(path+".title", issue.Title); err != nil {
			return err
		}
		if err := ValidateText(path+".title", issue.Title, MaxTitleRunes); err != nil {
			return err
		}
		if issue.Description != nil {
			if err := ValidateText(path+".description", *issue.Description, MaxDescriptionRunes); err != nil {
				return err
			}
		}
		if issue.AcceptanceCriteria != nil {
			if err := ValidateText(path+".acceptance_criteria", *issue.AcceptanceCriteria, MaxAcceptanceCriteriaRunes); err != nil {
				return err
			}
		}
		if err := requireNonEmptyString(path+".status", issue.Status); err != nil {
			return err
		}
		if _, err := ParseStatus(issue.Status); err != nil {
			return invalidArgumentPath(path+".status", "INVALID_ENUM", err.Error())
		}
		if err := requireNonEmptyString(path+".priority", issue.Priority); err != nil {
			return err
		}
		if _, err := ParsePriority(issue.Priority); err != nil {
			return invalidArgumentPath(path+".priority", "INVALID_ENUM", err.Error())
		}
		if err := validateUTCTimestamp(path+".created_at", issue.CreatedAt); err != nil {
			return err
		}
		if err := validateUTCTimestamp(path+".updated_at", issue.UpdatedAt); err != nil {
			return err
		}
		if issue.ParentID != nil {
			if err := validateNullableCanonicalULID(path+".parent_id", *issue.ParentID); err != nil {
				return err
			}
		}
		if issue.Status == "blocked" && (issue.BlockedReason == nil || strings.TrimSpace(*issue.BlockedReason) == "") {
			return invalidArgumentPath(path+".blocked_reason", "REQUIRED", "required when status is blocked")
		}
		if issue.BlockedReason != nil {
			if err := ValidateText(path+".blocked_reason", *issue.BlockedReason, -1); err != nil {
				return err
			}
		}
		if issue.Type == "epic" && issue.ParentID != nil {
			return invalidArgumentPath(path+".parent_id", "INVALID_PARENT", "epics cannot have a parent")
		}
		if issue.CreatedBySessionID != nil {
			return unsupportedSessionReferenceError(path + ".created_by_session_id")
		}
		if issue.ClosedAt != nil {
			if err := validateNullableUTCTimestamp(path+".closed_at", *issue.ClosedAt); err != nil {
				return err
			}
		}
		if issue.Version != nil {
			// Version 1 has no issue version and the structural pass already
			// rejects the key there; this guards a document assembled
			// in-process rather than parsed, exactly like the event source
			// check below.
			if document.Version < 2 {
				return invalidArgumentPath(path+".version", "UNSUPPORTED_FIELD", "issue version requires version 2")
			}
			if *issue.Version < 1 {
				return invalidArgumentPath(path+".version", "INVALID", "must be >= 1")
			}
			issueVersions[issue.ID] = *issue.Version
		}
	}

	for index, issue := range document.Issues {
		path := fmt.Sprintf("$.issues[%d]", index)
		if issue.ParentID != nil {
			if issue.Type == "epic" {
				return invalidArgumentPath(path+".parent_id", "INVALID_PARENT", "epics cannot have a parent")
			}
			if issue.Type != "task" && issue.Type != "bug" {
				return invalidArgumentPath(path+".parent_id", "INVALID_PARENT", "issues with a parent must be task or bug")
			}
			parentID := *issue.ParentID
			if err := validateNullableCanonicalULID(path+".parent_id", parentID); err != nil {
				return err
			}
			if err := validateReference(path+".parent_id", parentID, issueIDs, "issue"); err != nil {
				return err
			}
			parentType := issueTypes[parentID]
			if parentType != "epic" {
				return invalidArgumentPath(path+".parent_id", "INVALID_PARENT", "parent issue must be an epic")
			}
		}
	}

	labelNames := make(map[string]struct{})
	for index, label := range document.Labels {
		path := fmt.Sprintf("$.labels[%d]", index)
		if err := requireNonEmptyString(path+".id", label.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", label.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[label.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[label.ID] = "label"
		labelIDs[label.ID] = struct{}{}
		if err := requireNonEmptyString(path+".name", label.Name); err != nil {
			return err
		}
		if err := ValidateText(path+".name", label.Name, MaxLabelNameRunes); err != nil {
			return err
		}
		if label.Description != nil {
			if err := ValidateText(path+".description", *label.Description, -1); err != nil {
				return err
			}
		}
		nameKey := strings.ToLower(label.Name)
		if _, exists := labelNames[nameKey]; exists {
			return invalidArgumentPath(path+".name", "DUPLICATE_LABEL_NAME", "label names must be unique case-insensitively")
		}
		labelNames[nameKey] = struct{}{}
		if err := validateUTCTimestamp(path+".created_at", label.CreatedAt); err != nil {
			return err
		}
	}

	seenIssueLabels := make(map[string]struct{})
	for index, link := range document.IssueLabels {
		path := fmt.Sprintf("$.issue_labels[%d]", index)
		if err := validateReference(path+".issue_id", link.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if err := validateReference(path+".label_id", link.LabelID, labelIDs, "label"); err != nil {
			return err
		}
		key := link.IssueID + "\x00" + link.LabelID
		if _, exists := seenIssueLabels[key]; exists {
			return invalidArgumentPath(path, "DUPLICATE_ISSUE_LABEL", "issue-label tuples must be unique")
		}
		seenIssueLabels[key] = struct{}{}
	}

	seenRelationKeys := make(map[string]struct{})
	for index, relation := range document.Relations {
		path := fmt.Sprintf("$.relations[%d]", index)
		if err := requireNonEmptyString(path+".id", relation.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", relation.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[relation.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[relation.ID] = "relation"
		relationIDs[relation.ID] = struct{}{}
		if err := validateReference(path+".source_issue_id", relation.SourceIssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if err := validateReference(path+".target_issue_id", relation.TargetIssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if relation.SourceIssueID == relation.TargetIssueID {
			return invalidArgumentPath(path+".target_issue_id", "SELF_RELATION", "self-relations are not allowed")
		}
		if _, err := ParseRelationType(relation.Type); err != nil {
			return invalidArgumentPath(path+".type", "INVALID_ENUM", err.Error())
		}
		if relation.Type == "related_to" && strings.Compare(relation.SourceIssueID, relation.TargetIssueID) >= 0 {
			return invalidArgumentPath(path+".target_issue_id", "NONCANONICAL_RELATION", "related_to relations must be ordered source_id < target_id")
		}
		key := relation.Type + ":" + relation.SourceIssueID + ":" + relation.TargetIssueID
		if _, exists := seenRelationKeys[key]; exists {
			return invalidArgumentPath(path, "DUPLICATE_RELATION", "relation identity must be unique")
		}
		seenRelationKeys[key] = struct{}{}
		if err := validateUTCTimestamp(path+".created_at", relation.CreatedAt); err != nil {
			return err
		}
		if relation.CreatedBySessionID != nil {
			return unsupportedSessionReferenceError(path + ".created_by_session_id")
		}
	}

	for index, comment := range document.Comments {
		path := fmt.Sprintf("$.comments[%d]", index)
		if err := requireNonEmptyString(path+".id", comment.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", comment.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[comment.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[comment.ID] = "comment"
		commentIDs[comment.ID] = struct{}{}
		if err := validateReference(path+".issue_id", comment.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".content", comment.Content); err != nil {
			return err
		}
		if err := ValidateText(path+".content", comment.Content, MaxCommentRunes); err != nil {
			return err
		}
		if comment.AuthorLabel != nil {
			if err := ValidateText(path+".author_label", *comment.AuthorLabel, -1); err != nil {
				return err
			}
		}
		if err := validateUTCTimestamp(path+".created_at", comment.CreatedAt); err != nil {
			return err
		}
		if comment.EditedAt != nil {
			if err := validateNullableUTCTimestamp(path+".edited_at", *comment.EditedAt); err != nil {
				return err
			}
		}
		if comment.CreatedBySessionID != nil {
			return unsupportedSessionReferenceError(path + ".created_by_session_id")
		}
	}

	for index, decision := range document.Decisions {
		path := fmt.Sprintf("$.decisions[%d]", index)
		if err := requireNonEmptyString(path+".id", decision.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", decision.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[decision.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[decision.ID] = "decision"
		decisionIDs[decision.ID] = struct{}{}
		if decision.IssueID != nil {
			if err := validateNullableCanonicalULID(path+".issue_id", *decision.IssueID); err != nil {
				return err
			}
			if err := validateReference(path+".issue_id", *decision.IssueID, issueIDs, "issue"); err != nil {
				return err
			}
		}
		if err := requireNonEmptyString(path+".title", decision.Title); err != nil {
			return err
		}
		if err := ValidateText(path+".title", decision.Title, MaxTitleRunes); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".summary", decision.Summary); err != nil {
			return err
		}
		if err := ValidateText(path+".summary", decision.Summary, MaxDecisionSummaryRunes); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".content", decision.Content); err != nil {
			return err
		}
		if err := ValidateText(path+".content", decision.Content, MaxDecisionContentRunes); err != nil {
			return err
		}
		if !DecisionStatus(decision.Status).Valid() {
			return invalidArgumentPath(path+".status", "INVALID_ENUM", "unsupported decision status")
		}
		if decision.SupersedesID != nil {
			if err := validateNullableCanonicalULID(path+".supersedes_id", *decision.SupersedesID); err != nil {
				return err
			}
		}
		if err := validateUTCTimestamp(path+".created_at", decision.CreatedAt); err != nil {
			return err
		}
		if decision.CreatedBySessionID != nil {
			return unsupportedSessionReferenceError(path + ".created_by_session_id")
		}
	}

	if err := validateDecisionSupersedesGraph(document.Decisions); err != nil {
		return err
	}

	for index, attempt := range document.Attempts {
		path := fmt.Sprintf("$.attempts[%d]", index)
		if err := requireNonEmptyString(path+".id", attempt.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", attempt.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[attempt.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[attempt.ID] = "attempt"
		attemptIDs[attempt.ID] = struct{}{}
		if err := validateReference(path+".issue_id", attempt.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		attemptIssueIDs[attempt.ID] = attempt.IssueID
		if attempt.Status == "active" {
			return invalidArgumentPath(path+".status", "UNSUPPORTED_ACTIVE_ATTEMPT", "active attempts are not supported")
		}
		if !AttemptKind(attempt.Kind).Valid() {
			return invalidArgumentPath(path+".kind", "INVALID_ENUM", "unsupported attempt kind")
		}
		if !AttemptStatus(attempt.Status).Valid() {
			return invalidArgumentPath(path+".status", "INVALID_ENUM", "unsupported attempt status")
		}
		if err := validateUTCTimestamp(path+".lease_expires_at", attempt.LeaseExpiresAt); err != nil {
			return err
		}
		if err := validateUTCTimestamp(path+".started_at", attempt.StartedAt); err != nil {
			return err
		}
		if err := validateUTCTimestamp(path+".last_heartbeat_at", attempt.LastHeartbeatAt); err != nil {
			return err
		}
		if attempt.FinishedAt != nil {
			if err := validateNullableUTCTimestamp(path+".finished_at", *attempt.FinishedAt); err != nil {
				return err
			}
			if attempt.Kind == "review" && attempt.Status == "completed" {
				completedReviewIssues[attempt.ID] = attempt.IssueID
			}
		}
		if attempt.SessionID != nil {
			return unsupportedSessionReferenceError(path + ".session_id")
		}
		if attempt.AgentLabel != nil {
			if err := validateNullableNonEmptyString(path+".agent_label", *attempt.AgentLabel); err != nil {
				return err
			}
			if err := ValidateText(path+".agent_label", *attempt.AgentLabel, MaxSessionMetadataRunes); err != nil {
				return err
			}
		}
		if attempt.ResultSummary != nil {
			if err := ValidateText(path+".result_summary", *attempt.ResultSummary, MaxAttemptNoteRunes); err != nil {
				return err
			}
		}
		if attempt.ReasonDetails != nil {
			if err := ValidateText(path+".reason_details", *attempt.ReasonDetails, MaxAttemptNoteRunes); err != nil {
				return err
			}
		}
		if _, err := CopyBounded(path+".next_steps", attempt.NextSteps, MaxAttemptNoteNextSteps); err != nil {
			return err
		}
		for nextIndex, nextStep := range attempt.NextSteps {
			nextPath := fmt.Sprintf("%s.next_steps[%d]", path, nextIndex)
			if strings.TrimSpace(nextStep) == "" {
				return invalidArgumentPath(nextPath, "REQUIRED", "items must be nonblank")
			}
			if err := ValidateText(nextPath, nextStep, MaxAttemptNoteNextStepRunes); err != nil {
				return err
			}
		}
		if _, err := CopyBounded(path+".verification", attempt.Verification, MaxVerificationItems); err != nil {
			return err
		}
		for verificationIndex, verification := range attempt.Verification {
			verificationPath := fmt.Sprintf("%s.verification[%d]", path, verificationIndex)
			if strings.TrimSpace(verification) == "" {
				return invalidArgumentPath(verificationPath, "REQUIRED", "items must be nonblank")
			}
			if err := ValidateText(verificationPath, verification, MaxVerificationRunes); err != nil {
				return err
			}
		}
		if err := validateFrozenIssueVersion(path+".issue_version_at_start", attempt.IssueID, attempt.IssueVersionAtStart, issueVersions); err != nil {
			return err
		}
	}

	for index, note := range document.AttemptNotes {
		path := fmt.Sprintf("$.attempt_notes[%d]", index)
		if err := requireNonEmptyString(path+".id", note.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", note.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[note.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[note.ID] = "attempt_note"
		attemptNoteIDs[note.ID] = struct{}{}
		if err := validateReference(path+".attempt_id", note.AttemptID, attemptIDs, "attempt"); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".content", note.Content); err != nil {
			return err
		}
		if !AttemptNoteKind(note.Kind).Valid() {
			return invalidArgumentPath(path+".kind", "INVALID_ENUM", "unsupported attempt note kind")
		}
		if err := validateUTCTimestamp(path+".created_at", note.CreatedAt); err != nil {
			return err
		}
		if err := ValidateText(path+".content", note.Content, MaxAttemptNoteRunes); err != nil {
			return err
		}
		if _, err := CopyBounded(path+".next_steps", note.NextSteps, MaxAttemptNoteNextSteps); err != nil {
			return err
		}
		for nextIndex, nextStep := range note.NextSteps {
			nextPath := fmt.Sprintf("%s.next_steps[%d]", path, nextIndex)
			if strings.TrimSpace(nextStep) == "" {
				return invalidArgumentPath(nextPath, "REQUIRED", "items must be nonblank")
			}
			if err := ValidateText(nextPath, nextStep, MaxAttemptNoteNextStepRunes); err != nil {
				return err
			}
		}
	}

	for index, artifact := range document.Artifacts {
		path := fmt.Sprintf("$.artifacts[%d]", index)
		if document.Version == 3 || document.Version == 4 {
			decoded, err := decodeLogicalV3ArtifactMetadata(path+".metadata", artifact.Metadata)
			if err != nil {
				return err
			}
			document.Artifacts[index].Metadata = decoded
			artifact.Metadata = decoded
		}
		if err := requireNonEmptyString(path+".id", artifact.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", artifact.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[artifact.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[artifact.ID] = "artifact"
		artifactIDs[artifact.ID] = struct{}{}
		artifactIssueIDs[artifact.ID] = artifact.IssueID
		if err := validateReference(path+".issue_id", artifact.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if artifact.AttemptID != nil {
			if err := validateNullableCanonicalULID(path+".attempt_id", *artifact.AttemptID); err != nil {
				return err
			}
			if err := validateReference(path+".attempt_id", *artifact.AttemptID, attemptIDs, "attempt"); err != nil {
				return err
			}
		}
		if err := requireNonEmptyString(path+".type", artifact.Type); err != nil {
			return err
		}
		if !ArtifactType(artifact.Type).Valid() {
			return invalidArgumentPath(path+".type", "INVALID_ENUM", "unsupported artifact type")
		}
		if err := requireNonEmptyString(path+".uri", artifact.URI); err != nil {
			return err
		}
		if err := ValidateText(path+".uri", artifact.URI, MaxArtifactURIRunes); err != nil {
			return err
		}
		if artifact.Title != nil {
			if strings.TrimSpace(*artifact.Title) == "" {
				return invalidArgumentPath(path+".title", "REQUIRED", "is required")
			}
			if err := ValidateText(path+".title", *artifact.Title, MaxTitleRunes); err != nil {
				return err
			}
		}
		if err := validateUTCTimestamp(path+".created_at", artifact.CreatedAt); err != nil {
			return err
		}
		if err := validateArtifactURI(path+".uri", ArtifactType(artifact.Type), artifact.URI); err != nil {
			return err
		}
		if err := validateArtifactMetadata(path+".metadata", artifact.Metadata); err != nil {
			return err
		}
	}

	for index, event := range document.Events {
		path := fmt.Sprintf("$.events[%d]", index)
		if err := requireNonEmptyString(path+".event_type", event.EventType); err != nil {
			return err
		}
		if err := validateUTCTimestamp(path+".created_at", event.CreatedAt); err != nil {
			return err
		}
		if event.IssueID != nil {
			if err := validateNullableCanonicalULID(path+".issue_id", *event.IssueID); err != nil {
				return err
			}
			if err := validateReference(path+".issue_id", *event.IssueID, issueIDs, "issue"); err != nil {
				return err
			}
		}
		if event.AttemptID != nil {
			if err := validateNullableCanonicalULID(path+".attempt_id", *event.AttemptID); err != nil {
				return err
			}
			if err := validateReference(path+".attempt_id", *event.AttemptID, attemptIDs, "attempt"); err != nil {
				return err
			}
		}
		if event.SessionID != nil {
			return unsupportedSessionReferenceError(path + ".session_id")
		}
		if !isValidEventPayload(event.Payload) {
			return invalidArgumentPath(path+".payload", "INVALID_JSON", "payload must be valid JSON")
		}
		// Version 1 has no event source and the structural pass already
		// rejects the key there; this guards a document assembled in-process
		// rather than parsed, so v1 cannot acquire v2 semantics by accident.
		if event.Source != "" {
			if document.Version < 2 {
				return invalidArgumentPath(path+".source", "UNSUPPORTED_FIELD", "event source requires version 2")
			}
			if event.Source != LogicalEventSourceIssue && event.Source != LogicalEventSourceReview {
				return invalidArgumentPath(path+".source", "INVALID_ENUM", "unsupported event source")
			}
		}
	}

	if err := validateBlocksAcyclicity(document.Relations); err != nil {
		return err
	}

	// Version 2 review entities: only validate when present (always empty for v1).
	if document.Version >= 2 {
		reviewTargetIDs := make(map[string]struct{})
		reviewTargets := make(map[string]LogicalReviewTarget)
		for index, target := range document.ReviewTargets {
			path := fmt.Sprintf("$.review_targets[%d]", index)
			if err := requireNonEmptyString(path+".id", target.ID); err != nil {
				return err
			}
			if err := validateCanonicalULID(path+".id", target.ID); err != nil {
				return err
			}
			if _, exists := seenIDs[target.ID]; exists {
				return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
			}
			seenIDs[target.ID] = "review_target"
			reviewTargetIDs[target.ID] = struct{}{}
			reviewTargets[target.ID] = target
			if err := validateReference(path+".issue_id", target.IssueID, issueIDs, "issue"); err != nil {
				return err
			}
			if err := validateLogicalArtifactReferences(path+".artifact_ids", target.IssueID, target.ArtifactIDs, artifactIDs, artifactIssueIDs); err != nil {
				return err
			}
			if target.IssueVersion < 1 {
				return invalidArgumentPath(path+".issue_version", "INVALID", "must be >= 1")
			}
			if err := validateFrozenIssueVersion(path+".issue_version", target.IssueID, target.IssueVersion, issueVersions); err != nil {
				return err
			}
			if target.LatestEventID < 0 {
				return invalidArgumentPath(path+".latest_event_id", "INVALID", "must be >= 0")
			}
			if target.Purposes != nil {
				if _, err := ValidateReviewPurposes(target.Purposes); err != nil {
					return invalidArgumentPath(path+".purposes", "INVALID", "invalid purposes list")
				}
			}
			if err := validateUTCTimestamp(path+".created_at", target.CreatedAt); err != nil {
				return err
			}
		}

		reviewRequestIDs := make(map[string]struct{})
		resolvedRequests := make(map[string]LogicalReviewRequest)
		for index, request := range document.ReviewRequests {
			path := fmt.Sprintf("$.review_requests[%d]", index)
			if err := requireNonEmptyString(path+".id", request.ID); err != nil {
				return err
			}
			if err := validateCanonicalULID(path+".id", request.ID); err != nil {
				return err
			}
			if _, exists := seenIDs[request.ID]; exists {
				return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
			}
			seenIDs[request.ID] = "review_request"
			reviewRequestIDs[request.ID] = struct{}{}
			if err := validateReference(path+".target_id", request.TargetID, reviewTargetIDs, "review_target"); err != nil {
				return err
			}
			if err := validateReference(path+".issue_id", request.IssueID, issueIDs, "issue"); err != nil {
				return err
			}
			if err := validateLogicalArtifactReferences(path+".artifact_ids", request.IssueID, request.ArtifactIDs, artifactIDs, artifactIssueIDs); err != nil {
				return err
			}
			if request.TargetIssueVersion < 1 {
				return invalidArgumentPath(path+".target_issue_version", "INVALID", "must be >= 1")
			}
			if err := validateFrozenIssueVersion(path+".target_issue_version", request.IssueID, request.TargetIssueVersion, issueVersions); err != nil {
				return err
			}
			if request.TargetEventID < 0 {
				return invalidArgumentPath(path+".target_event_id", "INVALID", "must be >= 0")
			}
			if request.Purposes != nil {
				if _, err := ValidateReviewPurposes(request.Purposes); err != nil {
					return invalidArgumentPath(path+".purposes", "INVALID", "invalid purposes list")
				}
			}
			if !ReviewRequestStatus(request.Status).Valid() {
				return invalidArgumentPath(path+".status", "INVALID_ENUM", "unsupported review request status")
			}
			if request.Status == "claimed" {
				return invalidArgumentPath(path+".status", "UNSUPPORTED_CLAIMED_REQUEST", "claimed requests are not supported in exports")
			}
			if request.Status == "open" && request.ApprovalStale && !request.KnownStale {
				return invalidArgumentPath(path+".approval_stale", "INCONSISTENT_VALUE", "an open request with stale approvals must itself be stale")
			}
			if request.SupersedesID != nil {
				if err := validateNullableCanonicalULID(path+".supersedes_id", *request.SupersedesID); err != nil {
					return err
				}
			}
			if err := validateUTCTimestamp(path+".created_at", request.CreatedAt); err != nil {
				return err
			}
			if request.ResolvedAt != nil {
				if err := validateNullableUTCTimestamp(path+".resolved_at", *request.ResolvedAt); err != nil {
					return err
				}
				resolvedRequests[request.ID] = request
			}
		}

		for index, request := range document.ReviewRequests {
			target := reviewTargets[request.TargetID]
			path := fmt.Sprintf("$.review_requests[%d]", index)
			if request.IssueID != target.IssueID {
				return invalidArgumentPath(path+".issue_id", "INCONSISTENT_REFERENCE", "must match the review target's issue")
			}
			if request.TargetIssueVersion != target.IssueVersion {
				return invalidArgumentPath(path+".target_issue_version", "INCONSISTENT_REFERENCE", "must match the review target's issue version")
			}
			if request.TargetEventID != target.LatestEventID {
				return invalidArgumentPath(path+".target_event_id", "INCONSISTENT_REFERENCE", "must match the review target's event position")
			}
			if !slices.Equal(request.ArtifactIDs, target.ArtifactIDs) {
				return invalidArgumentPath(path+".artifact_ids", "INCONSISTENT_REFERENCE", "must match the review target's artifacts")
			}
		}

		if err := validateReviewRequestSupersedesGraph(document.ReviewRequests); err != nil {
			return err
		}

		if err := validateIncludedReviewEventPayloadTargets(document.Events, document.ReviewEvents, reviewTargets, document.ReviewRequests); err != nil {
			return err
		}

		outcomeRequests := make(map[string]struct{})
		for index, outcome := range document.ReviewOutcomes {
			path := fmt.Sprintf("$.review_outcomes[%d]", index)
			if err := requireNonEmptyString(path+".id", outcome.ID); err != nil {
				return err
			}
			if err := validateCanonicalULID(path+".id", outcome.ID); err != nil {
				return err
			}
			if owner, exists := seenIDs[outcome.ID]; exists {
				request, resolved := resolvedRequests[outcome.RequestID]
				if owner != "attempt" || outcome.ID != outcome.AttemptID || !resolved ||
					request.Status != outcome.Outcome || completedReviewIssues[outcome.AttemptID] != request.IssueID {
					return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
				}
			}
			seenIDs[outcome.ID] = "review_outcome"
			if err := validateReference(path+".request_id", outcome.RequestID, reviewRequestIDs, "review_request"); err != nil {
				return err
			}
			if _, exists := outcomeRequests[outcome.RequestID]; exists {
				return invalidArgumentPath(path+".request_id", "DUPLICATE_ID", "one outcome per review request")
			}
			outcomeRequests[outcome.RequestID] = struct{}{}
			if err := validateReference(path+".attempt_id", outcome.AttemptID, attemptIDs, "attempt"); err != nil {
				return err
			}
			if !ReviewOutcome(outcome.Outcome).Valid() {
				return invalidArgumentPath(path+".outcome", "INVALID_ENUM", "unsupported review outcome")
			}
			if outcome.Outcome == "blocked" && (outcome.Reason == nil || strings.TrimSpace(*outcome.Reason) == "") {
				return invalidArgumentPath(path+".reason", "REQUIRED", "required when outcome is blocked")
			}
			if outcome.Reason != nil && outcome.Outcome != "blocked" {
				return invalidArgumentPath(path+".reason", "UNEXPECTED_FIELD", "only blocked outcomes may have a reason")
			}
			if outcome.Reason != nil {
				if err := ValidateText(path+".reason", *outcome.Reason, MaxAttemptNoteRunes); err != nil {
					return err
				}
			}
			if err := validateUTCTimestamp(path+".created_at", outcome.CreatedAt); err != nil {
				return err
			}
		}

		for index, event := range document.ReviewEvents {
			path := fmt.Sprintf("$.review_events[%d]", index)
			if event.SourceID < 0 {
				return invalidArgumentPath(path+".source_id", "INVALID", "must be >= 0")
			}
			if err := validateReference(path+".request_id", event.RequestID, reviewRequestIDs, "review_request"); err != nil {
				return err
			}
			if err := validateReference(path+".target_id", event.TargetID, reviewTargetIDs, "review_target"); err != nil {
				return err
			}
			if event.AttemptID != nil {
				if err := validateNullableCanonicalULID(path+".attempt_id", *event.AttemptID); err != nil {
					return err
				}
				if err := validateReference(path+".attempt_id", *event.AttemptID, attemptIDs, "attempt"); err != nil {
					return err
				}
			}
			if err := requireNonEmptyString(path+".event_type", event.EventType); err != nil {
				return err
			}
			if _, err := ParseReviewEventType(event.EventType); err != nil {
				return invalidArgumentPath(path+".event_type", "INVALID_ENUM", "unsupported review event type")
			}
			if !isValidEventPayload(event.Payload) {
				return invalidArgumentPath(path+".payload", "INVALID_JSON", "payload must be valid JSON")
			}
			if err := validateUTCTimestamp(path+".created_at", event.CreatedAt); err != nil {
				return err
			}
		}

		if err := validateLogicalReservations(document, seenIDs, issueIDs, attemptIDs, attemptIssueIDs); err != nil {
			return err
		}

		if err := validateLogicalGates(document, seenIDs, issueIDs, issueVersions, attemptIDs, attemptIssueIDs, artifactIDs, artifactIssueIDs); err != nil {
			return err
		}
	}

	return nil
}

// validateLogicalReservations validates the extensions["reservations"]
// namespace. It is version-2 only: v1 has no extensions map at all, and
// the v1 key table stays frozen, so a v1 document cannot smuggle
// reservations in.
//
// The importer accepts released reservations only. An active reservation
// is owned by an active attempt, active attempts are already rejected
// above, and importing an "active" row would resurrect a live claim on
// resources in a database where nothing holds the corresponding lease --
// so it is rejected explicitly rather than downgraded.
func validateLogicalReservations(
	document *LogicalProjectDocument,
	seenIDs map[string]string,
	issueIDs map[string]struct{},
	attemptIDs map[string]struct{},
	attemptIssueIDs map[string]string,
) error {
	reservations, err := document.DecodeReservationsExtension()
	if err != nil {
		return err
	}
	base := "$.extensions." + LogicalReservationsExtensionKey + ".records"
	for index, reservation := range reservations {
		path := fmt.Sprintf("%s[%d]", base, index)
		if err := requireNonEmptyString(path+".id", reservation.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", reservation.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[reservation.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[reservation.ID] = "reservation"
		if err := validateReference(path+".issue_id", reservation.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if err := validateReference(path+".attempt_id", reservation.AttemptID, attemptIDs, "attempt"); err != nil {
			return err
		}
		// A reservation is owned by an attempt, and that attempt belongs to
		// exactly one issue. A record naming a different issue than its own
		// attempt does would import as a row the acquisition path could
		// never have produced.
		if owner := attemptIssueIDs[reservation.AttemptID]; owner != reservation.IssueID {
			return invalidArgumentPath(path+".issue_id", "INCONSISTENT_REFERENCE", "must match the owning attempt's issue")
		}
		if !ResourceKind(reservation.Kind).Valid() {
			return invalidArgumentPath(path+".kind", "INVALID_ENUM", "unsupported resource kind")
		}
		if err := requireNonEmptyString(path+".display_value", reservation.DisplayValue); err != nil {
			return err
		}
		if err := ValidateText(path+".display_value", reservation.DisplayValue, -1); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".comparison_value", reservation.ComparisonValue); err != nil {
			return err
		}
		if err := ValidateText(path+".comparison_value", reservation.ComparisonValue, -1); err != nil {
			return err
		}
		if !isJSONObject(reservation.NormalizedJSON) {
			return invalidArgumentPath(path+".normalized_json", "INVALID_JSON", "normalized_json must be a JSON object")
		}
		if reservation.Status == string(ReservationStatusActive) {
			return invalidArgumentPath(path+".status", "UNSUPPORTED_ACTIVE_RESERVATION", "active reservations are not supported")
		}
		if reservation.Status != string(ReservationStatusReleased) {
			return invalidArgumentPath(path+".status", "INVALID_ENUM", "unsupported reservation status")
		}
		if err := validateUTCTimestamp(path+".created_at", reservation.CreatedAt); err != nil {
			return err
		}
		// A released row must carry both release fields: the storage CHECK
		// enforces exactly this pairing, so a record missing one would fail
		// at insert time with an opaque constraint error instead of a
		// located validation error.
		if err := requireNonEmptyString(path+".released_at", reservation.ReleasedAt); err != nil {
			return err
		}
		if err := validateUTCTimestamp(path+".released_at", reservation.ReleasedAt); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".release_reason", reservation.ReleaseReason); err != nil {
			return err
		}
		if err := ValidateText(path+".release_reason", reservation.ReleaseReason, -1); err != nil {
			return err
		}
		if !ReservationReleaseReason(reservation.ReleaseReason).Valid() {
			return invalidArgumentPath(path+".release_reason", "INVALID_ENUM", "unsupported release reason")
		}
	}
	return nil
}

// validateLogicalGates validates the extensions["gates"] namespace
// (ISSUE-175 AC3). From version 2, like reservations: v1's frozen key table
// has no extensions map at all. Every record must reference entities that
// exist in this document, and cross-entity identities must be consistent,
// so the apply pass is a plain insert. Snapshot requirements and
// source policies are inspected without rewriting their JSON values --
// their embedded policy identities are frozen audit facts protected by the
// snapshot fingerprint, not references to remap (see
// LogicalAttemptGateSnapshot).
func validateLogicalGates(
	document *LogicalProjectDocument,
	seenIDs map[string]string,
	issueIDs map[string]struct{},
	issueVersions map[string]int64,
	attemptIDs map[string]struct{},
	attemptIssueIDs map[string]string,
	artifactIDs map[string]struct{},
	artifactIssueIDs map[string]string,
) error {
	gates, err := document.DecodeGatesExtension()
	if err != nil {
		return err
	}
	base := "$.extensions." + LogicalGatesExtensionKey

	// Review target/request lookups rebuilt locally so this validator stays
	// self-contained; both arrays were fully validated just above.
	reviewTargetIDs := make(map[string]struct{}, len(document.ReviewTargets))
	reviewTargetIssueIDs := make(map[string]string, len(document.ReviewTargets))
	for _, target := range document.ReviewTargets {
		reviewTargetIDs[target.ID] = struct{}{}
		reviewTargetIssueIDs[target.ID] = target.IssueID
	}
	reviewRequestIDs := make(map[string]struct{}, len(document.ReviewRequests))
	reviewRequestTargetIDs := make(map[string]string, len(document.ReviewRequests))
	reviewRequests := make(map[string]LogicalReviewRequest, len(document.ReviewRequests))
	reviewRequestPurposes := make(map[string]map[string]struct{}, len(document.ReviewRequests))
	for _, request := range document.ReviewRequests {
		reviewRequestIDs[request.ID] = struct{}{}
		reviewRequestTargetIDs[request.ID] = request.TargetID
		reviewRequests[request.ID] = request
		purposes := request.Purposes
		if purposes == nil {
			purposes = DefaultReviewPurposes()
		}
		purposeSet := make(map[string]struct{}, len(purposes))
		for _, purpose := range purposes {
			purposeSet[strings.TrimSpace(purpose)] = struct{}{}
		}
		reviewRequestPurposes[request.ID] = purposeSet
	}

	policyIDs := make(map[string]struct{}, len(gates.Policies))
	for index, policy := range gates.Policies {
		path := fmt.Sprintf("%s.policies[%d]", base, index)
		if err := requireNonEmptyString(path+".id", policy.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", policy.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[policy.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[policy.ID] = "workflow_policy"
		policyIDs[policy.ID] = struct{}{}
		if !isJSONObject(policy.SelectorJSON) {
			return invalidArgumentPath(path+".selector_json", "INVALID_JSON", "selector_json must be a JSON object")
		}
		if !isJSONArray(policy.RequirementsJSON) {
			return invalidArgumentPath(path+".requirements_json", "INVALID_JSON", "requirements_json must be a JSON array")
		}
		if err := validateLogicalWorkflowRequirements(path+".requirements_json", policy.RequirementsJSON, logicalRequirementRules{}); err != nil {
			return err
		}
		if !PolicyStatus(policy.Status).Valid() {
			return invalidArgumentPath(path+".status", "INVALID_ENUM", "unsupported policy status")
		}
		if policy.Version < 1 {
			return invalidArgumentPath(path+".version", "INVALID", "must be >= 1")
		}
		if err := validateUTCTimestamp(path+".created_at", policy.CreatedAt); err != nil {
			return err
		}
		if err := validateUTCTimestamp(path+".updated_at", policy.UpdatedAt); err != nil {
			return err
		}
	}

	for index, event := range gates.PolicyEvents {
		path := fmt.Sprintf("%s.policy_events[%d]", base, index)
		if event.SourceID < 0 {
			return invalidArgumentPath(path+".source_id", "INVALID", "must be >= 0")
		}
		if err := validateReference(path+".policy_id", event.PolicyID, policyIDs, "workflow_policy"); err != nil {
			return err
		}
		switch event.EventType {
		case "policy_created":
			if event.PriorVersion != nil {
				return invalidArgumentPath(path+".prior_version", "INVALID", "must be absent for policy_created")
			}
		case "policy_updated", "policy_archived":
			if event.PriorVersion == nil || *event.PriorVersion < 1 {
				return invalidArgumentPath(path+".prior_version", "INVALID", "must be >= 1 for non-created events")
			}
		default:
			return invalidArgumentPath(path+".event_type", "INVALID_ENUM", "unsupported policy event type")
		}
		if event.NewVersion < 1 {
			return invalidArgumentPath(path+".new_version", "INVALID", "must be >= 1")
		}
		if !isValidEventPayload(event.Payload) {
			return invalidArgumentPath(path+".payload", "INVALID_JSON", "payload must be valid JSON")
		}
		if err := validateUTCTimestamp(path+".created_at", event.CreatedAt); err != nil {
			return err
		}
	}

	snapshotAttempts := make(map[string]struct{}, len(gates.AttemptSnapshots))
	for index, snapshot := range gates.AttemptSnapshots {
		path := fmt.Sprintf("%s.attempt_snapshots[%d]", base, index)
		if err := validateReference(path+".attempt_id", snapshot.AttemptID, attemptIDs, "attempt"); err != nil {
			return err
		}
		if _, exists := snapshotAttempts[snapshot.AttemptID]; exists {
			return invalidArgumentPath(path+".attempt_id", "DUPLICATE_ID", "one snapshot per attempt")
		}
		snapshotAttempts[snapshot.AttemptID] = struct{}{}
		if err := validateLogicalGateSnapshotBody(path, snapshot.RequirementsJSON, snapshot.SourcePoliciesJSON, snapshot.Fingerprint, snapshot.IssueVersion, snapshot.CreatedAt, nil); err != nil {
			return err
		}
		if err := validateFrozenIssueVersion(path+".issue_version", attemptIssueIDs[snapshot.AttemptID], snapshot.IssueVersion, issueVersions); err != nil {
			return err
		}
	}

	snapshotTargets := make(map[string]map[string]struct{}, len(gates.ReviewTargetSnapshots))
	for index, snapshot := range gates.ReviewTargetSnapshots {
		path := fmt.Sprintf("%s.review_target_snapshots[%d]", base, index)
		if err := validateReference(path+".target_id", snapshot.TargetID, reviewTargetIDs, "review_target"); err != nil {
			return err
		}
		if _, exists := snapshotTargets[snapshot.TargetID]; exists {
			return invalidArgumentPath(path+".target_id", "DUPLICATE_ID", "one snapshot per review target")
		}
		required := make(map[string]struct{})
		snapshotTargets[snapshot.TargetID] = required
		if err := validateLogicalGateSnapshotBody(path, snapshot.RequirementsJSON, snapshot.SourcePoliciesJSON, snapshot.Fingerprint, snapshot.IssueVersion, snapshot.CreatedAt, required); err != nil {
			return err
		}
		if err := validateFrozenIssueVersion(path+".issue_version", reviewTargetIssueIDs[snapshot.TargetID], snapshot.IssueVersion, issueVersions); err != nil {
			return err
		}
	}
	for index, request := range document.ReviewRequests {
		required := snapshotTargets[request.TargetID]
		if len(required) == 0 {
			continue
		}
		purposes := request.Purposes
		if purposes == nil {
			purposes = DefaultReviewPurposes()
		}
		covered := 0
		for _, purpose := range purposes {
			// ValidateReviewPurposes checked uniqueness after trimming; compare
			// the values that will actually be stored, not the input spelling.
			if _, ok := required[strings.TrimSpace(purpose)]; ok {
				covered++
			}
		}
		if covered != len(required) {
			return invalidArgumentPath(fmt.Sprintf("$.review_requests[%d].purposes", index), "INCONSISTENT_REFERENCE", "must cover the review target's frozen approval requirements")
		}
	}

	evidenceIDs := make(map[string]struct{}, len(gates.Evidence))
	evidenceAttemptIDs := make(map[string]string, len(gates.Evidence))
	evidenceKeys := make(map[string]struct{}, len(gates.Evidence))
	for index, evidence := range gates.Evidence {
		path := fmt.Sprintf("%s.evidence[%d]", base, index)
		if err := requireNonEmptyString(path+".id", evidence.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", evidence.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[evidence.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[evidence.ID] = "gate_evidence"
		evidenceIDs[evidence.ID] = struct{}{}
		evidenceAttemptIDs[evidence.ID] = evidence.AttemptID
		if err := validateReference(path+".attempt_id", evidence.AttemptID, attemptIDs, "attempt"); err != nil {
			return err
		}
		if err := validateReference(path+".issue_id", evidence.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if owner := attemptIssueIDs[evidence.AttemptID]; owner != evidence.IssueID {
			return invalidArgumentPath(path+".issue_id", "INCONSISTENT_REFERENCE", "must match the owning attempt's issue")
		}
		if err := validateLogicalArtifactReferences(path+".artifact_ids", evidence.IssueID, evidence.ArtifactIDs, artifactIDs, artifactIssueIDs); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".key", evidence.Key); err != nil {
			return err
		}
		if err := ValidateText(path+".key", evidence.Key, MaxGateEvidenceKeyRunes); err != nil {
			return err
		}
		attemptKey := evidence.AttemptID + "\x00" + evidence.Key
		if _, exists := evidenceKeys[attemptKey]; exists {
			return invalidArgumentPath(path+".key", "DUPLICATE_ID", "one evidence record per attempt and key")
		}
		evidenceKeys[attemptKey] = struct{}{}
		if !EvidenceResult(evidence.Result).Valid() {
			return invalidArgumentPath(path+".result", "INVALID_ENUM", "unsupported evidence result")
		}
		if err := requireNonEmptyString(path+".summary", evidence.Summary); err != nil {
			return err
		}
		if err := ValidateText(path+".summary", evidence.Summary, MaxGateEvidenceSummaryRunes); err != nil {
			return err
		}
		if evidence.Details != nil {
			if err := ValidateText(path+".details", *evidence.Details, MaxGateEvidenceDetailsRunes); err != nil {
				return err
			}
		}
		if evidence.Version < 1 {
			return invalidArgumentPath(path+".version", "INVALID", "must be >= 1")
		}
		if err := validateUTCTimestamp(path+".created_at", evidence.CreatedAt); err != nil {
			return err
		}
		if err := validateUTCTimestamp(path+".updated_at", evidence.UpdatedAt); err != nil {
			return err
		}
	}

	for index, event := range gates.EvidenceEvents {
		path := fmt.Sprintf("%s.evidence_events[%d]", base, index)
		if event.SourceID < 0 {
			return invalidArgumentPath(path+".source_id", "INVALID", "must be >= 0")
		}
		if err := validateReference(path+".evidence_id", event.EvidenceID, evidenceIDs, "gate_evidence"); err != nil {
			return err
		}
		if err := validateReference(path+".attempt_id", event.AttemptID, attemptIDs, "attempt"); err != nil {
			return err
		}
		if owner := evidenceAttemptIDs[event.EvidenceID]; owner != event.AttemptID {
			return invalidArgumentPath(path+".attempt_id", "INCONSISTENT_REFERENCE", "must match the evidence record's attempt")
		}
		if err := validateReference(path+".issue_id", event.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if err := requireNonEmptyString(path+".key", event.Key); err != nil {
			return err
		}
		if event.EventType != "evidence_submitted" && event.EventType != "evidence_replaced" {
			return invalidArgumentPath(path+".event_type", "INVALID_ENUM", "unsupported evidence event type")
		}
		if event.Version < 1 {
			return invalidArgumentPath(path+".version", "INVALID", "must be >= 1")
		}
		if !isValidEventPayload(event.Payload) {
			return invalidArgumentPath(path+".payload", "INVALID_JSON", "payload must be valid JSON")
		}
		if err := validateUTCTimestamp(path+".created_at", event.CreatedAt); err != nil {
			return err
		}
	}

	var maxSourceEventID int64
	for _, event := range document.Events {
		if event.SourceID > maxSourceEventID {
			maxSourceEventID = event.SourceID
		}
	}
	for _, event := range document.ReviewEvents {
		if event.SourceID > maxSourceEventID {
			maxSourceEventID = event.SourceID
		}
	}
	var futureSourceHead int64
	hasFutureSourceHead := false
	approvalPurposes := make(map[string]struct{}, len(gates.ReviewApprovals))
	for index, approval := range gates.ReviewApprovals {
		path := fmt.Sprintf("%s.review_approvals[%d]", base, index)
		if err := requireNonEmptyString(path+".id", approval.ID); err != nil {
			return err
		}
		if err := validateCanonicalULID(path+".id", approval.ID); err != nil {
			return err
		}
		if _, exists := seenIDs[approval.ID]; exists {
			return invalidArgumentPath(path+".id", "DUPLICATE_ID", "duplicate logical ID")
		}
		seenIDs[approval.ID] = "review_approval"
		if err := validateReference(path+".issue_id", approval.IssueID, issueIDs, "issue"); err != nil {
			return err
		}
		if err := validateReference(path+".target_id", approval.TargetID, reviewTargetIDs, "review_target"); err != nil {
			return err
		}
		if err := validateReference(path+".request_id", approval.RequestID, reviewRequestIDs, "review_request"); err != nil {
			return err
		}
		if err := validateReference(path+".attempt_id", approval.AttemptID, attemptIDs, "attempt"); err != nil {
			return err
		}
		if reviewRequestTargetIDs[approval.RequestID] != approval.TargetID {
			return invalidArgumentPath(path+".target_id", "INCONSISTENT_REFERENCE", "must match the request's review target")
		}
		if reviewTargetIssueIDs[approval.TargetID] != approval.IssueID {
			return invalidArgumentPath(path+".issue_id", "INCONSISTENT_REFERENCE", "must match the review target's issue")
		}
		if reviewRequests[approval.RequestID].Status != string(ReviewRequestStatusApproved) {
			return invalidArgumentPath(path+".request_id", "INCONSISTENT_REFERENCE", "must reference an approved review request")
		}
		if attemptIssueIDs[approval.AttemptID] != approval.IssueID {
			return invalidArgumentPath(path+".attempt_id", "INCONSISTENT_REFERENCE", "must belong to the approval's issue")
		}
		if err := requireNonEmptyString(path+".purpose", approval.Purpose); err != nil {
			return err
		}
		if _, ok := reviewRequestPurposes[approval.RequestID][approval.Purpose]; !ok {
			return invalidArgumentPath(path+".purpose", "INCONSISTENT_REFERENCE", "must be included in the request's purposes")
		}
		requestPurpose := approval.RequestID + "\x00" + approval.Purpose
		if _, exists := approvalPurposes[requestPurpose]; exists {
			return invalidArgumentPath(path+".purpose", "DUPLICATE_ID", "a request grants each purpose exactly once")
		}
		approvalPurposes[requestPurpose] = struct{}{}
		if approval.TargetIssueVersion < 1 {
			return invalidArgumentPath(path+".target_issue_version", "INVALID", "must be >= 1")
		}
		if err := validateFrozenIssueVersion(path+".target_issue_version", approval.IssueID, approval.TargetIssueVersion, issueVersions); err != nil {
			return err
		}
		if approval.TargetEventID < 0 {
			return invalidArgumentPath(path+".target_event_id", "INVALID", "must be >= 0")
		}
		if approval.FutureCursorOffset > 0 {
			offsetPath := path + ".future_cursor_offset"
			if approval.FutureCursorOffset > approval.TargetEventID {
				return invalidArgumentPath(offsetPath, "INVALID", "implied source event head must be nonnegative")
			}
			sourceHead := approval.TargetEventID - approval.FutureCursorOffset
			if sourceHead < maxSourceEventID || (hasFutureSourceHead && sourceHead != futureSourceHead) {
				return invalidArgumentPath(offsetPath, "INVALID", "implied source event head must agree with retained events and other future offsets")
			}
			if approval.FutureCursorOffset > math.MaxInt64-int64(len(document.Events)) {
				return NewError(CodeLimitExceeded, "approval future cursor exceeds the destination event range", false,
					Detail{Field: offsetPath, Code: "MAX_CURSOR", Message: "offset cannot fit after replaying events"})
			}
			futureSourceHead = sourceHead
			hasFutureSourceHead = true
		}
		if approval.Version < 1 {
			return invalidArgumentPath(path+".version", "INVALID", "must be >= 1")
		}
		if err := validateUTCTimestamp(path+".created_at", approval.CreatedAt); err != nil {
			return err
		}
	}
	if hasFutureSourceHead {
		for index, approval := range gates.ReviewApprovals {
			if approval.TargetEventID > futureSourceHead && approval.FutureCursorOffset == 0 {
				return invalidArgumentPath(fmt.Sprintf("%s.review_approvals[%d].target_event_id", base, index), "INCONSISTENT_VALUE", "an approval beyond the source event head must preserve its future cursor offset")
			}
		}
		for index, request := range document.ReviewRequests {
			if request.TargetEventID > futureSourceHead && (!request.KnownStale || !request.ApprovalStale) {
				return invalidArgumentPath(fmt.Sprintf("$.review_requests[%d].target_event_id", index), "INCONSISTENT_VALUE", "a request beyond the source event head must preserve both stale markers")
			}
		}
	}
	return nil
}

type logicalWorkflowRequirementJSON struct {
	PolicyID           string          `json:"policy_id"`
	Key                string          `json:"key"`
	Kind               RequirementKind `json:"kind"`
	Field              string          `json:"field"`
	EvidenceKey        string          `json:"evidence_key"`
	Purpose            string          `json:"purpose"`
	AllowNotApplicable bool            `json:"allow_not_applicable"`
}

type logicalRequirementRules struct {
	frozen         bool
	reviewPurposes map[string]struct{} // non-nil only for a review target
}

// Inspect requirements without rewriting audit bytes. Frozen policies are
// source identities, not references to the destination's current policy rows.
func validateLogicalWorkflowRequirements(path string, payload json.RawMessage, rules logicalRequirementRules) error {
	var rawRequirements []json.RawMessage
	if err := json.Unmarshal(payload, &rawRequirements); err != nil {
		return invalidArgumentPath(path, "INVALID_JSON", "must be a JSON array")
	}
	if !rules.frozen {
		if _, err := CopyBounded(path, rawRequirements, MaxPolicyRequirements); err != nil {
			return err
		}
	}

	keysByPolicy := make(map[string]map[string]struct{})
	for index, raw := range rawRequirements {
		requirementPath := fmt.Sprintf("%s[%d]", path, index)
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return invalidArgumentPath(requirementPath, "INVALID_JSON_TYPE", "requirement must be a JSON object")
		}
		var requirement logicalWorkflowRequirementJSON
		if err := json.Unmarshal(trimmed, &requirement); err != nil {
			return invalidArgumentPath(requirementPath, "INVALID_JSON", "requirement must contain a valid policy requirement shape")
		}
		if rules.frozen {
			if err := validateCanonicalULID(requirementPath+".policy_id", requirement.PolicyID); err != nil {
				return err
			}
		} else if requirement.PolicyID != "" {
			return invalidArgumentPath(requirementPath+".policy_id", "UNEXPECTED_FIELD", "policy ownership is implicit")
		}
		if rules.reviewPurposes != nil && requirement.Kind != RequirementKindReviewApproval {
			return invalidArgumentPath(requirementPath+".kind", "INVALID_ENUM", "review targets only freeze review_approval requirements")
		}
		normalized, err := (PolicyRequirementInput{
			Key:                requirement.Key,
			Kind:               requirement.Kind,
			Field:              requirement.Field,
			EvidenceKey:        requirement.EvidenceKey,
			Purpose:            requirement.Purpose,
			AllowNotApplicable: requirement.AllowNotApplicable,
		}).validate()
		if err != nil {
			return rebaseLogicalRequirementValidationError(err, requirementPath)
		}
		if requirement.Key != normalized.Key {
			return invalidArgumentPath(requirementPath+".key", "NONCANONICAL_VALUE", "key must not have surrounding whitespace")
		}
		if requirement.EvidenceKey != normalized.EvidenceKey {
			return invalidArgumentPath(requirementPath+".evidence_key", "NONCANONICAL_VALUE", "evidence_key must not have surrounding whitespace")
		}
		if requirement.Purpose != normalized.Purpose {
			return invalidArgumentPath(requirementPath+".purpose", "NONCANONICAL_VALUE", "purpose must not have surrounding whitespace")
		}
		seenKeys := keysByPolicy[requirement.PolicyID]
		if seenKeys == nil {
			seenKeys = make(map[string]struct{})
			keysByPolicy[requirement.PolicyID] = seenKeys
		}
		if _, exists := seenKeys[normalized.Key]; exists {
			return invalidArgumentPath(requirementPath+".key", "DUPLICATE_KEY", "must not contain duplicate keys")
		}
		if len(seenKeys) >= MaxPolicyRequirements {
			return NewError(CodeLimitExceeded, "too many requirements for a single policy", false,
				Detail{Field: requirementPath + ".policy_id", Code: "MAX_ITEMS", Message: fmt.Sprintf("maximum %d", MaxPolicyRequirements)})
		}
		seenKeys[normalized.Key] = struct{}{}
		if rules.reviewPurposes != nil {
			rules.reviewPurposes[normalized.Purpose] = struct{}{}
		}
	}
	return nil
}

func rebaseLogicalRequirementValidationError(err error, requirementPath string) error {
	domainErr, ok := err.(*Error)
	if !ok || len(domainErr.Details) == 0 {
		return err
	}
	detail := domainErr.Details[0]
	fieldPath := requirementPath
	if detail.Field != "" {
		fieldPath += "." + detail.Field
	}
	message := detail.Message
	if message == "" {
		message = domainErr.Message
	}
	return invalidArgumentPath(fieldPath, detail.Code, message)
}

// validateFrozenIssueVersion checks one frozen issue-version cursor against
// the version its issue will be restored at. Review targets, review requests,
// attempts, gate snapshots, and review approvals each freeze the issue
// version they observed, and a restored project has to be able to reach every
// one of them: a cursor above the issue's own version names a position the
// destination can never occupy, so a review target frozen there imports
// permanently stale and unclaimable (ISSUE-230).
//
// An issue that carries no version is not checked. That is the documented
// fallback of docs/07 §3: a version 1 document, or a version 2 document
// written before issues carried their version, restores every issue at
// DefaultLogicalIssueVersion while keeping its frozen cursors verbatim, and
// enforcing the ceiling there would reject documents that have always
// imported successfully.
func validateFrozenIssueVersion(path, issueID string, frozen int64, issueVersions map[string]int64) error {
	restored, carried := issueVersions[issueID]
	if !carried || frozen <= restored {
		return nil
	}
	return invalidArgumentPath(path, "INCONSISTENT_ISSUE_VERSION", "must not exceed the issue's own version")
}

// validateLogicalGateSnapshotBody validates the fields the two snapshot
// tables share. Fingerprint length matches the storage CHECK (64).
// JSON null is accepted alongside an array because the snapshot
// writer marshals a nil source-policy slice as null (a shape live rows
// really hold), and rewriting it to [] would change the canonical snapshot.
func validateLogicalGateSnapshotBody(path string, requirements, sourcePolicies json.RawMessage, fingerprint string, issueVersion int64, createdAt string, reviewPurposes map[string]struct{}) error {
	if !isJSONArrayOrNull(requirements) {
		return invalidArgumentPath(path+".requirements_json", "INVALID_JSON", "requirements_json must be a JSON array or null")
	}
	if err := validateLogicalWorkflowRequirements(path+".requirements_json", requirements, logicalRequirementRules{frozen: true, reviewPurposes: reviewPurposes}); err != nil {
		return err
	}
	if !isJSONArrayOrNull(sourcePolicies) {
		return invalidArgumentPath(path+".source_policies_json", "INVALID_JSON", "source_policies_json must be a JSON array or null")
	}
	if len(fingerprint) != 64 {
		return invalidArgumentPath(path+".fingerprint", "INVALID", "must be 64 characters")
	}
	if issueVersion < 1 {
		return invalidArgumentPath(path+".issue_version", "INVALID", "must be >= 1")
	}
	return validateUTCTimestamp(path+".created_at", createdAt)
}

// isJSONArray reports whether payload is a valid JSON array.
func isJSONArray(payload json.RawMessage) bool {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return false
	}
	return json.Valid(trimmed)
}

// isJSONArrayOrNull additionally accepts the literal null; see
// validateLogicalGateSnapshotBody for why snapshot blobs allow it.
func isJSONArrayOrNull(payload json.RawMessage) bool {
	return isJSONArray(payload) || string(bytes.TrimSpace(payload)) == "null"
}

func validateDecisionSupersedesGraph(decisions []LogicalDecision) error {
	byID := make(map[string]LogicalDecision, len(decisions))
	for _, decision := range decisions {
		byID[decision.ID] = decision
	}
	for index, decision := range decisions {
		path := fmt.Sprintf("$.decisions[%d].supersedes_id", index)
		if decision.SupersedesID == nil {
			continue
		}
		target, exists := byID[*decision.SupersedesID]
		if !exists {
			return invalidArgumentPath(path, "INVALID_REFERENCE", "supersedes_id must reference an included decision")
		}
		if decision.ID == *decision.SupersedesID {
			return invalidArgumentPath(path, "SUPERSEDES_SELF", "supersedes_id must not reference the decision itself")
		}
		if !sameDecisionScope(decision.IssueID, target.IssueID) {
			return invalidArgumentPath(path, "INVALID_REFERENCE", "supersedes_id must reference an included decision in the same issue scope")
		}
	}

	state := make(map[string]uint8, len(decisions))
	var visit func(string) (bool, string)
	visit = func(id string) (bool, string) {
		if state[id] == 1 {
			return true, id
		}
		if state[id] == 2 {
			return false, ""
		}
		state[id] = 1
		decision := byID[id]
		if decision.SupersedesID != nil {
			if cycle, _ := visit(*decision.SupersedesID); cycle {
				return true, id
			}
		}
		state[id] = 2
		return false, ""
	}
	for index, decision := range decisions {
		if state[decision.ID] != 0 {
			continue
		}
		if cycle, _ := visit(decision.ID); cycle {
			return invalidArgumentPath(fmt.Sprintf("$.decisions[%d].supersedes_id", index), "SUPERSEDES_CYCLE", "supersedes_id must not contain cycles")
		}
	}
	return nil
}

func sameDecisionScope(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func validateIncludedReviewEventPayloadTargets(
	events []LogicalEvent,
	reviewEvents []LogicalReviewEvent,
	targets map[string]LogicalReviewTarget,
	requests []LogicalReviewRequest,
) error {
	requestTargets := make(map[string]string, len(requests))
	for _, request := range requests {
		requestTargets[request.ID] = request.TargetID
	}

	for index, event := range events {
		if event.Source != LogicalEventSourceReview {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(event.Payload, &fields); err != nil || fields == nil {
			continue
		}
		requestRaw, present := fields["request_id"]
		if !present {
			continue
		}
		var requestID string
		if err := json.Unmarshal(requestRaw, &requestID); err != nil {
			continue
		}
		requestTarget, included := requestTargets[requestID]
		if !included {
			continue
		}
		if !ReviewEventType(event.EventType).Valid() {
			return invalidArgumentPath(fmt.Sprintf("$.events[%d].event_type", index), "INVALID_ENUM", "unsupported review event type for an included request")
		}
		if err := validateReviewPayloadTarget(fields, requestTarget, targets, fmt.Sprintf("$.events[%d].payload", index)); err != nil {
			return err
		}
	}

	for index, event := range reviewEvents {
		requestTarget, included := requestTargets[event.RequestID]
		if !included {
			continue
		}
		path := fmt.Sprintf("$.review_events[%d]", index)
		if event.TargetID != requestTarget {
			return invalidArgumentPath(path+".target_id", "INCONSISTENT_REFERENCE", "must equal the review request's target")
		}
		if err := validateOptionalReviewPayloadTarget(event.Payload, requestTarget, targets, path); err != nil {
			return err
		}
	}
	return nil
}

func validateOptionalReviewPayloadTarget(payload json.RawMessage, requestTarget string, targets map[string]LogicalReviewTarget, path string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil || fields == nil {
		return nil
	}
	if _, present := fields["target_id"]; !present {
		return nil
	}
	return validateReviewPayloadTarget(fields, requestTarget, targets, path+".payload")
}

func validateReviewPayloadTarget(fields map[string]json.RawMessage, requestTarget string, targets map[string]LogicalReviewTarget, path string) error {
	raw, present := fields["target_id"]
	targetPath := path + ".target_id"
	if !present {
		return invalidArgumentPath(targetPath, "REQUIRED", "target_id is required for an included review request")
	}
	trimmedTarget := bytes.TrimSpace(raw)
	if len(trimmedTarget) == 0 || trimmedTarget[0] != '"' {
		return invalidArgumentPath(targetPath, "INVALID_JSON_TYPE", "target_id must be a string")
	}
	var targetID string
	if err := json.Unmarshal(raw, &targetID); err != nil {
		return invalidArgumentPath(targetPath, "INVALID_JSON_TYPE", "target_id must be a string")
	}
	if _, err := ids.ParseStrict(targetID); err != nil {
		return invalidArgumentPath(targetPath, "INVALID_ULID", "target_id must be a canonical ULID")
	}
	if _, exists := targets[targetID]; !exists {
		return invalidArgumentPath(targetPath, "INVALID_REFERENCE", "target_id must name an included review target")
	}
	if targetID != requestTarget {
		return invalidArgumentPath(targetPath, "INCONSISTENT_REFERENCE", "must equal the review request's target")
	}
	return nil
}

func validateReviewRequestSupersedesGraph(requests []LogicalReviewRequest) error {
	byID := make(map[string]LogicalReviewRequest, len(requests))
	for _, request := range requests {
		byID[request.ID] = request
	}
	for index, request := range requests {
		path := fmt.Sprintf("$.review_requests[%d].supersedes_id", index)
		if request.SupersedesID == nil {
			continue
		}
		target, exists := byID[*request.SupersedesID]
		if !exists {
			return invalidArgumentPath(path, "INVALID_REFERENCE", "supersedes_id must reference an included review request")
		}
		if request.ID == *request.SupersedesID {
			return invalidArgumentPath(path, "SUPERSEDES_SELF", "supersedes_id must not reference the request itself")
		}
		if request.IssueID != target.IssueID {
			return invalidArgumentPath(path, "INVALID_REFERENCE", "supersedes_id must reference a review request in the same issue scope")
		}
	}

	state := make(map[string]uint8, len(requests))
	var visit func(string) bool
	visit = func(id string) bool {
		if state[id] == 1 {
			return true
		}
		if state[id] == 2 {
			return false
		}
		state[id] = 1
		request := byID[id]
		if request.SupersedesID != nil && visit(*request.SupersedesID) {
			return true
		}
		state[id] = 2
		return false
	}
	for index, request := range requests {
		if state[request.ID] != 0 {
			continue
		}
		if visit(request.ID) {
			return invalidArgumentPath(fmt.Sprintf("$.review_requests[%d].supersedes_id", index), "SUPERSEDES_CYCLE", "supersedes_id must not contain cycles")
		}
	}
	return nil
}

func validateBlocksAcyclicity(relations []LogicalRelation) error {
	adjacency := make(map[string][]string)
	for _, relation := range relations {
		if relation.Type != "blocks" {
			continue
		}
		adjacency[relation.SourceIssueID] = append(adjacency[relation.SourceIssueID], relation.TargetIssueID)
	}
	for node := range adjacency {
		if BlocksPathExists(node, node, func(n string) []string { return adjacency[n] }) {
			return invalidArgumentPath("$.relations", "BLOCKS_CYCLE", "blocks relation graph must be acyclic")
		}
	}
	return nil
}

func validateLogicalArtifactReferences(path, issueID string, references []string, artifactIDs map[string]struct{}, artifactIssueIDs map[string]string) error {
	for index, artifactID := range references {
		itemPath := fmt.Sprintf("%s[%d]", path, index)
		if err := validateReference(itemPath, artifactID, artifactIDs, "artifact"); err != nil {
			return err
		}
		if artifactIssueIDs[artifactID] != issueID {
			return invalidArgumentPath(itemPath, "INCONSISTENT_REFERENCE", "must reference an artifact on the same issue")
		}
	}
	return nil
}

func validateReference(path, target string, known map[string]struct{}, entity string) error {
	if _, exists := known[target]; !exists {
		return invalidArgumentPath(path, "INVALID_REFERENCE", "reference does not resolve to an included "+entity)
	}
	return nil
}

func decodeLogicalV3ArtifactMetadata(path string, encoded json.RawMessage) (json.RawMessage, error) {
	if encoded == nil {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 {
		return nil, invalidArgumentPath(path, "INVALID_JSON_TYPE", "v3 artifact metadata must be a JSON string or null")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] != '"' {
		return nil, invalidArgumentPath(path, "INVALID_JSON_TYPE", "v3 artifact metadata must be a JSON string or null")
	}
	var decoded string
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return nil, invalidArgumentPath(path, "INVALID_JSON_TYPE", "v3 artifact metadata must be a JSON string or null")
	}
	decodedBytes := []byte(decoded)
	if err := validateArtifactMetadata(path, decodedBytes); err != nil {
		return nil, err
	}
	if bytes.Equal(bytes.TrimSpace(decodedBytes), []byte("null")) {
		return nil, invalidArgumentPath(path, "INVALID_JSON_TYPE", "artifact metadata must be a JSON object")
	}
	result := make(json.RawMessage, len(decodedBytes))
	copy(result, decodedBytes)
	return result, nil
}

func validateArtifactMetadata(path string, metadata json.RawMessage) error {
	if metadata == nil {
		return nil
	}
	if len(metadata) > MaxArtifactMetadataBytes {
		return invalidArgumentPath(path, "MAX_BYTES", "artifact metadata exceeds the maximum size")
	}
	if !utf8.Valid(metadata) {
		return invalidArgumentPath(path, "INVALID_UTF8", "artifact metadata must contain valid UTF-8")
	}
	if !json.Valid(metadata) {
		return invalidArgumentPath(path, "INVALID_JSON", "artifact metadata must be valid JSON")
	}
	trimmed := bytes.TrimSpace(metadata)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return invalidArgumentPath(path, "INVALID_JSON_TYPE", "artifact metadata must be a JSON object")
	}
	if depth := sqliteArtifactMetadataNestingDepth(trimmed); depth > MaxSQLiteArtifactMetadataDepth {
		return invalidArgumentPath(path, "MAX_DEPTH", "artifact metadata nesting exceeds the SQLite json_valid storage limit")
	}
	return nil
}

// sqliteArtifactMetadataNestingDepth counts JSON containers in decoded
// artifact metadata, including the root object. Bracket characters inside
// JSON strings are opaque even when escaped; only structural brackets outside
// strings advance the depth.
func sqliteArtifactMetadataNestingDepth(metadata []byte) int {
	depth, maxDepth := 0, 0
	inString, escaped := false, false
	for _, char := range metadata {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch char {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
		case '{', '[':
			depth++
			if depth > maxDepth {
				maxDepth = depth
			}
		case '}', ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return maxDepth
}

// isJSONObject is stricter than isValidEventPayload: the normalized
// resource form is always an object, and SQLite's json_valid() would
// happily accept a bare string or number, so the domain is the only place
// that can hold the shape.
func isJSONObject(payload json.RawMessage) bool {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	return json.Valid(trimmed)
}

func isValidEventPayload(payload json.RawMessage) bool {
	if len(payload) == 0 {
		return false
	}
	return json.Valid(payload)
}

func validateCanonicalULID(path, value string) error {
	if _, err := ids.ParseStrict(value); err != nil {
		return invalidArgumentPath(path, "INVALID_ULID", "must be a canonical ULID")
	}
	return nil
}

func validateNullableCanonicalULID(path, value string) error {
	if strings.TrimSpace(value) == "" {
		return invalidArgumentPath(path, "REQUIRED", "cannot be blank")
	}
	return validateCanonicalULID(path, value)
}

func validateUTCTimestamp(path, value string) error {
	if err := requireNonEmptyString(path, value); err != nil {
		return err
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return invalidArgumentPath(path, "INVALID_TIMESTAMP", "must be a valid RFC3339 UTC timestamp")
	}
	if parsed.Location() != time.UTC {
		return invalidArgumentPath(path, "INVALID_TIMESTAMP", "must be a UTC timestamp")
	}
	return nil
}

func validateNullableUTCTimestamp(path, value string) error {
	if strings.TrimSpace(value) == "" {
		return invalidArgumentPath(path, "REQUIRED", "cannot be blank")
	}
	return validateUTCTimestamp(path, value)
}

func requireNonEmptyString(path, value string) error {
	if strings.TrimSpace(value) == "" {
		return invalidArgumentPath(path, "REQUIRED", "is required")
	}
	return nil
}

func validateNullableNonEmptyString(path, value string) error {
	if strings.TrimSpace(value) == "" {
		return invalidArgumentPath(path, "REQUIRED", "cannot be blank")
	}
	return nil
}

func unsupportedFormatVersionError(path string) *Error {
	return NewError(
		CodeUnsupportedFormatVersion,
		"unsupported format or version",
		false,
		Detail{Field: path, Code: "UNSUPPORTED_FORMAT_VERSION"},
	)
}

func unsupportedFieldError(path string) *Error {
	return NewError(
		CodeUnsupportedField,
		"unsupported field",
		false,
		Detail{Field: path, Code: "UNSUPPORTED_FIELD"},
	)
}

func invalidArgumentPath(path, code, message string) *Error {
	return NewError(
		CodeInvalidArgument,
		message,
		false,
		Detail{Field: path, Code: code},
	)
}

func unsupportedSessionReferenceError(path string) *Error {
	return invalidArgumentPath(path, "UNSUPPORTED_SESSION_REFERENCE", "must be null")
}

func decodeError(err error, path string) *Error {
	if err == nil {
		return nil
	}
	return NewError(
		CodeInvalidArgument,
		"malformed JSON document",
		false,
		Detail{Field: path, Code: "INVALID_JSON", Message: err.Error()},
	)
}

func joinPath(base, field string) string {
	if base == "$" {
		return "$" + "." + field
	}
	return base + "." + field
}

func sortConflicts(conflicts []LogicalProjectImportConflict) {
	sort.SliceStable(conflicts, func(i, j int) bool {
		if conflicts[i].Code != conflicts[j].Code {
			return conflicts[i].Code < conflicts[j].Code
		}
		if conflicts[i].Field != conflicts[j].Field {
			return conflicts[i].Field < conflicts[j].Field
		}
		return conflicts[i].Message < conflicts[j].Message
	})
}

// AddDestinationConflicts appends deterministic import conflicts for a nonempty destination.
func AddDestinationConflicts(plan *LogicalProjectImportPlan, conflictCode, message, field string) {
	plan.DryRun.Conflicts = append(plan.DryRun.Conflicts, LogicalProjectImportConflict{Code: conflictCode, Message: message, Field: field})
	sortConflicts(plan.DryRun.Conflicts)
}
