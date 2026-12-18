package mcp_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"rhizome-mcp/internal/adapters/mcp"
)

// TestOutputSchemaConformance implements ISSUE-199 AC1: success() always
// passes a nil typed output to the go-sdk (see success() in adapter.go), so
// the SDK's own output-schema validation path never runs -- a declared
// output schema can drift from what a handler actually returns with nothing
// catching it. This test drives every registered tool -- and, where a tool
// accepts a view parameter, each view variant -- through a single coherent
// fixture scenario via the in-process client, resolves each tool's strict
// output schema (the pre-projection original behind the advertised compact
// catalog schema; see advertisedOutputSchema) with jsonschema.Resolve, and
// validates the real returned structuredContent against both the strict
// schema and the advertised projection. The strict pass preserves full
// missing-field and extra-field drift detection; the advertised pass proves
// the projection never rejects an output the strict contract accepts.
//
// Steps run in one fixed sequence (conformanceSteps below) because most
// tools need state a prior tool created (an issue ID, a lease token, a
// review request ID, ...): each step is a small function that builds that
// step's call arguments from a shared conformanceState and, after the call
// succeeds and its output validates, may capture new state for later steps.
//
// TestOutputSchemaConformanceApplyImport and TestOutputSchemaConformanceReviewRequests
// below cover apply_import (needs a genuinely empty destination database)
// and the four review-request tools (need a review-request lifecycle that
// doesn't disturb this file's single-issue work/review/done scenario) as
// separate test functions with their own fixtures, for the same reason.
func TestOutputSchemaConformance(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "output-conformance.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	resolved := make(map[string]*jsonschema.Resolved, len(tools.Tools))
	advertised := make(map[string]*jsonschema.Resolved, len(tools.Tools))
	for _, tool := range tools.Tools {
		schema := mcp.StrictOutputSchemaForTest(tool.Name)
		if schema == nil {
			t.Fatalf("no strict output schema registered for advertised tool %q", tool.Name)
		}
		r, err := schema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s strict output schema: %v", tool.Name, err)
		}
		resolved[tool.Name] = r
		advertisedSchema := decodeOutputSchema(t, tool)
		if advertisedSchema == nil {
			continue
		}
		a, err := advertisedSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s advertised output schema: %v", tool.Name, err)
		}
		advertised[tool.Name] = a
	}

	state := &conformanceState{}
	executed := make(map[string]map[string]bool)
	for _, step := range conformanceSteps {
		step := step
		t.Run(step.name, func(t *testing.T) {
			args := step.args(t, state)
			result := call(t, client, step.tool, args)
			if result.IsError {
				var text string
				if len(result.Content) > 0 {
					if tc, ok := result.Content[0].(*sdkmcp.TextContent); ok {
						text = tc.Text
					}
				}
				t.Fatalf("%s call failed: %s (structured=%#v)", step.tool, text, result.StructuredContent)
			}
			if executed[step.tool] == nil {
				executed[step.tool] = make(map[string]bool)
			}
			viewKey := "default"
			if view, ok := args["view"].(string); ok && view != "" {
				viewKey = "explicit:" + view
			}
			executed[step.tool][viewKey] = true
			schema, ok := resolved[step.tool]
			if !ok {
				t.Fatalf("no strict output schema found for tool %q (renamed or removed from the catalog?)", step.tool)
			}
			if err := schema.Validate(result.StructuredContent); err != nil {
				t.Errorf("%s structuredContent failed its own strict output schema: %v\noutput: %#v", step.tool, err, result.StructuredContent)
			}
			if advertisedSchema, ok := advertised[step.tool]; ok {
				if err := advertisedSchema.Validate(result.StructuredContent); err != nil {
					t.Errorf("%s structuredContent failed the advertised (projected) OutputSchema: %v\noutput: %#v", step.tool, err, result.StructuredContent)
				}
			}
			if step.capture != nil {
				step.capture(t, state, result)
			}
		})
	}

	runApplyImportConformance(t, ctx, state, executed, resolved, advertised)
	runReviewRequestConformance(t, ctx, executed, resolved, advertised)

	for _, tool := range tools.Tools {
		variants, ok := executed[tool.Name]
		if !ok || len(variants) == 0 {
			t.Errorf("live catalog tool %q has no successful real conformance invocation", tool.Name)
			continue
		}
		if !variants["default"] {
			t.Errorf("live catalog tool %q lacks a successful default-view invocation", tool.Name)
		}
		input := decodeInputSchema(t, tool)
		if input == nil || input.Properties == nil {
			continue
		}
		view, ok := input.Properties["view"]
		if !ok || view == nil {
			continue
		}
		for _, value := range view.Enum {
			text, ok := value.(string)
			if !ok {
				continue
			}
			if !variants["explicit:"+text] {
				t.Errorf("live catalog tool %q view %q lacks a successful explicit invocation", tool.Name, text)
			}
		}
	}
}

// decodeOutputSchema re-decodes a tool's wire-level OutputSchema (typed any
// on sdkmcp.Tool) into *jsonschema.Schema, mirroring
// schema_coverage_test.go's decodeInputSchema for the input side.
func decodeOutputSchema(t *testing.T, tool *sdkmcp.Tool) *jsonschema.Schema {
	t.Helper()
	if tool.OutputSchema == nil {
		return nil
	}
	data, err := json.Marshal(tool.OutputSchema)
	if err != nil {
		t.Fatalf("marshal %s output schema: %v", tool.Name, err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("unmarshal %s output schema: %v", tool.Name, err)
	}
	return &schema
}

func validateConformanceResult(t *testing.T, name string, result *sdkmcp.CallToolResult, resolved map[string]*jsonschema.Resolved, advertised map[string]*jsonschema.Resolved) {
	t.Helper()
	if result.IsError {
		t.Fatalf("%s live conformance call failed: %#v", name, result)
	}
	strict, ok := resolved[name]
	if !ok {
		t.Fatalf("no strict output schema resolved for live tool %q", name)
	}
	if err := strict.Validate(result.StructuredContent); err != nil {
		t.Errorf("%s structuredContent failed strict output schema: %v\noutput: %#v", name, err, result.StructuredContent)
	}
	if schema, ok := advertised[name]; ok {
		if err := schema.Validate(result.StructuredContent); err != nil {
			t.Errorf("%s structuredContent failed advertised output schema: %v\noutput: %#v", name, err, result.StructuredContent)
		}
	}
}

func markConformanceInvocation(executed map[string]map[string]bool, name, variant string) {
	if executed[name] == nil {
		executed[name] = make(map[string]bool)
	}
	executed[name][variant] = true
}

func runApplyImportConformance(t *testing.T, ctx context.Context, state *conformanceState, executed map[string]map[string]bool, resolved map[string]*jsonschema.Resolved, advertised map[string]*jsonschema.Resolved) {
	t.Helper()
	importDB, importSource := openDatabase(t, filepath.Join(t.TempDir(), "apply-import-output-conformance.db"))
	defer importDB.Close(ctx)
	importClient, stop := newClient(t, composeServices(t, importDB, importSource))
	defer stop()
	doc, err := json.Marshal(state.exportedDocument)
	if err != nil {
		t.Fatalf("marshal export document for apply_import conformance: %v", err)
	}
	result := call(t, importClient, "apply_import", map[string]any{"document": string(doc)})
	validateConformanceResult(t, "apply_import", result, resolved, advertised)
	markConformanceInvocation(executed, "apply_import", "default")
}

func runReviewRequestConformance(t *testing.T, ctx context.Context, executed map[string]map[string]bool, resolved map[string]*jsonschema.Resolved, advertised map[string]*jsonschema.Resolved) {
	t.Helper()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "review-output-conformance.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created1 := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Review conformance 1", "status": "review"})
	validateConformanceResult(t, "create_issue", created1, resolved, advertised)
	markConformanceInvocation(executed, "create_issue", "default")
	var issue1 struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created1, &issue1)
	version1, event1 := currentReviewTargetPosition(t, db, issue1.ID)
	request1 := call(t, client, "create_review_request", map[string]any{
		"issue_id": issue1.ID, "target_issue_version": version1, "target_event_id": event1,
		"purposes": []string{"implementation"},
	})
	validateConformanceResult(t, "create_review_request", request1, resolved, advertised)
	markConformanceInvocation(executed, "create_review_request", "default")
	var first struct {
		ID string `json:"id"`
	}
	decodeStructured(t, request1, &first)

	got := call(t, client, "get_review_request", map[string]any{"review_request_id": first.ID})
	validateConformanceResult(t, "get_review_request", got, resolved, advertised)
	markConformanceInvocation(executed, "get_review_request", "default")
	listed := call(t, client, "list_review_requests", map[string]any{"status": "open", "limit": 10})
	validateConformanceResult(t, "list_review_requests", listed, resolved, advertised)
	markConformanceInvocation(executed, "list_review_requests", "default")

	created2 := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Review conformance 2", "status": "review"})
	validateConformanceResult(t, "create_issue", created2, resolved, advertised)
	var issue2 struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created2, &issue2)
	version2, event2 := currentReviewTargetPosition(t, db, issue2.ID)
	request2 := call(t, client, "create_review_request", map[string]any{
		"issue_id": issue2.ID, "target_issue_version": version2, "target_event_id": event2,
	})
	validateConformanceResult(t, "create_review_request", request2, resolved, advertised)
	var second struct {
		ID string `json:"id"`
	}
	decodeStructured(t, request2, &second)
	cancelled := call(t, client, "cancel_review_request", map[string]any{
		"review_request_id": second.ID, "expected_version": 1,
	})
	validateConformanceResult(t, "cancel_review_request", cancelled, resolved, advertised)
	markConformanceInvocation(executed, "cancel_review_request", "default")

	created3 := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Review conformance 3", "status": "review"})
	validateConformanceResult(t, "create_issue", created3, resolved, advertised)
	var issue3 struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created3, &issue3)
	version3, event3 := currentReviewTargetPosition(t, db, issue3.ID)
	request3 := call(t, client, "create_review_request", map[string]any{
		"issue_id": issue3.ID, "target_issue_version": version3, "target_event_id": event3,
	})
	validateConformanceResult(t, "create_review_request", request3, resolved, advertised)
	var third struct {
		ID string `json:"id"`
	}
	decodeStructured(t, request3, &third)
	successorVersion, successorEventID := advanceReviewedIssueForTest(t, db, issue3.ID, source.Now().UTC())
	replaced := call(t, client, "replace_review_request", map[string]any{
		"predecessor_request_id": third.ID, "predecessor_expected_version": 1,
		"target_issue_version": successorVersion, "target_event_id": successorEventID,
		"idempotency_key": "replace-key-output-conformance",
	})
	validateConformanceResult(t, "replace_review_request", replaced, resolved, advertised)
	markConformanceInvocation(executed, "replace_review_request", "default")
}

// conformanceState threads IDs and tokens captured from one step's output
// into later steps' input, mirroring a real agent session's use of the tool
// catalog against one issue/attempt/review lifecycle.
type conformanceState struct {
	sessionHandle string

	epicID string

	issueID        string
	issueDisplayID string

	labelID string

	archivableID        string
	archivableVersion   float64
	archivableFullID    string
	archivableCompactID string

	policyID string

	attemptID  string
	leaseToken string

	claimCoverageIssueID    string
	claimCoverageAttemptID  string
	claimCoverageLeaseToken string

	reservationID string

	commentID string

	exportedDocument any
}

type conformanceStep struct {
	// name identifies the subtest; distinct from tool for a view variant
	// (e.g. "get_issue/full") so both variants of one tool run and report
	// independently.
	name    string
	tool    string
	args    func(t *testing.T, state *conformanceState) map[string]any
	capture func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult)
}

// structuredField reads one top-level field out of a successful call's
// structuredContent, failing the test if it's absent or the wrong type --
// used by capture funcs below to pull IDs/tokens forward into later steps.
func structuredField[T any](t *testing.T, result *sdkmcp.CallToolResult, path ...string) T {
	t.Helper()
	current, ok := result.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("structuredContent is not an object: %#v", result.StructuredContent)
	}
	for i, key := range path {
		value, present := current[key]
		if !present {
			t.Fatalf("structuredContent missing field %q (path %v): %#v", key, path, result.StructuredContent)
		}
		if i == len(path)-1 {
			typed, ok := value.(T)
			if !ok {
				t.Fatalf("structuredContent field %q = %#v, want type %T", key, value, *new(T))
			}
			return typed
		}
		next, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("structuredContent field %q is not an object: %#v", key, value)
		}
		current = next
	}
	panic("unreachable: empty path")
}

func structuredVersion(t *testing.T, result *sdkmcp.CallToolResult) float64 {
	t.Helper()
	current, ok := result.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("structuredContent is not an object: %#v", result.StructuredContent)
	}
	value, present := current["version"]
	if !present {
		t.Fatalf("structuredContent missing field %q: %#v", "version", result.StructuredContent)
	}
	switch typed := value.(type) {
	case float64:
		return typed
	case int64:
		return float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			t.Fatalf("structuredContent version %q is not numeric", typed)
		}
		return parsed
	case string:
		parsed, err := strconv.ParseFloat(typed, 64)
		if err != nil {
			t.Fatalf("structuredContent version %q is not numeric", typed)
		}
		return parsed
	default:
		t.Fatalf("structuredContent version = %#v, want numeric", value)
		return 0
	}
}

// conformanceSteps is the fixed, ordered fixture scenario. Add new steps by
// appending -- later steps may depend on any earlier step's captured state,
// but never the reverse, so keep dependency order in mind when inserting.
var conformanceSteps = []conformanceStep{
	{
		name: "open_project",
		tool: "open_project",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"project_id": projectID}
		},
	},
	{
		name: "create_agent_session",
		tool: "create_agent_session",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"client_name": "conformance-test", "client_version": "1.0"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.sessionHandle = structuredField[string](t, result, "agent_session_handle")
		},
	},
	{
		name: "create_issue/epic",
		tool: "create_issue",
		args: func(t *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"type": "epic", "title": "Conformance epic", "priority": "medium"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.epicID = structuredField[string](t, result, "id")
		},
	},
	{
		name: "create_issue/task",
		tool: "create_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"type": "task", "title": "Conformance task", "priority": "high", "status": "ready",
				"parent_issue_id": state.epicID, "description": "exercised by the output conformance harness",
				"acceptance_criteria": "structuredContent validates against OutputSchema",
			}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.issueID = structuredField[string](t, result, "id")
			state.issueDisplayID = structuredField[string](t, result, "display_id")
		},
	},
	{
		name: "create_issue/compact",
		tool: "create_issue",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"type": "task", "title": "Conformance compact create", "priority": "medium", "view": "compact"}
		},
	},
	{
		name: "manage_workflow_policy",
		tool: "manage_workflow_policy",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{
				"action": "create",
				"requirements": []map[string]any{
					{"key": "acceptance", "kind": "issue_field_nonblank", "field": "acceptance_criteria"},
					{"key": "implementation", "kind": "attempt_evidence", "evidence_key": "implementation"},
				},
			}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.policyID = structuredField[string](t, result, "id")
		},
	},
	{
		name: "get_workflow_policy/compact",
		tool: "get_workflow_policy",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"policy_id": state.policyID, "view": "compact"}
		},
	},
	{
		name: "get_workflow_policy/full",
		tool: "get_workflow_policy",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"policy_id": state.policyID, "view": "full"}
		},
	},
	{
		name: "get_workflow_policy/default",
		tool: "get_workflow_policy",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"policy_id": state.policyID}
		},
	},
	{
		name: "list_workflow_policies",
		tool: "list_workflow_policies",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{}
		},
	},
	{
		name: "list_labels",
		tool: "list_labels",
		args: func(_ *testing.T, _ *conformanceState) map[string]any { return map[string]any{} },
	},
	{
		name: "update_issue",
		tool: "update_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueID, "expected_version": float64(1), "changes": map[string]any{"priority": "critical"}}
		},
	},
	{
		name: "update_issue/full",
		tool: "update_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueID, "expected_version": float64(2), "changes": map[string]any{"priority": "high"}, "view": "full"}
		},
	},
	{
		name: "update_issue/compact",
		tool: "update_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueID, "expected_version": float64(3), "changes": map[string]any{"priority": "medium"}, "view": "compact"}
		},
	},
	{
		name: "get_issue/compact",
		tool: "get_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "view": "compact"}
		},
	},
	{
		name: "get_issue/standard",
		tool: "get_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "view": "standard"}
		},
	},
	{
		name: "get_issue/full",
		tool: "get_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "view": "full"}
		},
	},
	{
		name: "get_issue/default",
		tool: "get_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID}
		},
	},
	{
		name: "list_issues",
		tool: "list_issues",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"statuses": []string{"ready"}, "limit": float64(5)}
		},
	},
	{
		name: "list_issues/full",
		tool: "list_issues",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"statuses": []string{"ready"}, "limit": float64(5), "view": "full"}
		},
	},
	{
		name: "list_issues/compact",
		tool: "list_issues",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"statuses": []string{"ready"}, "limit": float64(5), "view": "compact"}
		},
	},
	{
		name: "evaluate_gates",
		tool: "evaluate_gates",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "enforcement_point": "claim_work"}
		},
	},
	{
		name: "claim_issue/compact",
		tool: "claim_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "lease_seconds": float64(900), "view": "compact"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.attemptID = structuredField[string](t, result, "attempt", "id")
			state.leaseToken = structuredField[string](t, result, "lease_token")
		},
	},
	{
		name: "reserve_resources",
		tool: "reserve_resources",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.attemptID, "lease_token": state.leaseToken,
				"resources": []map[string]any{{"kind": "file", "path": "conformance.txt"}},
			}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			var output struct {
				Reservations []struct {
					ID string `json:"id"`
				} `json:"reservations"`
			}
			decodeStructured(t, result, &output)
			if len(output.Reservations) == 0 {
				t.Fatal("reserve_resources returned no reservation")
			}
			state.reservationID = output.Reservations[0].ID
		},
	},
	{
		name: "list_resource_reservations",
		tool: "list_resource_reservations",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"attempt_id": state.attemptID}
		},
	},
	{
		name: "get_resource_reservation/compact",
		tool: "get_resource_reservation",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"reservation_id": state.reservationID, "view": "compact"}
		},
	},
	{
		name: "get_resource_reservation/full",
		tool: "get_resource_reservation",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"reservation_id": state.reservationID, "view": "full"}
		},
	},
	{
		name: "get_resource_reservation/default",
		tool: "get_resource_reservation",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"reservation_id": state.reservationID}
		},
	},
	{
		name: "submit_gate_evidence",
		tool: "submit_gate_evidence",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.attemptID, "lease_token": state.leaseToken,
				"key": "implementation", "result": "satisfied", "summary": "Implementation evidence supplied",
			}
		},
	},
	{
		name: "release_resources",
		tool: "release_resources",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.attemptID, "lease_token": state.leaseToken,
				"reservation_ids": []string{},
			}
		},
	},
	{
		name: "renew_attempt",
		tool: "renew_attempt",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"attempt_id": state.attemptID, "lease_token": state.leaseToken, "lease_seconds": float64(900)}
		},
	},
	{
		name: "add_comment",
		tool: "add_comment",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "content": "conformance comment"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.commentID = structuredField[string](t, result, "comment", "id")
		},
	},
	{
		name: "record_decision",
		tool: "record_decision",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"issue_id": state.issueDisplayID, "title": "Conformance decision",
				"summary": "one-line summary", "content": "full decision content",
			}
		},
	},
	{
		name: "get_issue_activity",
		tool: "get_issue_activity",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "limit": float64(10)}
		},
	},
	{
		name: "get_work_context",
		tool: "get_work_context",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID}
		},
	},
	{
		name: "get_changes",
		tool: "get_changes",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"since_event_id": float64(0), "limit": float64(10)}
		},
	},
	{
		name: "search",
		tool: "search",
		args: func(_ *testing.T, _ *conformanceState) map[string]any { return map[string]any{"query": "conformance"} },
	},
	{
		name: "list_decisions",
		tool: "list_decisions",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID}
		},
	},
	{
		name: "get_issue_graph",
		tool: "get_issue_graph",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"root_issue_id": state.issueDisplayID}
		},
	},
	{
		name: "get_issue_graph/compact",
		tool: "get_issue_graph",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"root_issue_id": state.issueDisplayID, "view": "compact"}
		},
	},
	{
		name: "get_planning_graph",
		tool: "get_planning_graph",
		args: func(_ *testing.T, _ *conformanceState) map[string]any { return map[string]any{} },
	},
	{
		name: "get_project",
		tool: "get_project",
		args: func(_ *testing.T, _ *conformanceState) map[string]any { return map[string]any{} },
	},
	{
		name: "finish_attempt/work_to_review",
		tool: "finish_attempt",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.attemptID, "lease_token": state.leaseToken,
				"outcome": "completed", "result_summary": "moved to review", "target_issue_status": "review",
			}
		},
	},
	{
		name: "claim_issue/review/full",
		tool: "claim_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.issueDisplayID, "lease_seconds": float64(900), "view": "full"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.attemptID = structuredField[string](t, result, "attempt", "id")
			state.leaseToken = structuredField[string](t, result, "lease_token")
		},
	},
	{
		name: "save_attempt_note",
		tool: "save_attempt_note",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.attemptID, "lease_token": state.leaseToken,
				"kind": "progress", "content": "reviewing",
			}
		},
	},
	{
		name: "finish_attempt/review_to_done/full",
		tool: "finish_attempt",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.attemptID, "lease_token": state.leaseToken,
				"outcome": "completed", "result_summary": "approved", "review_outcome": "approved", "view": "full",
			}
		},
	},
	{
		name: "create_issue/claim_view_default",
		tool: "create_issue",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{
				"type": "task", "title": "Claim view coverage", "priority": "low", "status": "ready",
				"acceptance_criteria": "coverage acceptance",
			}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.claimCoverageIssueID = structuredField[string](t, result, "id")
		},
	},
	{
		name: "claim_issue/default",
		tool: "claim_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.claimCoverageIssueID, "lease_seconds": float64(900)}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.claimCoverageAttemptID = structuredField[string](t, result, "attempt", "id")
			state.claimCoverageLeaseToken = structuredField[string](t, result, "lease_token")
		},
	},
	{
		name: "submit_gate_evidence/coverage_attempt",
		tool: "submit_gate_evidence",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.claimCoverageAttemptID, "lease_token": state.claimCoverageLeaseToken,
				"key": "implementation", "result": "satisfied", "summary": "Implementation evidence supplied",
			}
		},
	},
	{
		name: "finish_attempt/compact",
		tool: "finish_attempt",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"attempt_id": state.claimCoverageAttemptID, "lease_token": state.claimCoverageLeaseToken,
				"outcome": "completed", "result_summary": "coverage complete", "target_issue_status": "done", "view": "compact",
			}
		},
	},
	{
		name: "manage_issue_relation",
		tool: "manage_issue_relation",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{
				"action": "add", "source_issue_id": state.epicID, "target_issue_id": state.issueDisplayID,
				"relation_type": "related_to",
			}
		},
	},
	{
		name: "create_issue/archivable/full",
		tool: "create_issue",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"type": "task", "title": "Conformance archivable", "priority": "low", "view": "full"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableID = structuredField[string](t, result, "id")
			state.archivableVersion = structuredVersion(t, result)
		},
	},
	{
		name: "create_issue/archive_full",
		tool: "create_issue",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"type": "task", "title": "Conformance archive full", "priority": "low"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableFullID = structuredField[string](t, result, "id")
		},
	},
	{
		name: "archive_issue/full",
		tool: "archive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableFullID, "expected_version": float64(1), "view": "full"}
		},
	},
	{
		name: "create_issue/archive_compact",
		tool: "create_issue",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"type": "task", "title": "Conformance archive compact", "priority": "low"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableCompactID = structuredField[string](t, result, "id")
		},
	},
	{
		name: "archive_issue/compact",
		tool: "archive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableCompactID, "expected_version": float64(1), "view": "compact"}
		},
	},
	{
		name: "archive_issue",
		tool: "archive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableID, "expected_version": state.archivableVersion}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableVersion = structuredVersion(t, result)
		},
	},
	{
		name: "unarchive_issue/compact",
		tool: "unarchive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableID, "expected_version": state.archivableVersion, "view": "compact"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableVersion = structuredVersion(t, result)
		},
	},
	{
		name: "archive_issue/for_unarchive_full",
		tool: "archive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableID, "expected_version": state.archivableVersion}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableVersion = structuredVersion(t, result)
		},
	},
	{
		name: "unarchive_issue/full",
		tool: "unarchive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableID, "expected_version": state.archivableVersion, "view": "full"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableVersion = structuredVersion(t, result)
		},
	},
	{
		name: "archive_issue/for_unarchive_default",
		tool: "archive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableID, "expected_version": state.archivableVersion}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.archivableVersion = structuredVersion(t, result)
		},
	},
	{
		name: "unarchive_issue/default",
		tool: "unarchive_issue",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"issue_id": state.archivableID, "expected_version": state.archivableVersion}
		},
	},
	{
		name: "end_agent_session",
		tool: "end_agent_session",
		args: func(_ *testing.T, state *conformanceState) map[string]any {
			return map[string]any{"agent_session_handle": state.sessionHandle}
		},
	},
	{
		name: "export_project",
		tool: "export_project",
		args: func(_ *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{"delivery": "inline"}
		},
		capture: func(t *testing.T, state *conformanceState, result *sdkmcp.CallToolResult) {
			state.exportedDocument = result.StructuredContent
		},
	},
	{
		name: "validate_import",
		tool: "validate_import",
		args: func(t *testing.T, state *conformanceState) map[string]any {
			doc, err := json.Marshal(state.exportedDocument)
			if err != nil {
				t.Fatalf("marshal exported document: %v", err)
			}
			return map[string]any{"document": string(doc)}
		},
	},
	{
		name: "validate_issue_plan",
		tool: "validate_issue_plan",
		args: func(t *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{
				"issues": []map[string]any{
					{
						"ref":      "plan-task-1",
						"type":     "task",
						"title":    "Plan issue",
						"priority": "medium",
						"status":   "ready",
					},
				},
				"relations": []map[string]any{},
				"decisions": []map[string]any{},
			}
		},
	},
	{
		name: "apply_issue_plan",
		tool: "apply_issue_plan",
		args: func(t *testing.T, _ *conformanceState) map[string]any {
			return map[string]any{
				"issues": []map[string]any{
					{
						"ref":      "plan-task-2",
						"type":     "task",
						"title":    "Applied plan issue",
						"priority": "low",
						"status":   "ready",
					},
				},
				"relations":       []map[string]any{},
				"decisions":       []map[string]any{},
				"idempotency_key": "apply-plan-1",
			}
		},
	},
}

// TestOutputSchemaConformanceApplyImport tests apply_import with an empty
// destination database, verifying the tool's output validates against its
// advertised OutputSchema. It uses export_project's output from a separate
// conformance instance as the import document.
func TestOutputSchemaConformanceApplyImport(t *testing.T) {
	ctx := context.Background()
	// Create two databases: one to export from, one to import into (empty).
	exportDB, exportSource := openDatabase(t, filepath.Join(t.TempDir(), "export.db"))
	defer exportDB.Close(ctx)
	importDB, importSource := openDatabase(t, filepath.Join(t.TempDir(), "import.db"))
	defer importDB.Close(ctx)

	// Create client from export DB to generate export data.
	exportClient, exportStop := newClient(t, composeServices(t, exportDB, exportSource))
	defer exportStop()

	// Create test content in export database.
	createdIssue := call(t, exportClient, "create_issue", map[string]any{
		"type": "task", "title": "Export test", "priority": "medium",
	})
	if createdIssue.IsError {
		t.Fatalf("create issue for export = %#v", createdIssue)
	}

	// Export the project.
	exported := call(t, exportClient, "export_project", map[string]any{"delivery": "inline"})
	if exported.IsError {
		t.Fatalf("export_project = %#v", exported)
	}

	// Resolve the strict apply_import schema to validate the import result.
	schema := mcp.StrictOutputSchemaForTest("apply_import")
	if schema == nil {
		t.Fatalf("apply_import has no strict output schema")
	}
	importToolSchema, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve apply_import output schema: %v", err)
	}

	// Create client from empty import DB and apply the export.
	importClient, importStop := newClient(t, composeServices(t, importDB, importSource))
	defer importStop()

	doc, err := json.Marshal(exported.StructuredContent)
	if err != nil {
		t.Fatalf("marshal exported document: %v", err)
	}
	applied := call(t, importClient, "apply_import", map[string]any{"document": string(doc)})
	if applied.IsError {
		var text string
		if len(applied.Content) > 0 {
			if tc, ok := applied.Content[0].(*sdkmcp.TextContent); ok {
				text = tc.Text
			}
		}
		t.Fatalf("apply_import failed: %s (structured=%#v)", text, applied.StructuredContent)
	}

	// Validate result against schema.
	if err := importToolSchema.Validate(applied.StructuredContent); err != nil {
		t.Errorf("apply_import structuredContent failed its advertised OutputSchema: %v\noutput: %#v", err, applied.StructuredContent)
	}
}

// TestOutputSchemaConformanceReviewRequests tests the review request tool
// lifecycle (get_review_request, list_review_requests, cancel_review_request,
// replace_review_request) with a separate issue and review attempt, distinct
// from the main conformance scenario to avoid interference.
func TestOutputSchemaConformanceReviewRequests(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "review-requests.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	// Resolve the strict schemas for the review-request tools.
	resolved := make(map[string]*jsonschema.Resolved)
	for _, name := range []string{"create_review_request", "get_review_request", "list_review_requests", "cancel_review_request", "replace_review_request"} {
		schema := mcp.StrictOutputSchemaForTest(name)
		if schema == nil {
			t.Fatalf("%s has no strict output schema", name)
		}
		r, err := schema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s output schema: %v", name, err)
		}
		resolved[name] = r
	}

	// Every request below is opened through create_review_request rather than
	// the repository: the tool is the only advertised path from "no request"
	// to `open` (ISSUE-247), and seeding past it here is what let its removal
	// go unnoticed.

	// Create a review-status issue for get/list testing.
	createdIssue1 := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "Review request 1", "status": "review",
	})
	if createdIssue1.IsError {
		t.Fatalf("create issue 1 = %#v", createdIssue1)
	}
	var issueOutput1 struct {
		ID string `json:"id"`
	}
	decodeStructured(t, createdIssue1, &issueOutput1)

	firstTargetVersion, firstTargetEventID := currentReviewTargetPosition(t, db, issueOutput1.ID)

	// Create first review request: for get_review_request and list_review_requests testing.
	createdRequest1 := call(t, client, "create_review_request", map[string]any{
		"issue_id": issueOutput1.ID, "target_issue_version": firstTargetVersion, "target_event_id": firstTargetEventID,
		"purposes": []string{"implementation"},
	})
	if createdRequest1.IsError {
		t.Fatalf("create_review_request failed: %#v", createdRequest1)
	}
	if err := resolved["create_review_request"].Validate(createdRequest1.StructuredContent); err != nil {
		t.Errorf("create_review_request output failed schema validation: %v\noutput: %#v", err, createdRequest1.StructuredContent)
	}
	var firstRequest struct {
		ID string `json:"id"`
	}
	decodeStructured(t, createdRequest1, &firstRequest)

	// Test get_review_request.
	gotRequest := call(t, client, "get_review_request", map[string]any{
		"review_request_id": firstRequest.ID,
	})
	if gotRequest.IsError {
		t.Fatalf("get_review_request failed: %#v", gotRequest)
	}
	if err := resolved["get_review_request"].Validate(gotRequest.StructuredContent); err != nil {
		t.Errorf("get_review_request output failed schema validation: %v\noutput: %#v", err, gotRequest.StructuredContent)
	}

	// Test list_review_requests.
	listedRequests := call(t, client, "list_review_requests", map[string]any{
		"status": "open", "limit": 10,
	})
	if listedRequests.IsError {
		t.Fatalf("list_review_requests failed: %#v", listedRequests)
	}
	if err := resolved["list_review_requests"].Validate(listedRequests.StructuredContent); err != nil {
		t.Errorf("list_review_requests output failed schema validation: %v\noutput: %#v", err, listedRequests.StructuredContent)
	}

	// Create a second review-status issue for cancel testing.
	createdIssue2 := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "Review request 2", "status": "review",
	})
	if createdIssue2.IsError {
		t.Fatalf("create issue 2 = %#v", createdIssue2)
	}
	var issueOutput2 struct {
		ID string `json:"id"`
	}
	decodeStructured(t, createdIssue2, &issueOutput2)

	secondTargetVersion, secondTargetEventID := currentReviewTargetPosition(t, db, issueOutput2.ID)

	// Create a second review request for cancel testing.
	createdRequest2 := call(t, client, "create_review_request", map[string]any{
		"issue_id": issueOutput2.ID, "target_issue_version": secondTargetVersion, "target_event_id": secondTargetEventID,
	})
	if createdRequest2.IsError {
		t.Fatalf("create_review_request (second) failed: %#v", createdRequest2)
	}
	var secondRequest struct {
		ID string `json:"id"`
	}
	decodeStructured(t, createdRequest2, &secondRequest)

	// Test cancel_review_request.
	cancelled := call(t, client, "cancel_review_request", map[string]any{
		"review_request_id": secondRequest.ID,
		"expected_version":  1,
	})
	if cancelled.IsError {
		t.Fatalf("cancel_review_request failed: %#v", cancelled)
	}
	if err := resolved["cancel_review_request"].Validate(cancelled.StructuredContent); err != nil {
		t.Errorf("cancel_review_request output failed schema validation: %v\noutput: %#v", err, cancelled.StructuredContent)
	}

	// Create a third review-status issue for replace testing.
	createdIssue3 := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "Review request 3", "status": "review",
	})
	if createdIssue3.IsError {
		t.Fatalf("create issue 3 = %#v", createdIssue3)
	}
	var issueOutput3 struct {
		ID string `json:"id"`
	}
	decodeStructured(t, createdIssue3, &issueOutput3)

	thirdTargetVersion, thirdTargetEventID := currentReviewTargetPosition(t, db, issueOutput3.ID)

	// Create a third review request for replace testing.
	createdRequest3 := call(t, client, "create_review_request", map[string]any{
		"issue_id": issueOutput3.ID, "target_issue_version": thirdTargetVersion, "target_event_id": thirdTargetEventID,
	})
	if createdRequest3.IsError {
		t.Fatalf("create_review_request (third) failed: %#v", createdRequest3)
	}
	var thirdRequest struct {
		ID string `json:"id"`
	}
	decodeStructured(t, createdRequest3, &thirdRequest)

	// Test replace_review_request. The successor freezes the issue's new
	// state, since a replace onto a target that no longer matches the issue
	// is rejected as stale (ISSUE-188).
	successorVersion, successorEventID := advanceReviewedIssueForTest(t, db, issueOutput3.ID, source.Now().UTC())
	replaced := call(t, client, "replace_review_request", map[string]any{
		"predecessor_request_id":       thirdRequest.ID,
		"predecessor_expected_version": 1,
		"target_issue_version":         successorVersion,
		"target_event_id":              successorEventID,
		"idempotency_key":              "replace-key-conformance-1",
	})
	if replaced.IsError {
		t.Fatalf("replace_review_request failed: %#v", replaced)
	}
	if err := resolved["replace_review_request"].Validate(replaced.StructuredContent); err != nil {
		t.Errorf("replace_review_request output failed schema validation: %v\noutput: %#v", err, replaced.StructuredContent)
	}
}
