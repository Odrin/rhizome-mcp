package sqlite_test

import (
	"context"
	"errors"
	"testing"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

// ISSUE-173: a review request must cover every purpose an active
// review_approval policy currently requires for its target, resolved and
// frozen at creation time (docs/02 §17.5/§17.6).
func TestCreateReviewRequestRejectsMissingRequiredPurpose(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-purpose-create-missing")
	defer fixture.close()
	createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
		{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
	})
	issue := createAttemptIssue(t, fixture, "needs security purpose", domain.StatusReady)
	workClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	toReview := finishInput(workClaim, domain.AttemptOutcomeCompleted)
	toReview.TargetIssueStatus = statusPointer(domain.StatusReview)
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, toReview)
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: finished.Issue.Version, TargetEventID: finished.LatestEventID,
		Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
	})
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeReviewPurposeRequired {
		t.Fatalf("error = %v, want CodeReviewPurposeRequired", err)
	}
	if len(domainErr.Details) != 1 || domainErr.Details[0].Field != "purposes" {
		t.Fatalf("details = %+v, want one purposes detail naming security", domainErr.Details)
	}
}

// The end-to-end promise ISSUE-173 exists for: a review request whose
// purposes cover the target's frozen requirement re-evaluates against that
// target's own snapshot at approve_review (not the reviewing attempt's
// claim-time snapshot), grants one immutable review_approvals row per
// purpose it covers, and that approval later satisfies the SAME
// review_approval requirement at complete_work_to_done for a completely
// different, later work attempt on the same issue -- proving the live,
// issue-scoped lookup (not a snapshot) is what complete_work_to_done reads.
// TestApproveReviewGrantsApprovalReusableOnlyWhileReviewedWorkIsUnchanged
// pins the ISSUE-223 semantics: approving a request grants one immutable
// approval row per covered purpose, and that approval keeps satisfying
// complete_work_to_done's review_approval requirement only while nothing
// disqualifying has happened to the issue since the position it was granted
// against. Reopening the issue and doing more work invalidates it, so the
// reviewer-free completion path can no longer ship unreviewed changes
// through a green security gate.
func TestApproveReviewGrantsApprovalReusableOnlyWhileReviewedWorkIsUnchanged(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-purpose-approve-grants")
	defer fixture.close()
	createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
		{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
	})
	issue := createAttemptIssue(t, fixture, "security reviewed", domain.StatusReady)
	workClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	toReview := finishInput(workClaim, domain.AttemptOutcomeCompleted)
	toReview.TargetIssueStatus = statusPointer(domain.StatusReview)
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, toReview)
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: finished.Issue.Version, TargetEventID: finished.LatestEventID,
		Purposes: []string{"security"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest: %v", err)
	}

	reviewClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if reviewClaim.Attempt.Kind != domain.AttemptKindReview {
		t.Fatalf("claimed attempt kind = %q, want review", reviewClaim.Attempt.Kind)
	}
	approved := domain.ReviewOutcomeApproved
	approveInput := finishInput(reviewClaim, domain.AttemptOutcomeCompleted)
	approveInput.ReviewOutcome = &approved
	approvedResult, err := fixture.attempts.FinishAttempt(fixture.ctx, approveInput)
	if err != nil {
		t.Fatalf("approve_review with a covering purpose must succeed via the target snapshot: %v", err)
	}
	if approvedResult.Issue.Status != domain.StatusDone {
		t.Fatalf("issue status = %q, want done", approvedResult.Issue.Status)
	}

	var approvalCount int
	var approvalIssueID, approvalTargetID, approvalRequestID, approvalAttemptID, approvalPurpose string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_approvals WHERE issue_id = ?`, issue.ID).Scan(&approvalCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT issue_id, target_id, request_id, attempt_id, purpose FROM review_approvals WHERE issue_id = ?`, issue.ID).
			Scan(&approvalIssueID, &approvalTargetID, &approvalRequestID, &approvalAttemptID, &approvalPurpose)
	}); err != nil {
		t.Fatal(err)
	}
	if approvalCount != 1 {
		t.Fatalf("review_approvals rows = %d, want 1", approvalCount)
	}
	if approvalIssueID != issue.ID || approvalTargetID != created.Target.ID || approvalRequestID != created.Request.ID ||
		approvalAttemptID != reviewClaim.Attempt.ID || approvalPurpose != "security" {
		t.Fatalf("approval = (%q,%q,%q,%q,%q), want (%q,%q,%q,%q,security)",
			approvalIssueID, approvalTargetID, approvalRequestID, approvalAttemptID, approvalPurpose,
			issue.ID, created.Target.ID, created.Request.ID, reviewClaim.Attempt.ID)
	}
	// review_approvals is append-only: attempting to mutate or delete it must fail.
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_approvals SET purpose = 'design' WHERE issue_id = ?`, issue.ID)
		return err
	}); err == nil {
		t.Fatal("UPDATE review_approvals succeeded; the immutability trigger did not fire")
	}

	// The positive half of the freshness rule, read straight off the
	// evidence the enforcement path uses: nothing disqualifying has happened
	// since the approval was granted -- the approving review attempt's own
	// events are excluded by reviewedWorkChangedSince -- so the purpose still
	// counts. Without this assertion the negative half below would pass even
	// if the qualifier rejected every approval unconditionally.
	policyRepository, err := sqlite.NewWorkflowPolicyRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	identifier, err := domain.ParseIssueIdentifier(issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	freshDiagnostic, err := policyRepository.LoadGateDiagnostic(fixture.ctx, ports.GateDiagnosticCommand{
		Identifier: identifier, Point: domain.EnforcementPointCompleteWorkToDone,
	})
	if err != nil {
		t.Fatalf("LoadGateDiagnostic before reopen: %v", err)
	}
	if !freshDiagnostic.Evidence.ReviewApprovalPurposes["security"] {
		t.Fatalf("security approval = %#v immediately after approval, want it to still count",
			freshDiagnostic.Evidence.ReviewApprovalPurposes)
	}

	// Reopen and run a brand-new work attempt straight to done with no review
	// request. This is the ISSUE-223 exploit path: before the staleness
	// qualifier the stale approval satisfied the gate and shipped code no
	// reviewer had seen. Reopening is itself a disqualifying issue event, so
	// the approval must no longer count.
	if _, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
		IssueID: issue.ID, ExpectedVersion: approvedResult.Issue.Version,
		Changes: domain.IssuePatch{Status: domain.OptionalValue[domain.Status]{Set: true, Value: domain.StatusReady}},
	}); err != nil {
		t.Fatalf("reopen to ready: %v", err)
	}
	staleDiagnostic, err := policyRepository.LoadGateDiagnostic(fixture.ctx, ports.GateDiagnosticCommand{
		Identifier: identifier, Point: domain.EnforcementPointCompleteWorkToDone,
	})
	if err != nil {
		t.Fatalf("LoadGateDiagnostic after reopen: %v", err)
	}
	if staleDiagnostic.Evidence.ReviewApprovalPurposes["security"] {
		t.Fatalf("security approval = %#v after the issue was reopened, want it to have gone stale",
			staleDiagnostic.Evidence.ReviewApprovalPurposes)
	}

	secondClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	secondFinish := finishInput(secondClaim, domain.AttemptOutcomeCompleted)
	secondFinish.TargetIssueStatus = statusPointer(domain.StatusDone)
	_, err = fixture.attempts.FinishAttempt(fixture.ctx, secondFinish)
	assertWorkflowGateUnsatisfied(t, err)

	// A rejected completion reads approvals; it never grants, consumes or
	// deletes one.
	var countAfter int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_approvals WHERE issue_id = ?`, issue.ID).Scan(&countAfter)
	}); err != nil {
		t.Fatal(err)
	}
	if countAfter != 1 {
		t.Fatalf("review_approvals rows after the rejected completion = %d, want still 1", countAfter)
	}
}

// The negative half of the live lookup: complete_work_to_done must still
// fail when no approval was ever granted for the issue.
func TestCompleteWorkToDoneRejectsReviewApprovalWithoutGrantedApproval(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-purpose-complete-done-unmet")
	defer fixture.close()
	createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
		{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
	})
	issue := createAttemptIssue(t, fixture, "no approval yet", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	toDone := finishInput(claim, domain.AttemptOutcomeCompleted)
	toDone.TargetIssueStatus = statusPointer(domain.StatusDone)
	_, err = fixture.attempts.FinishAttempt(fixture.ctx, toDone)
	assertWorkflowGateUnsatisfied(t, err)
}

// A replacement review request inherits the predecessor's purposes when it
// names none of its own; an explicit list on the successor is used instead
// and is still checked for required-purpose coverage.
func TestReplaceReviewRequestPurposeInheritanceAndCoverage(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-purpose-replace")
	defer fixture.close()
	createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
		{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
	})
	issue := createAttemptIssue(t, fixture, "replace purposes", domain.StatusReady)
	workClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	toReview := finishInput(workClaim, domain.AttemptOutcomeCompleted)
	toReview.TargetIssueStatus = statusPointer(domain.StatusReview)
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, toReview)
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	predecessor, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: finished.Issue.Version, TargetEventID: finished.LatestEventID,
		Purposes: []string{"implementation", "security"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest: %v", err)
	}

	// The implementation changed, so the successor freezes the issue's new
	// version and event position -- a replace onto a target that no longer
	// matches the issue is rejected as stale (ISSUE-188).
	successorVersion, successorEventID := advanceReviewedIssue(t, fixture.ctx, fixture.db, issue.ID, fixture.clock.Now())

	// Omitting purposes on replace inherits the predecessor's.
	inherited, err := reviewRepository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: predecessor.Request.ID, PredecessorExpectedVersion: predecessor.Request.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t),
		TargetIssueVersion: successorVersion, TargetEventID: successorEventID,
		OccurredAt: fixture.clock.Now(), IdempotencyKey: "replace-inherit", RequestHash: []byte("hash-inherit"),
	})
	if err != nil {
		t.Fatalf("ReplaceReviewRequest (inherit): %v", err)
	}
	if got := inherited.Successor.Purposes; len(got) != 2 || got[0] != "implementation" || got[1] != "security" {
		t.Fatalf("inherited successor purposes = %v, want [implementation security]", got)
	}

	secondSuccessorVersion, secondSuccessorEventID := advanceReviewedIssue(t, fixture.ctx, fixture.db, issue.ID, fixture.clock.Now())

	// An explicit successor purposes list that drops the required purpose fails.
	_, err = reviewRepository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: inherited.Successor.ID, PredecessorExpectedVersion: inherited.Successor.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t),
		TargetIssueVersion: secondSuccessorVersion, TargetEventID: secondSuccessorEventID,
		Purposes:       []string{"implementation"},
		OccurredAt:     fixture.clock.Now(),
		IdempotencyKey: "replace-drop-required",
		RequestHash:    []byte("hash-drop"),
	})
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeReviewPurposeRequired {
		t.Fatalf("error = %v, want CodeReviewPurposeRequired", err)
	}
}

func TestInconsistentPersistedReviewApprovalsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name              string
		requestStatus     string
		requestPurposes   string
		approvalPurpose   string
		crossIssueAttempt bool
		mismatchTarget    bool
	}{
		{name: "cancelled request", requestStatus: "cancelled", requestPurposes: `["security"]`, approvalPurpose: "security"},
		{name: "open request", requestStatus: "open", requestPurposes: `["security"]`, approvalPurpose: "security"},
		{name: "purpose outside request purposes", requestStatus: "approved", requestPurposes: `["implementation"]`, approvalPurpose: "security"},
		{name: "cross-issue approving attempt", requestStatus: "approved", requestPurposes: `["security"]`, approvalPurpose: "security", crossIssueAttempt: true},
		{name: "mismatched approval target_id", requestStatus: "approved", requestPurposes: `["security"]`, approvalPurpose: "security", mismatchTarget: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAttemptTestFixture(t, "inconsistent-approval-"+tc.name)
			defer fixture.close()
			createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
				{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
			})
			issue := createAttemptIssue(t, fixture, "needs security approval", domain.StatusReady)
			otherIssue := createAttemptIssue(t, fixture, "other issue", domain.StatusReady)

			workAttemptID := fixture.newID(t)
			otherAttemptID := fixture.newID(t)
			targetID := fixture.newID(t)
			otherTargetID := fixture.newID(t)
			requestID := fixture.newID(t)
			approvalID := fixture.newID(t)
			timestamp := sqlite.FormatStorageTime(fixture.clock.Now())

			approvingAttemptID := workAttemptID
			if tc.crossIssueAttempt {
				approvingAttemptID = otherAttemptID
			}
			approvalTargetID := targetID
			if tc.mismatchTarget {
				approvalTargetID = otherTargetID
			}
			var resolvedAt any
			if tc.requestStatus != "open" {
				resolvedAt = timestamp
			}

			if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
				for _, stmt := range []struct {
					query string
					args  []any
				}{
					{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at)
						VALUES (?, ?, 'review', 'completed', 1, 0, X'01', ?, ?, ?, ?)`, []any{workAttemptID, issue.ID, timestamp, timestamp, timestamp, timestamp}},
					{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at)
						VALUES (?, ?, 'review', 'completed', 1, 0, X'02', ?, ?, ?, ?)`, []any{otherAttemptID, otherIssue.ID, timestamp, timestamp, timestamp, timestamp}},
					{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
						VALUES (?, ?, 1, 0, '[]', ?, 1, ?)`, []any{targetID, issue.ID, tc.requestPurposes, timestamp}},
					{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
						VALUES (?, ?, 1, 0, '[]', ?, 1, ?)`, []any{otherTargetID, issue.ID, tc.requestPurposes, timestamp}},
					{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
						VALUES (?, ?, ?, 1, 0, '[]', ?, ?, 1, ?, ?)`, []any{requestID, targetID, issue.ID, tc.requestPurposes, tc.requestStatus, timestamp, resolvedAt}},
					{`INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at)
						VALUES (?, ?, ?, ?, ?, ?, 1, 0, 1, ?)`, []any{approvalID, issue.ID, approvalTargetID, requestID, approvingAttemptID, tc.approvalPurpose, timestamp}},
				} {
					if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("seed inconsistent approval: %v", err)
			}

			policyRepo, err := sqlite.NewWorkflowPolicyRepository(fixture.db)
			if err != nil {
				t.Fatal(err)
			}
			identifier, err := domain.ParseIssueIdentifier(issue.ID)
			if err != nil {
				t.Fatal(err)
			}
			diagnostic, err := policyRepo.LoadGateDiagnostic(fixture.ctx, ports.GateDiagnosticCommand{
				Identifier: identifier, Point: domain.EnforcementPointCompleteWorkToDone,
			})
			if err != nil {
				t.Fatalf("LoadGateDiagnostic: %v", err)
			}
			if diagnostic.Evidence.ReviewApprovalPurposes["security"] {
				t.Fatalf("inconsistent approval satisfied diagnostic: %#v", diagnostic.Evidence.ReviewApprovalPurposes)
			}

			claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			if err != nil {
				t.Fatal(err)
			}
			toDone := finishInput(claim, domain.AttemptOutcomeCompleted)
			toDone.TargetIssueStatus = statusPointer(domain.StatusDone)
			_, err = fixture.attempts.FinishAttempt(fixture.ctx, toDone)
			assertWorkflowGateUnsatisfied(t, err)

			// Persisted row must remain untouched (no rewrite/deletion).
			var count int
			if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
				return query.QueryRowContext(ctx, `SELECT COUNT(*) FROM review_approvals WHERE id = ?`, approvalID).Scan(&count)
			}); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("review_approvals row count = %d, want 1", count)
			}
		})
	}
}
