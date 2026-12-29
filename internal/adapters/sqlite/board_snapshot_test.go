package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/compose"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/ports"
	"rhizome-mcp/internal/runtime"
)

func openBoardSnapshotFixture(t *testing.T) (*sqlite.DB, string, time.Time, *clock.FakeClock, application.Bundle) {
	t.Helper()
	now := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	dbPath := filepath.Join(t.TempDir(), "board-snapshot.db")
	db := openTestDB(t, dbPath, true)
	fakeClock := clock.NewFakeClock(now)
	if _, err := migrations.Migrate(context.Background(), db, fakeClock); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		ts := sqlite.FormatStorageTime(now)
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`, sqliteTestProjectID, ts, ts)
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	services, err := compose.NewServices(&runtime.Project{ProjectID: sqliteTestProjectID, Database: db}, fakeClock)
	if err != nil {
		t.Fatalf("compose.NewServices() error = %v", err)
	}
	return db, dbPath, now, fakeClock, services.Bundle()
}

func latestEventIDForIssue(t *testing.T, db *sqlite.DB, issueID string) int64 {
	t.Helper()
	var eventID int64
	if err := db.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events WHERE issue_id = ?`, issueID).Scan(&eventID)
	}); err != nil {
		t.Fatalf("query latest event for %s: %v", issueID, err)
	}
	return eventID
}

func TestNewBoardSnapshotRepositoryRejectsNilDB(t *testing.T) {
	if _, err := sqlite.NewBoardSnapshotRepository(nil); !errors.Is(err, &domain.Error{Code: domain.CodeStorageConfiguration}) {
		t.Fatalf("NewBoardSnapshotRepository(nil) error = %v, want %s", err, domain.CodeStorageConfiguration)
	}
}

func TestBoardSnapshotRejectsCorruptReviewTarget(t *testing.T) {
	for _, corruption := range []string{"null element", "missing"} {
		t.Run(corruption, func(t *testing.T) {
			db, path, now, _, bundle := openBoardSnapshotFixture(t)
			issueID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
			if err := seedIssue(t, db, issueID, 1, domain.StatusReview, "review issue", nil, nil, now); err != nil {
				t.Fatal(err)
			}
			reviews, err := sqlite.NewReviewRepository(db)
			if err != nil {
				t.Fatal(err)
			}
			created, err := reviews.CreateReviewRequest(context.Background(), ports.CreateReviewRequestCommand{
				RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", TargetID: "01ARZ3NDEKTSV4RRFFQ69G5FA2",
				IssueID: issueID, TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, context.Background(), db),
				Purposes: []string{"implementation"}, OccurredAt: now,
			})
			if err != nil {
				t.Fatal(err)
			}
			if corruption == "missing" {
				raw, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				defer raw.Close()
				conn, err := raw.Conn(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
					t.Fatal(err)
				}
				if _, err := conn.ExecContext(context.Background(), `DELETE FROM review_targets WHERE id = ?`, created.Target.ID); err != nil {
					t.Fatal(err)
				}
			} else if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
				_, err := tx.ExecContext(ctx, `UPDATE review_targets SET artifact_ids_json = '[null]' WHERE id = ?`, created.Target.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := bundle.BoardService.GetBoard(context.Background()); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
				t.Fatalf("GetBoard() error = %v, want STORAGE_CORRUPT", err)
			}
		})
	}
}

func TestBoardSnapshotFiltersOverdueReservationsBeforeLimit(t *testing.T) {
	db, _, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	liveIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA0"
	expiredIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	liveAttemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	expiredAttemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	for index, id := range []string{liveIssueID, expiredIssueID} {
		if err := seedIssue(t, db, id, int64(index+1), domain.StatusReady, "reservation holder", nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := seedAttempt(t, db, liveAttemptID, liveIssueID, domain.AttemptStatusActive, now.Add(time.Minute), now.Add(-time.Minute), nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, expiredAttemptID, expiredIssueID, domain.AttemptStatusActive, now, now.Add(-time.Minute), nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA4", liveIssueID, liveAttemptID, domain.ResourceKindFile, "live.go", domain.ReservationStatusActive, now.Add(-time.Second), nil, nil); err != nil {
		t.Fatal(err)
	}
	generator := newTestULIDGenerator(t, now)
	for i := 0; i <= domain.MaxBoardCollectionLimit; i++ {
		id, err := generator.New()
		if err != nil {
			t.Fatal(err)
		}
		if err := seedReservation(t, db, id, expiredIssueID, expiredAttemptID, domain.ResourceKindFile, fmt.Sprintf("expired-%d.go", i), domain.ReservationStatusActive, now, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	board, err := bundle.BoardService.GetBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(board.ActiveReservations) != 1 || board.ActiveReservations[0].DisplayValue != "live.go" {
		t.Fatalf("active reservations = %+v, want the live holder", board.ActiveReservations)
	}
	if got := board.IssueDisplayIDs[liveIssueID]; got != "ISSUE-1" {
		t.Errorf("snapshot reservation issue display ID = %q, want ISSUE-1", got)
	}
	composed, err := application.NewComposedBoardService(bundle.IssueService, bundle.AttemptService, bundle.ReservationService,
		bundle.ReviewService, bundle.GraphService, bundle.WorkflowPolicyService, fakeClock)
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := composed.GetBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fallback.ActiveReservations) != 1 || fallback.ActiveReservations[0].DisplayValue != "live.go" || fallback.Truncation.ActiveReservations {
		t.Fatalf("composed active reservations = %+v (truncation %+v), want the live holder without truncation", fallback.ActiveReservations, fallback.Truncation)
	}
	if got := fallback.IssueDisplayIDs[liveIssueID]; got != "ISSUE-1" {
		t.Errorf("composed reservation issue display ID = %q, want ISSUE-1", got)
	}
}

func TestBoardSnapshotRepositoryGetBoardParityWithComposedServiceAndSingleConnection(t *testing.T) {
	db, _, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	// Seed active policy requiring nonblank acceptance criteria and attempt evidence.
	if _, err := bundle.WorkflowPolicyService.CreatePolicy(ctx, domain.WorkflowPolicyInput{
		Selector: domain.PolicySelectorInput{IssueTypes: []domain.Type{domain.TypeTask}},
		Requirements: []domain.PolicyRequirementInput{
			{Key: "ac", Kind: domain.RequirementKindIssueFieldNonblank, Field: "acceptance_criteria"},
			{Key: "tests", Kind: domain.RequirementKindAttemptEvidence, EvidenceKey: "tests"},
		},
	}, nil, ""); err != nil {
		t.Fatalf("CreatePolicy() error = %v", err)
	}

	acceptance := "clear acceptance criteria"
	epic, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeEpic, Title: "Parent Epic", Status: domain.StatusOpen, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("CreateIssue(epic) error = %v", err)
	}
	taskOne, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Attempted Task With Evidence", AcceptanceCriteria: &acceptance,
		Status: domain.StatusReady, Priority: domain.PriorityHigh, ParentID: &epic.ID,
		Labels: []string{"backend"}, CreateMissingLabels: true,
	})
	if err != nil {
		t.Fatalf("CreateIssue(taskOne) error = %v", err)
	}
	taskTwo, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Attempted Task Missing Evidence", AcceptanceCriteria: &acceptance,
		Status: domain.StatusReady, Priority: domain.PriorityMedium, ParentID: &epic.ID,
		Labels: []string{"api"}, CreateMissingLabels: true,
	})
	if err != nil {
		t.Fatalf("CreateIssue(taskTwo) error = %v", err)
	}
	blockedTask, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Blocked Task", Status: domain.StatusReady, Priority: domain.PriorityHigh,
		Labels: []string{"blocked-label"}, CreateMissingLabels: true,
	})
	if err != nil {
		t.Fatalf("CreateIssue(blockedTask) error = %v", err)
	}
	reviewTask, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeBug, Title: "Review Bug", Status: domain.StatusReview, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("CreateIssue(reviewTask) error = %v", err)
	}
	doneTask, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeBug, Title: "Done Bug", Status: domain.StatusDone, Priority: domain.PriorityLow,
	})
	if err != nil {
		t.Fatalf("CreateIssue(doneTask) error = %v", err)
	}
	_ = doneTask

	if _, err := bundle.RelationService.ManageIssueRelation(ctx, domain.ManageIssueRelationInput{
		Action: domain.RelationActionAdd, SourceIssueID: taskOne.ID, TargetIssueID: blockedTask.ID, RelationType: domain.RelationTypeBlocks,
	}); err != nil {
		t.Fatalf("ManageIssueRelation(blocks) error = %v", err)
	}

	claimOne, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
		IssueID: taskOne.ID,
		Resources: []domain.Resource{
			{Kind: domain.ResourceKindFile, Path: "internal/compose/compose.go"},
		},
	})
	if err != nil {
		t.Fatalf("ClaimIssue(taskOne) error = %v", err)
	}
	if _, err := bundle.AttemptService.SubmitGateEvidence(ctx, domain.SubmitGateEvidenceInput{
		AttemptID: claimOne.Attempt.ID, LeaseToken: claimOne.LeaseToken,
		Key: "tests", Result: domain.EvidenceResultSatisfied, Summary: "unit tests passed",
	}); err != nil {
		t.Fatalf("SubmitGateEvidence(taskOne) error = %v", err)
	}

	if _, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
		IssueID: taskTwo.ID,
		Resources: []domain.Resource{
			{Kind: domain.ResourceKindFile, Path: "internal/ports/board.go"},
		},
	}); err != nil {
		t.Fatalf("ClaimIssue(taskTwo) error = %v", err)
	}

	// Seed an un-swept expired active attempt holding an orphaned active reservation
	// to verify FilterReservationsByActiveAttempts parity.
	orphanIssue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Expired Attempt Issue", Status: domain.StatusOpen, Priority: domain.PriorityLow,
	})
	if err != nil {
		t.Fatalf("CreateIssue(orphanIssue) error = %v", err)
	}
	expiredAttemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA9"
	if err := seedAttempt(t, db, expiredAttemptID, orphanIssue.ID, domain.AttemptStatusActive, now.Add(-time.Minute), now.Add(-10*time.Minute), nil, now); err != nil {
		t.Fatalf("seedAttempt(expired) error = %v", err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FAB", orphanIssue.ID, expiredAttemptID, domain.ResourceKindFile, "orphan.go", domain.ReservationStatusActive, now, nil, nil); err != nil {
		t.Fatalf("seedReservation(orphan) error = %v", err)
	}

	reviewTargetEvent := latestEventIDForIssue(t, db, reviewTask.ID)
	if _, err := bundle.ReviewService.CreateReviewRequest(ctx, application.CreateReviewRequestInput{
		IssueID: reviewTask.ID, TargetIssueVersion: reviewTask.Issue.Version, TargetEventID: reviewTargetEvent,
	}); err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	composedBoardService, err := application.NewComposedBoardService(
		bundle.IssueService, bundle.AttemptService, bundle.ReservationService,
		bundle.ReviewService, bundle.GraphService, bundle.WorkflowPolicyService, fakeClock,
	)
	if err != nil {
		t.Fatalf("NewComposedBoardService() error = %v", err)
	}

	composedResult, err := composedBoardService.GetBoard(ctx)
	if err != nil {
		t.Fatalf("composedBoardService.GetBoard() error = %v", err)
	}
	snapshotResult, err := bundle.BoardService.GetBoard(ctx)
	if err != nil {
		t.Fatalf("snapshot BoardService.GetBoard() error = %v", err)
	}

	if snapshotResult.ProjectID != sqliteTestProjectID {
		t.Fatalf("snapshot ProjectID = %q, want %q", snapshotResult.ProjectID, sqliteTestProjectID)
	}
	if len(snapshotResult.ReviewRequests) != 1 || snapshotResult.ReviewStates[snapshotResult.ReviewRequests[0].ID] != (domain.BoardReviewState{
		TargetFreshness: domain.ReviewTargetFreshnessFresh,
		ReviewClaimable: true,
	}) {
		t.Fatalf("snapshot ReviewStates = %#v, want fresh claimable review", snapshotResult.ReviewStates)
	}
	if len(snapshotResult.EntryPointPrompts) != len(snapshotResult.PlanningGraph.EntryPoints) {
		t.Fatalf("len(EntryPointPrompts) = %d, want %d", len(snapshotResult.EntryPointPrompts), len(snapshotResult.PlanningGraph.EntryPoints))
	}
	for i, ep := range snapshotResult.PlanningGraph.EntryPoints {
		if snapshotResult.EntryPointPrompts[i].IssueID != ep {
			t.Fatalf("EntryPointPrompts[%d].IssueID = %q, want %q", i, snapshotResult.EntryPointPrompts[i].IssueID, ep)
		}
	}
	snapshotComparable := snapshotResult
	snapshotComparable.ProjectID = ""
	snapshotComparable.ProjectName = nil
	snapshotComparable.ReviewStates = nil
	snapshotComparable.EntryPointPrompts = nil
	if !reflect.DeepEqual(snapshotComparable, composedResult) {
		t.Fatalf("snapshot GetBoard mismatch with composed GetBoard:\nsnapshot = %#v\ncomposed = %#v", snapshotComparable, composedResult)
	}
	if len(snapshotResult.AttemptGates) != 2 {
		t.Fatalf("len(AttemptGates) = %d, want 2", len(snapshotResult.AttemptGates))
	}
	if snapshotResult.AttemptGates[0].IssueID != taskOne.ID || snapshotResult.AttemptGates[0].Gates.SatisfiedCount != 2 || len(snapshotResult.AttemptGates[0].Gates.Unmet) != 0 {
		t.Fatalf("AttemptGates[0] = %#v, want satisfied gates for taskOne", snapshotResult.AttemptGates[0])
	}
	if snapshotResult.AttemptGates[1].IssueID != taskTwo.ID || snapshotResult.AttemptGates[1].Gates.SatisfiedCount != 1 || len(snapshotResult.AttemptGates[1].Gates.Unmet) != 1 {
		t.Fatalf("AttemptGates[1] = %#v, want 1 satisfied / 1 unmet gate for taskTwo", snapshotResult.AttemptGates[1])
	}
	if len(snapshotResult.ActiveReservations) != 2 {
		t.Fatalf("len(ActiveReservations) = %d, want 2 (orphaned reservation excluded)", len(snapshotResult.ActiveReservations))
	}
	if len(snapshotResult.BlockedIssues) != 1 || len(snapshotResult.BlockedIssues[0].Labels) != 1 || snapshotResult.BlockedIssues[0].Labels[0].Name != "blocked-label" {
		t.Fatalf("BlockedIssues = %#v, want blockedTask with label", snapshotResult.BlockedIssues)
	}
	if len(snapshotResult.ReviewRequests) != 1 || snapshotResult.ReviewRequests[0].IssueID != reviewTask.ID {
		t.Fatalf("ReviewRequests = %#v, want open review for reviewTask", snapshotResult.ReviewRequests)
	}
	if got := snapshotResult.IssueDisplayIDs[reviewTask.ID]; got != reviewTask.DisplayID {
		t.Fatalf("IssueDisplayIDs[%q] = %q, want %q", reviewTask.ID, got, reviewTask.DisplayID)
	}

	// Pin the database pool to a single open connection: if any sub-query opens a
	// second read transaction while readSnapshot holds the connection, it blocks.
	sqlite.SetPoolMaxOpenConnsForTest(db, 1)
	singleConnCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	singleConnResult, err := bundle.BoardService.GetBoard(singleConnCtx)
	if err != nil {
		t.Fatalf("GetBoard(MaxOpenConns=1) error = %v", err)
	}
	singleConnComparable := singleConnResult
	singleConnComparable.ProjectID = ""
	singleConnComparable.ProjectName = nil
	singleConnComparable.ReviewStates = nil
	singleConnComparable.EntryPointPrompts = nil
	if !reflect.DeepEqual(singleConnComparable, composedResult) {
		t.Fatalf("single-conn GetBoard mismatch: got %#v, want %#v", singleConnComparable, composedResult)
	}
}

func TestBoardSnapshotMapsReviewIssueAbsentFromEmptyPlanningGraph(t *testing.T) {
	db, _, now, _, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	doneReviewIssue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeBug, Title: "Done Review Target", Status: domain.StatusDone, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("CreateIssue(done review target) error = %v", err)
	}
	targetEventID := latestEventIDForIssue(t, db, doneReviewIssue.ID)
	if _, err := bundle.ReviewService.CreateReviewRequest(ctx, application.CreateReviewRequestInput{
		IssueID: doneReviewIssue.ID, TargetIssueVersion: doneReviewIssue.Issue.Version, TargetEventID: targetEventID,
	}); err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	repository, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository() error = %v", err)
	}
	result, err := repository.LoadBoardSnapshot(ctx, now)
	if err != nil {
		t.Fatalf("LoadBoardSnapshot() error = %v", err)
	}
	if len(result.PlanningGraph.Nodes) != 0 {
		t.Fatalf("PlanningGraph.Nodes = %#v, want empty graph", result.PlanningGraph.Nodes)
	}
	if len(result.ReviewRequests) != 1 {
		t.Fatalf("ReviewRequests = %#v, want one retained review", result.ReviewRequests)
	}
	if got := result.IssueDisplayIDs[doneReviewIssue.ID]; got != doneReviewIssue.DisplayID {
		t.Fatalf("IssueDisplayIDs[%q] = %q, want %q", doneReviewIssue.ID, got, doneReviewIssue.DisplayID)
	}
	if got := result.IssueTitles[doneReviewIssue.ID]; got != doneReviewIssue.Issue.Title {
		t.Fatalf("IssueTitles[%q] = %q, want %q", doneReviewIssue.ID, got, doneReviewIssue.Issue.Title)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET title = ? WHERE id = ?`, "Renamed off graph", doneReviewIssue.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	updated, err := repository.LoadBoardSnapshot(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.IssueTitles[doneReviewIssue.ID]; got != "Renamed off graph" {
		t.Fatalf("updated title = %q", got)
	}
}

func TestBoardSnapshotRepositoryGetBoardConsistentUnderConcurrentWriters(t *testing.T) {
	db, dbPath, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	seedBlockedTitle := "Initial Blocker"
	blocker, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: seedBlockedTitle, Status: domain.StatusOpen, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("CreateIssue(blocker) error = %v", err)
	}
	_ = blocker

	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository() error = %v", err)
	}

	t.Run("uncommitted writer transaction is invisible", func(t *testing.T) {
		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open() error = %v", err)
		}
		defer rawDB.Close()
		conn, err := rawDB.Conn(ctx)
		if err != nil {
			t.Fatalf("rawDB.Conn() error = %v", err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
			t.Fatalf("BEGIN error = %v", err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()

		uncommittedIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FC1"
		ts := sqlite.FormatStorageTime(now)
		if _, err := conn.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 99, 'task', 'uncommitted', 'ready', 'high', 1, ?, ?)`, uncommittedIssueID, ts, ts); err != nil {
			t.Fatalf("INSERT uncommitted issue: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at) VALUES ('01ARZ3NDEKTSV4RRFFQ69G5FC2', ?, 'work', 'active', 1, 0, X'01', ?, ?, ?)`, uncommittedIssueID, sqlite.FormatStorageTime(now.Add(time.Hour)), ts, ts); err != nil {
			t.Fatalf("INSERT uncommitted attempt: %v", err)
		}

		board, err := repo.LoadBoardSnapshot(ctx, now)
		if err != nil {
			t.Fatalf("LoadBoardSnapshot() error = %v", err)
		}
		if len(board.ActiveAttempts) != 0 || len(board.AttemptGates) != 0 || len(board.PlanningGraph.Nodes) != 1 {
			t.Fatalf("board leaked uncommitted data: attempts=%d gates=%d nodes=%d", len(board.ActiveAttempts), len(board.AttemptGates), len(board.PlanningGraph.Nodes))
		}
	})

	t.Run("committed concurrent writer mid-snapshot produces zero torn sections", func(t *testing.T) {
		var committedDuringHook bool
		cleanup := sqlite.SetBoardSnapshotAfterFirstReadHookForTest(repo, func() {
			if committedDuringHook {
				return
			}
			committedDuringHook = true
			// Commit a brand-new issue, active attempt, reservation, blocked relation,
			// and review request through a separate writer connection mid-snapshot.
			fakeClock.Advance(time.Second)
			concurrentIssue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
				Type: domain.TypeTask, Title: "Concurrent Committed Issue", Status: domain.StatusReady, Priority: domain.PriorityCritical,
			})
			if err != nil {
				t.Fatalf("concurrent CreateIssue() error = %v", err)
			}
			claim, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
				IssueID: concurrentIssue.ID,
				Resources: []domain.Resource{
					{Kind: domain.ResourceKindFile, Path: "concurrent.go"},
				},
			})
			if err != nil {
				t.Fatalf("concurrent ClaimIssue() error = %v", err)
			}
			_ = claim
			if _, err := bundle.RelationService.ManageIssueRelation(ctx, domain.ManageIssueRelationInput{
				Action: domain.RelationActionAdd, SourceIssueID: concurrentIssue.ID, TargetIssueID: blocker.ID, RelationType: domain.RelationTypeBlocks,
			}); err != nil {
				t.Fatalf("concurrent ManageIssueRelation() error = %v", err)
			}
			if _, err := bundle.ReviewService.CreateReviewRequest(ctx, application.CreateReviewRequestInput{
				IssueID: concurrentIssue.ID, TargetIssueVersion: claim.Issue.Version, TargetEventID: latestEventIDForIssue(t, db, concurrentIssue.ID),
			}); err != nil {
				t.Fatalf("concurrent CreateReviewRequest() error = %v", err)
			}
		})
		defer cleanup()

		snapshotBoard, err := repo.LoadBoardSnapshot(ctx, now)
		if err != nil {
			t.Fatalf("LoadBoardSnapshot() error = %v", err)
		}
		if !committedDuringHook {
			t.Fatal("expected mid-snapshot hook to run")
		}
		if len(snapshotBoard.ActiveAttempts) != 0 || len(snapshotBoard.AttemptGates) != 0 ||
			len(snapshotBoard.ActiveReservations) != 0 || len(snapshotBoard.BlockedIssues) != 0 ||
			len(snapshotBoard.ReviewRequests) != 0 || len(snapshotBoard.PlanningGraph.Nodes) != 1 {
			t.Fatalf("torn board snapshot observed mid-transaction: %#v", snapshotBoard)
		}

		// Subsequent read after the transaction finishes observes the full new committed state.
		laterBoard, err := repo.LoadBoardSnapshot(ctx, fakeClock.Now().UTC())
		if err != nil {
			t.Fatalf("subsequent LoadBoardSnapshot() error = %v", err)
		}
		if len(laterBoard.ActiveAttempts) != 1 || len(laterBoard.AttemptGates) != 1 ||
			len(laterBoard.ActiveReservations) != 1 || len(laterBoard.BlockedIssues) != 1 ||
			len(laterBoard.ReviewRequests) != 1 || len(laterBoard.PlanningGraph.Nodes) != 2 {
			t.Fatalf("subsequent LoadBoardSnapshot() missing committed state: %#v", laterBoard)
		}
	})
}

func TestBoardSnapshotRepositoryGetIssueDetailParityAndArchivedSupport(t *testing.T) {
	db, _, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	if _, err := bundle.WorkflowPolicyService.CreatePolicy(ctx, domain.WorkflowPolicyInput{
		Selector: domain.PolicySelectorInput{IssueTypes: []domain.Type{domain.TypeTask}},
		Requirements: []domain.PolicyRequirementInput{
			{Key: "ac", Kind: domain.RequirementKindIssueFieldNonblank, Field: "acceptance_criteria"},
		},
	}, nil, ""); err != nil {
		t.Fatalf("CreatePolicy() error = %v", err)
	}

	parent, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeEpic, Title: "Parent Epic", Status: domain.StatusOpen, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("CreateIssue(parent) error = %v", err)
	}
	acceptance := "clear acceptance criteria"
	target, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Active Detail Issue", AcceptanceCriteria: &acceptance,
		Status: domain.StatusReady, Priority: domain.PriorityHigh,
		ParentID: &parent.ID, Labels: []string{"core"}, CreateMissingLabels: true,
	})
	if err != nil {
		t.Fatalf("CreateIssue(target) error = %v", err)
	}
	claim, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
		IssueID: target.ID,
		Resources: []domain.Resource{
			{Kind: domain.ResourceKindFile, Path: "internal/adapters/sqlite/board_snapshot.go"},
		},
	})
	if err != nil {
		t.Fatalf("ClaimIssue(target) error = %v", err)
	}
	blocker, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Upstream Blocker", Status: domain.StatusOpen, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("CreateIssue(blocker) error = %v", err)
	}
	if _, err := bundle.RelationService.ManageIssueRelation(ctx, domain.ManageIssueRelationInput{
		Action: domain.RelationActionAdd, SourceIssueID: blocker.ID, TargetIssueID: target.ID, RelationType: domain.RelationTypeBlocks,
	}); err != nil {
		t.Fatalf("ManageIssueRelation() error = %v", err)
	}
	fakeClock.Advance(time.Second)
	if _, err := bundle.CommentService.AddComment(ctx, domain.AddCommentInput{
		IssueID: target.ID, Content: "snapshot comment",
	}); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	fakeClock.Advance(time.Second)
	if _, err := bundle.DecisionService.RecordDecision(ctx, domain.RecordDecisionInput{
		IssueID: &target.ID, Title: "Single Snapshot", Summary: "Use readSnapshot", Content: "Full detail inside one tx", Status: domain.DecisionStatusActive,
	}); err != nil {
		t.Fatalf("RecordDecision() error = %v", err)
	}
	fakeClock.Advance(time.Second)
	if _, err := bundle.ReviewService.CreateReviewRequest(ctx, application.CreateReviewRequestInput{
		IssueID: target.ID, TargetIssueVersion: claim.Issue.Version, TargetEventID: latestEventIDForIssue(t, db, target.ID),
	}); err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	// Archived issue (ISSUE-341 parity).
	archivedTarget, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Archived Detail Issue", AcceptanceCriteria: &acceptance, Status: domain.StatusDone, Priority: domain.PriorityLow,
		Labels: []string{"legacy"}, CreateMissingLabels: true,
	})
	if err != nil {
		t.Fatalf("CreateIssue(archivedTarget) error = %v", err)
	}
	if _, err := bundle.CommentService.AddComment(ctx, domain.AddCommentInput{
		IssueID: archivedTarget.ID, Content: "comment before archive",
	}); err != nil {
		t.Fatalf("AddComment(archivedTarget) error = %v", err)
	}
	expiredID := "01ARZ3NDEKTSV4RRFFQ69G5FD1"
	if err := seedAttempt(t, db, expiredID, archivedTarget.ID, domain.AttemptStatusCompleted, now.Add(-time.Minute), now.Add(-2*time.Minute), &now, now); err != nil {
		t.Fatalf("seedAttempt(archivedTarget) error = %v", err)
	}
	releasedReason := domain.ReservationReleaseReasonCompleted
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FD2", archivedTarget.ID, expiredID, domain.ResourceKindFile, "archived_file.go", domain.ReservationStatusReleased, now, &now, &releasedReason); err != nil {
		t.Fatalf("seedReservation(archivedTarget) error = %v", err)
	}
	fakeClock.Advance(time.Second)
	if _, err := bundle.IssueService.ArchiveIssue(ctx, domain.ArchiveIssueInput{
		IssueID: archivedTarget.ID, ExpectedVersion: archivedTarget.Issue.Version,
	}); err != nil {
		t.Fatalf("ArchiveIssue() error = %v", err)
	}

	composedDetailService, err := application.NewComposedIssueDetailService(
		bundle.IssueService, bundle.GraphService, bundle.ActivityService, bundle.ReservationService, bundle.WorkflowPolicyService, fakeClock,
	)
	if err != nil {
		t.Fatalf("NewComposedIssueDetailService() error = %v", err)
	}

	for _, id := range []string{target.ID, target.DisplayID, archivedTarget.ID, archivedTarget.DisplayID} {
		composed, err := composedDetailService.GetIssueDetail(ctx, id)
		if err != nil {
			t.Fatalf("composed GetIssueDetail(%s) error = %v", id, err)
		}
		snapshot, err := bundle.IssueDetailService.GetIssueDetail(ctx, id)
		if err != nil {
			t.Fatalf("snapshot GetIssueDetail(%s) error = %v", id, err)
		}
		if snapshot.ProjectID != sqliteTestProjectID {
			t.Fatalf("snapshot GetIssueDetail(%s) ProjectID = %q, want %q", id, snapshot.ProjectID, sqliteTestProjectID)
		}
		if snapshot.PromptContext == nil {
			t.Fatalf("snapshot GetIssueDetail(%s) PromptContext = nil, want populated", id)
		}
		if id == target.ID || id == target.DisplayID {
			if snapshot.PromptContext.IsClaimable || !snapshot.PromptContext.IsBlocked || snapshot.PromptContext.Review == nil || snapshot.PromptContext.Review.ReviewClaimable {
				t.Fatalf("snapshot GetIssueDetail(%s) PromptContext = %#v, want blocked+leased non-claimable with review", id, snapshot.PromptContext)
			}
		} else if snapshot.PromptContext.IsClaimable || snapshot.PromptContext.Review != nil || snapshot.PromptContext.ResumeAttemptID != nil {
			t.Fatalf("archived snapshot GetIssueDetail(%s) PromptContext = %#v, want non-claimable nil review/resume", id, snapshot.PromptContext)
		}
		if id == target.ID || id == target.DisplayID {
			if snapshot.OpenReviewState == nil || snapshot.OpenReviewState.TargetFreshness != domain.ReviewTargetFreshnessFresh || snapshot.OpenReviewState.ReviewClaimable {
				t.Fatalf("snapshot GetIssueDetail(%s) OpenReviewState = %#v, want fresh non-claimable", id, snapshot.OpenReviewState)
			}
			if snapshot.OpenReview == nil || snapshot.PromptContext.Review == nil || snapshot.OpenReview.ID != snapshot.PromptContext.Review.Request.ID {
				t.Fatalf("snapshot GetIssueDetail(%s) OpenReview = %#v, want %#v", id, snapshot.OpenReview, snapshot.PromptContext.Review)
			}
			if len(snapshot.Decisions) != 1 || snapshot.LatestDecision == nil || snapshot.LatestDecision.ID != snapshot.Decisions[0].ID {
				t.Fatalf("snapshot GetIssueDetail(%s) Decisions = %#v, LatestDecision = %#v", id, snapshot.Decisions, snapshot.LatestDecision)
			}
		} else if snapshot.OpenReviewState != nil || snapshot.Decisions == nil || len(snapshot.Decisions) != 0 {
			t.Fatalf("archived snapshot GetIssueDetail(%s) OpenReviewState=%#v Decisions=%#v, want nil and empty slice", id, snapshot.OpenReviewState, snapshot.Decisions)
		}
		snapshotComparable := snapshot
		snapshotComparable.ProjectID = ""
		snapshotComparable.ProjectName = nil
		snapshotComparable.PromptContext = nil
		snapshotComparable.OpenReviewState = nil
		snapshotComparable.Decisions = []domain.Decision{}
		if snapshotComparable.OpenReview != nil && composed.OpenReview != nil &&
			len(snapshotComparable.OpenReview.ArtifactIDs) == 0 && len(composed.OpenReview.ArtifactIDs) == 0 {
			copiedReview := *snapshotComparable.OpenReview
			copiedReview.ArtifactIDs = composed.OpenReview.ArtifactIDs
			snapshotComparable.OpenReview = &copiedReview
		}
		if !reflect.DeepEqual(snapshotComparable, composed) {
			t.Fatalf("snapshot GetIssueDetail(%s) mismatch:\n  LatestAttempt equal=%v snap=%#v comp=%#v\n  OpenReview equal=%v snap=%#v comp=%#v\n  LatestDecision equal=%v snap=%#v comp=%#v",
				id,
				reflect.DeepEqual(snapshotComparable.LatestAttempt, composed.LatestAttempt), snapshotComparable.LatestAttempt, composed.LatestAttempt,
				reflect.DeepEqual(snapshotComparable.OpenReview, composed.OpenReview), snapshotComparable.OpenReview, composed.OpenReview,
				reflect.DeepEqual(snapshotComparable.LatestDecision, composed.LatestDecision), snapshotComparable.LatestDecision, composed.LatestDecision)
		}
	}

	archivedDetail, err := bundle.IssueDetailService.GetIssueDetail(ctx, archivedTarget.DisplayID)
	if err != nil {
		t.Fatalf("GetIssueDetail(archived) error = %v", err)
	}
	if archivedDetail.Graph.RootIssueID == nil || *archivedDetail.Graph.RootIssueID != archivedTarget.ID {
		t.Fatalf("archived Graph.RootIssueID = %#v, want %q", archivedDetail.Graph.RootIssueID, archivedTarget.ID)
	}
	if archivedDetail.Graph.Nodes == nil || len(archivedDetail.Graph.Nodes) != 0 || archivedDetail.Graph.Edges == nil || len(archivedDetail.Graph.Edges) != 0 {
		t.Fatalf("archived Graph = %#v, want non-nil empty nodes and edges", archivedDetail.Graph)
	}
	if archivedDetail.RootIssueProjection == nil || archivedDetail.RootIssueProjection.ArchivedAt == nil {
		t.Fatalf("archived RootIssueProjection = %#v, want populated projection with ArchivedAt", archivedDetail.RootIssueProjection)
	}
	if len(archivedDetail.Activity.Items) == 0 || len(archivedDetail.Reservations) != 1 || archivedDetail.Gates.RequirementCount != 1 {
		t.Fatalf("archived detail missing activity/reservations/gates: activity=%d res=%d gates=%#v",
			len(archivedDetail.Activity.Items), len(archivedDetail.Reservations), archivedDetail.Gates)
	}

	// Single-connection check proves zero nested transactions during detail snapshot reads.
	sqlite.SetPoolMaxOpenConnsForTest(db, 1)
	singleConnCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := bundle.IssueDetailService.GetIssueDetail(singleConnCtx, target.DisplayID); err != nil {
		t.Fatalf("GetIssueDetail(MaxOpenConns=1) error = %v", err)
	}
}

func TestBoardSnapshotRepositoryGetIssueDetailConsistentUnderConcurrentWriters(t *testing.T) {
	db, dbPath, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	target, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Concurrent Detail Issue", Status: domain.StatusReady, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("CreateIssue(target) error = %v", err)
	}

	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository() error = %v", err)
	}
	identifier, err := domain.ParseIssueIdentifier(target.ID)
	if err != nil {
		t.Fatalf("ParseIssueIdentifier() error = %v", err)
	}

	t.Run("uncommitted writer transaction is invisible", func(t *testing.T) {
		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open() error = %v", err)
		}
		defer rawDB.Close()
		conn, err := rawDB.Conn(ctx)
		if err != nil {
			t.Fatalf("rawDB.Conn() error = %v", err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
			t.Fatalf("BEGIN error = %v", err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()

		if _, err := conn.ExecContext(ctx, `INSERT INTO decisions(id, issue_id, title, summary, content, status, created_at) VALUES ('01ARZ3NDEKTSV4RRFFQ69G5FE1', ?, 'uncommitted', 'summary', 'content', 'active', ?)`, target.ID, sqlite.FormatStorageTime(now)); err != nil {
			t.Fatalf("INSERT uncommitted decision: %v", err)
		}

		detail, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{Identifier: identifier, Now: now})
		if err != nil {
			t.Fatalf("LoadIssueDetailSnapshot() error = %v", err)
		}
		if detail.LatestDecision != nil || len(detail.Activity.Items) != 1 {
			t.Fatalf("leaked uncommitted decision into detail: latestDecision=%#v activity=%d", detail.LatestDecision, len(detail.Activity.Items))
		}
	})

	t.Run("committed concurrent writer mid-snapshot produces zero torn sections", func(t *testing.T) {
		var committedDuringHook bool
		cleanup := sqlite.SetBoardSnapshotAfterFirstReadHookForTest(repo, func() {
			if committedDuringHook {
				return
			}
			committedDuringHook = true
			fakeClock.Advance(time.Second)
			if _, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
				IssueID: target.ID,
				Resources: []domain.Resource{
					{Kind: domain.ResourceKindFile, Path: "mid_snapshot.go"},
				},
			}); err != nil {
				t.Fatalf("concurrent ClaimIssue() error = %v", err)
			}
			blocker, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
				Type: domain.TypeTask, Title: "Mid-Snapshot Blocker", Status: domain.StatusOpen, Priority: domain.PriorityHigh,
			})
			if err != nil {
				t.Fatalf("concurrent CreateIssue() error = %v", err)
			}
			if _, err := bundle.RelationService.ManageIssueRelation(ctx, domain.ManageIssueRelationInput{
				Action: domain.RelationActionAdd, SourceIssueID: blocker.ID, TargetIssueID: target.ID, RelationType: domain.RelationTypeBlocks,
			}); err != nil {
				t.Fatalf("concurrent ManageIssueRelation() error = %v", err)
			}
			if _, err := bundle.DecisionService.RecordDecision(ctx, domain.RecordDecisionInput{
				IssueID: &target.ID, Title: "Mid-Snapshot Decision", Summary: "S", Content: "C", Status: domain.DecisionStatusActive,
			}); err != nil {
				t.Fatalf("concurrent RecordDecision() error = %v", err)
			}
		})
		defer cleanup()

		detail, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{Identifier: identifier, Now: now})
		if err != nil {
			t.Fatalf("LoadIssueDetailSnapshot() error = %v", err)
		}
		if !committedDuringHook {
			t.Fatal("expected mid-snapshot hook to run")
		}
		if len(detail.Graph.Edges) != 0 || detail.LatestAttempt != nil || detail.LatestDecision != nil || len(detail.Reservations) != 0 || len(detail.Activity.Items) != 1 {
			t.Fatalf("torn issue detail snapshot observed: edges=%d attempt=%#v decision=%#v res=%d activity=%d",
				len(detail.Graph.Edges), detail.LatestAttempt, detail.LatestDecision, len(detail.Reservations), len(detail.Activity.Items))
		}

		later, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{Identifier: identifier, Now: fakeClock.Now().UTC()})
		if err != nil {
			t.Fatalf("subsequent LoadIssueDetailSnapshot() error = %v", err)
		}
		if len(later.Graph.Edges) != 1 || later.LatestAttempt == nil || later.LatestDecision == nil || len(later.Reservations) != 1 {
			t.Fatalf("subsequent detail missing committed mutations: %#v", later)
		}
	})
}

func TestBoardSnapshotRepositoryLoadBoardWatermark(t *testing.T) {
	t.Run("nil repository returns configuration error", func(t *testing.T) {
		var nilRepo *sqlite.BoardSnapshotRepository
		_, err := nilRepo.LoadBoardWatermark(context.Background(), time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC))
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeStorageConfiguration {
			t.Fatalf("nil LoadBoardWatermark error = %v, want code %s", err, domain.CodeStorageConfiguration)
		}
	})

	db, dbPath, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()
	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository() error = %v", err)
	}

	assertStableWatermark := func(t *testing.T, want string) {
		t.Helper()
		for i := range 6 {
			if i%2 == 1 {
				if _, err := repo.LoadBoardSnapshot(ctx, fakeClock.Now().UTC()); err != nil {
					t.Fatalf("LoadBoardSnapshot() error = %v", err)
				}
			}
			got, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
			if err != nil {
				t.Fatalf("LoadBoardWatermark() call %d error = %v", i, err)
			}
			if got != want {
				t.Fatalf("LoadBoardWatermark() call %d = %q, want stable %q", i, got, want)
			}
		}
	}

	w0, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w0 == "" {
		t.Fatalf("initial LoadBoardWatermark() = %q, err=%v", w0, err)
	}
	assertStableWatermark(t, w0)

	if _, err := bundle.WorkflowPolicyService.CreatePolicy(ctx, domain.WorkflowPolicyInput{
		Selector: domain.PolicySelectorInput{IssueTypes: []domain.Type{domain.TypeTask}},
		Requirements: []domain.PolicyRequirementInput{
			{Key: "tests", Kind: domain.RequirementKindAttemptEvidence, EvidenceKey: "tests"},
		},
	}, nil, ""); err != nil {
		t.Fatalf("CreatePolicy() error = %v", err)
	}
	wPolicy, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || wPolicy == w0 {
		t.Fatalf("after CreatePolicy watermark = %q (want != %q), err=%v", wPolicy, w0, err)
	}
	assertStableWatermark(t, wPolicy)

	issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Watermark Issue", Status: domain.StatusReady, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	w1, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w1 == wPolicy {
		t.Fatalf("after CreateIssue watermark = %q (want != %q), err=%v", w1, wPolicy, err)
	}
	assertStableWatermark(t, w1)

	claim, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
		IssueID:   issue.ID,
		Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "watermark.go"}},
	})
	if err != nil {
		t.Fatalf("ClaimIssue() error = %v", err)
	}
	w2, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w2 == w1 {
		t.Fatalf("after ClaimIssue watermark = %q (want != %q), err=%v", w2, w1, err)
	}
	assertStableWatermark(t, w2)

	fakeClock.Advance(time.Second)
	if _, err := bundle.AttemptService.RenewAttempt(ctx, domain.RenewAttemptInput{
		AttemptID:  claim.Attempt.ID,
		LeaseToken: claim.LeaseToken,
	}); err != nil {
		t.Fatalf("RenewAttempt() error = %v", err)
	}
	w3, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w3 == w2 {
		t.Fatalf("after RenewAttempt watermark = %q (want != %q), err=%v", w3, w2, err)
	}
	assertStableWatermark(t, w3)

	if _, err := bundle.AttemptService.SubmitGateEvidence(ctx, domain.SubmitGateEvidenceInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Key: "tests", Result: domain.EvidenceResultSatisfied, Summary: "ok",
	}); err != nil {
		t.Fatalf("SubmitGateEvidence() error = %v", err)
	}
	w4, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w4 == w3 {
		t.Fatalf("after SubmitGateEvidence watermark = %q (want != %q), err=%v", w4, w3, err)
	}
	assertStableWatermark(t, w4)

	reviewTarget, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeBug, Title: "Watermark Review Bug", Status: domain.StatusReview, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("CreateIssue(review) error = %v", err)
	}
	reviewEventID := latestEventIDForIssue(t, db, reviewTarget.ID)
	if _, err := bundle.ReviewService.CreateReviewRequest(ctx, application.CreateReviewRequestInput{
		IssueID: reviewTarget.ID, TargetIssueVersion: reviewTarget.Issue.Version, TargetEventID: reviewEventID,
	}); err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}
	w5, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w5 == w4 {
		t.Fatalf("after CreateReviewRequest watermark = %q (want != %q), err=%v", w5, w4, err)
	}
	assertStableWatermark(t, w5)

	t.Run("external process write caught via PRAGMA data_version", func(t *testing.T) {
		extDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open() error = %v", err)
		}
		defer extDB.Close()

		// Mutate only title without changing version/updated_at/events so PRAGMA data_version
		// itself is proven to change the watermark when an external writer commits.
		if _, err := extDB.ExecContext(ctx, `UPDATE issues SET title = 'Externally Updated Title' WHERE id = ?`, issue.ID); err != nil {
			t.Fatalf("external UPDATE error = %v", err)
		}
		wExt, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
		if err != nil || wExt == w5 {
			t.Fatalf("after external write watermark = %q (want != %q), err=%v", wExt, w5, err)
		}
	})

	t.Run("single pool connection does not deadlock subsequent writes", func(t *testing.T) {
		sqlite.SetPoolMaxOpenConnsForTest(db, 1)

		wBefore, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
		if err != nil {
			t.Fatalf("LoadBoardWatermark() single-conn error = %v", err)
		}
		if _, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
			Type: domain.TypeTask, Title: "Single Pool Conn Task", Status: domain.StatusOpen, Priority: domain.PriorityLow,
		}); err != nil {
			t.Fatalf("CreateIssue() after LoadBoardWatermark error = %v", err)
		}
		wAfter, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
		if err != nil || wAfter == wBefore {
			t.Fatalf("single-conn after write watermark = %q (want != %q), err=%v", wAfter, wBefore, err)
		}
		_ = now
	})
}

func TestBoardServiceGetBoardWatermark(t *testing.T) {
	t.Run("nil service returns error", func(t *testing.T) {
		var nilService *application.BoardService
		_, err := nilService.GetBoardWatermark(context.Background())
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeStorageConfiguration {
			t.Fatalf("nil GetBoardWatermark error = %v, want code %s", err, domain.CodeStorageConfiguration)
		}
	})

	db, _, _, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()
	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository() error = %v", err)
	}

	fallbackService, err := application.NewBoardService(repo, nil, fakeClock)
	if err != nil {
		t.Fatalf("NewBoardService(fallback) error = %v", err)
	}

	// Fallback path without watermark loader computes deterministic GetBoard digest
	// ignoring clock ticks (GeneratedAt).
	fallbackW0, err := fallbackService.GetBoardWatermark(ctx)
	if err != nil || fallbackW0 == "" {
		t.Fatalf("fallback GetBoardWatermark() = %q, err=%v", fallbackW0, err)
	}
	fakeClock.Advance(5 * time.Minute)
	fallbackW1, err := fallbackService.GetBoardWatermark(ctx)
	if err != nil || fallbackW1 != fallbackW0 {
		t.Fatalf("fallback watermark drifted across clock advance: %q vs %q, err=%v", fallbackW1, fallbackW0, err)
	}

	if _, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Fallback Digest Mutation", Status: domain.StatusReady, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	fallbackW2, err := fallbackService.GetBoardWatermark(ctx)
	if err != nil || fallbackW2 == fallbackW1 {
		t.Fatalf("fallback watermark did not change after CreateIssue: %q vs %q, err=%v", fallbackW2, fallbackW1, err)
	}

	// Explicit snapshot + watermark loader path.
	service, err := application.NewBoardService(repo, repo, fakeClock)
	if err != nil {
		t.Fatalf("NewBoardService(watermark) error = %v", err)
	}
	repoW0, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil {
		t.Fatalf("repo.LoadBoardWatermark() error = %v", err)
	}
	serviceW0, err := service.GetBoardWatermark(ctx)
	if err != nil || serviceW0 != repoW0 {
		t.Fatalf("service.GetBoardWatermark() = %q, want %q, err=%v", serviceW0, repoW0, err)
	}
}

func TestBoardSnapshotWatermarkDetectsClockOnlyLeaseExpiry(t *testing.T) {
	db, _, _, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatalf("NewBoardSnapshotRepository() error = %v", err)
	}

	service, err := application.NewBoardService(repo, repo, fakeClock)
	if err != nil {
		t.Fatalf("NewBoardService() error = %v", err)
	}

	issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Lease Expiry Watermark Task", Status: domain.StatusReady, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	claim, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
		IssueID:   issue.ID,
		Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "expiry.go"}},
	})
	if err != nil {
		t.Fatalf("ClaimIssue() error = %v", err)
	}

	w0, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil {
		t.Fatalf("LoadBoardWatermark(active) error = %v", err)
	}

	// Advancing clock before lease expiry must keep watermark stable.
	untilExpiry := claim.Attempt.LeaseExpiresAt.Sub(fakeClock.Now())
	if untilExpiry <= time.Second {
		t.Fatalf("unexpectedly short lease duration: %s", untilExpiry)
	}
	fakeClock.Advance(untilExpiry - time.Second)
	wBeforeExpiry, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil {
		t.Fatalf("LoadBoardWatermark(pre-expiry) error = %v", err)
	}
	if wBeforeExpiry != w0 {
		t.Fatalf("watermark changed before lease expiry: got %q want %q", wBeforeExpiry, w0)
	}

	// Advancing clock past lease_expires_at with zero DB writes must change the watermark.
	fakeClock.Advance(2 * time.Second)
	wAfterExpiry, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil {
		t.Fatalf("LoadBoardWatermark(post-expiry) error = %v", err)
	}
	if wAfterExpiry == w0 {
		t.Fatalf("LoadBoardWatermark did not change after wall-clock lease expiry: %q == %q", wAfterExpiry, w0)
	}
	serviceWAfter, err := service.GetBoardWatermark(ctx)
	if err != nil || serviceWAfter != wAfterExpiry {
		t.Fatalf("service.GetBoardWatermark() = %q, want %q, err=%v", serviceWAfter, wAfterExpiry, err)
	}
}

func TestIssueDetailSnapshotEffectiveStatusAcrossLifecycleStates(t *testing.T) {
	_, _, _, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	assertStatus := func(t *testing.T, detail domain.IssueDetail, want domain.EffectiveStatus) {
		t.Helper()
		if got := detail.RootIssueProjection.EffectiveStatus; got != want {
			t.Fatalf("RootIssueProjection.EffectiveStatus = %q, want %q", got, want)
		}
		if got := detail.LiveEffectiveStatus; got != want {
			t.Fatalf("LiveEffectiveStatus = %q, want %q", got, want)
		}
		if got := domain.ResolveIssueDetailEffectiveStatus(detail); got != want {
			t.Fatalf("ResolveIssueDetailEffectiveStatus(fast) = %q, want %q", got, want)
		}
		for _, tc := range []struct {
			name string
			root *domain.IssueProjection
		}{
			{name: "missing", root: nil},
			{name: "invalid", root: &domain.IssueProjection{Issue: detail.Issue, EffectiveStatus: domain.EffectiveStatus("invalid")}},
			{name: "mismatched", root: &domain.IssueProjection{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FZZ"}, EffectiveStatus: domain.EffectiveStatusCancelled}},
		} {
			copyDetail := detail
			copyDetail.RootIssueProjection = tc.root
			if got := domain.ResolveIssueDetailEffectiveStatus(copyDetail); got != want {
				t.Fatalf("%s root fallback = %q, want %q", tc.name, got, want)
			}
		}
	}

	t.Run("finished attempt", func(t *testing.T) {
		issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
			Type: domain.TypeTask, Title: "Finished detail", Status: domain.StatusReady, Priority: domain.PriorityMedium,
		})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		done := domain.StatusDone
		if _, err := bundle.AttemptService.FinishAttempt(ctx, domain.FinishAttemptInput{
			AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Outcome: domain.AttemptOutcomeCompleted,
			ResultSummary: "done", TargetIssueStatus: &done,
		}); err != nil {
			t.Fatal(err)
		}
		detail, err := bundle.IssueDetailService.GetIssueDetail(ctx, issue.ID)
		if err != nil {
			t.Fatal(err)
		}
		assertStatus(t, detail, domain.EffectiveStatusDone)
	})

	t.Run("expired lease before cleanup", func(t *testing.T) {
		issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
			Type: domain.TypeTask, Title: "Expired detail", Status: domain.StatusReady, Priority: domain.PriorityMedium,
		})
		if err != nil {
			t.Fatal(err)
		}
		leaseSeconds := 60
		if _, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
			IssueID: issue.ID, LeaseSeconds: &leaseSeconds,
		}); err != nil {
			t.Fatal(err)
		}
		fakeClock.Advance(2 * time.Minute)
		detail, err := bundle.IssueDetailService.GetIssueDetail(ctx, issue.ID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.LatestAttempt == nil || detail.LatestAttempt.Status != domain.AttemptStatusActive {
			t.Fatalf("expected un-swept active row in LatestAttempt, got %#v", detail.LatestAttempt)
		}
		assertStatus(t, detail, domain.EffectiveStatusReady)
	})

	t.Run("active attempt outside latest 20 activity items", func(t *testing.T) {
		issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
			Type: domain.TypeTask, Title: "Old active attempt", Status: domain.StatusReady, Priority: domain.PriorityMedium,
		})
		if err != nil {
			t.Fatal(err)
		}
		leaseSeconds := 3600
		if _, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{
			IssueID: issue.ID, LeaseSeconds: &leaseSeconds,
		}); err != nil {
			t.Fatal(err)
		}
		for i := range 25 {
			fakeClock.Advance(time.Second)
			if _, err := bundle.CommentService.AddComment(ctx, domain.AddCommentInput{
				IssueID: issue.ID, Content: fmt.Sprintf("comment %d", i),
			}); err != nil {
				t.Fatal(err)
			}
		}
		detail, err := bundle.IssueDetailService.GetIssueDetail(ctx, issue.ID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.LatestAttempt == nil || detail.LatestAttempt.Status != domain.AttemptStatusActive {
			t.Fatalf("expected authoritative LatestAttempt outside 20-row window to be active, got %#v", detail.LatestAttempt)
		}
		assertStatus(t, detail, domain.EffectiveStatusInProgress)
	})

	t.Run("archived issue", func(t *testing.T) {
		issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
			Type: domain.TypeTask, Title: "Archived detail", Status: domain.StatusDone, Priority: domain.PriorityLow,
		})
		if err != nil {
			t.Fatal(err)
		}
		fakeClock.Advance(time.Second)
		if _, err := bundle.IssueService.ArchiveIssue(ctx, domain.ArchiveIssueInput{
			IssueID: issue.ID, ExpectedVersion: issue.Issue.Version,
		}); err != nil {
			t.Fatal(err)
		}
		detail, err := bundle.IssueDetailService.GetIssueDetail(ctx, issue.ID)
		if err != nil {
			t.Fatal(err)
		}
		assertStatus(t, detail, domain.EffectiveStatusDone)
	})
}

func BenchmarkLoadBoardWatermark(b *testing.B) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(b.TempDir(), "wm.db"), sqlite.Options{})
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close(ctx)
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	if _, err := migrations.Migrate(ctx, db, clock.NewFakeClock(now)); err != nil {
		b.Fatal(err)
	}
	ts := sqlite.FormatStorageTime(now)
	leaseExp := sqlite.FormatStorageTime(now.Add(time.Hour))
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		for i := 1; i <= 500; i++ {
			issueID := fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ61%05d", i)
			status := "ready"
			var blockedReason any
			if i%5 == 0 {
				status = "blocked"
				blockedReason = "waiting"
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, blocked_reason, version, created_at, updated_at)
				VALUES (?, ?, 'task', 'bench', ?, 'medium', ?, 1, ?, ?)`, issueID, i, status, blockedReason, ts, ts); err != nil {
				return err
			}
			if i <= 20 {
				if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at)
					VALUES (?, ?, 'work', 'active', 1, 0, X'01', ?, ?, ?)`, fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ62%05d", i), issueID, leaseExp, ts, ts); err != nil {
					return err
				}
			}
		}
		for i := 1; i <= 2000; i++ {
			issueID := fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ61%05d", (i%500)+1)
			if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at, source)
				VALUES (?, 'issue_updated', '{}', ?, 'issue')`, issueID, ts); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		b.Fatal(err)
	}
	// Warm up conn state before timing.
	if _, err := repo.LoadBoardWatermark(ctx, now); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := repo.LoadBoardWatermark(ctx, now); err != nil {
			b.Fatal(err)
		}
	}
}

func TestBoardSnapshotWatermarkMultipleConnsNoDoubleBump(t *testing.T) {
	_, dbPath, _, fakeClock, _ := openBoardSnapshotFixture(t)
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	w0, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		got, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
		if err != nil || got != w0 {
			t.Fatalf("stable read %d = %q, want %q (err=%v)", i, got, w0, err)
		}
	}
	extDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer extDB.Close()
	if _, err := extDB.ExecContext(ctx, `UPDATE projects SET name = 'external-update'`); err != nil {
		t.Fatal(err)
	}
	w1, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w1 == w0 {
		t.Fatalf("after external update watermark = %q, want != %q (err=%v)", w1, w0, err)
	}
	for i := range 6 {
		got, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
		if err != nil || got != w1 {
			t.Fatalf("post-external read %d = %q, want stable %q (err=%v)", i, got, w1, err)
		}
	}
}

func TestBoardSnapshotWatermarkPoolRotationAndFreshConn(t *testing.T) {
	_, dbPath, now, fakeClock, _ := openBoardSnapshotFixture(t)
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	repo, err := sqlite.NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	issueID := "01ARZ3NDEKTSV4RRFFQ69G5F90"
	if err := seedIssue(t, db, issueID, 1, domain.StatusReady, "title v1", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	w0, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil {
		t.Fatal(err)
	}

	// Exact pool-rotation repro: warm conn A, hold A inside db.Read, warm conn B,
	// perform external update #1, poll while A is held, release A, perform
	// external update #2, and confirm the next poll immediately detects it.
	holdStarted := make(chan struct{})
	releaseA := make(chan struct{})
	readErrCh := make(chan error, 1)
	go func() {
		readErrCh <- db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
			var title string
			if err := query.QueryRowContext(ctx, `SELECT title FROM issues WHERE id = ?`, issueID).Scan(&title); err != nil {
				return err
			}
			close(holdStarted)
			<-releaseA
			return nil
		})
	}()
	<-holdStarted

	// Warm conn B on db.pool while A is held.
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		var count int
		return query.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues`).Scan(&count)
	}); err != nil {
		close(releaseA)
		t.Fatal(err)
	}

	extDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		close(releaseA)
		t.Fatal(err)
	}
	defer extDB.Close()

	// External update #1 (version 2) while conn A is held.
	if _, err := extDB.ExecContext(ctx, `UPDATE issues SET title = 'title v2', version = 2 WHERE id = ?`, issueID); err != nil {
		close(releaseA)
		t.Fatal(err)
	}
	w1, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w1 == w0 {
		close(releaseA)
		t.Fatalf("after external update #1 watermark = %q, want != %q (err=%v)", w1, w0, err)
	}

	close(releaseA)
	if err := <-readErrCh; err != nil {
		t.Fatal(err)
	}

	// External update #2 (version 3) after conn A is released.
	if _, err := extDB.ExecContext(ctx, `UPDATE issues SET title = 'title v3', version = 3 WHERE id = ?`, issueID); err != nil {
		t.Fatal(err)
	}
	w2, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w2 == w1 {
		t.Fatalf("after external update #2 watermark = %q, want != %q (err=%v)", w2, w1, err)
	}
	for i := range 6 {
		got, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
		if err != nil || got != w2 {
			t.Fatalf("post-update-#2 read %d = %q, want stable %q (err=%v)", i, got, w2, err)
		}
	}

	// Fresh watermark connection must advance epoch so an external commit cannot be masked.
	sqlite.ResetWatermarkConnForTest(db)
	if _, err := extDB.ExecContext(ctx, `UPDATE issues SET title = 'title v4', version = 4 WHERE id = ?`, issueID); err != nil {
		t.Fatal(err)
	}
	w3, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil || w3 == w2 {
		t.Fatalf("after watermark conn reset + external update watermark = %q, want != %q (err=%v)", w3, w2, err)
	}
	for i := range 6 {
		got, err := repo.LoadBoardWatermark(ctx, fakeClock.Now())
		if err != nil || got != w3 {
			t.Fatalf("post-reset read %d = %q, want stable %q (err=%v)", i, got, w3, err)
		}
	}

	// Single-connection pool non-starvation: holding the sole db.pool conn must not block LoadBoardWatermark.
	singleDB, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer singleDB.Close(ctx)
	sqlite.SetPoolMaxOpenConnsForTest(singleDB, 1)
	singleRepo, err := sqlite.NewBoardSnapshotRepository(singleDB)
	if err != nil {
		t.Fatal(err)
	}
	s0, err := singleRepo.LoadBoardWatermark(ctx, fakeClock.Now())
	if err != nil {
		t.Fatal(err)
	}
	singleHoldStarted := make(chan struct{})
	singleRelease := make(chan struct{})
	singleReadErr := make(chan error, 1)
	go func() {
		singleReadErr <- singleDB.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
			var count int
			if err := query.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues`).Scan(&count); err != nil {
				return err
			}
			close(singleHoldStarted)
			<-singleRelease
			return nil
		})
	}()
	<-singleHoldStarted

	pollCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := extDB.ExecContext(pollCtx, `UPDATE issues SET title = 'title v5', version = 5 WHERE id = ?`, issueID); err != nil {
		close(singleRelease)
		t.Fatal(err)
	}
	s1, err := singleRepo.LoadBoardWatermark(pollCtx, fakeClock.Now())
	close(singleRelease)
	if readErr := <-singleReadErr; readErr != nil {
		t.Fatal(readErr)
	}
	if err != nil || s1 == s0 {
		t.Fatalf("single-conn concurrent watermark = %q, want != %q (err=%v)", s1, s0, err)
	}

	// Backup (PRAGMA wal_checkpoint(FULL)) after LoadBoardWatermark must succeed without contention.
	backupPath := filepath.Join(t.TempDir(), "after-watermark.db")
	if _, err := singleDB.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup() after LoadBoardWatermark error = %v", err)
	}
}

func TestBoardSnapshotBatchedAttemptGatesParity(t *testing.T) {
	db, _, _, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()
	ac := "done criteria"
	if _, err := bundle.WorkflowPolicyService.CreatePolicy(ctx, domain.WorkflowPolicyInput{
		Selector: domain.PolicySelectorInput{IssueTypes: []domain.Type{domain.TypeTask}},
		Requirements: []domain.PolicyRequirementInput{
			{Key: "tests", Kind: domain.RequirementKindAttemptEvidence, EvidenceKey: "tests"},
			{Key: "sec", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
		},
	}, nil, ""); err != nil {
		t.Fatal(err)
	}
	issueIDs := make([]string, 0, 12)
	for i := range 12 {
		created, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
			Type: domain.TypeTask, Title: fmt.Sprintf("Batched gate %d", i),
			AcceptanceCriteria: &ac, Status: domain.StatusReady, Priority: domain.PriorityMedium,
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == 11 {
			// Insert an active attempt directly with no frozen snapshot to exercise batched live-policy fallback.
			if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
				ts := sqlite.FormatStorageTime(fakeClock.Now())
				exp := sqlite.FormatStorageTime(fakeClock.Now().Add(time.Hour))
				_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at)
					VALUES ('01ARZ3NDEKTSV4RRFFQ69G5G99', ?, 'work', 'active', 1, 0, X'99', ?, ?, ?)`, created.ID, exp, ts, ts)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			issueIDs = append(issueIDs, created.ID)
			continue
		}
		claim, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: created.ID})
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			if _, err := bundle.AttemptService.SubmitGateEvidence(ctx, domain.SubmitGateEvidenceInput{
				AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Key: "tests",
				Result: domain.EvidenceResultSatisfied, Summary: "ok",
			}); err != nil {
				t.Fatal(err)
			}
		}
		issueIDs = append(issueIDs, created.ID)
	}

	board, err := bundle.BoardService.GetBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(board.AttemptGates) != 12 {
		t.Fatalf("len(AttemptGates) = %d, want 12", len(board.AttemptGates))
	}
	workCtxRepo, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	gatesByIssue := make(map[string]domain.WorkContextGateSummary, len(board.AttemptGates))
	for _, entry := range board.AttemptGates {
		gatesByIssue[entry.IssueID] = entry.Gates
	}
	for _, issueID := range issueIDs {
		wc, err := workCtxRepo.GetWorkContext(ctx, ports.GetWorkContextCommand{
			Input: domain.GetWorkContextInput{IssueID: issueID},
			Now:   fakeClock.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		got := gatesByIssue[issueID]
		if !reflect.DeepEqual(got, wc.Gates) {
			t.Fatalf("issue %s board gates = %#v, want work context gates %#v", issueID, got, wc.Gates)
		}
	}
}

func TestBoardAndIssueDetailProjectName(t *testing.T) {
	db, _, _, _, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Project metadata task", Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatal(err)
	}

	board, err := bundle.BoardService.GetBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if board.ProjectName != nil {
		t.Fatalf("unset board ProjectName = %#v, want nil", board.ProjectName)
	}
	detail, err := bundle.IssueDetailService.GetIssueDetail(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ProjectName != nil {
		t.Fatalf("unset detail ProjectName = %#v, want nil", detail.ProjectName)
	}

	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE projects SET name = ? WHERE id = ?`, "Rhizome Demo", sqliteTestProjectID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	board, err = bundle.BoardService.GetBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if board.ProjectName == nil || *board.ProjectName != "Rhizome Demo" {
		t.Fatalf("set board ProjectName = %#v, want %q", board.ProjectName, "Rhizome Demo")
	}
	detail, err = bundle.IssueDetailService.GetIssueDetail(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ProjectName == nil || *detail.ProjectName != "Rhizome Demo" {
		t.Fatalf("set detail ProjectName = %#v, want %q", detail.ProjectName, "Rhizome Demo")
	}
}

func TestBoardSnapshotActiveAttemptCheckpointProgress(t *testing.T) {
	db, _, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	taskNone, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "No notes", Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	taskTwo, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Two notes", Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatal(err)
	}

	claimNone, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: taskNone.ID})
	if err != nil {
		t.Fatal(err)
	}
	claimTwo, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: taskTwo.ID})
	if err != nil {
		t.Fatal(err)
	}

	fakeClock.Advance(2 * time.Minute)
	if _, err := bundle.AttemptService.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
		AttemptID: claimTwo.Attempt.ID, LeaseToken: claimTwo.LeaseToken,
		Kind: domain.AttemptNoteKindProgress, Content: "SECRET_PROGRESS_NOTE_BODY",
	}); err != nil {
		t.Fatal(err)
	}
	fakeClock.Advance(3 * time.Minute)
	lastTime := fakeClock.Now().UTC()
	if _, err := bundle.AttemptService.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
		AttemptID: claimTwo.Attempt.ID, LeaseToken: claimTwo.LeaseToken,
		Kind: domain.AttemptNoteKindCheckpoint, Content: "SECRET_CHECKPOINT_NOTE_BODY",
	}); err != nil {
		t.Fatal(err)
	}

	board, err := bundle.BoardService.GetBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(board.ActiveAttempts) != 2 {
		t.Fatalf("len(ActiveAttempts) = %d, want 2", len(board.ActiveAttempts))
	}
	byID := make(map[string]domain.ActiveAttemptSummary, len(board.ActiveAttempts))
	for _, attempt := range board.ActiveAttempts {
		byID[attempt.AttemptID] = attempt
	}
	if got := byID[claimNone.Attempt.ID]; got.CheckpointCount != 0 || got.LastCheckpointAt != nil {
		t.Fatalf("attempt with no notes = %#v, want count=0 last=nil", got)
	}
	gotTwo := byID[claimTwo.Attempt.ID]
	if gotTwo.CheckpointCount != 2 || gotTwo.LastCheckpointAt == nil || !gotTwo.LastCheckpointAt.Equal(lastTime) || gotTwo.LastCheckpointAt.Location() != time.UTC {
		t.Fatalf("attempt with two notes = %#v, want count=2 last=%v UTC", gotTwo, lastTime)
	}
	raw := fmt.Sprintf("%#v", board)
	for _, forbidden := range []string{"SECRET_PROGRESS_NOTE_BODY", "SECRET_CHECKPOINT_NOTE_BODY", claimTwo.LeaseToken} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("board leaked %q", forbidden)
		}
	}
	_ = db
	_ = now
}

func TestIssueDetailSnapshotAuthoritativeSummariesBeyondActivityLimit(t *testing.T) {
	db, _, now, fakeClock, bundle := openBoardSnapshotFixture(t)
	ctx := context.Background()

	// Issue with active attempt, open review, and active + superseded decisions
	// all pushed beyond the 20-item activity slice by >25 comments.
	issue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Rich summaries", Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := bundle.AttemptService.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	fakeClock.Advance(time.Second)
	targetReview := domain.StatusReview
	if _, err := bundle.AttemptService.FinishAttempt(ctx, domain.FinishAttemptInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
		Outcome: domain.AttemptOutcomeCompleted, ResultSummary: "ready for review",
		TargetIssueStatus: &targetReview,
	}); err != nil {
		t.Fatal(err)
	}
	fakeClock.Advance(time.Second)
	dOld, err := bundle.DecisionService.RecordDecision(ctx, domain.RecordDecisionInput{
		IssueID: &issue.ID, Title: "Old decision", Summary: "old summary", Content: "old content", Status: domain.DecisionStatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	fakeClock.Advance(time.Second)
	dActive, err := bundle.DecisionService.RecordDecision(ctx, domain.RecordDecisionInput{
		IssueID: &issue.ID, Title: "Active decision", Summary: "active summary", Content: "active content",
		Status: domain.DecisionStatusActive, SupersedesID: &dOld.Decision.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	fakeClock.Advance(time.Second)
	targetEventID := latestEventIDForIssue(t, db, issue.ID)
	createdReview, err := bundle.ReviewService.CreateReviewRequest(ctx, application.CreateReviewRequestInput{
		IssueID: issue.ID, TargetIssueVersion: 2, TargetEventID: targetEventID,
		Purposes: []string{"implementation", "security"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 26 {
		fakeClock.Advance(time.Second)
		if _, err := bundle.CommentService.AddComment(ctx, domain.AddCommentInput{
			IssueID: issue.ID, Content: fmt.Sprintf("push comment %d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	detail, err := bundle.IssueDetailService.GetIssueDetail(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LatestAttempt == nil || detail.LatestAttempt.ID != claim.Attempt.ID {
		t.Fatalf("LatestAttempt = %#v, want %q", detail.LatestAttempt, claim.Attempt.ID)
	}
	if detail.OpenReview == nil || detail.OpenReview.ID != createdReview.Request.ID || !reflect.DeepEqual(detail.OpenReview.Purposes, []string{"implementation", "security"}) {
		t.Fatalf("OpenReview = %#v, want %q with purposes", detail.OpenReview, createdReview.Request.ID)
	}
	if detail.OpenReviewState == nil || detail.OpenReviewState.TargetFreshness != domain.ReviewTargetFreshnessStale || detail.OpenReviewState.ReviewClaimable {
		t.Fatalf("OpenReviewState = %#v, want stale non-claimable after comment_added events", detail.OpenReviewState)
	}
	if len(detail.Decisions) != 1 || detail.Decisions[0].ID != dActive.Decision.ID {
		t.Fatalf("Decisions = %#v, want only active decision %q", detail.Decisions, dActive.Decision.ID)
	}
	if detail.LatestDecision == nil || detail.LatestDecision.ID != dActive.Decision.ID {
		t.Fatalf("LatestDecision = %#v, want %q", detail.LatestDecision, dActive.Decision.ID)
	}

	// Issue with only rejected/superseded decisions still surfaces LatestDecision
	// while Decisions is a non-nil empty slice.
	rejectedIssue, err := bundle.IssueService.CreateIssue(ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: "Rejected decision only", Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	fakeClock.Advance(time.Second)
	dRej, err := bundle.DecisionService.RecordDecision(ctx, domain.RecordDecisionInput{
		IssueID: &rejectedIssue.ID, Title: "Rejected option", Summary: "not chosen", Content: "details", Status: domain.DecisionStatusRejected,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 26 {
		fakeClock.Advance(time.Second)
		if _, err := bundle.CommentService.AddComment(ctx, domain.AddCommentInput{
			IssueID: rejectedIssue.ID, Content: fmt.Sprintf("comment %d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	rejDetail, err := bundle.IssueDetailService.GetIssueDetail(ctx, rejectedIssue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rejDetail.Decisions == nil || len(rejDetail.Decisions) != 0 {
		t.Fatalf("rejDetail.Decisions = %#v, want non-nil empty slice", rejDetail.Decisions)
	}
	if rejDetail.LatestDecision == nil || rejDetail.LatestDecision.ID != dRej.Decision.ID {
		t.Fatalf("rejDetail.LatestDecision = %#v, want %q", rejDetail.LatestDecision, dRej.Decision.ID)
	}
	_ = now
}
