package domain_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"rhizome-mcp/internal/domain"
)

// buildGatesDocument returns a v2 document carrying one finished attempt,
// one review target/request pair, and a gates namespace with one policy,
// one evidence record, and one approval. mutate may adjust the namespace
// before the document is rendered.
func buildGatesDocument(mutate func(namespace map[string]any)) []byte {
	attemptID := ulid.Make().String()
	policyID := ulid.Make().String()
	targetID := ulid.Make().String()
	requestID := ulid.Make().String()
	evidenceID := ulid.Make().String()
	approvalID := ulid.Make().String()
	fingerprint := strings.Repeat("a", 64)
	return buildLogicalProjectDocument(func(document map[string]any) {
		document["version"] = 2
		issueID := document["issues"].([]any)[0].(map[string]any)["id"]
		document["attempts"] = []any{map[string]any{
			"id":                        attemptID,
			"issue_id":                  issueID,
			"session_id":                nil,
			"agent_label":               nil,
			"kind":                      "work",
			"status":                    "completed",
			"issue_version_at_start":    1,
			"context_event_id_at_start": 0,
			"lease_expires_at":          "2026-07-17T18:24:07Z",
			"started_at":                "2026-07-17T18:24:07Z",
			"last_heartbeat_at":         "2026-07-17T18:24:07Z",
			"finished_at":               "2026-07-17T18:24:08Z",
			"result_summary":            nil,
			"next_steps":                []any{},
			"verification":              []any{},
			"failure_reason_code":       nil,
			"interruption_reason_code":  nil,
			"reason_details":            nil,
		}}
		document["review_targets"] = []any{map[string]any{
			"id": targetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0,
			"artifact_ids": []any{}, "purposes": []any{"implementation", "security"},
			"created_at": "2026-07-17T18:24:07Z",
		}}
		document["review_requests"] = []any{map[string]any{
			"id": requestID, "target_id": targetID, "issue_id": issueID,
			"target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{},
			"purposes": []any{"implementation", "security"},
			"status":   "approved", "supersedes_id": nil,
			"created_at": "2026-07-17T18:24:07Z", "resolved_at": "2026-07-17T18:24:08Z",
		}}
		namespace := map[string]any{
			"version": 1,
			"policies": []any{map[string]any{
				"id":                policyID,
				"selector_json":     map[string]any{"issue_types": []any{"task"}},
				"requirements_json": []any{map[string]any{"key": "impl", "kind": "attempt_evidence", "evidence_key": "impl"}},
				"status":            "active",
				"version":           1,
				"created_at":        "2026-07-17T18:24:07Z",
				"updated_at":        "2026-07-17T18:24:07Z",
			}},
			"policy_events": []any{map[string]any{
				"source_id": 1, "policy_id": policyID, "event_type": "policy_created",
				"session_id": nil, "prior_version": nil, "new_version": 1,
				"payload": map[string]any{}, "created_at": "2026-07-17T18:24:07Z",
			}},
			"attempt_snapshots": []any{map[string]any{
				"attempt_id":           attemptID,
				"requirements_json":    []any{},
				"source_policies_json": nil,
				"fingerprint":          fingerprint,
				"issue_version":        1,
				"created_at":           "2026-07-17T18:24:07Z",
			}},
			"review_target_snapshots": []any{},
			"evidence": []any{map[string]any{
				"id": evidenceID, "attempt_id": attemptID, "issue_id": issueID,
				"key": "impl", "result": "satisfied", "summary": "Implemented",
				"details": nil, "artifact_ids": []any{}, "version": 1,
				"created_at": "2026-07-17T18:24:07Z", "updated_at": "2026-07-17T18:24:07Z",
			}},
			"evidence_events": []any{},
			"review_approvals": []any{map[string]any{
				"id": approvalID, "issue_id": issueID, "target_id": targetID,
				"request_id": requestID, "attempt_id": attemptID, "purpose": "security",
				"target_issue_version": 1, "target_event_id": 0, "version": 1,
				"created_at": "2026-07-17T18:24:08Z",
			}},
		}
		if mutate != nil {
			mutate(namespace)
		}
		document["extensions"] = map[string]any{"gates": namespace}
	})
}

// TestLogicalProjectGatesExtensionIsVersionGated: v1's frozen key table has
// no extensions map, so a v1 document cannot smuggle gate state in.
func TestLogicalProjectGatesExtensionIsVersionGated(t *testing.T) {
	payload := buildLogicalProjectDocument(func(document map[string]any) {
		document["version"] = 1
		document["extensions"] = map[string]any{"gates": map[string]any{"version": 1}}
	})
	_, err := domain.ParseLogicalProjectImportPlan(payload)
	assertDomainErrorDetail(t, err, domain.CodeUnsupportedField, domain.CodeUnsupportedField, "$.extensions")
}

func TestLogicalProjectGatesExtensionCaseVariantAliases(t *testing.T) {
	t.Run("single top-level alias is accepted", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			namespace["Policies"] = namespace["policies"]
			delete(namespace, "policies")
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("single top-level alias rejected: %v", err)
		}
	})

	t.Run("conflicting top-level aliases are rejected", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			namespace["Policies"] = namespace["policies"]
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_KEY", "$.extensions.gates.policies")
	})

	t.Run("single nested alias is accepted", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			policies := namespace["policies"].([]any)
			policy := policies[0].(map[string]any)
			policy["ID"] = policy["id"]
			delete(policy, "id")
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("single nested alias rejected: %v", err)
		}
	})

	t.Run("conflicting nested aliases are rejected", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			policies := namespace["policies"].([]any)
			policy := policies[0].(map[string]any)
			policy["ID"] = policy["id"]
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_KEY", "$.extensions.gates.policies[0].id")
	})

	t.Run("opaque selector JSON preserves case-distinct keys", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			policies := namespace["policies"].([]any)
			policy := policies[0].(map[string]any)
			policy["selector_json"] = map[string]any{"issue_types": []any{"task"}, "Issue_Types": []any{"bug"}}
		})
		plan, err := domain.ParseLogicalProjectImportPlan(payload)
		if err != nil {
			t.Fatalf("case-distinct opaque JSON rejected: %v", err)
		}
		gates, err := plan.Document.DecodeGatesExtension()
		if err != nil {
			t.Fatal(err)
		}
		raw := string(gates.Policies[0].SelectorJSON)
		if !json.Valid(gates.Policies[0].SelectorJSON) || !strings.Contains(raw, `"issue_types"`) || !strings.Contains(raw, `"Issue_Types"`) {
			t.Fatalf("opaque selector JSON changed: %s", raw)
		}
	})
}

// TestLogicalProjectGatesExtensionRoundTripsThroughParse: a well-formed
// namespace parses, is counted in the dry run, and mints destination IDs
// for its identified records.
func TestLogicalProjectGatesExtensionRoundTripsThroughParse(t *testing.T) {
	plan, err := domain.ParseLogicalProjectImportPlan(buildGatesDocument(nil))
	if err != nil {
		t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
	}
	counts := plan.DryRun.Counts
	if counts.WorkflowPolicies != 1 || counts.WorkflowPolicyEvents != 1 || counts.AttemptGateSnapshots != 1 ||
		counts.GateEvidence != 1 || counts.ReviewApprovals != 1 {
		t.Fatalf("gate counts = %+v", counts)
	}
	destinationIDs, err := domain.NewLogicalProjectImportDestinationIDs(plan.Document, func() (string, error) {
		return ulid.Make().String(), nil
	})
	if err != nil {
		t.Fatalf("NewLogicalProjectImportDestinationIDs() error = %v", err)
	}
	if len(destinationIDs.WorkflowPolicyIDs) != 1 || len(destinationIDs.GateEvidenceIDs) != 1 || len(destinationIDs.ReviewApprovalIDs) != 1 {
		t.Fatalf("gate destination IDs = %#v", destinationIDs)
	}
}

// TestLogicalProjectGatesExtensionRejectsBrokenReferences pins the
// referential and consistency rules a hand-crafted namespace must satisfy.
func TestLogicalProjectGatesExtensionRejectsBrokenReferences(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(namespace map[string]any)
	}{
		{name: "policy event names an unknown policy", mutate: func(namespace map[string]any) {
			namespace["policy_events"].([]any)[0].(map[string]any)["policy_id"] = ulid.Make().String()
		}},
		{name: "evidence issue does not match its attempt's issue", mutate: func(namespace map[string]any) {
			namespace["evidence"].([]any)[0].(map[string]any)["issue_id"] = ulid.Make().String()
		}},
		{name: "approval duplicates a request purpose", mutate: func(namespace map[string]any) {
			approvals := namespace["review_approvals"].([]any)
			duplicate := map[string]any{}
			for key, value := range approvals[0].(map[string]any) {
				duplicate[key] = value
			}
			duplicate["id"] = ulid.Make().String()
			namespace["review_approvals"] = append(approvals, duplicate)
		}},
		{name: "snapshot fingerprint has the wrong length", mutate: func(namespace map[string]any) {
			namespace["attempt_snapshots"].([]any)[0].(map[string]any)["fingerprint"] = "short"
		}},
		{name: "unsupported namespace version", mutate: func(namespace map[string]any) {
			namespace["version"] = 2
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := domain.ParseLogicalProjectImportPlan(buildGatesDocument(tt.mutate)); err == nil {
				t.Fatal("ParseLogicalProjectImportPlan() succeeded, want a validation error")
			}
		})
	}
}

// TestLogicalProjectReviewPurposesValidateWhenPresent: a malformed purposes
// list on a review target is rejected; an absent one is the compatibility
// default and parses.
func TestLogicalProjectReviewPurposesValidateWhenPresent(t *testing.T) {
	bad := buildGatesDocument(nil)
	badDocument := strings.Replace(string(bad), `"implementation",`, `"implementation","implementation",`, 1)
	if _, err := domain.ParseLogicalProjectImportPlan([]byte(badDocument)); err == nil {
		t.Fatal("duplicate purpose accepted, want a validation error")
	}
}

func TestLogicalProjectGatesPolicyRequirementEvidenceKeyValidation(t *testing.T) {
	t.Run("rejects NUL evidence_key", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			requirement := namespace["policies"].([]any)[0].(map[string]any)["requirements_json"].([]any)[0].(map[string]any)
			requirement["evidence_key"] = "impl\x00bad"
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "NUL_NOT_ALLOWED", "$.extensions.gates.policies[0].requirements_json[0].evidence_key")
	})

	t.Run("rejects blank evidence_key", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			requirement := namespace["policies"].([]any)[0].(map[string]any)["requirements_json"].([]any)[0].(map[string]any)
			requirement["evidence_key"] = "  "
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "REQUIRED", "$.extensions.gates.policies[0].requirements_json[0].evidence_key")
	})

	t.Run("accepts valid evidence_key", func(t *testing.T) {
		payload := buildGatesDocument(nil)
		var source map[string]any
		if err := json.Unmarshal(payload, &source); err != nil {
			t.Fatal(err)
		}
		sourceGates := source["extensions"].(map[string]any)["gates"].(map[string]any)
		sourcePolicy := sourceGates["policies"].([]any)[0].(map[string]any)
		wantRequirements, err := json.Marshal(sourcePolicy["requirements_json"])
		if err != nil {
			t.Fatal(err)
		}
		plan, err := domain.ParseLogicalProjectImportPlan(payload)
		if err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
		gates, err := plan.Document.DecodeGatesExtension()
		if err != nil {
			t.Fatalf("DecodeGatesExtension() error = %v", err)
		}
		if len(gates.Policies) != 1 || string(gates.Policies[0].RequirementsJSON) == "" {
			t.Fatalf("valid policy requirements = %#v", gates.Policies)
		}
		if string(gates.Policies[0].RequirementsJSON) != string(wantRequirements) {
			t.Fatalf("requirements_json changed: got %s, want %s", gates.Policies[0].RequirementsJSON, wantRequirements)
		}
	})
}

func TestLogicalProjectRequirementValidation(t *testing.T) {
	const policy = "01ARZ3NDEKTSV4RRFFQ69G5GA3"
	makeDocument := func(section string, requirements any) []byte {
		return buildGatesDocument(func(gates map[string]any) {
			if section == "review_target_snapshots" {
				gates[section] = []any{map[string]any{
					"target_id":            gates["review_approvals"].([]any)[0].(map[string]any)["target_id"],
					"source_policies_json": nil, "fingerprint": strings.Repeat("b", 64),
					"issue_version": 1, "created_at": "2026-07-17T18:24:06Z",
				}}
			}
			gates[section].([]any)[0].(map[string]any)["requirements_json"] = requirements
		})
	}
	for _, section := range []string{"policies", "attempt_snapshots", "review_target_snapshots"} {
		for _, field := range []string{"key", "purpose", "evidence_key"} {
			if section == "review_target_snapshots" && field == "evidence_key" {
				continue
			}
			req := map[string]any{"key": "tests", "kind": "review_approval", "purpose": "security"}
			if field == "evidence_key" {
				req = map[string]any{"key": "tests", "kind": "attempt_evidence", "evidence_key": "tests"}
			}
			if section != "policies" {
				req["policy_id"] = policy
			}
			req[field] = "\t" + req[field].(string) + "\u00a0"
			_, err := domain.ParseLogicalProjectImportPlan(makeDocument(section, []any{req}))
			assertDetail(t, err, "NONCANONICAL_VALUE", "$.extensions.gates."+section+"[0].requirements_json[0]."+field)
		}
	}
	approval := func(id, key, purpose string) map[string]any {
		return map[string]any{"policy_id": id, "key": key, "kind": "review_approval", "purpose": purpose}
	}
	const section = "review_target_snapshots"
	const path = "$.extensions.gates.review_target_snapshots[0].requirements_json"
	for _, tc := range []struct {
		requirements []any
		code, field  string
	}{
		{[]any{nil}, "INVALID_JSON_TYPE", path + "[0]"},
		{[]any{approval("invalid", "a", "security")}, "INVALID_ULID", path + "[0].policy_id"},
		{[]any{approval(policy, "a", "x\x00y")}, "NUL_NOT_ALLOWED", path + "[0].purpose"},
		{[]any{map[string]any{"policy_id": policy, "key": "tests", "kind": "attempt_evidence", "evidence_key": "tests"}}, "INVALID_ENUM", path + "[0].kind"},
		{[]any{approval(policy, "a", "security"), approval(policy, "a", "security")}, "DUPLICATE_KEY", path + "[1].key"},
		{[]any{approval(policy, "a", "design")}, "INCONSISTENT_REFERENCE", "$.review_requests[0].purposes"},
	} {
		_, err := domain.ParseLogicalProjectImportPlan(makeDocument(section, tc.requirements))
		assertDetail(t, err, tc.code, tc.field)
	}
	requirements := []any{approval(ulid.Make().String(), "key0", "security")}
	for i := range domain.MaxPolicyRequirements {
		requirements = append(requirements, approval(policy, fmt.Sprintf("key%d", i), "security"))
	}
	for _, name := range []string{"attempt_snapshots", section} {
		for _, valid := range []any{nil, []any{}, requirements} {
			if _, err := domain.ParseLogicalProjectImportPlan(makeDocument(name, valid)); err != nil {
				t.Fatalf("%s rejected valid historical snapshot: %v", name, err)
			}
		}
		_, err := domain.ParseLogicalProjectImportPlan(makeDocument(name, append(requirements, approval(policy, "extra", "security"))))
		assertDomainErrorDetail(t, err, domain.CodeLimitExceeded, "MAX_ITEMS", "$.extensions.gates."+name+"[0].requirements_json[51].policy_id")
	}
}

func TestLogicalProjectAttemptListEntryValidation(t *testing.T) {
	tests := []struct {
		name   string
		field  string
		value  []any
		wantAt string
	}{
		{name: "null next step", field: "next_steps", value: []any{nil}, wantAt: "$.attempts[0].next_steps[0]"},
		{name: "blank next step", field: "next_steps", value: []any{"  "}, wantAt: "$.attempts[0].next_steps[0]"},
		{name: "null verification", field: "verification", value: []any{nil}, wantAt: "$.attempts[0].verification[0]"},
		{name: "empty verification", field: "verification", value: []any{""}, wantAt: "$.attempts[0].verification[0]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := buildGatesDocument(func(namespace map[string]any) {
				_ = namespace
			})
			var document map[string]any
			if err := json.Unmarshal(payload, &document); err != nil {
				t.Fatal(err)
			}
			attempt := document["attempts"].([]any)[0].(map[string]any)
			attempt[tt.field] = tt.value
			payload, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			_, err = domain.ParseLogicalProjectImportPlan(payload)
			assertDetail(t, err, "REQUIRED", tt.wantAt)
		})
	}

	t.Run("blank attempt note next step", func(t *testing.T) {
		payload := buildGatesDocument(func(namespace map[string]any) {
			_ = namespace
		})
		var document map[string]any
		if err := json.Unmarshal(payload, &document); err != nil {
			t.Fatal(err)
		}
		attemptID := document["attempts"].([]any)[0].(map[string]any)["id"].(string)
		document["attempt_notes"] = []any{map[string]any{
			"id": ulid.Make().String(), "attempt_id": attemptID, "kind": "checkpoint",
			"content": "checkpoint", "next_steps": []any{" "}, "important": false,
			"created_at": "2026-07-17T18:24:08Z",
		}}
		payload, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		_, err = domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "REQUIRED", "$.attempt_notes[0].next_steps[0]")
	})
}

func TestLogicalProjectGatesApprovalConsistency(t *testing.T) {
	buildWithDoc := func(mutate func(document map[string]any)) []byte {
		payload := buildGatesDocument(nil)
		var document map[string]any
		if err := json.Unmarshal(payload, &document); err != nil {
			t.Fatal(err)
		}
		mutate(document)
		encoded, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}

	for _, status := range []string{"cancelled", "open", "changes_requested", "blocked", "superseded"} {
		t.Run("rejects non-approved request status "+status, func(t *testing.T) {
			payload := buildWithDoc(func(document map[string]any) {
				document["review_requests"].([]any)[0].(map[string]any)["status"] = status
			})
			_, err := domain.ParseLogicalProjectImportPlan(payload)
			assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.extensions.gates.review_approvals[0].request_id")
		})
	}

	t.Run("rejects purpose outside request purposes", func(t *testing.T) {
		payload := buildWithDoc(func(document map[string]any) {
			gates := document["extensions"].(map[string]any)["gates"].(map[string]any)
			gates["review_approvals"].([]any)[0].(map[string]any)["purpose"] = "design"
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.extensions.gates.review_approvals[0].purpose")
	})

	t.Run("rejects purpose outside omitted default purposes", func(t *testing.T) {
		payload := buildWithDoc(func(document map[string]any) {
			delete(document["review_requests"].([]any)[0].(map[string]any), "purposes")
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.extensions.gates.review_approvals[0].purpose")
	})

	t.Run("rejects noncanonical padded approval purpose", func(t *testing.T) {
		payload := buildWithDoc(func(document map[string]any) {
			gates := document["extensions"].(map[string]any)["gates"].(map[string]any)
			gates["review_approvals"].([]any)[0].(map[string]any)["purpose"] = " security "
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.extensions.gates.review_approvals[0].purpose")
	})

	t.Run("rejects approving attempt from another issue", func(t *testing.T) {
		otherIssueID := ulid.Make().String()
		otherAttemptID := ulid.Make().String()
		payload := buildWithDoc(func(document map[string]any) {
			otherIssue := map[string]any{
				"id": otherIssueID, "type": "task", "title": "Other issue",
				"description": nil, "acceptance_criteria": nil, "status": "ready",
				"priority": "medium", "parent_id": nil, "blocked_reason": nil,
				"created_by_session_id": nil, "created_at": "2026-07-17T18:24:06Z",
				"updated_at": "2026-07-17T18:24:06Z", "closed_at": nil,
			}
			otherAttempt := map[string]any{
				"id": otherAttemptID, "issue_id": otherIssueID, "session_id": nil, "agent_label": nil,
				"kind": "work", "status": "completed", "issue_version_at_start": 1, "context_event_id_at_start": 0,
				"lease_expires_at": "2026-07-17T18:24:07Z", "started_at": "2026-07-17T18:24:07Z",
				"last_heartbeat_at": "2026-07-17T18:24:07Z", "finished_at": "2026-07-17T18:24:08Z",
				"result_summary": nil, "next_steps": []any{}, "verification": []any{},
				"failure_reason_code": nil, "interruption_reason_code": nil, "reason_details": nil,
			}
			document["issues"] = append(document["issues"].([]any), otherIssue)
			document["attempts"] = append(document["attempts"].([]any), otherAttempt)
			gates := document["extensions"].(map[string]any)["gates"].(map[string]any)
			gates["review_approvals"].([]any)[0].(map[string]any)["attempt_id"] = otherAttemptID
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.extensions.gates.review_approvals[0].attempt_id")
	})

	t.Run("accepts sparse legacy history with mismatched cursors and padded request purposes", func(t *testing.T) {
		payload := buildWithDoc(func(document map[string]any) {
			document["events"] = []any{
				map[string]any{
					"source_id": 1, "issue_id": document["issues"].([]any)[0].(map[string]any)["id"],
					"event_type": "issue_updated", "session_id": nil, "attempt_id": nil,
					"payload": map[string]any{}, "created_at": "2026-07-17T18:24:07Z", "source": "issue",
				},
			}
			document["review_outcomes"] = []any{}
			document["review_requests"].([]any)[0].(map[string]any)["purposes"] = []any{" security ", "implementation"}
			gates := document["extensions"].(map[string]any)["gates"].(map[string]any)
			gates["review_approvals"].([]any)[0].(map[string]any)["target_event_id"] = 1
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("valid sparse legacy history rejected: %v", err)
		}
	})

	t.Run("accepts omitted request purposes with implementation approval", func(t *testing.T) {
		payload := buildWithDoc(func(document map[string]any) {
			delete(document["review_targets"].([]any)[0].(map[string]any), "purposes")
			delete(document["review_requests"].([]any)[0].(map[string]any), "purposes")
			gates := document["extensions"].(map[string]any)["gates"].(map[string]any)
			gates["review_approvals"].([]any)[0].(map[string]any)["purpose"] = "implementation"
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("omitted default request purposes with implementation approval rejected: %v", err)
		}
	})
}

func TestMarshalLogicalProjectDocumentApprovalVersionSelection(t *testing.T) {
	decodeGatesDoc := func(t *testing.T, version int, mutate func(namespace map[string]any)) domain.LogicalProjectDocument {
		t.Helper()
		payload := buildGatesDocument(mutate)
		var doc domain.LogicalProjectDocument
		if err := json.Unmarshal(payload, &doc); err != nil {
			t.Fatal(err)
		}
		doc.Version = version
		return doc
	}

	for _, startVersion := range []int{2, 3} {
		t.Run(fmt.Sprintf("v%d approval known_stale promotes to v4 and round-trips", startVersion), func(t *testing.T) {
			doc := decodeGatesDoc(t, startVersion, func(namespace map[string]any) {
				namespace["review_approvals"].([]any)[0].(map[string]any)["known_stale"] = true
			})
			wire, err := domain.MarshalLogicalProjectDocument(doc)
			if err != nil {
				t.Fatalf("MarshalLogicalProjectDocument() error = %v", err)
			}
			plan, err := domain.ParseLogicalProjectImportPlan(wire)
			if err != nil {
				t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
			}
			if plan.Document.Version != 4 {
				t.Fatalf("parsed version = %d, want 4", plan.Document.Version)
			}
			gates, err := plan.Document.DecodeGatesExtension()
			if err != nil {
				t.Fatal(err)
			}
			if !gates.ReviewApprovals[0].KnownStale {
				t.Fatal("known_stale marker was lost during v4 promotion")
			}
		})

		t.Run(fmt.Sprintf("v%d approval future_cursor_offset promotes to v4 and round-trips", startVersion), func(t *testing.T) {
			doc := decodeGatesDoc(t, startVersion, func(namespace map[string]any) {
				approval := namespace["review_approvals"].([]any)[0].(map[string]any)
				approval["target_event_id"] = 3
				approval["future_cursor_offset"] = 2
			})
			wire, err := domain.MarshalLogicalProjectDocument(doc)
			if err != nil {
				t.Fatalf("MarshalLogicalProjectDocument() error = %v", err)
			}
			plan, err := domain.ParseLogicalProjectImportPlan(wire)
			if err != nil {
				t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
			}
			if plan.Document.Version != 4 {
				t.Fatalf("parsed version = %d, want 4", plan.Document.Version)
			}
			gates, err := plan.Document.DecodeGatesExtension()
			if err != nil {
				t.Fatal(err)
			}
			if gates.ReviewApprovals[0].FutureCursorOffset != 2 {
				t.Fatalf("future_cursor_offset = %d, want 2", gates.ReviewApprovals[0].FutureCursorOffset)
			}
		})

		for _, tc := range []struct {
			name      string
			mutate    func(doc *domain.LogicalProjectDocument, namespace map[string]any)
			wantErr   string
			wantCode  string
			wantField string
		}{
			{
				name: "negative implied source head (offset > target_event_id)",
				mutate: func(_ *domain.LogicalProjectDocument, namespace map[string]any) {
					approval := namespace["review_approvals"].([]any)[0].(map[string]any)
					approval["target_event_id"] = 1
					approval["future_cursor_offset"] = 2
				},
				wantErr:   domain.CodeInvalidArgument,
				wantCode:  "INVALID",
				wantField: "$.extensions.gates.review_approvals[0].future_cursor_offset",
			},
			{
				name: "implied source head behind retained event",
				mutate: func(_ *domain.LogicalProjectDocument, namespace map[string]any) {
					approval := namespace["review_approvals"].([]any)[0].(map[string]any)
					approval["target_event_id"] = 1
					approval["future_cursor_offset"] = 1
				},
				wantErr:   domain.CodeInvalidArgument,
				wantCode:  "INVALID",
				wantField: "$.extensions.gates.review_approvals[0].future_cursor_offset",
			},
			{
				name: "guaranteed destination overflow",
				mutate: func(doc *domain.LogicalProjectDocument, namespace map[string]any) {
					doc.Events[0].SourceID = 0
					approval := namespace["review_approvals"].([]any)[0].(map[string]any)
					approval["target_event_id"] = math.MaxInt64
					approval["future_cursor_offset"] = math.MaxInt64
				},
				wantErr:   domain.CodeLimitExceeded,
				wantCode:  "MAX_CURSOR",
				wantField: "$.extensions.gates.review_approvals[0].future_cursor_offset",
			},
			{
				name: "unmarked future approval beyond inferred head",
				mutate: func(_ *domain.LogicalProjectDocument, namespace map[string]any) {
					approvals := namespace["review_approvals"].([]any)
					first := approvals[0].(map[string]any)
					first["target_event_id"] = 3
					first["future_cursor_offset"] = 2
					second := map[string]any{}
					for key, value := range first {
						second[key] = value
					}
					second["id"] = ulid.Make().String()
					second["purpose"] = "implementation"
					delete(second, "future_cursor_offset")
					namespace["review_approvals"] = append(approvals, second)
				},
				wantErr:   domain.CodeInvalidArgument,
				wantCode:  "INCONSISTENT_VALUE",
				wantField: "$.extensions.gates.review_approvals[1].target_event_id",
			},
			{
				name: "request beyond inferred head without stale markers",
				mutate: func(doc *domain.LogicalProjectDocument, namespace map[string]any) {
					approval := namespace["review_approvals"].([]any)[0].(map[string]any)
					approval["target_event_id"] = 3
					approval["future_cursor_offset"] = 2
					doc.ReviewRequests[0].TargetEventID = 2
				},
				wantErr:   domain.CodeInvalidArgument,
				wantCode:  "INCONSISTENT_VALUE",
				wantField: "$.review_requests[0].target_event_id",
			},
		} {
			t.Run(fmt.Sprintf("v%d rejects invalid future cursor: %s", startVersion, tc.name), func(t *testing.T) {
				doc := decodeGatesDoc(t, startVersion, nil)
				var namespace map[string]any
				if err := json.Unmarshal(doc.Extensions[domain.LogicalGatesExtensionKey], &namespace); err != nil {
					t.Fatal(err)
				}
				tc.mutate(&doc, namespace)
				rawGates, err := json.Marshal(namespace)
				if err != nil {
					t.Fatal(err)
				}
				doc.Extensions[domain.LogicalGatesExtensionKey] = rawGates

				_, err = domain.ResolveLogicalProjectExportVersion(doc)
				assertDomainErrorDetail(t, err, tc.wantErr, tc.wantCode, tc.wantField)

				_, err = domain.MarshalLogicalProjectDocument(doc)
				assertDomainErrorDetail(t, err, tc.wantErr, tc.wantCode, tc.wantField)
			})
		}
	}

	t.Run("metadata alone retains v3", func(t *testing.T) {
		doc := decodeGatesDoc(t, 2, nil)
		doc.Artifacts = []domain.LogicalArtifact{{Metadata: json.RawMessage(`{"k":"v"}`)}}
		version, err := domain.ResolveLogicalProjectExportVersion(doc)
		if err != nil || version != 3 {
			t.Fatalf("ResolveLogicalProjectExportVersion() = (%d, %v), want (3, nil)", version, err)
		}
	})

	t.Run("request staleness alone selects v4", func(t *testing.T) {
		doc := decodeGatesDoc(t, 2, nil)
		doc.ReviewRequests[0].KnownStale = true
		version, err := domain.ResolveLogicalProjectExportVersion(doc)
		if err != nil || version != 4 {
			t.Fatalf("ResolveLogicalProjectExportVersion() = (%d, %v), want (4, nil)", version, err)
		}
	})

	t.Run("opaque custom extension preserved without version bump", func(t *testing.T) {
		doc := decodeGatesDoc(t, 2, nil)
		rawCustom := json.RawMessage(`{"known_stale":true,"Nested":{"a":1}}`)
		doc.Extensions["custom"] = rawCustom
		version, err := domain.ResolveLogicalProjectExportVersion(doc)
		if err != nil || version != 2 {
			t.Fatalf("ResolveLogicalProjectExportVersion() = (%d, %v), want (2, nil)", version, err)
		}
		wire, err := domain.MarshalLogicalProjectDocument(doc)
		if err != nil {
			t.Fatal(err)
		}
		var parsed map[string]json.RawMessage
		if err := json.Unmarshal(wire, &parsed); err != nil {
			t.Fatal(err)
		}
		var extensions map[string]json.RawMessage
		if err := json.Unmarshal(parsed["extensions"], &extensions); err != nil {
			t.Fatal(err)
		}
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, extensions["custom"]); err != nil {
			t.Fatal(err)
		}
		if compacted.String() != string(rawCustom) {
			t.Fatalf("custom extension changed: got %s, want %s", compacted.String(), rawCustom)
		}
	})

	for _, tc := range []struct {
		name      string
		rawGates  string
		wantErr   string
		wantCode  string
		wantField string
	}{
		{
			name:      "known_stale null",
			rawGates:  `{"version":1,"review_approvals":[{"known_stale":null}]}`,
			wantErr:   domain.CodeInvalidArgument,
			wantCode:  "INVALID_JSON_TYPE",
			wantField: "$.extensions.gates.review_approvals[0].known_stale",
		},
		{
			name:      "future_cursor_offset zero",
			rawGates:  `{"version":1,"review_approvals":[{"future_cursor_offset":0}]}`,
			wantErr:   domain.CodeInvalidArgument,
			wantCode:  "INVALID",
			wantField: "$.extensions.gates.review_approvals[0].future_cursor_offset",
		},
		{
			name:      "case variant Known_Stale",
			rawGates:  `{"version":1,"review_approvals":[{"Known_Stale":true}]}`,
			wantErr:   domain.CodeInvalidArgument,
			wantCode:  "UNKNOWN_KEY",
			wantField: "$.extensions.gates.review_approvals[0].Known_Stale",
		},
		{
			name:      "unsupported gates version",
			rawGates:  `{"version":2}`,
			wantErr:   domain.CodeUnsupportedFormatVersion,
			wantCode:  domain.CodeUnsupportedFormatVersion,
			wantField: "$.extensions.gates.version",
		},
		{
			name:     "invalid JSON",
			rawGates: `{not-json`,
		},
	} {
		t.Run("malformed gates fails marshal: "+tc.name, func(t *testing.T) {
			doc := domain.LogicalProjectDocument{
				Format:     "rhizome-logical-project",
				Version:    2,
				Extensions: map[string]json.RawMessage{domain.LogicalGatesExtensionKey: json.RawMessage(tc.rawGates)},
			}
			_, err := domain.MarshalLogicalProjectDocument(doc)
			if err == nil {
				t.Fatal("MarshalLogicalProjectDocument() succeeded, want validation error")
			}
			if tc.wantCode != "" {
				assertDomainErrorDetail(t, err, tc.wantErr, tc.wantCode, tc.wantField)
			}
		})
	}

	for _, version := range []int{2, 3} {
		for _, field := range []string{"known_stale", "future_cursor_offset"} {
			t.Run(fmt.Sprintf("strict import rejects v4 approval field %s on v%d", field, version), func(t *testing.T) {
				payload := buildGatesDocument(func(namespace map[string]any) {
					approval := namespace["review_approvals"].([]any)[0].(map[string]any)
					if field == "known_stale" {
						approval[field] = true
					} else {
						approval[field] = 1
					}
				})
				var raw map[string]any
				if err := json.Unmarshal(payload, &raw); err != nil {
					t.Fatal(err)
				}
				raw["version"] = version
				wire, err := json.Marshal(raw)
				if err != nil {
					t.Fatal(err)
				}
				_, err = domain.ParseLogicalProjectImportPlan(wire)
				assertDetail(t, err, "UNKNOWN_KEY", "$.extensions.gates.review_approvals[0]."+field)
			})
		}
	}
}
