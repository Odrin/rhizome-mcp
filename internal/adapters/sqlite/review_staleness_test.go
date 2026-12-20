package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

// ISSUE-188: staleness used to be detected only at review completion, so a
// request could be born stale, be advertised as claimable, consume a
// reviewer's attempt, and only then fail. These tests pin the three earlier
// enforcement points -- create/replace, claim, and the release path -- plus
// the claimability projection they feed.

func TestKnownStaleApprovalDoesNotSatisfyGate(t *testing.T) {
	fixture := newAttemptTestFixture(t, "known-stale-approval-gate")
	defer fixture.close()
	createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
		{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
	})
	issue := createAttemptIssue(t, fixture, "security reviewed", domain.StatusReady)
	work, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	toReview := finishInput(work, domain.AttemptOutcomeCompleted)
	toReview.TargetIssueStatus = statusPointer(domain.StatusReview)
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, toReview)
	if err != nil {
		t.Fatal(err)
	}
	reviews, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviews.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
		TargetIssueVersion: finished.Issue.Version, TargetEventID: finished.LatestEventID,
		Purposes: []string{"security"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	review, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	approval := domain.ReviewOutcomeApproved
	complete := finishInput(review, domain.AttemptOutcomeCompleted)
	complete.ReviewOutcome = &approval
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, complete); err != nil {
		t.Fatal(err)
	}
	policies, err := sqlite.NewWorkflowPolicyRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	identifier, err := domain.ParseIssueIdentifier(issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	diagnostic := func() bool {
		result, err := policies.LoadGateDiagnostic(fixture.ctx, ports.GateDiagnosticCommand{
			Identifier: identifier, Point: domain.EnforcementPointCompleteWorkToDone,
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.Evidence.ReviewApprovalPurposes["security"]
	}
	if !diagnostic() {
		t.Fatal("fresh approval must satisfy security purpose")
	}
	assertRoundTrip := func(wantApproval bool) {
		t.Helper()
		source, err := sqlite.NewProjectRepository(fixture.db)
		if err != nil {
			t.Fatal(err)
		}
		document, err := source.ExportLogicalProject(fixture.ctx)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := domain.MarshalLogicalProjectDocument(document)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := domain.ParseLogicalProjectImportPlan(wire)
		if err != nil {
			var domainErr *domain.Error
			if errors.As(err, &domainErr) {
				t.Fatalf("parse round trip: %+v", *domainErr)
			}
			t.Fatal(err)
		}
		destination, _ := openProjectDatabase(t, "approval round trip", "instructions")
		importer, err := sqlite.NewProjectRepository(destination)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := importer.ApplyLogicalProjectImport(fixture.ctx, assignImportDestinationIDs(t, plan)); err != nil {
			t.Fatal(err)
		}
		var importedIssueID string
		if err := destination.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			return query.QueryRowContext(ctx, `SELECT id FROM issues`).Scan(&importedIssueID)
		}); err != nil {
			t.Fatal(err)
		}
		importedIdentifier, err := domain.ParseIssueIdentifier(importedIssueID)
		if err != nil {
			t.Fatal(err)
		}
		importedPolicies, err := sqlite.NewWorkflowPolicyRepository(destination)
		if err != nil {
			t.Fatal(err)
		}
		result, err := importedPolicies.LoadGateDiagnostic(fixture.ctx, ports.GateDiagnosticCommand{
			Identifier: importedIdentifier, Point: domain.EnforcementPointCompleteWorkToDone,
		})
		if err != nil || result.Evidence.ReviewApprovalPurposes["security"] != wantApproval {
			t.Fatalf("imported approval=%t, want %t; error=%v", result.Evidence.ReviewApprovalPurposes["security"], wantApproval, err)
		}
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET known_stale = 1 WHERE id = ?`, created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !diagnostic() {
		t.Fatal("request staleness alone must not invalidate an otherwise fresh approval")
	}
	assertRoundTrip(true)
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET approval_stale = 1 WHERE id = ?`, created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if diagnostic() {
		t.Fatal("known-stale approval must not satisfy security purpose")
	}
	assertRoundTrip(false)
}

func TestArchivedReviewTargetsAreNotActionable(t *testing.T) {
	fixture := newReviewFixture(t, "review-archived-target")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "archived review")
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	command := ports.CreateReviewRequestCommand{
		Purposes: []string{"implementation"}, RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issueID, TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db), OccurredAt: now,
	}
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET archived_at = ? WHERE id = ?`, sqlite.FormatStorageTime(now), issueID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	command.RequestID, command.TargetID = fixture.newID(t), fixture.newID(t)
	if _, err := fixture.repository.CreateReviewRequest(fixture.ctx, command); !errors.Is(err, &domain.Error{Code: domain.CodeIssueArchived}) {
		t.Errorf("create on archived target = %v, want ISSUE_ARCHIVED", err)
	}
	if _, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t), TargetIssueVersion: 1,
		TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db), OccurredAt: now,
	}); !errors.Is(err, &domain.Error{Code: domain.CodeIssueArchived}) {
		t.Errorf("replace on archived target = %v, want ISSUE_ARCHIVED", err)
	}
	got, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
	if err != nil || !got.TargetStale {
		t.Errorf("archived request must not be claimable: %+v, %v", got, err)
	}
	list, err := fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 10})
	if err != nil || len(list.Items) != 0 {
		t.Errorf("archived open request list = %+v, %v", list.Items, err)
	}
	boardRepository, err := sqlite.NewBoardSnapshotRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	board, err := boardRepository.LoadBoardSnapshot(fixture.ctx, now)
	if err != nil || len(board.ReviewRequests) != 0 {
		t.Errorf("archived open reviews on board = %+v, %v", board.ReviewRequests, err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET status='approved', resolved_at=? WHERE id=?`, sqlite.FormatStorageTime(now), created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	list, err = fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 10})
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != created.Request.ID {
		t.Errorf("archived resolved review history = %+v, %v", list.Items, err)
	}
}

func TestLegacyFutureReviewCursorRemainsStaleAfterLogCatchesUp(t *testing.T) {
	fixture := newReviewFixture(t, "review-legacy-future")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "legacy future review")
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	command := ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issueID,
		TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: now,
	}
	future := command
	future.TargetEventID += 100
	if _, err := fixture.repository.CreateReviewRequest(fixture.ctx, future); !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("new future target error = %v, want STALE_REVIEW_TARGET", err)
	}
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	command.TargetEventID = currentEventPosition(t, fixture.ctx, fixture.db) + 10
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET latest_event_id = ? WHERE id = ?`, command.TargetEventID, created.Target.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET target_event_id = ? WHERE id = ?`, command.TargetEventID, created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	recordReviewedIssueEvent(t, fixture.ctx, fixture.db, issueID, now)
	for _, catchUp := range []bool{false, true} {
		if catchUp {
			if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
				for i := 0; i < 12; i++ {
					if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at, source) VALUES (NULL, 'project_event', '{}', ?, 'issue')`, sqlite.FormatStorageTime(now)); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		got, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
		if err != nil || !got.TargetStale {
			t.Errorf("catchUp=%t: GetReviewRequest stale=%t error=%v", catchUp, got.TargetStale, err)
		}
		claimable := true
		page, err := fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 10, Claimable: &claimable})
		if err != nil || len(page.Items) != 0 {
			t.Errorf("catchUp=%t: claimable list=%+v error=%v", catchUp, page.Items, err)
		}
		if _, err := fixture.repository.CreateReviewRequest(fixture.ctx, command); !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
			t.Errorf("catchUp=%t: duplicate create error=%v", catchUp, err)
		}
	}
	attemptID := fixture.insertReviewAttempt(t, issueID)
	_, err = fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version, ActiveAttemptID: &attemptID, OccurredAt: now,
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("claim after log catch-up error = %v, want STALE_REVIEW_TARGET", err)
	}
}

func TestImportedReviewCreationEventPreservesCursorFreshness(t *testing.T) {
	for _, tt := range []struct {
		future bool
		source string
	}{{false, "review"}, {true, "review"}, {true, "issue"}} {
		t.Run(fmt.Sprintf("future=%t/source=%s", tt.future, tt.source), func(t *testing.T) {
			db, now := openProjectDatabase(t, "cursor source", "instructions")
			ctx := context.Background()
			issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
			if err := seedIssue(t, db, issueID, 1, domain.StatusReady, "review", nil, nil, now); err != nil {
				t.Fatal(err)
			}
			reviews, err := sqlite.NewReviewRepository(db)
			if err != nil {
				t.Fatal(err)
			}
			created, err := reviews.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
				RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", TargetID: "01ARZ3NDEKTSV4RRFFQ69G5FA2",
				IssueID: issueID, TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, ctx, db),
				Purposes: []string{"implementation"}, OccurredAt: now,
			})
			if err != nil {
				t.Fatal(err)
			}
			if tt.future {
				if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
					if tt.source == "issue" {
						if _, err := tx.ExecContext(ctx, `DROP TRIGGER issue_events_append_only_update`); err != nil {
							return err
						}
						if _, err := tx.ExecContext(ctx, `UPDATE issue_events SET source = 'issue' WHERE event_type = 'review_requested'`); err != nil {
							return err
						}
						if _, err := tx.ExecContext(ctx, `CREATE TRIGGER issue_events_append_only_update BEFORE UPDATE ON issue_events BEGIN SELECT RAISE(ABORT, 'issue events are append-only'); END`); err != nil {
							return err
						}
					}
					if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET latest_event_id = 100 WHERE id = ?`, created.Target.ID); err != nil {
						return err
					}
					_, err := tx.ExecContext(ctx, `UPDATE review_requests SET target_event_id = 100 WHERE id = ?`, created.Request.ID)
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			project, err := sqlite.NewProjectRepository(db)
			if err != nil {
				t.Fatal(err)
			}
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
			destination, _ := openProjectDatabase(t, "cursor destination", "instructions")
			importer, err := sqlite.NewProjectRepository(destination)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := importer.ApplyLogicalProjectImport(ctx, assignImportDestinationIDs(t, plan)); err != nil {
				t.Fatal(err)
			}
			var requestID string
			if err := destination.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
				return query.QueryRowContext(ctx, `SELECT id FROM review_requests`).Scan(&requestID)
			}); err != nil {
				t.Fatal(err)
			}
			importedReviews, err := sqlite.NewReviewRepository(destination)
			if err != nil {
				t.Fatal(err)
			}
			imported, err := importedReviews.GetReviewRequest(ctx, requestID)
			if err != nil || imported.TargetStale != tt.future {
				t.Fatalf("imported target stale=%t, want %t; error=%v", imported.TargetStale, tt.future, err)
			}
		})
	}
}

func TestExportPreservesObservedStalenessAcrossExcludedAndTerminalHistory(t *testing.T) {
	for _, tt := range []struct {
		name      string
		excluded  bool
		wrongCase bool
		terminal  bool
		changed   bool
		wantStale bool
	}{
		{name: "excluded creation event", excluded: true, wantStale: true},
		{name: "exact payload key", wrongCase: true},
		{name: "cancelled future request", excluded: true, terminal: true, wantStale: true},
		{name: "excluded changed work", changed: true, wantStale: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, now := openProjectDatabase(t, "review export", "instructions")
			ctx := context.Background()
			issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
			if err := seedIssue(t, db, issueID, 1, domain.StatusReady, "review", nil, nil, now); err != nil {
				t.Fatal(err)
			}
			reviews, err := sqlite.NewReviewRepository(db)
			if err != nil {
				t.Fatal(err)
			}
			created, err := reviews.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
				RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", TargetID: "01ARZ3NDEKTSV4RRFFQ69G5FA2",
				IssueID: issueID, TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, ctx, db),
				Purposes: []string{"implementation"}, OccurredAt: now,
			})
			if err != nil {
				t.Fatal(err)
			}
			head := currentEventPosition(t, ctx, db)
			if tt.terminal {
				head += 100
			}
			if tt.changed {
				head = created.Target.LatestEventID
			}
			if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
				if _, err := tx.ExecContext(ctx, `DROP TRIGGER issue_events_append_only_update`); err != nil {
					return err
				}
				if tt.excluded {
					attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
					if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at)
						VALUES (?, ?, 'review', 'active', 1, 0, X'01', ?, ?, ?)`, attemptID, issueID,
						sqlite.FormatStorageTime(now.Add(time.Hour)), sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now)); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `UPDATE issue_events SET attempt_id = ? WHERE event_type = 'review_requested'`, attemptID); err != nil {
						return err
					}
				}
				if tt.wrongCase {
					payload := fmt.Sprintf(`{"Request_ID":%q,"target_id":%q}`, created.Request.ID, created.Target.ID)
					if _, err := tx.ExecContext(ctx, `UPDATE issue_events SET source = 'issue', payload = ? WHERE event_type = 'review_requested'`, payload); err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, `CREATE TRIGGER issue_events_append_only_update BEFORE UPDATE ON issue_events BEGIN SELECT RAISE(ABORT, 'issue events are append-only'); END`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET latest_event_id = ? WHERE id = ?`, head, created.Target.ID); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE review_requests SET target_event_id = ? WHERE id = ?`, head, created.Request.ID); err != nil {
					return err
				}
				if tt.changed {
					attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
					if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at)
						VALUES (?, ?, 'work', 'active', 1, 0, X'01', ?, ?, ?)`, attemptID, issueID,
						sqlite.FormatStorageTime(now.Add(time.Hour)), sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now)); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, attempt_id, event_type, payload, created_at, source)
						VALUES (?, ?, 'attempt_note_added', '{}', ?, 'issue')`, issueID, attemptID, sqlite.FormatStorageTime(now)); err != nil {
						return err
					}
				}
				if tt.terminal {
					_, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = 'cancelled', resolved_at = ? WHERE id = ?`, sqlite.FormatStorageTime(now), created.Request.ID)
					return err
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			project, err := sqlite.NewProjectRepository(db)
			if err != nil {
				t.Fatal(err)
			}
			document, err := project.ExportLogicalProject(ctx)
			if err != nil {
				t.Fatal(err)
			}
			wantRequestApprovalStale := tt.wantStale && !tt.changed
			if document.ReviewRequests[0].KnownStale != tt.wantStale || document.ReviewRequests[0].ApprovalStale != wantRequestApprovalStale {
				t.Fatalf("export markers = %t/%t, want %t/%t", document.ReviewRequests[0].KnownStale, document.ReviewRequests[0].ApprovalStale, tt.wantStale, wantRequestApprovalStale)
			}
			data, err := domain.MarshalLogicalProjectDocument(document)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := domain.ParseLogicalProjectImportPlan(data)
			if err != nil {
				t.Fatal(err)
			}
			destination, _ := openProjectDatabase(t, "review import", "instructions")
			importer, err := sqlite.NewProjectRepository(destination)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := importer.ApplyLogicalProjectImport(ctx, assignImportDestinationIDs(t, plan)); err != nil {
				t.Fatal(err)
			}
			var requestID string
			if err := destination.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
				return query.QueryRowContext(ctx, `SELECT id FROM review_requests`).Scan(&requestID)
			}); err != nil {
				t.Fatal(err)
			}
			importedReviews, err := sqlite.NewReviewRepository(destination)
			if err != nil {
				t.Fatal(err)
			}
			imported, err := importedReviews.GetReviewRequest(ctx, requestID)
			if err != nil || imported.TargetStale != tt.wantStale {
				t.Fatalf("imported stale=%t, want %t; error=%v", imported.TargetStale, tt.wantStale, err)
			}
		})
	}
}

func TestExportPreservesFutureCursorAndAcceptsSparseHistory(t *testing.T) {
	db, now := openProjectDatabase(t, "sparse export", "instructions")
	ctx := context.Background()
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
	archivedID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	for index, id := range []string{issueID, archivedID} {
		if err := seedIssue(t, db, id, int64(index+1), domain.StatusReady, "review", nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	reviews, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviews.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
		RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", TargetID: "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		IssueID: issueID, TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, ctx, db),
		Purposes: []string{"implementation"}, OccurredAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	var head int64
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER issue_events_append_only_delete`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM issue_events WHERE event_type = 'review_requested'`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE TRIGGER issue_events_append_only_delete BEFORE DELETE ON issue_events BEGIN SELECT RAISE(ABORT, 'issue events are append-only'); END`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET archived_at = ? WHERE id = ?`, sqlite.FormatStorageTime(now), archivedID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at, source) VALUES (?, 'issue_created', '{}', ?, 'issue') RETURNING id`, archivedID, sqlite.FormatStorageTime(now)).Scan(&head); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET latest_event_id = ? WHERE id = ?`, head, created.Target.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET target_event_id = ? WHERE id = ?`, head, created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	project, err := sqlite.NewProjectRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	document, err := project.ExportLogicalProject(ctx)
	if err != nil || len(document.Events) != 0 {
		t.Fatalf("sparse export events=%v error=%v; want success with no exported events", document.Events, err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET latest_event_id = ? WHERE id = ?`, head+1, created.Target.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET target_event_id = ? WHERE id = ?`, head+1, created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	document, err = project.ExportLogicalProject(ctx)
	if err != nil || document.Version != 4 {
		t.Fatalf("export future cursor version=%d error=%v; want lossless version 4", document.Version, err)
	}
	data, err := domain.MarshalLogicalProjectDocument(document)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := domain.ParseLogicalProjectImportPlan(data)
	if err != nil {
		t.Fatal(err)
	}
	destination, _ := openProjectDatabase(t, "future cursor destination", "instructions")
	importer, err := sqlite.NewProjectRepository(destination)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.ApplyLogicalProjectImport(ctx, assignImportDestinationIDs(t, plan)); err != nil {
		t.Fatal(err)
	}
	var importedID string
	if err := destination.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT id FROM review_requests`).Scan(&importedID)
	}); err != nil {
		t.Fatal(err)
	}
	importedReviews, err := sqlite.NewReviewRepository(destination)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := importedReviews.GetReviewRequest(ctx, importedID)
	if err != nil || !imported.TargetStale {
		t.Fatalf("imported target stale=%t error=%v; want stale", imported.TargetStale, err)
	}
}

func TestBlankHistoricalRequestIDDoesNotInvalidateNewTargets(t *testing.T) {
	fixture := newReviewFixture(t, "blank-historical-request-id")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "blank historical review")
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at, source) VALUES (?, 'review_requested', '{"request_id":""}', ?, 'issue')`, issueID, sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issueID,
		TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: now,
	})
	if err != nil {
		t.Fatalf("create with blank historical request ID: %v", err)
	}
	_, err = fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t), TargetIssueVersion: 1,
		TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db), OccurredAt: now,
	})
	if err != nil {
		t.Fatalf("replace with blank historical request ID: %v", err)
	}
}

func TestCreateReviewRequestRejectsTargetThatDoesNotMatchTheIssue(t *testing.T) {
	fixture := newReviewFixture(t, "review-create-stale")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "create stale target")

	for _, testCase := range []struct {
		name          string
		targetVersion int64
		mutate        func()
	}{
		{name: "wrong_target_issue_version", targetVersion: 2},
		{
			name:          "work_changed_after_target_event",
			targetVersion: 1,
			mutate: func() {
				recordReviewedIssueEvent(t, fixture.ctx, fixture.db, issueID, time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC))
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.mutate != nil {
				testCase.mutate()
			}

			_, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
				Purposes:           []string{"implementation"},
				RequestID:          fixture.newID(t),
				TargetID:           fixture.newID(t),
				IssueID:            issueID,
				TargetIssueVersion: testCase.targetVersion,
				TargetEventID:      0,
				OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
			})
			if !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
				t.Fatalf("CreateReviewRequest() error = %v, want STALE_REVIEW_TARGET", err)
			}
			assertReviewRequestCount(t, fixture.ctx, fixture.db, issueID, 0)
		})
	}
}

func TestReviewListBatchesPriorityOnlyAndSubstantiveFreshness(t *testing.T) {
	fixture := newReviewFixture(t, "review-batch-freshness")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "batch freshness")
	created := sqlite.FormatStorageTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		for _, payload := range []string{`{"changed_fields":["priority"]}`, `{"changed_fields":["title"]}`} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, source, payload, created_at)
				VALUES (?, 'issue_updated', 'issue', ?, ?)`, issueID, payload, created); err != nil {
				return err
			}
		}
		for i := 1; i <= 3; i++ {
			targetID, requestID := fmt.Sprintf("%026d", i+10), fmt.Sprintf("%026d", i+20)
			if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
				VALUES (?, ?, ?, ?, '[]', '["implementation"]', 1, ?)`, targetID, issueID, i, i-1, created); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
				VALUES (?, ?, ?, ?, ?, '[]', '["implementation"]', 'approved', 1, ?, ?)`,
				requestID, targetID, issueID, i, i-1, created, created); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE issues SET version=3 WHERE id=?`, issueID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	list, err := fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 || list.StaleTargets[fmt.Sprintf("%026d", 23)] ||
		!list.StaleTargets[fmt.Sprintf("%026d", 22)] || len(list.StaleTargets) != 1 {
		t.Fatalf("first batch stale targets = %+v", list.StaleTargets)
	}
	remaining, err := fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{
		Limit: 2, AfterCreatedAt: created, AfterID: fmt.Sprintf("%026d", 22),
	})
	if err != nil || len(remaining.Items) != 1 || !remaining.StaleTargets[fmt.Sprintf("%026d", 21)] {
		t.Fatalf("remaining batch: %+v, %v", remaining, err)
	}
}

func TestReplaceReviewRequestRejectsStaleSuccessorTarget(t *testing.T) {
	fixture := newReviewFixture(t, "review-replace-stale")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "replace stale target")
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      0,
		OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	// The successor names a version the issue never reached.
	_, err = fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t),
		TargetIssueVersion: 7, TargetEventID: 0,
		OccurredAt: time.Date(2026, 7, 17, 12, 1, 0, 0, time.UTC),
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("ReplaceReviewRequest() error = %v, want STALE_REVIEW_TARGET", err)
	}

	// The rejected replace wrote nothing: the predecessor is untouched.
	var status string
	var version int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status, version FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&status, &version)
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.ReviewRequestStatusOpen) || version != created.Request.Version {
		t.Fatalf("predecessor after rejected replace = status %q version %d", status, version)
	}
	assertReviewRequestCount(t, fixture.ctx, fixture.db, issueID, 1)
}

func TestReplaceReviewRequestAfterCommentGetsFreshTarget(t *testing.T) {
	fixture := newReviewFixture(t, "review-comment-replace")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "comment changes review target")
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes: []string{"implementation"}, RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issueID, TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db), OccurredAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	comments, err := sqlite.NewCommentRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := comments.AddComment(fixture.ctx, ports.AddCommentCommand{
		ID: fixture.newID(t), Input: domain.AddCommentInput{IssueID: issueID, Content: "Updated implementation evidence"}, OccurredAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	position := currentEventPosition(t, fixture.ctx, fixture.db)
	replaced, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t),
		TargetIssueVersion: 1, TargetEventID: position, OccurredAt: now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("replace event-only stale review: %v", err)
	}
	if replaced.Successor.TargetID == created.Target.ID || replaced.Successor.TargetIssueVersion != 1 || replaced.Successor.TargetEventID != position {
		t.Fatalf("successor did not capture a fresh same-version target: %#v", replaced)
	}
	var originalPosition, issueVersion int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT latest_event_id FROM review_targets WHERE id = ?`, created.Target.ID).Scan(&originalPosition); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT version FROM issues WHERE id = ?`, issueID).Scan(&issueVersion)
	}); err != nil {
		t.Fatal(err)
	}
	if originalPosition != created.Target.LatestEventID || issueVersion != 1 {
		t.Fatalf("historical target or issue mutated: position %d version %d", originalPosition, issueVersion)
	}
}

func TestClaimReviewRequestSupersedesStaleTarget(t *testing.T) {
	fixture := newReviewFixture(t, "review-claim-stale")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "claim stale target")
	attemptID := fixture.insertReviewAttempt(t, issueID)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      0,
		OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	// The issue is edited after the request was created but before anyone
	// claims it -- the case that used to hand a reviewer doomed work.
	setReviewedIssueVersion(t, fixture.ctx, fixture.db, issueID, 2)

	_, err = fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &attemptID,
		OccurredAt:      time.Date(2026, 7, 17, 12, 1, 0, 0, time.UTC),
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("ClaimReviewRequest() error = %v, want STALE_REVIEW_TARGET", err)
	}

	var status string
	var activeAttemptID sql.NullString
	var superseded int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status, active_attempt_id FROM review_requests WHERE id = ?`,
			created.Request.ID).Scan(&status, &activeAttemptID); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ? AND event_type = 'review_superseded'`,
			issueID).Scan(&superseded)
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.ReviewRequestStatusSuperseded) || activeAttemptID.Valid {
		t.Fatalf("stale claim left request = status %q active_attempt_id %#v", status, activeAttemptID)
	}
	if superseded != 1 {
		t.Fatalf("review_superseded event count = %d, want 1", superseded)
	}

	// The supersede is durable even though the call reported an error.
	got, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if got.Request.Status != domain.ReviewRequestStatusSuperseded || !got.TargetStale {
		t.Fatalf("request after stale claim = %+v (stale %v)", got.Request, got.TargetStale)
	}
}

func TestCreateReviewRequestFutureEvent(t *testing.T) {
	t.Run("future_project_cursor_is_rejected_and_writes_nothing", func(t *testing.T) {
		fixture := newReviewFixture(t, "review-create-future-event")
		defer fixture.close()

		issueID := fixture.insertIssue(t, "future cursor create")
		current := currentEventPosition(t, fixture.ctx, fixture.db)
		_, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issueID,
			TargetIssueVersion: 1,
			TargetEventID:      current + 1,
			OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
		})
		if !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
			t.Fatalf("CreateReviewRequest() error = %v, want STALE_REVIEW_TARGET", err)
		}
		assertReviewRequestCount(t, fixture.ctx, fixture.db, issueID, 0)
	})

	t.Run("current_project_cursor_is_valid_for_other_issue_activity", func(t *testing.T) {
		fixture := newReviewFixture(t, "review-create-global-cursor-other-issue")
		defer fixture.close()

		issueID := fixture.newID(t)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
				VALUES (?, 1, 'task', ?, 'ready', 'medium', 1, ?, ?)`, issueID, "review target on current global cursor",
				sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)), sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		otherIssueID := fixture.newID(t)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
				VALUES (?, 2, 'task', ?, 'ready', 'medium', 1, ?, ?)`, otherIssueID, "other issue activity",
				sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)), sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
				VALUES (?, 'issue_updated', NULL, NULL, '{}', ?)`, otherIssueID, sqlite.FormatStorageTime(time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		current := currentEventPosition(t, fixture.ctx, fixture.db)
		created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issueID,
			TargetIssueVersion: 1,
			TargetEventID:      current,
			OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("CreateReviewRequest() error = %v", err)
		}
		if created.Request.TargetEventID != current {
			t.Fatalf("created target_event_id = %d, want %d", created.Request.TargetEventID, current)
		}
	})

	t.Run("current_global_cursor_is_valid_for_excluded_event_types", func(t *testing.T) {
		fixture := newReviewFixture(t, "review-create-global-cursor-excluded-event")
		defer fixture.close()

		issueID := fixture.newID(t)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
				VALUES (?, 1, 'task', ?, 'ready', 'medium', 1, ?, ?)`, issueID, "review target on excluded event",
				sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)), sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
				VALUES (?, 'attempt_started', NULL, NULL, '{}', ?)`, issueID, sqlite.FormatStorageTime(time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		current := currentEventPosition(t, fixture.ctx, fixture.db)
		created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issueID,
			TargetIssueVersion: 1,
			TargetEventID:      current,
			OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("CreateReviewRequest() error = %v", err)
		}
		if created.Request.TargetEventID != current {
			t.Fatalf("created target_event_id = %d, want %d", created.Request.TargetEventID, current)
		}
	})
}

func TestReplaceReviewRequestFutureEvent(t *testing.T) {
	t.Run("future_project_cursor_is_rejected_and_leaves_predecessor_open", func(t *testing.T) {
		fixture := newReviewFixture(t, "review-replace-future-event")
		defer fixture.close()

		issueID := fixture.insertIssue(t, "future cursor replace")
		created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issueID,
			TargetIssueVersion: 1,
			TargetEventID:      0,
			OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("CreateReviewRequest() error = %v", err)
		}
		current := currentEventPosition(t, fixture.ctx, fixture.db)
		_, err = fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
			PredecessorRequestID:       created.Request.ID,
			PredecessorExpectedVersion: created.Request.Version,
			SuccessorID:                fixture.newID(t),
			SuccessorTargetID:          fixture.newID(t),
			TargetIssueVersion:         1,
			TargetEventID:              current + 1,
			OccurredAt:                 time.Date(2026, 7, 17, 12, 1, 0, 0, time.UTC),
		})
		if !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
			t.Fatalf("ReplaceReviewRequest() error = %v, want STALE_REVIEW_TARGET", err)
		}

		var status string
		var version int64
		if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			return query.QueryRowContext(ctx, `SELECT status, version FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&status, &version)
		}); err != nil {
			t.Fatal(err)
		}
		if status != string(domain.ReviewRequestStatusOpen) || version != created.Request.Version {
			t.Fatalf("predecessor after rejected replace = status %q version %d", status, version)
		}
		assertReviewRequestCount(t, fixture.ctx, fixture.db, issueID, 1)
	})

	t.Run("current_project_cursor_is_valid_for_other_issue_activity", func(t *testing.T) {
		fixture := newReviewFixture(t, "review-replace-global-cursor-other-issue")
		defer fixture.close()

		issueID := fixture.newID(t)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
				VALUES (?, 1, 'task', ?, 'ready', 'medium', 1, ?, ?)`, issueID, "replace target on current global cursor",
				sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)), sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		otherIssueID := fixture.newID(t)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
				VALUES (?, 2, 'task', ?, 'ready', 'medium', 1, ?, ?)`, otherIssueID, "other issue activity",
				sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)), sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
				VALUES (?, 'issue_updated', NULL, NULL, '{}', ?)`, otherIssueID, sqlite.FormatStorageTime(time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		current := currentEventPosition(t, fixture.ctx, fixture.db)
		created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issueID,
			TargetIssueVersion: 1,
			TargetEventID:      current,
			ArtifactIDs:        []string{},
			OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("CreateReviewRequest() error = %v", err)
		}
		successor, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
			PredecessorRequestID:       created.Request.ID,
			PredecessorExpectedVersion: created.Request.Version,
			SuccessorID:                fixture.newID(t),
			SuccessorTargetID:          fixture.newID(t),
			TargetIssueVersion:         1,
			TargetEventID:              current,
			ArtifactIDs:                []string{},
			OccurredAt:                 time.Date(2026, 7, 17, 12, 1, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("ReplaceReviewRequest() error = %v", err)
		}
		if successor.Successor.TargetEventID != current {
			t.Fatalf("successor target_event_id = %d, want %d", successor.Successor.TargetEventID, current)
		}
		if current <= 0 {
			t.Fatalf("project current cursor = %d, want > 0", current)
		}
	})

	t.Run("current_global_cursor_is_valid_for_excluded_event_types", func(t *testing.T) {
		fixture := newReviewFixture(t, "review-replace-global-cursor-excluded-event")
		defer fixture.close()

		issueID := fixture.newID(t)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
				VALUES (?, 1, 'task', ?, 'ready', 'medium', 1, ?, ?)`, issueID, "replace target on excluded event",
				sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)), sqlite.FormatStorageTime(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
				VALUES (?, 'attempt_started', NULL, NULL, '{}', ?)`, issueID, sqlite.FormatStorageTime(time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		current := currentEventPosition(t, fixture.ctx, fixture.db)
		created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issueID,
			TargetIssueVersion: 1,
			TargetEventID:      current,
			ArtifactIDs:        []string{},
			OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("CreateReviewRequest() error = %v", err)
		}
		successor, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
			PredecessorRequestID:       created.Request.ID,
			PredecessorExpectedVersion: created.Request.Version,
			SuccessorID:                fixture.newID(t),
			SuccessorTargetID:          fixture.newID(t),
			TargetIssueVersion:         1,
			TargetEventID:              current,
			ArtifactIDs:                []string{},
			OccurredAt:                 time.Date(2026, 7, 17, 12, 1, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("ReplaceReviewRequest() error = %v", err)
		}
		if successor.Successor.TargetEventID != current {
			t.Fatalf("successor target_event_id = %d, want %d", successor.Successor.TargetEventID, current)
		}
		if current <= 0 {
			t.Fatalf("project current cursor = %d, want > 0", current)
		}
	})
}

func TestGetAndListReportStaleTargetsAsNotClaimable(t *testing.T) {
	fixture := newReviewFixture(t, "review-stale-projection")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "stale projection")
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      0,
		OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	fresh, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if fresh.TargetStale {
		t.Fatalf("freshly created request reported a stale target: %+v", fresh.Request)
	}
	freshList, err := fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 20})
	if err != nil {
		t.Fatalf("ListReviewRequests() error = %v", err)
	}
	if freshList.StaleTargets[created.Request.ID] {
		t.Fatalf("freshly created request listed as stale: %+v", freshList.StaleTargets)
	}

	recordReviewedIssueEvent(t, fixture.ctx, fixture.db, issueID, time.Date(2026, 7, 17, 13, 0, 0, 0, time.UTC))

	stale, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if stale.Request.Status != domain.ReviewRequestStatusOpen || !stale.TargetStale {
		t.Fatalf("request after the issue changed = %+v (stale %v)", stale.Request, stale.TargetStale)
	}
	staleList, err := fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 20})
	if err != nil {
		t.Fatalf("ListReviewRequests() error = %v", err)
	}
	if !staleList.StaleTargets[created.Request.ID] {
		t.Fatalf("request after the issue changed not listed as stale: %+v", staleList.StaleTargets)
	}
}

func TestReviewAttemptExpirySupersedesStaleRequestInsteadOfReopening(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-expiry-stale")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "review expiry stale", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issue.ID,
		TargetIssueVersion: issue.Issue.Version,
		TargetEventID:      captureClientVisibleEventPosition(t, fixture),
		OccurredAt:         fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewRepository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &claim.Attempt.ID,
		OccurredAt:      fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// The implementation moves on while the reviewer holds the lease, then
	// the lease lapses: docs/09 says such a request is superseded, not
	// returned to open for the next reviewer to waste an attempt on.
	recordImplementationChange(t, fixture, issue.ID)
	fixture.clock.Advance(2 * time.Hour)
	if _, err := fixture.attempts.ExpireAttempts(fixture.ctx); err != nil {
		t.Fatal(err)
	}

	var status string
	var activeAttemptID sql.NullString
	var resolvedAt sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status, active_attempt_id, resolved_at FROM review_requests WHERE id = ?`,
			created.Request.ID).Scan(&status, &activeAttemptID, &resolvedAt)
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.ReviewRequestStatusSuperseded) || activeAttemptID.Valid || !resolvedAt.Valid {
		t.Fatalf("expired stale request = status %q active_attempt_id %#v resolved_at %#v", status, activeAttemptID, resolvedAt)
	}
}

func TestClaimIssueDoesNotBindAStaleReviewRequest(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-bind-stale")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "bind stale", domain.StatusReview)
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issue.ID,
		TargetIssueVersion: issue.Issue.Version,
		TargetEventID:      captureClientVisibleEventPosition(t, fixture),
		OccurredAt:         fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	recordImplementationChange(t, fixture, issue.ID)

	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID}); err != nil {
		t.Fatalf("ClaimIssue() error = %v", err)
	}

	var status string
	var activeAttemptID sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status, active_attempt_id FROM review_requests WHERE id = ?`,
			created.Request.ID).Scan(&status, &activeAttemptID)
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.ReviewRequestStatusOpen) || activeAttemptID.Valid {
		t.Fatalf("stale request after claim = status %q active_attempt_id %#v, want an untouched open request", status, activeAttemptID)
	}
}

// recordReviewedIssueEvent appends one ordinary issue event -- the kind an
// implementation change produces -- so a target frozen before the call is
// stale afterwards.
func recordReviewedIssueEvent(t *testing.T, ctx context.Context, db *sqlite.DB, issueID string, now time.Time) {
	t.Helper()
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, 'issue_updated', NULL, NULL, '{}', ?)`, issueID, sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("record reviewed issue event: %v", err)
	}
}

func assertReviewRequestCount(t *testing.T, ctx context.Context, db *sqlite.DB, issueID string, want int) {
	t.Helper()
	var got int
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_requests WHERE issue_id = ?`, issueID).Scan(&got)
	}); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("review request rows for issue %s = %d, want %d", issueID, got, want)
	}
}

// ISSUE-229: docs/09 promises that a priority-only change does not invalidate
// a review target, but staleness treated every version mismatch as stale --
// and every update, priority included, increments issues.version. Re-ordering
// a queue therefore superseded every review in flight. These tests pin the
// exemption at each lifecycle point that asks the question, with the
// disqualifying control the exemption must not swallow.

// reprioritizeReviewedIssue applies a real priority-only update through the
// issue service, so the event payload's changed_fields is whatever production
// actually writes rather than a hand-built fixture.
func reprioritizeReviewedIssue(t *testing.T, fixture *attemptTestFixture, issueID string, version int64, priority domain.Priority) int64 {
	t.Helper()
	updated, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
		IssueID: issueID, ExpectedVersion: version,
		Changes: domain.IssuePatch{Priority: domain.OptionalValue[domain.Priority]{Set: true, Value: priority}},
	})
	if err != nil {
		t.Fatalf("priority-only update: %v", err)
	}
	if updated.Issue.Version != version+1 {
		t.Fatalf("priority-only update left version %d, want %d; the fixture must exercise a real version bump", updated.Issue.Version, version+1)
	}
	return updated.Issue.Version
}

func openReviewRequestFor(t *testing.T, fixture *attemptTestFixture, issue application.CreateIssueResult) (*sqlite.ReviewRepository, string) {
	t.Helper()
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture),
		OccurredAt:    fixture.clock.Now(),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}
	return reviewRepository, created.Request.ID
}

func TestPriorityOnlyUpdateKeepsReviewTargetFreshAtGetAndList(t *testing.T) {
	fixture := newAttemptTestFixture(t, "priority-projection")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "priority projection", domain.StatusReview)
	reviewRepository, requestID := openReviewRequestFor(t, fixture, issue)
	reprioritizeReviewedIssue(t, fixture, issue.ID, issue.Issue.Version, domain.PriorityCritical)

	got, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if got.TargetStale {
		t.Fatalf("request went stale after a priority-only update: %+v", got.Request)
	}
	listed, err := reviewRepository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 20})
	if err != nil {
		t.Fatalf("ListReviewRequests() error = %v", err)
	}
	if listed.StaleTargets[requestID] {
		t.Fatalf("request listed as stale after a priority-only update: %+v", listed.StaleTargets)
	}

	// Repeated re-prioritisation stays fresh: the version gap is explained
	// one step per update, not tolerated as a fixed slack of one.
	version := issue.Issue.Version + 1
	for _, priority := range []domain.Priority{domain.PriorityLow, domain.PriorityHigh, domain.PriorityMedium} {
		version = reprioritizeReviewedIssue(t, fixture, issue.ID, version, priority)
	}
	afterMany, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if afterMany.TargetStale {
		t.Fatalf("request went stale after four priority-only updates: %+v", afterMany.Request)
	}
}

func TestPriorityOnlyUpdateKeepsReviewTargetFreshAtClaimReleaseAndCompletion(t *testing.T) {
	fixture := newAttemptTestFixture(t, "priority-lifecycle")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "priority lifecycle", domain.StatusReview)
	reviewRepository, requestID := openReviewRequestFor(t, fixture, issue)
	reprioritizeReviewedIssue(t, fixture, issue.ID, issue.Issue.Version, domain.PriorityCritical)

	// Claim: an explicit claim of a stale request supersedes it and fails.
	reviewAttempt, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatalf("claim a review attempt: %v", err)
	}
	current, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	// claim_issue's own binding already ran the same check; a stale request
	// would have been left open and unbound instead.
	if current.Request.Status != domain.ReviewRequestStatusClaimed {
		t.Fatalf("claim_issue did not bind the request after a priority-only update: %+v", current.Request)
	}

	// Release: an interrupted review attempt returns the request to open
	// rather than superseding it.
	input := finishInput(reviewAttempt, domain.AttemptOutcomeInterrupted)
	input.InterruptionReasonCode = interruptionPointer(domain.InterruptionReasonHandoff)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("interrupt the review attempt: %v", err)
	}
	released, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	if released.Request.Status != domain.ReviewRequestStatusOpen || released.TargetStale {
		t.Fatalf("released request = %+v (stale %v), want open and fresh", released.Request, released.TargetStale)
	}

	// Completion: one more priority-only update, then approve.
	issueVersion := issue.Issue.Version + 1
	reprioritizeReviewedIssue(t, fixture, issue.ID, issueVersion, domain.PriorityLow)
	reclaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatalf("re-claim a review attempt: %v", err)
	}
	approve := finishInput(reclaim, domain.AttemptOutcomeCompleted)
	approve.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, approve); err != nil {
		t.Fatalf("approve after priority-only updates: %v", err)
	}
	approved, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	if approved.Request.Status != domain.ReviewRequestStatusApproved {
		t.Fatalf("request after approval = %+v, want approved", approved.Request)
	}
}

// The control the exemption must not swallow: a title-only update is in the
// same warning class as priority (docs/02 §16) and still bumps the version by
// one, so nothing but the changed field itself distinguishes it.
func TestNonPriorityUpdateStillStalesReviewTarget(t *testing.T) {
	fixture := newAttemptTestFixture(t, "priority-control")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "priority control", domain.StatusReview)
	reviewRepository, requestID := openReviewRequestFor(t, fixture, issue)
	if _, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
		IssueID: issue.ID, ExpectedVersion: issue.Issue.Version,
		Changes: domain.IssuePatch{Title: domain.OptionalValue[string]{Set: true, Value: "priority control, retitled"}},
	}); err != nil {
		t.Fatalf("title-only update: %v", err)
	}

	got, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if !got.TargetStale {
		t.Fatalf("request survived a title change: %+v", got.Request)
	}

	// And at completion: claim_issue leaves a stale request unbound, so the
	// approval is refused rather than silently resolving it.
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatalf("claim a review attempt: %v", err)
	}
	approve := finishInput(claim, domain.AttemptOutcomeCompleted)
	approve.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, approve); err == nil {
		t.Fatal("approving against a title-changed target succeeded")
	}
}

// A priority change bundled with anything else is not a priority-only change:
// update_issue reports both fields, and the exemption must read the whole
// list rather than merely noticing that priority is in it.
func TestPriorityBundledWithAnotherChangeStillStalesReviewTarget(t *testing.T) {
	fixture := newAttemptTestFixture(t, "priority-bundled")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "priority bundled", domain.StatusReview)
	reviewRepository, requestID := openReviewRequestFor(t, fixture, issue)
	if _, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
		IssueID: issue.ID, ExpectedVersion: issue.Issue.Version,
		Changes: domain.IssuePatch{
			Priority:    domain.OptionalValue[domain.Priority]{Set: true, Value: domain.PriorityCritical},
			Description: domain.OptionalString{Set: true, Value: pointer("re-scoped while re-prioritised")},
		},
	}); err != nil {
		t.Fatalf("priority and description update: %v", err)
	}

	got, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatalf("GetReviewRequest() error = %v", err)
	}
	if !got.TargetStale {
		t.Fatalf("request survived a description change bundled with the priority change: %+v", got.Request)
	}
}

func TestReviewFreshnessProjectionAgreementMatrix(t *testing.T) {
	t.Run("scenario agreement across point, list, activity, work_context, claim, finish, board, export", func(t *testing.T) {
		for _, tc := range []struct {
			name            string
			priorityOnly    bool
			nonPriorityEdit bool
			archiveIssue    bool
			futureCursor    bool
			requestOnlyFlag bool
			wantClaimable   bool
			wantApproval    bool
			wantExportStale bool
			wantExportAppr  bool
		}{
			{
				name:          "fresh",
				wantClaimable: true, wantApproval: true,
			},
			{
				name:         "priority_only_edit",
				priorityOnly: true, wantClaimable: true, wantApproval: true,
			},
			{
				name:            "non_priority_edit",
				nonPriorityEdit: true, wantClaimable: false, wantApproval: false, wantExportStale: true,
			},
			{
				name:         "archived_issue",
				archiveIssue: true, wantClaimable: false, wantApproval: false,
			},
			{
				name:         "future_cursor",
				futureCursor: true, wantClaimable: false, wantApproval: false, wantExportStale: true, wantExportAppr: true,
			},
			{
				name:            "request_only_known_stale_keeps_approval_fresh",
				requestOnlyFlag: true, wantClaimable: false, wantApproval: true, wantExportStale: true, wantExportAppr: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fixture := newAttemptTestFixture(t, "r4-matrix-"+tc.name)
				defer fixture.close()
				createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
					{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
				})
				issue := createAttemptIssue(t, fixture, "matrix "+tc.name, domain.StatusReady)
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
				reviews, err := sqlite.NewReviewRepository(fixture.db)
				if err != nil {
					t.Fatal(err)
				}
				created, err := reviews.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
					RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
					TargetIssueVersion: finished.Issue.Version, TargetEventID: finished.LatestEventID,
					Purposes: []string{"security"}, OccurredAt: fixture.clock.Now(),
				})
				if err != nil {
					t.Fatal(err)
				}
				// Seed an approval row bound to the same target/event (request marked approved only for approval check below).
				if tc.wantApproval || tc.requestOnlyFlag || tc.futureCursor || tc.nonPriorityEdit || tc.priorityOnly || tc.archiveIssue {
					// Add a separate approval on a fresh approved request to verify independent approval freshness.
					if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
						ts := sqlite.FormatStorageTime(fixture.clock.Now())
						apprReqID := fixture.newID(t)
						apprTargetID := fixture.newID(t)
						apprID := fixture.newID(t)
						if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
							VALUES (?, ?, ?, ?, '[]', '["security"]', 1, ?)`, apprTargetID, issue.ID, finished.Issue.Version, finished.LatestEventID, ts); err != nil {
							return err
						}
						if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
							VALUES (?, ?, ?, ?, ?, '[]', '["security"]', 'approved', 1, ?, ?)`, apprReqID, apprTargetID, issue.ID, finished.Issue.Version, finished.LatestEventID, ts, ts); err != nil {
							return err
						}
						if _, err := tx.ExecContext(ctx, `INSERT INTO review_approvals(id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at)
							VALUES (?, ?, ?, ?, ?, 'security', ?, ?, 1, ?)`, apprID, issue.ID, apprTargetID, apprReqID, workClaim.Attempt.ID, finished.Issue.Version, finished.LatestEventID, ts); err != nil {
							return err
						}
						if tc.requestOnlyFlag {
							if _, err := tx.ExecContext(ctx, `UPDATE review_requests SET known_stale = 1 WHERE id IN (?, ?)`, created.Request.ID, apprReqID); err != nil {
								return err
							}
						}
						if tc.futureCursor {
							futurePos := finished.LatestEventID + 100
							if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET latest_event_id = ? WHERE id IN (?, ?)`, futurePos, created.Target.ID, apprTargetID); err != nil {
								return err
							}
							if _, err := tx.ExecContext(ctx, `UPDATE review_requests SET target_event_id = ? WHERE id IN (?, ?)`, futurePos, created.Request.ID, apprReqID); err != nil {
								return err
							}
						}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
				if tc.priorityOnly {
					if _, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
						IssueID: issue.ID, ExpectedVersion: finished.Issue.Version,
						Changes: domain.IssuePatch{Priority: domain.OptionalValue[domain.Priority]{Set: true, Value: domain.PriorityHigh}},
					}); err != nil {
						t.Fatal(err)
					}
				}
				if tc.nonPriorityEdit {
					if _, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
						IssueID: issue.ID, ExpectedVersion: finished.Issue.Version,
						Changes: domain.IssuePatch{Title: domain.OptionalValue[string]{Set: true, Value: "edited title"}},
					}); err != nil {
						t.Fatal(err)
					}
				}
				if tc.archiveIssue {
					if _, err := fixture.issues.ArchiveIssue(fixture.ctx, domain.ArchiveIssueInput{
						IssueID: issue.ID, ExpectedVersion: finished.Issue.Version,
					}); err != nil {
						t.Fatal(err)
					}
				}

				// 1. Point read: GetReviewRequest
				point, err := reviews.GetReviewRequest(fixture.ctx, created.Request.ID)
				if err != nil {
					t.Fatalf("GetReviewRequest: %v", err)
				}
				gotPointClaimable := point.Request.Status == domain.ReviewRequestStatusOpen && !point.TargetStale
				if gotPointClaimable != tc.wantClaimable {
					t.Fatalf("GetReviewRequest claimable = %t, want %t", gotPointClaimable, tc.wantClaimable)
				}

				// 2. List projection (unfiltered and Claimable filter)
				listed, err := reviews.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 20})
				if err != nil {
					t.Fatalf("ListReviewRequests: %v", err)
				}
				if !tc.archiveIssue {
					found := false
					for _, item := range listed.Items {
						if item.ID == created.Request.ID {
							found = true
							gotListClaimable := item.Status == domain.ReviewRequestStatusOpen && !listed.StaleTargets[item.ID]
							if gotListClaimable != tc.wantClaimable {
								t.Fatalf("ListReviewRequests claimable = %t, want %t", gotListClaimable, tc.wantClaimable)
							}
						}
					}
					if !found {
						t.Fatalf("ListReviewRequests omitted %s", created.Request.ID)
					}
				} else {
					for _, item := range listed.Items {
						if item.ID == created.Request.ID {
							t.Fatalf("archived open request leaked into ListReviewRequests")
						}
					}
				}

				claimableTrue := true
				filtered, err := reviews.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 20, Claimable: &claimableTrue})
				if err != nil {
					t.Fatalf("ListReviewRequests(claimable=true): %v", err)
				}
				inFiltered := false
				for _, item := range filtered.Items {
					if item.ID == created.Request.ID {
						inFiltered = true
					}
				}
				if inFiltered != tc.wantClaimable {
					t.Fatalf("in claimable=true list = %t, want %t", inFiltered, tc.wantClaimable)
				}

				// 3. Activity projection
				activityRepo, err := sqlite.NewActivityRepository(fixture.db)
				if err != nil {
					t.Fatal(err)
				}
				activity, err := activityRepo.GetIssueActivity(fixture.ctx, ports.GetIssueActivityCommand{
					Input: domain.GetIssueActivityInput{IssueID: issue.ID, Limit: 50},
				})
				if err != nil {
					t.Fatalf("GetIssueActivity: %v", err)
				}
				for _, item := range activity.Items {
					if item.Review != nil && item.Review.ID == created.Request.ID {
						if item.ReviewClaimable != tc.wantClaimable {
							t.Fatalf("GetIssueActivity ReviewClaimable = %t, want %t", item.ReviewClaimable, tc.wantClaimable)
						}
					}
				}

				// 4. WorkContext gate summary + LoadGateDiagnostic (approval freshness at complete_work_to_done)
				workCtxRepo, err := sqlite.NewWorkContextRepository(fixture.db)
				if err != nil {
					t.Fatal(err)
				}
				workCtx, err := workCtxRepo.GetWorkContext(fixture.ctx, ports.GetWorkContextCommand{
					Input: domain.GetWorkContextInput{IssueID: issue.ID},
					Now:   fixture.clock.Now(),
				})
				if err != nil {
					t.Fatalf("GetWorkContext: %v", err)
				}
				if workCtx.Gates.Point != domain.EnforcementPointClaimWork || len(workCtx.Gates.Unmet) != 0 {
					t.Fatalf("GetWorkContext unclaimed gates = (%s, %+v), want (claim_work, empty)", workCtx.Gates.Point, workCtx.Gates.Unmet)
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
				if diagnostic.Evidence.ReviewApprovalPurposes["security"] != tc.wantApproval {
					t.Fatalf("LoadGateDiagnostic approval fresh = %t, want %t", diagnostic.Evidence.ReviewApprovalPurposes["security"], tc.wantApproval)
				}

				// 5. Board snapshot (excludes archived issues; validates integrity without error)
				boardRepo, err := sqlite.NewBoardSnapshotRepository(fixture.db)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := boardRepo.LoadBoardSnapshot(fixture.ctx, fixture.clock.Now()); err != nil {
					t.Fatalf("LoadBoardSnapshot: %v", err)
				}

				// 6. ExportLogicalProject (excludes archived issues)
				if !tc.archiveIssue {
					projectRepo, err := sqlite.NewProjectRepository(fixture.db)
					if err != nil {
						t.Fatal(err)
					}
					doc, err := projectRepo.ExportLogicalProject(fixture.ctx)
					if err != nil {
						t.Fatalf("ExportLogicalProject: %v", err)
					}
					foundExport := false
					for _, req := range doc.ReviewRequests {
						if req.ID == created.Request.ID {
							foundExport = true
							if req.KnownStale != tc.wantExportStale || req.ApprovalStale != tc.wantExportAppr {
								t.Fatalf("export flags = (%t, %t), want (%t, %t)", req.KnownStale, req.ApprovalStale, tc.wantExportStale, tc.wantExportAppr)
							}
						}
					}
					if !foundExport {
						t.Fatalf("export omitted request %s", created.Request.ID)
					}
				}

				// 7. ClaimReviewRequest agrees with claimability (skip archived -> CodeReviewTargetStale)
				reviewAttemptID := fixture.newID(t)
				if !tc.archiveIssue {
					if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
						ts := sqlite.FormatStorageTime(fixture.clock.Now())
						expires := sqlite.FormatStorageTime(fixture.clock.Now().Add(5 * time.Minute))
						_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at)
							VALUES (?, ?, 'review', 'active', 1, 0, X'09', ?, ?, ?)`, reviewAttemptID, issue.ID, expires, ts, ts)
						return err
					}); err != nil {
						t.Fatal(err)
					}
					_, err := reviews.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
						RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
						ActiveAttemptID: &reviewAttemptID, OccurredAt: fixture.clock.Now(),
					})
					if tc.wantClaimable {
						if err != nil {
							t.Fatalf("ClaimReviewRequest on claimable request failed: %v", err)
						}
					} else if !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
						t.Fatalf("ClaimReviewRequest on stale request = %v, want STALE_REVIEW_TARGET", err)
					}
				}
			})
		}
	})

	t.Run("tied timestamps paginate identically via decimal offset and k1 cursor under claimable filter", func(t *testing.T) {
		fixture := newAttemptTestFixture(t, "r4-matrix-tied-cursors")
		defer fixture.close()
		reviews, err := sqlite.NewReviewRepository(fixture.db)
		if err != nil {
			t.Fatal(err)
		}
		issueRepo, err := sqlite.NewIssueRepository(fixture.db)
		if err != nil {
			t.Fatal(err)
		}
		service, err := application.NewReviewService(reviews, issueRepo, fixture.clock, fixture.generator)
		if err != nil {
			t.Fatal(err)
		}
		var wantIDs []string
		for i := 0; i < 3; i++ {
			issue := createAttemptIssue(t, fixture, fmt.Sprintf("tied %d", i), domain.StatusReview)
			_, reqID := openReviewRequestFor(t, fixture, issue)
			wantIDs = append(wantIDs, reqID)
		}
		// Force identical created_at across all three requests.
		tiedTime := sqlite.FormatStorageTime(fixture.clock.Now())
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `UPDATE review_requests SET created_at = ?`, tiedTime)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		// Also create one stale request at the same timestamp; must be filtered out.
		staleIssue := createAttemptIssue(t, fixture, "tied stale", domain.StatusReview)
		_, staleReqID := openReviewRequestFor(t, fixture, staleIssue)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `UPDATE review_requests SET created_at = ?, known_stale = 1 WHERE id = ?`, tiedTime, staleReqID)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		claimable := true
		page1, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Claimable: &claimable, Limit: 2})
		if err != nil {
			t.Fatalf("page1: %v", err)
		}
		if len(page1.Items) != 2 || !page1.HasMore || page1.NextCursor == nil {
			t.Fatalf("page1 = (%d items, hasMore=%t, cursor=%v)", len(page1.Items), page1.HasMore, page1.NextCursor)
		}
		page2Keyset, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Claimable: &claimable, Limit: 2, Cursor: page1.NextCursor})
		if err != nil {
			t.Fatalf("page2 keyset: %v", err)
		}
		offsetCursor := "2"
		page2Offset, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Claimable: &claimable, Limit: 2, Cursor: &offsetCursor})
		if err != nil {
			t.Fatalf("page2 offset: %v", err)
		}
		if len(page2Keyset.Items) != 1 {
			t.Fatalf("page2 keyset returned %d items, want 1", len(page2Keyset.Items))
		}
		// Per docs/09, decimal offset is interpreted against the status-filtered
		// list (including staleReqID at rank 0), so offset=2 yields the last 2
		// claimable rows rather than only the last 1.
		if len(page2Offset.Items) != 2 ||
			page2Offset.Items[0].Request.ID != page1.Items[1].Request.ID ||
			page2Offset.Items[1].Request.ID != page2Keyset.Items[0].Request.ID {
			t.Fatalf("decimal offset did not match status-filtered position: offset=%+v page1=%+v page2Keyset=%+v",
				page2Offset.Items, page1.Items, page2Keyset.Items)
		}
		seen := map[string]bool{
			page1.Items[0].Request.ID:       true,
			page1.Items[1].Request.ID:       true,
			page2Keyset.Items[0].Request.ID: true,
		}
		if seen[staleReqID] || len(seen) != len(wantIDs) {
			t.Fatalf("seen=%v wantIDs=%v staleReqID=%s", seen, wantIDs, staleReqID)
		}
	})
}
