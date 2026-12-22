package sqlite_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

func TestProjectRoundTripPreservesMismatchedApprovalCursorFreshness(t *testing.T) {
	for _, tt := range []struct {
		name                string
		requestCursor       int
		approvalCursor      int
		excludeChangedEvent bool
		wantApproval        bool
		futureApproval      bool
	}{
		{name: "fresh approval after stale request", requestCursor: 0, approvalCursor: 1, wantApproval: true},
		{name: "stale approval before excluded change", requestCursor: 1, approvalCursor: 0, excludeChangedEvent: true},
		{name: "future approval cursor", requestCursor: 1, approvalCursor: 2, wantApproval: true, futureApproval: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, now := openProjectDatabase(t, "approval cursor", "instructions")
			ctx := context.Background()
			issueID, attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA0", "01ARZ3NDEKTSV4RRFFQ69G5FA1"
			targetID, requestID, approvalID := "01ARZ3NDEKTSV4RRFFQ69G5FA2", "01ARZ3NDEKTSV4RRFFQ69G5FA3", "01ARZ3NDEKTSV4RRFFQ69G5FA4"
			if err := seedIssue(t, db, issueID, 1, domain.StatusReady, "review", nil, nil, now); err != nil {
				t.Fatal(err)
			}
			if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
				timestamp := sqlite.FormatStorageTime(now)
				if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at)
					VALUES (?, ?, 'work', 'completed', 1, 0, X'01', ?, ?, ?, ?)`, attemptID, issueID, timestamp, timestamp, timestamp, timestamp); err != nil {
					return err
				}
				var eventAttempt any
				if tt.excludeChangedEvent {
					activeID := "01ARZ3NDEKTSV4RRFFQ69G5FA5"
					if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at)
						VALUES (?, ?, 'work', 'active', 1, 0, X'02', ?, ?, ?)`, activeID, issueID, timestamp, timestamp, timestamp); err != nil {
						return err
					}
					eventAttempt = activeID
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(id, issue_id, attempt_id, event_type, payload, created_at, source)
					VALUES (1, ?, ?, 'issue_updated', '{"changed_fields":["title"]}', ?, 'issue')`, issueID, eventAttempt, timestamp); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
					VALUES (?, ?, 1, ?, '[]', '["security"]', 1, ?)`, targetID, issueID, tt.requestCursor, timestamp); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
					VALUES (?, ?, ?, 1, ?, '[]', '["security"]', 'approved', 1, ?, ?)`, requestID, targetID, issueID, tt.requestCursor, timestamp, timestamp); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at)
					VALUES (?, ?, ?, ?, ?, 'security', 1, ?, 1, ?)`, approvalID, issueID, targetID, requestID, attemptID, tt.approvalCursor, timestamp)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			checkApproval := func(database *sqlite.DB, id string) bool {
				t.Helper()
				policies, err := sqlite.NewWorkflowPolicyRepository(database)
				if err != nil {
					t.Fatal(err)
				}
				identifier, err := domain.ParseIssueIdentifier(id)
				if err != nil {
					t.Fatal(err)
				}
				diagnostic, err := policies.LoadGateDiagnostic(ctx, ports.GateDiagnosticCommand{Identifier: identifier, Point: domain.EnforcementPointCompleteWorkToDone})
				if err != nil {
					t.Fatal(err)
				}
				return diagnostic.Evidence.ReviewApprovalPurposes["security"]
			}
			if got := checkApproval(db, issueID); got != tt.wantApproval {
				t.Fatalf("source approval = %t, want %t", got, tt.wantApproval)
			}
			project, _ := sqlite.NewProjectRepository(db)
			document, err := project.ExportLogicalProject(ctx)
			if err != nil {
				t.Fatal(err)
			}
			data, err := domain.MarshalLogicalProjectDocument(document)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := domain.ParseLogicalProjectImportPlan(data)
			if err != nil {
				t.Fatal(err)
			}
			if tt.futureApproval {
				gates := plan.Gates
				baseGatesPayload, err := json.Marshal(gates)
				if err != nil {
					t.Fatal(err)
				}
				for _, tc := range []struct {
					name       string
					target     int64
					offset     int64
					sourceID   int64
					second     bool
					wantCode   string
					wantDetail string
					wantField  string
				}{
					{name: "negative implied head", target: 0, offset: 1, sourceID: 1, wantCode: domain.CodeInvalidArgument, wantDetail: "INVALID"},
					{name: "head behind retained event", target: 1, offset: 1, sourceID: 1, wantCode: domain.CodeInvalidArgument, wantDetail: "INVALID"},
					{name: "guaranteed destination overflow", target: math.MaxInt64, offset: math.MaxInt64, sourceID: 0, wantCode: domain.CodeLimitExceeded, wantDetail: "MAX_CURSOR"},
					{name: "conflicting implied heads", target: 3, offset: 1, sourceID: 1, second: true, wantCode: domain.CodeInvalidArgument, wantDetail: "INVALID", wantField: "$.extensions.gates.review_approvals[1].future_cursor_offset"},
					{name: "sparse excluded history", target: 3, offset: 1, sourceID: 1},
				} {
					t.Run(tc.name, func(t *testing.T) {
						mutated := plan.Document
						mutated.Events = append([]domain.LogicalEvent(nil), plan.Document.Events...)
						mutated.Events[0].SourceID = tc.sourceID
						changedGates := plan.Gates
						changedGates.ReviewApprovals = append([]domain.LogicalReviewApproval(nil), plan.Gates.ReviewApprovals...)
						changedGates.ReviewApprovals[0].TargetEventID = tc.target
						changedGates.ReviewApprovals[0].FutureCursorOffset = tc.offset
						if tc.second {
							mutated.ReviewRequests = append([]domain.LogicalReviewRequest(nil), plan.Document.ReviewRequests...)
							mutated.ReviewRequests[0].Purposes = []string{"other", "security"}
							approval := changedGates.ReviewApprovals[0]
							approval.ID = "01ARZ3NDEKTSV4RRFFQ69G5FA6"
							approval.Purpose = "other"
							approval.TargetEventID++
							changedGates.ReviewApprovals = append(changedGates.ReviewApprovals, approval)
						}
						payload, err := json.Marshal(changedGates)
						if err != nil {
							t.Fatal(err)
						}
						mutated.Extensions = map[string]json.RawMessage{domain.LogicalGatesExtensionKey: payload}
						payload, err = json.Marshal(mutated)
						if err != nil {
							t.Fatal(err)
						}
						_, err = domain.ParseLogicalProjectImportPlan(payload)
						if tc.wantCode == "" {
							if err != nil {
								t.Fatalf("valid sparse offset rejected: %v", err)
							}
							return
						}
						var domainErr *domain.Error
						field := tc.wantField
						if field == "" {
							field = "$.extensions.gates.review_approvals[0].future_cursor_offset"
						}
						if !errors.As(err, &domainErr) || domainErr.Code != tc.wantCode || len(domainErr.Details) != 1 ||
							domainErr.Details[0].Code != tc.wantDetail || domainErr.Details[0].Field != field {
							t.Fatalf("offset validation error = %#v, want %s/%s at future_cursor_offset", err, tc.wantCode, tc.wantDetail)
						}
					})
				}
				for _, tc := range []struct {
					name          string
					knownStale    bool
					approvalStale bool
					valid         bool
				}{
					{name: "both markers missing"},
					{name: "approval marker missing", knownStale: true},
					{name: "request marker missing", approvalStale: true},
					{name: "both markers preserved", knownStale: true, approvalStale: true, valid: true},
				} {
					t.Run(tc.name, func(t *testing.T) {
						mutated := plan.Document
						mutated.Extensions = map[string]json.RawMessage{domain.LogicalGatesExtensionKey: baseGatesPayload}
						mutated.ReviewTargets = append([]domain.LogicalReviewTarget(nil), plan.Document.ReviewTargets...)
						mutated.ReviewRequests = append([]domain.LogicalReviewRequest(nil), plan.Document.ReviewRequests...)
						mutated.ReviewTargets[0].LatestEventID = 2
						mutated.ReviewRequests[0].TargetEventID = 2
						mutated.ReviewRequests[0].KnownStale = tc.knownStale
						mutated.ReviewRequests[0].ApprovalStale = tc.approvalStale
						payload, err := json.Marshal(mutated)
						if err != nil {
							t.Fatal(err)
						}
						parsed, err := domain.ParseLogicalProjectImportPlan(payload)
						if !tc.valid {
							var domainErr *domain.Error
							if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeInvalidArgument || len(domainErr.Details) != 1 ||
								domainErr.Details[0].Code != "INCONSISTENT_VALUE" || domainErr.Details[0].Field != "$.review_requests[0].target_event_id" {
								t.Fatalf("future request validation error = %#v", err)
							}
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						destination, _ := openProjectDatabase(t, "future request restore", "instructions")
						repository, _ := sqlite.NewProjectRepository(destination)
						if _, err := repository.ApplyLogicalProjectImport(ctx, assignImportDestinationIDs(t, parsed)); err != nil {
							t.Fatal(err)
						}
						var restoredIssueID string
						if err := destination.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
							return query.QueryRowContext(ctx, `SELECT id FROM issues`).Scan(&restoredIssueID)
						}); err != nil {
							t.Fatal(err)
						}
						if checkApproval(destination, restoredIssueID) {
							t.Fatal("future request approval revived after import")
						}
					})
				}
				for _, tc := range []struct {
					name     string
					cursor   int64
					offset   int64
					reversed bool
					valid    bool
				}{
					{name: "unmarked future approval", cursor: 3},
					{name: "unmarked future approval before evidence", cursor: 3, reversed: true},
					{name: "marked future approval", cursor: 3, offset: 2, valid: true},
					{name: "historical approval", cursor: 1, valid: true},
				} {
					t.Run(tc.name, func(t *testing.T) {
						mutated := plan.Document
						mutated.ReviewRequests = append([]domain.LogicalReviewRequest(nil), plan.Document.ReviewRequests...)
						mutated.ReviewRequests[0].Purposes = []string{"other", "security"}
						changedGates := plan.Gates
						changedGates.ReviewApprovals = append([]domain.LogicalReviewApproval(nil), plan.Gates.ReviewApprovals...)
						approval := changedGates.ReviewApprovals[0]
						approval.ID = "01ARZ3NDEKTSV4RRFFQ69G5FA6"
						approval.Purpose = "other"
						approval.TargetEventID = tc.cursor
						approval.FutureCursorOffset = tc.offset
						changedGates.ReviewApprovals = append(changedGates.ReviewApprovals, approval)
						index := 1
						if tc.reversed {
							changedGates.ReviewApprovals[0], changedGates.ReviewApprovals[1] = changedGates.ReviewApprovals[1], changedGates.ReviewApprovals[0]
							index = 0
						}
						payload, err := json.Marshal(changedGates)
						if err != nil {
							t.Fatal(err)
						}
						mutated.Extensions = map[string]json.RawMessage{domain.LogicalGatesExtensionKey: payload}
						payload, err = json.Marshal(mutated)
						if err != nil {
							t.Fatal(err)
						}
						_, err = domain.ParseLogicalProjectImportPlan(payload)
						if tc.valid {
							if err != nil {
								t.Fatalf("valid approval rejected: %v", err)
							}
							return
						}
						var domainErr *domain.Error
						wantField := fmt.Sprintf("$.extensions.gates.review_approvals[%d].target_event_id", index)
						if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeInvalidArgument || len(domainErr.Details) != 1 ||
							domainErr.Details[0].Code != "INCONSISTENT_VALUE" || domainErr.Details[0].Field != wantField {
							t.Fatalf("unmarked future approval validation error = %#v", err)
						}
					})
				}
				for _, tc := range []struct {
					name     string
					sourceID int64
					valid    bool
				}{
					{name: "typed event beyond inferred head", sourceID: 2},
					{name: "typed event at inferred head", sourceID: 1, valid: true},
				} {
					t.Run(tc.name, func(t *testing.T) {
						mutated := plan.Document
						mutated.Extensions = map[string]json.RawMessage{domain.LogicalGatesExtensionKey: baseGatesPayload}
						mutated.ReviewEvents = []domain.LogicalReviewEvent{{
							SourceID:  tc.sourceID,
							RequestID: requestID,
							TargetID:  targetID,
							EventType: string(domain.ReviewEventTypeRequested),
							Payload:   json.RawMessage(`{}`),
							CreatedAt: now.UTC().Format(time.RFC3339Nano),
						}}
						payload, err := json.Marshal(mutated)
						if err != nil {
							t.Fatal(err)
						}
						_, err = domain.ParseLogicalProjectImportPlan(payload)
						if tc.valid {
							if err != nil {
								t.Fatalf("valid typed event position rejected: %v", err)
							}
							return
						}
						var domainErr *domain.Error
						if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeInvalidArgument || len(domainErr.Details) != 1 ||
							domainErr.Details[0].Code != "INVALID" || domainErr.Details[0].Field != "$.extensions.gates.review_approvals[0].future_cursor_offset" {
							t.Fatalf("typed event position validation error = %#v", err)
						}
					})
				}
				overflowPlan := plan
				overflowPlan.Gates = gates
				overflowPlan.Gates.ReviewApprovals = append([]domain.LogicalReviewApproval(nil), gates.ReviewApprovals...)
				overflowPlan.Gates.ReviewApprovals[0].FutureCursorOffset = math.MaxInt64
				overflowDB, _ := openProjectDatabase(t, "approval overflow", "instructions")
				overflowImporter, _ := sqlite.NewProjectRepository(overflowDB)
				if _, err := overflowImporter.ApplyLogicalProjectImport(ctx, assignImportDestinationIDs(t, overflowPlan)); !errors.Is(err, &domain.Error{Code: domain.CodeLimitExceeded}) {
					t.Fatalf("overflow import error = %v, want LIMIT_EXCEEDED", err)
				}
				var issueCount int
				if err := overflowDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
					return query.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues`).Scan(&issueCount)
				}); err != nil || issueCount != 0 {
					t.Fatalf("overflow import left %d issues: %v", issueCount, err)
				}
			}
			dest, _ := openProjectDatabase(t, "approval cursor restore", "instructions")
			importer, _ := sqlite.NewProjectRepository(dest)
			if _, err := importer.ApplyLogicalProjectImport(ctx, assignImportDestinationIDs(t, plan)); err != nil {
				t.Fatal(err)
			}
			var destIssueID string
			if err := dest.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
				return query.QueryRowContext(ctx, `SELECT id FROM issues`).Scan(&destIssueID)
			}); err != nil {
				t.Fatal(err)
			}
			if got := checkApproval(dest, destIssueID); got != tt.wantApproval {
				t.Fatalf("restored approval = %t, want %t", got, tt.wantApproval)
			}
			secondDocument, err := importer.ExportLogicalProject(ctx)
			if err != nil {
				t.Fatal(err)
			}
			secondData, err := domain.MarshalLogicalProjectDocument(secondDocument)
			if err != nil {
				t.Fatal(err)
			}
			secondPlan, err := domain.ParseLogicalProjectImportPlan(secondData)
			if err != nil {
				t.Fatal(err)
			}
			secondDest, _ := openProjectDatabase(t, "approval second restore", "instructions")
			secondImporter, _ := sqlite.NewProjectRepository(secondDest)
			if _, err := secondImporter.ApplyLogicalProjectImport(ctx, assignImportDestinationIDs(t, secondPlan)); err != nil {
				t.Fatal(err)
			}
			var secondIssueID string
			if err := secondDest.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
				return query.QueryRowContext(ctx, `SELECT id FROM issues`).Scan(&secondIssueID)
			}); err != nil {
				t.Fatal(err)
			}
			if got := checkApproval(secondDest, secondIssueID); got != tt.wantApproval {
				t.Fatalf("twice-restored approval = %t, want %t", got, tt.wantApproval)
			}
			if tt.futureApproval {
				for eventIndex, want := range []bool{true, false} {
					for _, target := range []struct {
						db *sqlite.DB
						id string
					}{{db, issueID}, {dest, destIssueID}, {secondDest, secondIssueID}} {
						if err := target.db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
							_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at, source)
								VALUES (?, 'issue_updated', '{"changed_fields":["title"]}', ?, 'issue')`, target.id, sqlite.FormatStorageTime(now))
							return err
						}); err != nil {
							t.Fatal(err)
						}
						if got := checkApproval(target.db, target.id); got != want {
							t.Fatalf("after event %d approval = %t, want %t", eventIndex+1, got, want)
						}
					}
				}
			}
		})
	}
}

// TestProjectRepositoryRoundTripsGateStateThroughExtensionsNamespace pins
// ISSUE-175 AC3: every durable gate entity -- policy, policy event, both
// snapshot kinds, evidence, evidence event, purpose-scoped approval, and
// non-default review purposes -- survives export and import, with reference
// columns remapped and frozen values and fingerprints intact.
func TestProjectRepositoryRoundTripsGateStateThroughExtensionsNamespace(t *testing.T) {
	db, now := openProjectDatabase(t, "Gates", "Instructions")
	ctx := context.Background()

	const (
		issueID    = "01ARZ3NDEKTSV4RRFFQ69G5GA1"
		attemptID  = "01ARZ3NDEKTSV4RRFFQ69G5GA2"
		policyID   = "01ARZ3NDEKTSV4RRFFQ69G5GA3"
		targetID   = "01ARZ3NDEKTSV4RRFFQ69G5GA4"
		requestID  = "01ARZ3NDEKTSV4RRFFQ69G5GA5"
		evidenceID = "01ARZ3NDEKTSV4RRFFQ69G5GA6"
		approvalID = "01ARZ3NDEKTSV4RRFFQ69G5GA7"
		artifactID = "01ARZ3NDEKTSV4RRFFQ69G5GA8"
	)
	artifactRefs := `["` + artifactID + `"]`
	sessionID := "01ARZ3NDEKTSV4RRFFQ69G5GA9"
	insertTestAgentSession(t, db, sessionID, now)
	sources := []domain.SourcePolicyRef{{PolicyID: policyID, Version: 1}}
	snapshot, err := domain.NewGateSnapshot([]domain.PolicyRequirement{
		{PolicyID: policyID, Key: "impl", Kind: domain.RequirementKindAttemptEvidence, EvidenceKey: "impl"},
	}, sources, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	reviewSnapshot, err := domain.NewGateSnapshot([]domain.PolicyRequirement{
		{PolicyID: policyID, Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
	}, sources, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	requirementsBlob := `[ { "policy_id" : "` + policyID + `", "key": "impl","kind":"attempt_evidence",  "evidence_key" : "\u0069mpl" } ]`
	reviewRequirements := `[{"policy_id":"` + policyID + `","key":"security","kind":"review_approval","purpose":"security"}]`
	sourcePoliciesBlob := `[ { "PolicyID" : "` + policyID + `", "Version":1 } ]`
	eventText := "<&>" + strings.Repeat("x", 1<<20)
	eventPayload := `{ "text" : "` + eventText + `", "value" : 1e1000 }`
	later := now.Add(2 * time.Second)

	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		statements := []struct {
			query string
			args  []any
		}{
			{`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 1, 'task', 'Gated issue', 'done', 'medium', 1, ?, ?)`,
				[]any{issueID, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now)}},
			{`INSERT INTO issue_events(issue_id, event_type, payload, created_at) VALUES (?, 'issue_created', ?, ?)`,
				[]any{issueID, eventPayload, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json, verification_json) VALUES (?, ?, 'work', 'completed', 1, 0, X'03', ?, ?, ?, ?, 'done', '[]', '[]')`,
				[]any{attemptID, issueID, sqlite.FormatStorageTime(later), sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(later), sqlite.FormatStorageTime(later)}},
			{`INSERT INTO artifacts(id, issue_id, attempt_id, type, uri, created_at) VALUES (?, ?, ?, 'file', 'evidence.txt', ?)`,
				[]any{artifactID, issueID, attemptID, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO workflow_policies(id, selector_json, requirements_json, status, version, created_at, updated_at) VALUES (?, '{"issue_types":["task"]}', '[{"key":"impl","kind":"attempt_evidence","evidence_key":"impl"}]', 'active', 2, ?, ?)`,
				[]any{policyID, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(later)}},
			{`INSERT INTO workflow_policy_events(policy_id, event_type, session_id, prior_version, new_version, payload, created_at) VALUES (?, 'policy_created', ?, NULL, 1, '{}', ?)`,
				[]any{policyID, sessionID, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO workflow_policy_events(policy_id, event_type, session_id, prior_version, new_version, payload, created_at) VALUES (?, 'policy_updated', NULL, 1, 2, '{}', ?)`,
				[]any{policyID, sqlite.FormatStorageTime(later)}},
			{`INSERT INTO attempt_gate_snapshots(attempt_id, requirements_json, source_policies_json, fingerprint, issue_version, created_at) VALUES (?, ?, ?, ?, 1, ?)`,
				[]any{attemptID, requirementsBlob, sourcePoliciesBlob, snapshot.Fingerprint, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO gate_evidence(id, attempt_id, issue_id, key, result, summary, details, artifact_ids_json, version, created_at, updated_at) VALUES (?, ?, ?, 'impl', 'satisfied', 'Implemented', 'details text', ?, 1, ?, ?)`,
				[]any{evidenceID, attemptID, issueID, artifactRefs, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(later)}},
			{`INSERT INTO gate_evidence_events(evidence_id, attempt_id, issue_id, key, event_type, version, payload, created_at) VALUES (?, ?, ?, 'impl', 'evidence_submitted', 1, '{}', ?)`,
				[]any{evidenceID, attemptID, issueID, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at) VALUES (?, ?, 1, 0, ?, '["implementation","security"]', 1, ?)`,
				[]any{targetID, issueID, artifactRefs, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO review_target_gate_snapshots(target_id, requirements_json, source_policies_json, fingerprint, issue_version, created_at) VALUES (?, ?, ?, ?, 1, ?)`,
				[]any{targetID, reviewRequirements, sourcePoliciesBlob, reviewSnapshot.Fingerprint, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, supersedes_id, active_attempt_id, version, created_at, resolved_at) VALUES (?, ?, ?, 1, 0, ?, '["implementation","security"]', 'approved', NULL, NULL, 1, ?, ?)`,
				[]any{requestID, targetID, issueID, artifactRefs, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(later)}},
			{`INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at) VALUES (?, ?, ?, ?, ?, 'security', 1, 0, 1, ?)`,
				[]any{approvalID, issueID, targetID, requestID, attemptID, sqlite.FormatStorageTime(later)}},
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed gate fixture: %v", err)
	}

	repository, err := sqlite.NewProjectRepository(db)
	if err != nil {
		t.Fatalf("NewProjectRepository() error = %v", err)
	}
	exported, err := repository.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatalf("ExportLogicalProject() error = %v", err)
	}

	gates, err := exported.DecodeGatesExtension()
	if err != nil {
		t.Fatalf("DecodeGatesExtension() error = %v", err)
	}
	if len(gates.Policies) != 1 || len(gates.PolicyEvents) != 2 || len(gates.AttemptSnapshots) != 1 ||
		len(gates.ReviewTargetSnapshots) != 1 || len(gates.Evidence) != 1 || len(gates.EvidenceEvents) != 1 ||
		len(gates.ReviewApprovals) != 1 {
		t.Fatalf("exported gates extension = %#v, want one of each entity and two policy events", gates)
	}
	if gates.Policies[0].ID != policyID || gates.Policies[0].Status != "active" || gates.Policies[0].Version != 2 {
		t.Fatalf("exported policy = %#v", gates.Policies[0])
	}
	if gates.PolicyEvents[0].EventType != "policy_created" || gates.PolicyEvents[0].PriorVersion != nil {
		t.Fatalf("first policy event = %#v, want policy_created without prior version", gates.PolicyEvents[0])
	}
	if gates.PolicyEvents[0].SessionID != nil {
		t.Fatal("export leaked a policy event session")
	}
	if gates.PolicyEvents[1].EventType != "policy_updated" || gates.PolicyEvents[1].PriorVersion == nil || *gates.PolicyEvents[1].PriorVersion != 1 {
		t.Fatalf("second policy event = %#v, want policy_updated from version 1", gates.PolicyEvents[1])
	}
	if gates.AttemptSnapshots[0].Fingerprint != snapshot.Fingerprint {
		t.Fatalf("attempt fingerprint changed on export: %s", gates.AttemptSnapshots[0].Fingerprint)
	}
	if gates.Evidence[0].Key != "impl" || gates.Evidence[0].Result != "satisfied" || gates.Evidence[0].Details == nil {
		t.Fatalf("evidence = %#v", gates.Evidence[0])
	}
	if gates.ReviewApprovals[0].Purpose != "security" || gates.ReviewApprovals[0].RequestID != requestID {
		t.Fatalf("approval = %#v", gates.ReviewApprovals[0])
	}
	if len(exported.ReviewTargets) != 1 || len(exported.ReviewTargets[0].Purposes) != 2 {
		t.Fatalf("review target purposes = %#v, want the non-default list carried", exported.ReviewTargets)
	}
	if len(exported.ReviewRequests) != 1 || len(exported.ReviewRequests[0].Purposes) != 2 {
		t.Fatalf("review request purposes = %#v, want the non-default list carried", exported.ReviewRequests)
	}

	// Older documents may contain the source session; import must redact it.
	gates.PolicyEvents[0].SessionID = &sessionID
	exported.Extensions[domain.LogicalGatesExtensionKey], err = json.Marshal(gates)
	if err != nil {
		t.Fatal(err)
	}
	data, err := domain.MarshalLogicalProjectDocument(exported)
	if err != nil {
		t.Fatalf("MarshalLogicalProjectDocument() error = %v", err)
	}
	plan, err := domain.ParseLogicalProjectImportPlan(data)
	if err != nil {
		t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
	}
	counts := plan.DryRun.Counts
	if counts.WorkflowPolicies != 1 || counts.WorkflowPolicyEvents != 2 || counts.AttemptGateSnapshots != 1 ||
		counts.ReviewTargetGateSnapshots != 1 || counts.GateEvidence != 1 || counts.GateEvidenceEvents != 1 ||
		counts.ReviewApprovals != 1 {
		t.Fatalf("dry run gate counts = %+v", counts)
	}
	plan = assignImportDestinationIDs(t, plan)

	destDB, _ := openProjectDatabase(t, "Gates destination", "Instructions")
	destRepository, err := sqlite.NewProjectRepository(destDB)
	if err != nil {
		t.Fatalf("NewProjectRepository() error = %v", err)
	}
	before, err := destRepository.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(clock.NewFakeClock(now), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewProjectService(destRepository, generator)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ original, padded, field string }{
		{`"evidence_key": "impl"`, `"evidence_key": " impl"`, "policies[0].requirements_json[0].evidence_key"},
		{`"purpose": "security"`, `"purpose": "security "`, "review_target_snapshots[0].requirements_json[0].purpose"},
	} {
		invalid := bytes.Replace(data, []byte(tc.original), []byte(tc.padded), 1)
		_, err := service.ValidateLogicalProjectImport(ctx, invalid)
		assertReservationImportDetail(t, err, domain.CodeInvalidArgument, "NONCANONICAL_VALUE", "$.extensions.gates."+tc.field)
		_, err = service.ApplyLogicalProjectImport(ctx, invalid)
		assertReservationImportDetail(t, err, domain.CodeInvalidArgument, "NONCANONICAL_VALUE", "$.extensions.gates."+tc.field)
	}
	t.Run("legacy purpose lists normalize without changing frozen requirements", func(t *testing.T) {
		legacy := exported
		legacy.ReviewTargets = append([]domain.LogicalReviewTarget(nil), exported.ReviewTargets...)
		legacy.ReviewRequests = append([]domain.LogicalReviewRequest(nil), exported.ReviewRequests...)
		legacy.ReviewTargets[0].Purposes = []string{" security ", "implementation"}
		legacy.ReviewRequests[0].Purposes = []string{"security\t", " implementation"}
		payload, err := domain.MarshalLogicalProjectDocument(legacy)
		if err != nil {
			t.Fatal(err)
		}
		db, _ := openProjectDatabase(t, "Legacy purposes", "Instructions")
		repo, err := sqlite.NewProjectRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		importer, err := application.NewProjectService(repo, generator)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := importer.ApplyLogicalProjectImport(ctx, payload); err != nil {
			t.Fatal(err)
		}
		restored, err := repo.ExportLogicalProject(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"implementation", "security"}
		if len(restored.ReviewTargets) != 1 || len(restored.ReviewRequests) != 1 ||
			!reflect.DeepEqual(restored.ReviewTargets[0].Purposes, want) || !reflect.DeepEqual(restored.ReviewRequests[0].Purposes, want) {
			t.Fatal("stored target and request purposes were not normalized")
		}
		restoredGates, err := restored.DecodeGatesExtension()
		if err != nil || len(restoredGates.ReviewTargetSnapshots) != 1 ||
			restoredGates.ReviewTargetSnapshots[0].Fingerprint != reviewSnapshot.Fingerprint ||
			!bytes.Equal(restoredGates.ReviewTargetSnapshots[0].RequirementsJSON, gates.ReviewTargetSnapshots[0].RequirementsJSON) {
			t.Fatalf("legacy list normalization changed the frozen snapshot: %v", err)
		}
		legacy.ReviewRequests[0].Purposes = []string{" implementation "}
		payload, err = domain.MarshalLogicalProjectDocument(legacy)
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.ValidateLogicalProjectImport(ctx, payload)
		assertReservationImportDetail(t, err, domain.CodeInvalidArgument, "INCONSISTENT_REFERENCE", "$.review_requests[0].purposes")
	})
	invalidPlan := plan
	invalidPlan.Document.ReviewTargets = append([]domain.LogicalReviewTarget(nil), plan.Document.ReviewTargets...)
	invalidPlan.Document.ReviewTargets[0].ArtifactIDs = []string{"01ARZ3NDEKTSV4RRFFQ69G5GA9"}
	_, err = destRepository.ApplyLogicalProjectImport(ctx, invalidPlan)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeStorageCorrupt {
		t.Fatalf("missing destination artifact mapping error = %v", err)
	}
	after, err := destRepository.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	after.ExportedAt = before.ExportedAt
	beforeJSON, err := domain.MarshalLogicalProjectDocument(before)
	if err != nil {
		t.Fatal(err)
	}
	afterJSON, err := domain.MarshalLogicalProjectDocument(after)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterJSON) != string(beforeJSON) {
		t.Fatal("rejected import left partial writes")
	}
	if _, err := destRepository.ApplyLogicalProjectImport(ctx, plan); err != nil {
		t.Fatalf("ApplyLogicalProjectImport() error = %v", err)
	}
	var wire domain.LogicalProjectDocument
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	wireGates, err := wire.DecodeGatesExtension()
	if err != nil {
		t.Fatal(err)
	}
	if err := destDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		for _, row := range []struct {
			table        string
			requirements json.RawMessage
		}{
			{"workflow_policies", wireGates.Policies[0].RequirementsJSON},
			{"attempt_gate_snapshots", wireGates.AttemptSnapshots[0].RequirementsJSON},
			{"review_target_gate_snapshots", wireGates.ReviewTargetSnapshots[0].RequirementsJSON},
		} {
			var stored string
			if err := query.QueryRowContext(ctx, "SELECT requirements_json FROM "+row.table).Scan(&stored); err != nil {
				return err
			}
			if stored != string(row.requirements) {
				return fmt.Errorf("import rewrote %s requirements: %s", row.table, stored)
			}
		}
		var count int
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM workflow_policy_events WHERE session_id IS NOT NULL`).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("import retained %d policy event sessions", count)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	destArtifactID := plan.DestinationIDs.ArtifactIDs[artifactID]
	if destArtifactID == "" || destArtifactID == artifactID {
		t.Fatalf("artifact ID not remapped: %q", destArtifactID)
	}
	if err := destDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		for _, table := range []string{"review_targets", "review_requests", "gate_evidence"} {
			var encoded string
			if err := query.QueryRowContext(ctx, "SELECT artifact_ids_json FROM "+table).Scan(&encoded); err != nil {
				return err
			}
			var references []string
			if err := json.Unmarshal([]byte(encoded), &references); err != nil {
				return err
			}
			if len(references) != 1 || references[0] != destArtifactID {
				t.Fatalf("%s artifact refs = %v, want restored artifact %q", table, references, destArtifactID)
			}
			var owner string
			if err := query.QueryRowContext(ctx, `SELECT issue_id FROM artifacts WHERE id = ?`, references[0]).Scan(&owner); err != nil {
				return err
			}
			if owner != plan.DestinationIDs.IssueIDs[issueID] {
				t.Fatalf("%s artifact belongs to %q", table, owner)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	destPolicyID := plan.DestinationIDs.WorkflowPolicyIDs[policyID]
	destAttemptID := plan.DestinationIDs.AttemptIDs[attemptID]
	destTargetID := plan.DestinationIDs.ReviewTargetIDs[targetID]
	destRequestID := plan.DestinationIDs.ReviewRequestIDs[requestID]
	if destPolicyID == "" || destPolicyID == policyID {
		t.Fatalf("destination policy id not remapped: %q", destPolicyID)
	}
	reexport, err := service.ExportLogicalProject(ctx)
	if err != nil || len(reexport) <= 1<<20 {
		t.Fatalf("large re-export: %d bytes, %v", len(reexport), err)
	}
	restored, err := domain.ParseLogicalProjectImportPlan(reexport)
	if err != nil || len(restored.Document.Events) != 1 {
		t.Fatalf("large re-export did not parse with one event: %v", err)
	}
	var event struct {
		Text  string      `json:"text"`
		Value json.Number `json:"value"`
	}
	if err := json.Unmarshal(restored.Document.Events[0].Payload, &event); err != nil || event.Text != eventText || event.Value != "1e1000" {
		t.Fatalf("opaque event value changed: %v", err)
	}
	policies, err := sqlite.NewWorkflowPolicyRepository(destDB)
	if err != nil {
		t.Fatal(err)
	}
	got, err := policies.GetAttemptGateSnapshot(ctx, ports.GetAttemptGateSnapshotCommand{AttemptID: destAttemptID})
	if err != nil || !reflect.DeepEqual(got, snapshot) {
		t.Fatalf("restored attempt snapshot = %+v, want %+v, err=%v", got, snapshot, err)
	}
	gotReview, err := policies.GetReviewTargetGateSnapshot(ctx, ports.GetReviewTargetGateSnapshotCommand{TargetID: destTargetID})
	if err != nil || !reflect.DeepEqual(gotReview, reviewSnapshot) {
		t.Fatalf("restored target snapshot = %+v, want %+v, err=%v", gotReview, reviewSnapshot, err)
	}
	for _, satisfied := range []bool{false, true} {
		evaluation, err := domain.EvaluateGate(domain.EnforcementPointCompleteWorkToDone, got.Requirements,
			domain.GateEvidence{AttemptEvidenceKeys: map[string]bool{"impl": satisfied}})
		if err != nil || evaluation.Passed() != satisfied {
			t.Fatalf("evidence=%t: gate passed=%t, err=%v", satisfied, evaluation.Passed(), err)
		}
	}

	if err := destDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		var policyStatus string
		var policyVersion int64
		if err := query.QueryRowContext(ctx, `SELECT status, version FROM workflow_policies WHERE id = ?`, destPolicyID).Scan(&policyStatus, &policyVersion); err != nil {
			t.Fatalf("imported policy row: %v", err)
		}
		if policyStatus != "active" || policyVersion != 2 {
			t.Fatalf("imported policy = %s v%d", policyStatus, policyVersion)
		}
		var eventCount int64
		if err := query.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_policy_events WHERE policy_id = ?`, destPolicyID).Scan(&eventCount); err != nil {
			t.Fatalf("imported policy events: %v", err)
		}
		if eventCount != 2 {
			t.Fatalf("imported policy events = %d, want 2", eventCount)
		}
		var storedFingerprint, storedRequirements string
		if err := query.QueryRowContext(ctx, `SELECT fingerprint, requirements_json FROM attempt_gate_snapshots WHERE attempt_id = ?`, destAttemptID).Scan(&storedFingerprint, &storedRequirements); err != nil {
			t.Fatalf("imported attempt snapshot: %v", err)
		}
		if storedFingerprint != snapshot.Fingerprint {
			t.Fatalf("imported snapshot fingerprint = %q, want the frozen %q", storedFingerprint, snapshot.Fingerprint)
		}
		if !strings.Contains(storedRequirements, policyID) || strings.Contains(storedRequirements, destPolicyID) {
			t.Fatalf("imported snapshot requirements = %q, want the source-document policy identity carried verbatim", storedRequirements)
		}
		var targetPurposes, requestPurposes string
		if err := query.QueryRowContext(ctx, `SELECT purposes_json FROM review_targets WHERE id = ?`, destTargetID).Scan(&targetPurposes); err != nil {
			t.Fatalf("imported target purposes: %v", err)
		}
		if err := query.QueryRowContext(ctx, `SELECT purposes_json FROM review_requests WHERE id = ?`, destRequestID).Scan(&requestPurposes); err != nil {
			t.Fatalf("imported request purposes: %v", err)
		}
		var parsed []string
		if err := json.Unmarshal([]byte(targetPurposes), &parsed); err != nil || len(parsed) != 2 || parsed[1] != "security" {
			t.Fatalf("imported target purposes = %q", targetPurposes)
		}
		if err := json.Unmarshal([]byte(requestPurposes), &parsed); err != nil || len(parsed) != 2 || parsed[1] != "security" {
			t.Fatalf("imported request purposes = %q", requestPurposes)
		}
		var targetSnapshotFingerprint string
		if err := query.QueryRowContext(ctx, `SELECT fingerprint FROM review_target_gate_snapshots WHERE target_id = ?`, destTargetID).Scan(&targetSnapshotFingerprint); err != nil {
			t.Fatalf("imported target snapshot: %v", err)
		}
		if targetSnapshotFingerprint != reviewSnapshot.Fingerprint {
			t.Fatalf("imported target snapshot fingerprint = %q, want the carried snapshot, not a backfill", targetSnapshotFingerprint)
		}
		var evidenceKey, evidenceResult, evidenceAttemptID string
		if err := query.QueryRowContext(ctx, `SELECT key, result, attempt_id FROM gate_evidence`).Scan(&evidenceKey, &evidenceResult, &evidenceAttemptID); err != nil {
			t.Fatalf("imported evidence: %v", err)
		}
		if evidenceKey != "impl" || evidenceResult != "satisfied" || evidenceAttemptID != destAttemptID {
			t.Fatalf("imported evidence = key=%q result=%q attempt=%q", evidenceKey, evidenceResult, evidenceAttemptID)
		}
		var evidenceEventCount int64
		if err := query.QueryRowContext(ctx, `SELECT COUNT(*) FROM gate_evidence_events`).Scan(&evidenceEventCount); err != nil {
			t.Fatalf("imported evidence events: %v", err)
		}
		if evidenceEventCount != 1 {
			t.Fatalf("imported evidence events = %d, want 1", evidenceEventCount)
		}
		var approvalPurpose, approvalRequestID string
		if err := query.QueryRowContext(ctx, `SELECT purpose, request_id FROM review_approvals`).Scan(&approvalPurpose, &approvalRequestID); err != nil {
			t.Fatalf("imported approval: %v", err)
		}
		if approvalPurpose != "security" || approvalRequestID != destRequestID {
			t.Fatalf("imported approval = purpose=%q request=%q", approvalPurpose, approvalRequestID)
		}
		return nil
	}); err != nil {
		t.Fatalf("read imported gate rows: %v", err)
	}
}

// TestProjectRepositoryGateFreeExportAndPreGatesImportStayCompatible pins
// the two compatibility promises: a project with no gate state exports a
// document without the gates namespace and without purposes fields, and
// importing a pre-gates document produces implementation-only purposes plus
// the sentinel empty target snapshot the migration backfill would have
// written -- so behaviour is unchanged (an absent snapshot already
// evaluated as zero requirements).
func TestProjectRepositoryGateFreeExportAndPreGatesImportStayCompatible(t *testing.T) {
	db, now := openProjectDatabase(t, "No gates", "Instructions")
	ctx := context.Background()

	const (
		issueID  = "01ARZ3NDEKTSV4RRFFQ69G5GB1"
		targetID = "01ARZ3NDEKTSV4RRFFQ69G5GB2"
	)
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 1, 'task', 'Plain issue', 'ready', 'medium', 1, ?, ?)`,
			issueID, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now)); err != nil {
			return err
		}
		// Default purposes and an (empty backfill) snapshot: the shapes a
		// pre-gates project holds after migration 012.
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, version, created_at) VALUES (?, ?, 1, 0, '[]', 1, ?)`,
			targetID, issueID, sqlite.FormatStorageTime(now)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO review_target_gate_snapshots(target_id, requirements_json, source_policies_json, fingerprint, issue_version, created_at) VALUES (?, '[]', '[]', ?, 1, ?)`,
			targetID, strings.Repeat("0", 64), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("seed fixture: %v", err)
	}

	repository, err := sqlite.NewProjectRepository(db)
	if err != nil {
		t.Fatalf("NewProjectRepository() error = %v", err)
	}
	exported, err := repository.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatalf("ExportLogicalProject() error = %v", err)
	}
	if len(exported.ReviewTargets) != 1 || exported.ReviewTargets[0].Purposes != nil {
		t.Fatalf("review target purposes = %#v, want omitted for the default", exported.ReviewTargets)
	}
	// The backfill snapshot is real gate state, so the namespace is present
	// for this project; a document with NO gate rows at all must omit it.
	// Simulate the pre-gates document by dropping the namespace and the
	// snapshot from the exported document, as an older build would have
	// produced.
	preGates := exported
	preGates.Extensions = nil
	data, err := domain.MarshalLogicalProjectDocument(preGates)
	if err != nil {
		t.Fatalf("MarshalLogicalProjectDocument() error = %v", err)
	}
	plan, err := domain.ParseLogicalProjectImportPlan(data)
	if err != nil {
		t.Fatalf("ParseLogicalProjectImportPlan(pre-gates) error = %v", err)
	}
	if plan.DryRun.Counts.WorkflowPolicies != 0 || plan.DryRun.Counts.ReviewTargetGateSnapshots != 0 {
		t.Fatalf("pre-gates dry run gate counts = %+v, want all zero", plan.DryRun.Counts)
	}
	plan = assignImportDestinationIDs(t, plan)

	destDB, _ := openProjectDatabase(t, "No gates destination", "Instructions")
	destRepository, err := sqlite.NewProjectRepository(destDB)
	if err != nil {
		t.Fatalf("NewProjectRepository() error = %v", err)
	}
	if _, err := destRepository.ApplyLogicalProjectImport(ctx, plan); err != nil {
		t.Fatalf("ApplyLogicalProjectImport(pre-gates) error = %v", err)
	}

	destTargetID := plan.DestinationIDs.ReviewTargetIDs[targetID]
	if err := destDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		var policyCount int64
		if err := query.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_policies`).Scan(&policyCount); err != nil {
			t.Fatalf("imported policies: %v", err)
		}
		if policyCount != 0 {
			t.Fatalf("imported policies = %d, want 0 from a pre-gates document", policyCount)
		}
		var purposesJSON string
		if err := query.QueryRowContext(ctx, `SELECT purposes_json FROM review_targets WHERE id = ?`, destTargetID).Scan(&purposesJSON); err != nil {
			t.Fatalf("imported target purposes: %v", err)
		}
		if purposesJSON != `["implementation"]` {
			t.Fatalf("imported target purposes = %q, want the implementation-only default", purposesJSON)
		}
		var storedFingerprint, storedRequirements string
		if err := query.QueryRowContext(ctx, `SELECT fingerprint, requirements_json FROM review_target_gate_snapshots WHERE target_id = ?`, destTargetID).Scan(&storedFingerprint, &storedRequirements); err != nil {
			t.Fatalf("backfilled target snapshot: %v", err)
		}
		if storedFingerprint != strings.Repeat("0", 64) || storedRequirements != "[]" {
			t.Fatalf("backfilled snapshot = fingerprint %q requirements %q, want the migration sentinel", storedFingerprint, storedRequirements)
		}
		return nil
	}); err != nil {
		t.Fatalf("read imported rows: %v", err)
	}
}

// TestProjectRepositoryRemapsEventCursorsOnImport is ISSUE-231's regression.
// Imported events get fresh destination IDs, but every durable cursor that
// names an event-log position used to be restored verbatim. A source project
// whose log had run past the destination's (here: source IDs 900 and 4100
// replayed into a two-event destination) therefore left cursors above every
// ID the destination could ever assign, so the "did anything happen after
// this position" question they exist to answer stayed answered "no" forever.
func TestProjectRepositoryRemapsEventCursorsOnImport(t *testing.T) {
	db, now := openProjectDatabase(t, "Cursors", "Instructions")
	ctx := context.Background()

	const (
		issueID    = "01ARZ3NDEKTSV4RRFFQ69G5HA1"
		attemptID  = "01ARZ3NDEKTSV4RRFFQ69G5HA2"
		targetID   = "01ARZ3NDEKTSV4RRFFQ69G5HA3"
		requestID  = "01ARZ3NDEKTSV4RRFFQ69G5HA4"
		approvalID = "01ARZ3NDEKTSV4RRFFQ69G5HA5"
		// Deliberately non-contiguous and far above anything an empty
		// destination will assign.
		firstSourceEventID  = 900
		secondSourceEventID = 4100
	)
	later := now.Add(2 * time.Second)

	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		statements := []struct {
			query string
			args  []any
		}{
			{`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 1, 'task', 'Cursor issue', 'review', 'medium', 2, ?, ?)`,
				[]any{issueID, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(later)}},
			{`INSERT INTO issue_events(id, issue_id, event_type, payload, created_at, source) VALUES (?, ?, 'issue_created', '{}', ?, 'issue')`,
				[]any{firstSourceEventID, issueID, sqlite.FormatStorageTime(now)}},
			{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json, verification_json) VALUES (?, ?, 'work', 'completed', 1, ?, X'04', ?, ?, ?, ?, 'done', '[]', '[]')`,
				[]any{attemptID, issueID, firstSourceEventID, sqlite.FormatStorageTime(later), sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(later), sqlite.FormatStorageTime(later)}},
			{`INSERT INTO issue_events(id, issue_id, event_type, payload, created_at, source) VALUES (?, ?, 'issue_updated', '{}', ?, 'issue')`,
				[]any{secondSourceEventID, issueID, sqlite.FormatStorageTime(later)}},
			{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at) VALUES (?, ?, 2, ?, '[]', '["implementation"]', 1, ?)`,
				[]any{targetID, issueID, secondSourceEventID, sqlite.FormatStorageTime(later)}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, supersedes_id, active_attempt_id, version, created_at, resolved_at) VALUES (?, ?, ?, 2, ?, '[]', '["implementation"]', 'approved', NULL, NULL, 1, ?, ?)`,
				[]any{requestID, targetID, issueID, secondSourceEventID, sqlite.FormatStorageTime(later), sqlite.FormatStorageTime(later)}},
			{`INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at) VALUES (?, ?, ?, ?, ?, 'implementation', 2, ?, 1, ?)`,
				[]any{approvalID, issueID, targetID, requestID, attemptID, secondSourceEventID, sqlite.FormatStorageTime(later)}},
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed cursor fixture: %v", err)
	}

	repository, err := sqlite.NewProjectRepository(db)
	if err != nil {
		t.Fatalf("NewProjectRepository() error = %v", err)
	}
	exported, err := repository.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatalf("ExportLogicalProject() error = %v", err)
	}
	if len(exported.Events) != 2 || exported.Events[0].SourceID != firstSourceEventID || exported.Events[1].SourceID != secondSourceEventID {
		t.Fatalf("exported events = %#v, want the two seeded source IDs", exported.Events)
	}

	data, err := domain.MarshalLogicalProjectDocument(exported)
	if err != nil {
		t.Fatalf("MarshalLogicalProjectDocument() error = %v", err)
	}
	plan, err := domain.ParseLogicalProjectImportPlan(data)
	if err != nil {
		t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
	}
	plan = assignImportDestinationIDs(t, plan)

	destDB, _ := openProjectDatabase(t, "Cursors destination", "Instructions")
	destRepository, err := sqlite.NewProjectRepository(destDB)
	if err != nil {
		t.Fatalf("NewProjectRepository() error = %v", err)
	}
	if _, err := destRepository.ApplyLogicalProjectImport(ctx, plan); err != nil {
		t.Fatalf("ApplyLogicalProjectImport() error = %v", err)
	}

	var latestDestEventID, firstDestEventID, attemptCursor, targetCursor, requestCursor, approvalCursor int64
	var destRequestID, destIssueID string
	if err := destDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT COALESCE(MIN(id), 0), COALESCE(MAX(id), 0) FROM issue_events`).Scan(&firstDestEventID, &latestDestEventID); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT context_event_id_at_start FROM work_attempts`).Scan(&attemptCursor); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT latest_event_id FROM review_targets`).Scan(&targetCursor); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT id, issue_id, target_event_id FROM review_requests`).Scan(&destRequestID, &destIssueID, &requestCursor); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT target_event_id FROM review_approvals`).Scan(&approvalCursor)
	}); err != nil {
		t.Fatalf("read imported cursors: %v", err)
	}

	// AC1/AC3: not one cursor still names a source-log position.
	for _, cursor := range []struct {
		name string
		got  int64
		want int64
	}{
		{name: "work_attempts.context_event_id_at_start", got: attemptCursor, want: firstDestEventID},
		{name: "review_targets.latest_event_id", got: targetCursor, want: latestDestEventID},
		{name: "review_requests.target_event_id", got: requestCursor, want: latestDestEventID},
		{name: "review_approvals.target_event_id", got: approvalCursor, want: latestDestEventID},
	} {
		if cursor.got != cursor.want {
			t.Fatalf("%s = %d, want the destination position %d (destination log ends at %d)", cursor.name, cursor.got, cursor.want, latestDestEventID)
		}
	}

	destReviews, err := sqlite.NewReviewRepository(destDB)
	if err != nil {
		t.Fatalf("NewReviewRepository() error = %v", err)
	}
	imported, err := destReviews.GetReviewRequest(ctx, destRequestID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if imported.TargetStale {
		t.Fatalf("imported review request is stale immediately after import")
	}

	// AC5: the third leg keeps the destination's own positions rather than
	// resurrecting the source's.
	reExported, err := destRepository.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatalf("re-export ExportLogicalProject() error = %v", err)
	}
	if len(reExported.ReviewTargets) != 1 || reExported.ReviewTargets[0].LatestEventID != latestDestEventID {
		t.Fatalf("re-exported review target = %#v, want latest_event_id %d", reExported.ReviewTargets, latestDestEventID)
	}

	// AC2: post-import implementation activity disqualifies the imported
	// review exactly as it would a natively created one -- the whole point
	// of a cursor the destination log can actually pass.
	if err := destDB.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at, source) VALUES (?, 'issue_updated', '{}', ?, 'issue')`,
			destIssueID, sqlite.FormatStorageTime(later.Add(time.Minute)))
		return err
	}); err != nil {
		t.Fatalf("record post-import activity: %v", err)
	}
	afterActivity, err := destReviews.GetReviewRequest(ctx, destRequestID)
	if err != nil {
		t.Fatalf("GetReviewRequest() after activity error = %v", err)
	}
	if !afterActivity.TargetStale {
		t.Fatalf("imported review request survived post-import implementation activity; its cursor is still unreachable")
	}
}

func TestProjectImportRejectsInconsistentReviewApprovals(t *testing.T) {
	sourceDB, now := openProjectDatabase(t, "Inconsistent approvals", "Instructions")
	ctx := context.Background()

	const (
		issueID        = "01ARZ3NDEKTSV4RRFFQ69G5HA0"
		otherIssueID   = "01ARZ3NDEKTSV4RRFFQ69G5HA1"
		attemptID      = "01ARZ3NDEKTSV4RRFFQ69G5HA2"
		otherAttemptID = "01ARZ3NDEKTSV4RRFFQ69G5HA3"
		targetID       = "01ARZ3NDEKTSV4RRFFQ69G5HA4"
		requestID      = "01ARZ3NDEKTSV4RRFFQ69G5HA5"
		approvalID     = "01ARZ3NDEKTSV4RRFFQ69G5HA6"
	)
	if err := seedIssue(t, sourceDB, issueID, 1, domain.StatusReady, "review", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, sourceDB, otherIssueID, 2, domain.StatusReady, "ready", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := sourceDB.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		timestamp := sqlite.FormatStorageTime(now)
		for _, stmt := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at)
				VALUES (?, ?, 'work', 'completed', 1, 0, X'01', ?, ?, ?, ?)`, []any{attemptID, issueID, timestamp, timestamp, timestamp, timestamp}},
			{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at)
				VALUES (?, ?, 'work', 'completed', 1, 0, X'02', ?, ?, ?, ?)`, []any{otherAttemptID, otherIssueID, timestamp, timestamp, timestamp, timestamp}},
			{`INSERT INTO issue_events(id, issue_id, event_type, payload, created_at, source)
				VALUES (1, ?, 'issue_updated', '{"changed_fields":["title"]}', ?, 'issue')`, []any{issueID, timestamp}},
			{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
				VALUES (?, ?, 1, 0, '[]', '["security"]', 1, ?)`, []any{targetID, issueID, timestamp}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
				VALUES (?, ?, ?, 1, 0, '[]', '["security"]', 'approved', 1, ?, ?)`, []any{requestID, targetID, issueID, timestamp, timestamp}},
			{`INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at)
				VALUES (?, ?, ?, ?, ?, 'security', 1, 1, 1, ?)`, []any{approvalID, issueID, targetID, requestID, attemptID, timestamp}},
		} {
			if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	sourceRepo, err := sqlite.NewProjectRepository(sourceDB)
	if err != nil {
		t.Fatal(err)
	}
	baseDoc, err := sourceRepo.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	baseGates, err := baseDoc.DecodeGatesExtension()
	if err != nil {
		t.Fatal(err)
	}

	generator, err := ids.NewGenerator(clock.NewFakeClock(now), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		mutate    func(doc *domain.LogicalProjectDocument, gates *domain.LogicalGatesExtension)
		wantField string
	}{
		{
			name: "cancelled request",
			mutate: func(doc *domain.LogicalProjectDocument, _ *domain.LogicalGatesExtension) {
				doc.ReviewRequests[0].Status = "cancelled"
			},
			wantField: "$.extensions.gates.review_approvals[0].request_id",
		},
		{
			name: "purpose outside request purposes",
			mutate: func(_ *domain.LogicalProjectDocument, gates *domain.LogicalGatesExtension) {
				gates.ReviewApprovals[0].Purpose = "design"
			},
			wantField: "$.extensions.gates.review_approvals[0].purpose",
		},
		{
			name: "cross-issue approving attempt",
			mutate: func(_ *domain.LogicalProjectDocument, gates *domain.LogicalGatesExtension) {
				gates.ReviewApprovals[0].AttemptID = otherAttemptID
			},
			wantField: "$.extensions.gates.review_approvals[0].attempt_id",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := baseDoc
			doc.ReviewRequests = append([]domain.LogicalReviewRequest(nil), baseDoc.ReviewRequests...)
			gates := baseGates
			gates.ReviewApprovals = append([]domain.LogicalReviewApproval(nil), baseGates.ReviewApprovals...)
			tc.mutate(&doc, &gates)
			rawGates, err := json.Marshal(gates)
			if err != nil {
				t.Fatal(err)
			}
			doc.Extensions = map[string]json.RawMessage{domain.LogicalGatesExtensionKey: rawGates}
			payload, err := domain.MarshalLogicalProjectDocument(doc)
			if err != nil {
				t.Fatal(err)
			}

			destDB, _ := openProjectDatabase(t, "Dest "+tc.name, "Instructions")
			destRepo, err := sqlite.NewProjectRepository(destDB)
			if err != nil {
				t.Fatal(err)
			}
			service, err := application.NewProjectService(destRepo, generator)
			if err != nil {
				t.Fatal(err)
			}

			_, err = service.ValidateLogicalProjectImport(ctx, payload)
			assertReservationImportDetail(t, err, domain.CodeInvalidArgument, "INCONSISTENT_REFERENCE", tc.wantField)

			_, err = service.ApplyLogicalProjectImport(ctx, payload)
			assertReservationImportDetail(t, err, domain.CodeInvalidArgument, "INCONSISTENT_REFERENCE", tc.wantField)

			hasContent, err := destRepo.HasLogicalProjectImportDestinationContent(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if hasContent {
				t.Fatal("failed apply left content in destination project")
			}
		})
	}
}

func TestExportLogicalProjectVersionMatchesDomainSerializer(t *testing.T) {
	for _, tc := range []struct {
		name           string
		artifactMeta   bool
		approvalStale  bool
		approvalFuture bool
		wantVersion    int
	}{
		{name: "plain v2", wantVersion: 2},
		{name: "artifact metadata only v3", artifactMeta: true, wantVersion: 3},
		{name: "approval known_stale only v4", approvalStale: true, wantVersion: 4},
		{name: "approval future_cursor_offset only v4", approvalFuture: true, wantVersion: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, now := openProjectDatabase(t, "Version parity", "Instructions")
			ctx := context.Background()
			const (
				issueID    = "01ARZ3NDEKTSV4RRFFQ69G5HB0"
				attemptID  = "01ARZ3NDEKTSV4RRFFQ69G5HB1"
				artifactID = "01ARZ3NDEKTSV4RRFFQ69G5HB2"
				targetID   = "01ARZ3NDEKTSV4RRFFQ69G5HB3"
				requestID  = "01ARZ3NDEKTSV4RRFFQ69G5HB4"
				approvalID = "01ARZ3NDEKTSV4RRFFQ69G5HB5"
			)
			if err := seedIssue(t, db, issueID, 1, domain.StatusReady, "review", nil, nil, now); err != nil {
				t.Fatal(err)
			}
			if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
				timestamp := sqlite.FormatStorageTime(now)
				if tc.artifactMeta {
					if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(id, issue_id, type, uri, metadata, created_at)
						VALUES (?, ?, 'file', 'note.txt', '{"a":1}', ?)`, artifactID, issueID, timestamp); err != nil {
						return err
					}
				}
				if tc.approvalStale || tc.approvalFuture {
					if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at)
						VALUES (?, ?, 'work', 'completed', 1, 0, X'01', ?, ?, ?, ?)`, attemptID, issueID, timestamp, timestamp, timestamp, timestamp); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
						VALUES (?, ?, 1, 0, '[]', '["implementation"]', 1, ?)`, targetID, issueID, timestamp); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
						VALUES (?, ?, ?, 1, 0, '[]', '["implementation"]', 'approved', 1, ?, ?)`, requestID, targetID, issueID, timestamp, timestamp); err != nil {
						return err
					}
					cursor := 0
					if tc.approvalFuture {
						cursor = 2
					}
					if _, err := tx.ExecContext(ctx, `INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at)
						VALUES (?, ?, ?, ?, ?, 'implementation', 1, ?, 1, ?)`, approvalID, issueID, targetID, requestID, attemptID, cursor, timestamp); err != nil {
						return err
					}
					if tc.approvalStale {
						if _, err := tx.ExecContext(ctx, `INSERT INTO review_approval_staleness(approval_id) VALUES (?)`, approvalID); err != nil {
							return err
						}
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			repo, err := sqlite.NewProjectRepository(db)
			if err != nil {
				t.Fatal(err)
			}
			exported, err := repo.ExportLogicalProject(ctx)
			if err != nil {
				t.Fatalf("ExportLogicalProject() error = %v", err)
			}
			if exported.Version != tc.wantVersion {
				t.Fatalf("SQLite exported version = %d, want %d", exported.Version, tc.wantVersion)
			}
			// Lower version to 2 and verify domain serializer promotes to the same version.
			exported.Version = 2
			resolved, err := domain.ResolveLogicalProjectExportVersion(exported)
			if err != nil {
				t.Fatalf("ResolveLogicalProjectExportVersion() error = %v", err)
			}
			if resolved != tc.wantVersion {
				t.Fatalf("domain resolved version = %d, want %d", resolved, tc.wantVersion)
			}
			wire, err := domain.MarshalLogicalProjectDocument(exported)
			if err != nil {
				t.Fatalf("MarshalLogicalProjectDocument() error = %v", err)
			}
			plan, err := domain.ParseLogicalProjectImportPlan(wire)
			if err != nil {
				t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
			}
			if plan.Document.Version != tc.wantVersion {
				t.Fatalf("wire parsed version = %d, want %d", plan.Document.Version, tc.wantVersion)
			}
		})
	}
}

func TestLogicalProjectTwoSuccessiveRoundTripsAndMidImportRollback(t *testing.T) {
	ctx := context.Background()
	db, now := openProjectDatabase(t, "r7-roundtrip", "Round trip instructions")
	timestamp := sqlite.FormatStorageTime(now)

	const (
		issueID         = "01ARZ3NDEKTSV4RRFFQ69G5FK0"
		otherIssueID    = "01ARZ3NDEKTSV4RRFFQ69G5FK1"
		attemptID       = "01ARZ3NDEKTSV4RRFFQ69G5FK2"
		activeAttemptID = "01ARZ3NDEKTSV4RRFFQ69G5FK3"
		policyID        = "01ARZ3NDEKTSV4RRFFQ69G5FK4"
		targetID        = "01ARZ3NDEKTSV4RRFFQ69G5FK5"
		requestID       = "01ARZ3NDEKTSV4RRFFQ69G5FK6"
		approvalSecID   = "01ARZ3NDEKTSV4RRFFQ69G5FK7"
		approvalCompID  = "01ARZ3NDEKTSV4RRFFQ69G5FK8"
		approvalAuditID = "01ARZ3NDEKTSV4RRFFQ69G5FK9"
	)

	opaquePayload := fmt.Sprintf(`{"changed_fields":["priority"],"opaque_issue_ref":"%s","request_id":"%s"}`, issueID, requestID)
	reviewEventPayload := fmt.Sprintf(`{"request_id":"%s","target_id":"%s"}`, requestID, targetID)
	requirementsJSON := `[{"key":"sec","kind":"review_approval","purpose":"security"},{"key":"comp","kind":"review_approval","purpose":"compliance"},{"key":"aud","kind":"review_approval","purpose":"audit"}]`

	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 1, 'task', 'Round trip target', 'ready', 'medium', 1, ?, ?)`, []any{issueID, timestamp, timestamp}},
			{`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 2, 'task', 'Active work holder', 'ready', 'low', 1, ?, ?)`, []any{otherIssueID, timestamp, timestamp}},
			{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at) VALUES (?, ?, 'work', 'completed', 1, 0, X'01', ?, ?, ?, ?)`, []any{attemptID, issueID, timestamp, timestamp, timestamp, timestamp}},
			{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at) VALUES (?, ?, 'work', 'active', 1, 0, X'02', ?, ?, ?)`, []any{activeAttemptID, otherIssueID, timestamp, timestamp, timestamp}},
			// Sparse event IDs: 2, 7, 9 (omitted active-attempt event), and 11 (priority-only opaque issue payload).
			{`INSERT INTO issue_events(id, issue_id, attempt_id, event_type, payload, created_at, source) VALUES (2, ?, NULL, 'issue_updated', '{"changed_fields":["title"]}', ?, 'issue')`, []any{issueID, timestamp}},
			{`INSERT INTO issue_events(id, issue_id, attempt_id, event_type, payload, created_at, source) VALUES (7, ?, NULL, 'review_requested', ?, ?, 'review')`, []any{issueID, reviewEventPayload, timestamp}},
			{`INSERT INTO issue_events(id, issue_id, attempt_id, event_type, payload, created_at, source) VALUES (9, ?, ?, 'issue_updated', '{"changed_fields":["description"]}', ?, 'issue')`, []any{otherIssueID, activeAttemptID, timestamp}},
			{`INSERT INTO issue_events(id, issue_id, attempt_id, event_type, payload, created_at, source) VALUES (11, ?, NULL, 'issue_updated', ?, ?, 'issue')`, []any{issueID, opaquePayload, timestamp}},
			{`INSERT INTO workflow_policies(id, selector_json, requirements_json, status, version, created_at, updated_at) VALUES (?, '{"issue_types":["task"]}', ?, 'active', 1, ?, ?)`, []any{policyID, requirementsJSON, timestamp, timestamp}},
			{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at) VALUES (?, ?, 1, 2, '[]', '["audit","compliance","security"]', 1, ?)`, []any{targetID, issueID, timestamp}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at) VALUES (?, ?, ?, 1, 2, '[]', '["audit","compliance","security"]', 'approved', 1, ?, ?)`, []any{requestID, targetID, issueID, timestamp, timestamp}},
			// Two future approvals sharing source head 11 (offsets 1 and 3), plus one explicitly stale approval.
			{`INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at) VALUES (?, ?, ?, ?, ?, 'security', 1, 12, 1, ?)`, []any{approvalSecID, issueID, targetID, requestID, attemptID, timestamp}},
			{`INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at) VALUES (?, ?, ?, ?, ?, 'compliance', 1, 14, 1, ?)`, []any{approvalCompID, issueID, targetID, requestID, attemptID, timestamp}},
			{`INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at) VALUES (?, ?, ?, ?, ?, 'audit', 1, 2, 1, ?)`, []any{approvalAuditID, issueID, targetID, requestID, attemptID, timestamp}},
			{`INSERT INTO review_approval_staleness(approval_id) VALUES (?)`, []any{approvalAuditID}},
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s.q, s.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed round-trip fixture: %v", err)
	}

	inspectState := func(database *sqlite.DB, targetIssueID string) (domain.GateEvaluation, domain.GateEvidence, bool, string, string) {
		t.Helper()
		policies, err := sqlite.NewWorkflowPolicyRepository(database)
		if err != nil {
			t.Fatal(err)
		}
		issues, err := sqlite.NewIssueRepository(database)
		if err != nil {
			t.Fatal(err)
		}
		identifier, err := domain.ParseIssueIdentifier(targetIssueID)
		if err != nil {
			t.Fatal(err)
		}
		diagnostic, err := policies.LoadGateDiagnostic(ctx, ports.GateDiagnosticCommand{
			Identifier: identifier,
			Point:      domain.EnforcementPointCompleteWorkToDone,
		})
		if err != nil {
			t.Fatalf("LoadGateDiagnostic() error = %v", err)
		}
		evaluation, err := domain.EvaluateGate(domain.EnforcementPointCompleteWorkToDone, diagnostic.Requirements, diagnostic.Evidence)
		if err != nil {
			t.Fatalf("EvaluateGate() error = %v", err)
		}
		claimableFilter := true
		claimableList, err := issues.ListIssues(ctx, ports.ListIssuesCommand{
			Input: domain.ListIssuesInput{IsClaimable: &claimableFilter},
			Now:   now,
		})
		if err != nil {
			t.Fatalf("ListIssues() error = %v", err)
		}
		isClaimable := false
		for _, item := range claimableList.Items {
			if item.ID == targetIssueID {
				isClaimable = true
			}
		}
		var gotOpaque, gotReview string
		if err := database.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
			if err := query.QueryRowContext(ctx, `SELECT payload FROM issue_events WHERE source = 'issue' AND payload LIKE '%opaque_issue_ref%'`).Scan(&gotOpaque); err != nil {
				return err
			}
			return query.QueryRowContext(ctx, `SELECT payload FROM issue_events WHERE source = 'review' AND event_type = 'review_requested'`).Scan(&gotReview)
		}); err != nil {
			t.Fatalf("read event payloads: %v", err)
		}
		return evaluation, diagnostic.Evidence, isClaimable, gotOpaque, gotReview
	}

	sourceEval, sourceEvidence, sourceClaimable, sourceOpaque, _ := inspectState(db, issueID)
	if sourceEval.Passed() || !sourceEvidence.ReviewApprovalPurposes["security"] || !sourceEvidence.ReviewApprovalPurposes["compliance"] || sourceEvidence.ReviewApprovalPurposes["audit"] {
		t.Fatalf("source evaluation = %#v evidence = %#v, want passed=false security=true compliance=true audit=false", sourceEval, sourceEvidence)
	}
	if !sourceClaimable {
		t.Fatal("source target issue should be claimable")
	}

	sourceRepo, _ := sqlite.NewProjectRepository(db)
	export1, err := sourceRepo.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatalf("export1 error = %v", err)
	}
	if export1.Version != 4 {
		t.Fatalf("export1.Version = %d, want 4", export1.Version)
	}
	if len(export1.Events) != 3 {
		t.Fatalf("len(export1.Events) = %d, want 3 (active-attempt event omitted)", len(export1.Events))
	}
	wire1, err := domain.MarshalLogicalProjectDocument(export1)
	if err != nil {
		t.Fatalf("marshal export1: %v", err)
	}

	roundTrip := func(name string, wire []byte) (*sqlite.DB, domain.LogicalProjectDocument, domain.LogicalProjectImportDestinationIDs) {
		t.Helper()
		plan, err := domain.ParseLogicalProjectImportPlan(wire)
		if err != nil {
			t.Fatalf("%s parse error = %v", name, err)
		}
		plan = assignImportDestinationIDs(t, plan)
		dest, _ := openProjectDatabase(t, name, "Empty")
		repo, _ := sqlite.NewProjectRepository(dest)
		if _, err := repo.ApplyLogicalProjectImport(ctx, plan); err != nil {
			t.Fatalf("%s apply error = %v", name, err)
		}
		exported, err := repo.ExportLogicalProject(ctx)
		if err != nil {
			t.Fatalf("%s re-export error = %v", name, err)
		}
		return dest, exported, plan.DestinationIDs
	}

	compactJSON := func(t *testing.T, raw string) string {
		t.Helper()
		var buf bytes.Buffer
		if err := json.Compact(&buf, []byte(raw)); err != nil {
			t.Fatalf("compact JSON %q: %v", raw, err)
		}
		return buf.String()
	}

	dest1, export2, dest1IDs := roundTrip("r7-dest1", wire1)
	dest1Eval, dest1Evidence, dest1Claimable, dest1Opaque, dest1Review := inspectState(dest1, dest1IDs.IssueIDs[issueID])
	if dest1Eval.Passed() != sourceEval.Passed() || !reflect.DeepEqual(dest1Evidence.ReviewApprovalPurposes, sourceEvidence.ReviewApprovalPurposes) {
		t.Fatalf("dest1 diagnostic mismatch: eval=%#v evidence=%#v, want eval=%#v evidence=%#v", dest1Eval, dest1Evidence, sourceEval, sourceEvidence)
	}
	if dest1Claimable != sourceClaimable {
		t.Fatalf("dest1 claimable = %t, want %t", dest1Claimable, sourceClaimable)
	}
	if compactJSON(t, dest1Opaque) != compactJSON(t, sourceOpaque) {
		t.Fatalf("dest1 opaque issue payload mutated: got %s, want %s", dest1Opaque, sourceOpaque)
	}
	wantDest1Review := fmt.Sprintf(`{"request_id":"%s","target_id":"%s"}`, dest1IDs.ReviewRequestIDs[requestID], dest1IDs.ReviewTargetIDs[targetID])
	if compactJSON(t, dest1Review) != compactJSON(t, wantDest1Review) {
		t.Fatalf("dest1 review payload = %s, want %s", dest1Review, wantDest1Review)
	}

	wire2, err := domain.MarshalLogicalProjectDocument(export2)
	if err != nil {
		t.Fatalf("marshal export2: %v", err)
	}
	dest2, export3, dest2IDs := roundTrip("r7-dest2", wire2)
	dest2Eval, dest2Evidence, dest2Claimable, dest2Opaque, dest2Review := inspectState(dest2, dest2IDs.IssueIDs[dest1IDs.IssueIDs[issueID]])
	if dest2Eval.Passed() != sourceEval.Passed() || !reflect.DeepEqual(dest2Evidence.ReviewApprovalPurposes, sourceEvidence.ReviewApprovalPurposes) {
		t.Fatalf("dest2 diagnostic mismatch: eval=%#v evidence=%#v, want eval=%#v evidence=%#v", dest2Eval, dest2Evidence, sourceEval, sourceEvidence)
	}
	if dest2Claimable != sourceClaimable {
		t.Fatalf("dest2 claimable = %t, want %t", dest2Claimable, sourceClaimable)
	}
	if compactJSON(t, dest2Opaque) != compactJSON(t, sourceOpaque) {
		t.Fatalf("dest2 opaque issue payload mutated: got %s, want %s", dest2Opaque, sourceOpaque)
	}
	wantDest2Review := fmt.Sprintf(`{"request_id":"%s","target_id":"%s"}`, dest2IDs.ReviewRequestIDs[dest1IDs.ReviewRequestIDs[requestID]], dest2IDs.ReviewTargetIDs[dest1IDs.ReviewTargetIDs[targetID]])
	if compactJSON(t, dest2Review) != compactJSON(t, wantDest2Review) {
		t.Fatalf("dest2 review payload = %s, want %s", dest2Review, wantDest2Review)
	}

	// Verify export2 and export3 normalize identically for version, counts, offsets, and stale flags.
	assertApprovalMetadata := func(label string, doc domain.LogicalProjectDocument) {
		t.Helper()
		if doc.Version != 4 {
			t.Fatalf("%s version = %d, want 4", label, doc.Version)
		}
		if len(doc.Events) != 3 || len(doc.Issues) != 2 || len(doc.ReviewRequests) != 1 {
			t.Fatalf("%s unexpected counts: events=%d issues=%d requests=%d", label, len(doc.Events), len(doc.Issues), len(doc.ReviewRequests))
		}
		gates, err := doc.DecodeGatesExtension()
		if err != nil {
			t.Fatalf("%s DecodeGatesExtension() error = %v", label, err)
		}
		offsets := map[string]int64{}
		stale := map[string]bool{}
		for _, a := range gates.ReviewApprovals {
			offsets[a.Purpose] = a.FutureCursorOffset
			stale[a.Purpose] = a.KnownStale
		}
		if offsets["security"] != 1 || offsets["compliance"] != 3 || offsets["audit"] != 0 {
			t.Fatalf("%s future cursor offsets = %v, want security=1 compliance=3 audit=0", label, offsets)
		}
		if stale["security"] || stale["compliance"] || !stale["audit"] {
			t.Fatalf("%s known_stale flags = %v, want security=false compliance=false audit=true", label, stale)
		}
	}
	assertApprovalMetadata("export2", export2)
	assertApprovalMetadata("export3", export3)

	// Injected mid-import failure must roll back every write and leave projects unchanged.
	rollbackDB, _ := openProjectDatabase(t, "r7-rollback-initial", "Initial instructions")
	var initialName, initialInstructions, initialCreatedAt, initialUpdatedAt string
	var initialNextSeq int64
	if err := rollbackDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT name, instructions, next_issue_number, created_at, updated_at FROM projects`).Scan(
			&initialName, &initialInstructions, &initialNextSeq, &initialCreatedAt, &initialUpdatedAt,
		)
	}); err != nil {
		t.Fatal(err)
	}
	if err := rollbackDB.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER fail_mid_import BEFORE INSERT ON review_approvals BEGIN SELECT RAISE(ABORT, 'injected mid-import failure'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rollbackPlan, err := domain.ParseLogicalProjectImportPlan(wire1)
	if err != nil {
		t.Fatal(err)
	}
	rollbackPlan = assignImportDestinationIDs(t, rollbackPlan)
	rollbackRepo, _ := sqlite.NewProjectRepository(rollbackDB)
	if _, err := rollbackRepo.ApplyLogicalProjectImport(ctx, rollbackPlan); err == nil {
		t.Fatal("ApplyLogicalProjectImport() succeeded despite injected mid-import failure trigger")
	}
	hasContent, err := rollbackRepo.HasLogicalProjectImportDestinationContent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if hasContent {
		t.Fatal("destination still has durable content after mid-import failure rollback")
	}
	for _, table := range []string{"issues", "issue_events", "review_requests", "workflow_policies", "review_approvals"} {
		var count int
		if err := rollbackDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
			return query.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count)
		}); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("table %s has %d rows after rollback, want 0", table, count)
		}
	}
	var afterName, afterInstructions, afterCreatedAt, afterUpdatedAt string
	var afterNextSeq int64
	if err := rollbackDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT name, instructions, next_issue_number, created_at, updated_at FROM projects`).Scan(
			&afterName, &afterInstructions, &afterNextSeq, &afterCreatedAt, &afterUpdatedAt,
		)
	}); err != nil {
		t.Fatal(err)
	}
	if afterName != initialName || afterInstructions != initialInstructions || afterNextSeq != initialNextSeq ||
		afterCreatedAt != initialCreatedAt || afterUpdatedAt != initialUpdatedAt {
		t.Fatalf("projects row changed after rollback: got (%q, %q, %d, %q, %q), want (%q, %q, %d, %q, %q)",
			afterName, afterInstructions, afterNextSeq, afterCreatedAt, afterUpdatedAt,
			initialName, initialInstructions, initialNextSeq, initialCreatedAt, initialUpdatedAt)
	}
}

func TestApplyLogicalProjectImportRejectsRawValidatedExtensionKeys(t *testing.T) {
	ctx := context.Background()
	for _, key := range []string{domain.LogicalReservationsExtensionKey, domain.LogicalGatesExtensionKey} {
		t.Run(key, func(t *testing.T) {
			destDB, _ := openProjectDatabase(t, "reject-raw-"+key, "instructions")
			repo, err := sqlite.NewProjectRepository(destDB)
			if err != nil {
				t.Fatal(err)
			}
			plan := domain.LogicalProjectImportPlan{
				Document: domain.LogicalProjectDocument{
					Extensions: map[string]json.RawMessage{key: json.RawMessage(`{"version":1}`)},
				},
			}
			_, err = repo.ApplyLogicalProjectImport(ctx, plan)
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeStorageCorrupt {
				t.Fatalf("ApplyLogicalProjectImport() error = %v, want %s", err, domain.CodeStorageCorrupt)
			}
		})
	}
}
