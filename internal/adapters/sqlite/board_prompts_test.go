package sqlite

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

func seedPromptTestProject(t *testing.T, db *DB, projectID string, now time.Time) {
	t.Helper()
	ts := formatStorageTime(now.UTC())
	if err := db.Write(context.Background(), func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`, projectID, ts, ts)
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
}

func seedPromptTestIssue(t *testing.T, db *DB, id string, seq int64, issueType domain.Type, status domain.Status, title string, version int64, archivedAt *time.Time, now time.Time) {
	t.Helper()
	ts := formatStorageTime(now.UTC())
	var archived any
	if archivedAt != nil {
		archived = formatStorageTime(archivedAt.UTC())
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issues(
			id, sequence_no, type, title, status, priority, version, created_at, updated_at, archived_at
		) VALUES (?, ?, ?, ?, ?, 'medium', ?, ?, ?, ?)`,
			id, seq, string(issueType), title, string(status), version, ts, ts, archived)
		return err
	}); err != nil {
		t.Fatalf("seed issue %s: %v", id, err)
	}
}

func seedPromptTestEvent(t *testing.T, db *DB, issueID, eventType, payload string, now time.Time) int64 {
	t.Helper()
	ts := formatStorageTime(now.UTC())
	var id int64
	if err := db.Write(context.Background(), func(ctx context.Context, tx Executor) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at) VALUES (?, ?, ?, ?)`,
			issueID, eventType, payload, ts)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatalf("seed event %s: %v", eventType, err)
	}
	return id
}

func seedPromptTestAttempt(t *testing.T, db *DB, id, issueID string, kind domain.AttemptKind, status domain.AttemptStatus, startedAt, leaseExpiresAt time.Time, finishedAt *time.Time) {
	t.Helper()
	var finished, failureReason, interruptionReason any
	if finishedAt != nil {
		finished = formatStorageTime(finishedAt.UTC())
	}
	if status == domain.AttemptStatusFailed {
		failureReason = "tests_failed"
	}
	if status == domain.AttemptStatusInterrupted {
		interruptionReason = "handoff"
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(
			id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start,
			lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at,
			failure_reason_code, interruption_reason_code
		) VALUES (?, ?, ?, ?, 1, 0, X'0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20', ?, ?, ?, ?, ?, ?)`,
			id, issueID, string(kind), string(status),
			formatStorageTime(leaseExpiresAt.UTC()), formatStorageTime(startedAt.UTC()), formatStorageTime(startedAt.UTC()), finished,
			failureReason, interruptionReason)
		return err
	}); err != nil {
		t.Fatalf("seed attempt %s: %v", id, err)
	}
}

func seedPromptTestCheckpoint(t *testing.T, db *DB, noteID, attemptID string, now time.Time) {
	t.Helper()
	if err := db.Write(context.Background(), func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO attempt_notes(id, attempt_id, kind, content, next_steps_json, important, created_at)
			VALUES (?, ?, 'checkpoint', 'private checkpoint body', '[]', 1, ?)`,
			noteID, attemptID, formatStorageTime(now.UTC()))
		return err
	}); err != nil {
		t.Fatalf("seed checkpoint %s: %v", noteID, err)
	}
}

func createPromptTestReview(t *testing.T, reviews *ReviewRepository, reqID, targetID, issueID string, version, eventID int64, now time.Time) domain.ReviewRequest {
	t.Helper()
	res, err := reviews.CreateReviewRequest(context.Background(), ports.CreateReviewRequestCommand{
		RequestID:          reqID,
		TargetID:           targetID,
		IssueID:            issueID,
		TargetIssueVersion: version,
		TargetEventID:      eventID,
		Purposes:           []string{"implementation"},
		OccurredAt:         now.UTC(),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest(%s): %v", reqID, err)
	}
	return res.Request
}

func makeTestULID(n int) string {
	return fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ69G%04d", n)
}

func TestBoardPromptsProjectIdentityAndMissingProjectError(t *testing.T) {
	const defaultProjectID = "01ARZ3NDEKTSV4RRFFQ69G5FP0"
	ctx := context.Background()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	db, _ := openMigratedInternalTestDB(t)
	repo, err := NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	issueID := makeTestULID(2)
	seedPromptTestIssue(t, db, issueID, 1, domain.TypeTask, domain.StatusReady, "Task", 1, nil, now)

	// 1. Default seeded project ID is returned on both board and issue detail.
	board, err := repo.LoadBoardSnapshot(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if board.ProjectID != defaultProjectID {
		t.Fatalf("board.ProjectID = %q, want %q", board.ProjectID, defaultProjectID)
	}
	detail, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
		Identifier: domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: issueID},
		Now:        now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if detail.ProjectID != defaultProjectID {
		t.Fatalf("detail.ProjectID = %q, want %q", detail.ProjectID, defaultProjectID)
	}

	// 2. Uninitialized projects table returns empty ProjectID without fabricating one.
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM projects`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	emptyBoard, err := repo.LoadBoardSnapshot(ctx, now)
	if err != nil || emptyBoard.ProjectID != "" {
		t.Fatalf("LoadBoardSnapshot without project = (%q, %v), want (\"\", nil)", emptyBoard.ProjectID, err)
	}
	emptyDetail, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
		Identifier: domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: issueID},
		Now:        now,
	})
	if err != nil || emptyDetail.ProjectID != "" {
		t.Fatalf("LoadIssueDetailSnapshot without project = (%q, %v), want (\"\", nil)", emptyDetail.ProjectID, err)
	}

	// 3. Corrupt multiple project rows still propagate CodeStorageCorrupt.
	seedPromptTestProject(t, db, makeTestULID(1), now)
	seedPromptTestProject(t, db, makeTestULID(9), now)
	if _, err := repo.LoadBoardSnapshot(ctx, now); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("LoadBoardSnapshot with duplicate projects = %v, want STORAGE_CORRUPT", err)
	}
	if _, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
		Identifier: domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: issueID},
		Now:        now,
	}); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("LoadIssueDetailSnapshot with duplicate projects = %v, want STORAGE_CORRUPT", err)
	}
}

func TestBoardPromptsReviewFreshnessAndClaimabilityMatrix(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	db, _ := openMigratedInternalTestDB(t)
	reviews, err := NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Fresh open review on claimable review issue (with a newer event on another issue).
	freshIssue := makeTestULID(10)
	seedPromptTestIssue(t, db, freshIssue, 1, domain.TypeTask, domain.StatusReview, "Fresh review", 1, nil, now)
	freshEvent := seedPromptTestEvent(t, db, freshIssue, "issue_updated", `{"fields":["status"]}`, now)
	freshReq := createPromptTestReview(t, reviews, makeTestULID(11), makeTestULID(12), freshIssue, 1, freshEvent, now)

	// 2. Stale at EQUAL version (disqualifying event after target_event_id without bumping issues.version).
	staleEqualVerIssue := makeTestULID(20)
	seedPromptTestIssue(t, db, staleEqualVerIssue, 2, domain.TypeTask, domain.StatusReview, "Stale equal version", 1, nil, now)
	staleEvent := seedPromptTestEvent(t, db, staleEqualVerIssue, "issue_updated", `{"fields":["status"]}`, now)
	staleReq := createPromptTestReview(t, reviews, makeTestULID(21), makeTestULID(22), staleEqualVerIssue, 1, staleEvent, now)
	_ = seedPromptTestEvent(t, db, staleEqualVerIssue, "issue_updated", `{"fields":["description"]}`, now.Add(time.Second))

	// 3. Priority-only update bumps version but stays fresh and claimable.
	prioIssue := makeTestULID(30)
	seedPromptTestIssue(t, db, prioIssue, 3, domain.TypeBug, domain.StatusReview, "Priority bump", 1, nil, now)
	prioEvent := seedPromptTestEvent(t, db, prioIssue, "issue_updated", `{"fields":["status"]}`, now)
	prioReq := createPromptTestReview(t, reviews, makeTestULID(31), makeTestULID(32), prioIssue, 1, prioEvent, now)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET priority = 'high', version = 2 WHERE id = ?`, prioIssue); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at) VALUES (?, 'issue_updated', '{"changed_fields":["priority"]}', ?)`, prioIssue, formatStorageTime(now.Add(2*time.Second)))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Replaced request: only successor is open and surfaced.
	replacedIssue := makeTestULID(40)
	seedPromptTestIssue(t, db, replacedIssue, 4, domain.TypeTask, domain.StatusReview, "Replaced review", 1, nil, now)
	replacedEvent1 := seedPromptTestEvent(t, db, replacedIssue, "issue_updated", `{"fields":["status"]}`, now)
	oldReq := createPromptTestReview(t, reviews, makeTestULID(41), makeTestULID(42), replacedIssue, 1, replacedEvent1, now)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET version = 2 WHERE id = ?`, replacedIssue)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	replacedEvent2 := seedPromptTestEvent(t, db, replacedIssue, "issue_updated", `{"fields":["title"]}`, now.Add(3*time.Second))
	replacedRes, err := reviews.ReplaceReviewRequest(ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID:       oldReq.ID,
		PredecessorExpectedVersion: oldReq.Version,
		SuccessorID:                makeTestULID(43),
		SuccessorTargetID:          makeTestULID(44),
		TargetIssueVersion:         2,
		TargetEventID:              replacedEvent2,
		Purposes:                   []string{"implementation"},
		OccurredAt:                 now.Add(4 * time.Second),
	})
	if err != nil {
		t.Fatalf("ReplaceReviewRequest: %v", err)
	}

	// 5. Claimed request excluded from board and detail prompt_context.review.
	claimedIssue := makeTestULID(50)
	seedPromptTestIssue(t, db, claimedIssue, 5, domain.TypeTask, domain.StatusReview, "Claimed review", 1, nil, now)
	claimedEvent := seedPromptTestEvent(t, db, claimedIssue, "issue_updated", `{"fields":["status"]}`, now)
	claimedReq := createPromptTestReview(t, reviews, makeTestULID(51), makeTestULID(52), claimedIssue, 1, claimedEvent, now)
	reviewAttemptID := makeTestULID(53)
	seedPromptTestAttempt(t, db, reviewAttemptID, claimedIssue, domain.AttemptKindReview, domain.AttemptStatusActive, now, now.Add(10*time.Minute), nil)
	if _, err := reviews.ClaimReviewRequest(ctx, ports.ReviewMutationCommand{
		RequestID:       claimedReq.ID,
		ExpectedVersion: claimedReq.Version,
		ActiveAttemptID: &reviewAttemptID,
		OccurredAt:      now.Add(time.Second),
	}); err != nil {
		t.Fatalf("ClaimReviewRequest: %v", err)
	}

	// 6. Closed issue with open review request: fresh, review_claimable=false.
	closedIssue := makeTestULID(60)
	seedPromptTestIssue(t, db, closedIssue, 6, domain.TypeTask, domain.StatusDone, "Closed review", 1, nil, now)
	closedEvent := seedPromptTestEvent(t, db, closedIssue, "issue_updated", `{"fields":["status"]}`, now)
	closedReq := createPromptTestReview(t, reviews, makeTestULID(61), makeTestULID(62), closedIssue, 1, closedEvent, now)

	// 7. Archived issue excluded from board; detail has is_claimable=false, review=nil, resume=nil.
	archivedIssue := makeTestULID(70)
	archivedAt := now.Add(time.Minute)
	seedPromptTestIssue(t, db, archivedIssue, 7, domain.TypeTask, domain.StatusReview, "Archived review", 1, nil, now)
	archivedEvent := seedPromptTestEvent(t, db, archivedIssue, "issue_updated", `{"fields":["status"]}`, now)
	archivedReq := createPromptTestReview(t, reviews, makeTestULID(71), makeTestULID(72), archivedIssue, 1, archivedEvent, now)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET archived_at = ? WHERE id = ?`, formatStorageTime(archivedAt), archivedIssue)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 8. Missing request on claimable review issue.
	missingReqIssue := makeTestULID(80)
	seedPromptTestIssue(t, db, missingReqIssue, 8, domain.TypeTask, domain.StatusReview, "No review request", 1, nil, now)

	// 9. Active lease on review issue with open fresh request -> not claimable.
	leasedReviewIssue := makeTestULID(90)
	seedPromptTestIssue(t, db, leasedReviewIssue, 9, domain.TypeTask, domain.StatusReview, "Leased review", 1, nil, now)
	leasedEvent := seedPromptTestEvent(t, db, leasedReviewIssue, "issue_updated", `{"fields":["status"]}`, now)
	leasedReq := createPromptTestReview(t, reviews, makeTestULID(91), makeTestULID(92), leasedReviewIssue, 1, leasedEvent, now)
	seedPromptTestAttempt(t, db, makeTestULID(93), leasedReviewIssue, domain.AttemptKindReview, domain.AttemptStatusActive, now, now.Add(10*time.Minute), nil)

	// 10. Blocked review issue (unresolved blocks relation).
	blockerIssue := makeTestULID(100)
	blockedReviewIssue := makeTestULID(101)
	seedPromptTestIssue(t, db, blockerIssue, 10, domain.TypeTask, domain.StatusOpen, "Blocker", 1, nil, now)
	seedPromptTestIssue(t, db, blockedReviewIssue, 11, domain.TypeTask, domain.StatusReview, "Blocked review", 1, nil, now)
	blockedEvent := seedPromptTestEvent(t, db, blockedReviewIssue, "issue_updated", `{"fields":["status"]}`, now)
	blockedReq := createPromptTestReview(t, reviews, makeTestULID(102), makeTestULID(103), blockedReviewIssue, 1, blockedEvent, now)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_at) VALUES (?, ?, ?, 'blocks', ?)`,
			makeTestULID(104), blockerIssue, blockedReviewIssue, formatStorageTime(now))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Emit unrelated newer event on another issue to verify target_event_id stays frozen.
	_ = seedPromptTestEvent(t, db, blockerIssue, "issue_updated", `{"fields":["title"]}`, now.Add(5*time.Second))

	// Check board snapshot + parity with ListReviewRequests(claimable=true).
	board, err := repo.LoadBoardSnapshot(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	wantStates := map[string]domain.BoardReviewState{
		freshReq.ID:                {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true},
		staleReq.ID:                {TargetFreshness: domain.ReviewTargetFreshnessStale, ReviewClaimable: false},
		prioReq.ID:                 {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true},
		replacedRes.Successor.ID:   {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: true},
		closedReq.ID:               {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: false},
		leasedReq.ID:               {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: false},
		blockedReq.ID:              {TargetFreshness: domain.ReviewTargetFreshnessFresh, ReviewClaimable: false},
	}
	if len(board.ReviewRequests) != len(wantStates) {
		t.Fatalf("len(board.ReviewRequests) = %d, want %d (got %+v)", len(board.ReviewRequests), len(wantStates), board.ReviewRequests)
	}
	for _, r := range board.ReviewRequests {
		want, ok := wantStates[r.ID]
		if !ok {
			t.Fatalf("unexpected review request on board: %s (issue %s)", r.ID, r.IssueID)
		}
		got := board.ReviewStates[r.ID]
		if got != want {
			t.Fatalf("board ReviewStates[%s] = %+v, want %+v", r.ID, got, want)
		}
		if r.ID == freshReq.ID && r.TargetEventID != freshEvent {
			t.Fatalf("fresh request TargetEventID = %d, want frozen %d", r.TargetEventID, freshEvent)
		}
		if r.ID == oldReq.ID || r.ID == claimedReq.ID || r.ID == archivedReq.ID {
			t.Fatalf("request %s should not be on board", r.ID)
		}
	}

	// Verify parity with authoritative ListReviewRequests staleness.
	listAll, err := reviews.ListReviewRequests(ctx, ports.ListReviewRequestsQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range listAll.Items {
		if state, ok := board.ReviewStates[r.ID]; ok {
			wantFreshness := domain.ReviewTargetFreshnessFresh
			if listAll.StaleTargets[r.ID] {
				wantFreshness = domain.ReviewTargetFreshnessStale
			}
			if state.TargetFreshness != wantFreshness {
				t.Fatalf("freshness mismatch for %s: board=%s list=%s", r.ID, state.TargetFreshness, wantFreshness)
			}
		}
	}

	// Check issue detail prompt contexts.
	loadDetail := func(id string) domain.IssueDetail {
		t.Helper()
		d, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
			Identifier: domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: id},
			Now:        now,
		})
		if err != nil {
			t.Fatalf("LoadIssueDetailSnapshot(%s): %v", id, err)
		}
		return d
	}

	dFresh := loadDetail(freshIssue)
	if !dFresh.PromptContext.IsClaimable || dFresh.PromptContext.IsBlocked || dFresh.PromptContext.Review == nil ||
		dFresh.PromptContext.Review.Request.ID != freshReq.ID || dFresh.PromptContext.Review.Request.TargetEventID != freshEvent ||
		dFresh.PromptContext.Review.TargetFreshness != domain.ReviewTargetFreshnessFresh || !dFresh.PromptContext.Review.ReviewClaimable {
		t.Fatalf("fresh detail prompt_context = %+v", dFresh.PromptContext)
	}
	dStale := loadDetail(staleEqualVerIssue)
	if dStale.PromptContext.Review == nil || dStale.PromptContext.Review.TargetFreshness != domain.ReviewTargetFreshnessStale || dStale.PromptContext.Review.ReviewClaimable {
		t.Fatalf("stale detail prompt_context = %+v", dStale.PromptContext)
	}
	dClaimed := loadDetail(claimedIssue)
	if dClaimed.PromptContext.IsClaimable || dClaimed.PromptContext.Review != nil {
		t.Fatalf("claimed detail prompt_context = %+v, want not claimable and nil review", dClaimed.PromptContext)
	}
	dArchived := loadDetail(archivedIssue)
	if dArchived.PromptContext.IsClaimable || dArchived.PromptContext.Review != nil || dArchived.PromptContext.ResumeAttemptID != nil {
		t.Fatalf("archived detail prompt_context = %+v", dArchived.PromptContext)
	}
	dMissing := loadDetail(missingReqIssue)
	if !dMissing.PromptContext.IsClaimable || dMissing.PromptContext.Review != nil {
		t.Fatalf("missing request detail prompt_context = %+v", dMissing.PromptContext)
	}
	dLeased := loadDetail(leasedReviewIssue)
	if dLeased.PromptContext.IsClaimable || dLeased.PromptContext.Review == nil || dLeased.PromptContext.Review.ReviewClaimable {
		t.Fatalf("leased detail prompt_context = %+v", dLeased.PromptContext)
	}
	dBlocked := loadDetail(blockedReviewIssue)
	if !dBlocked.PromptContext.IsBlocked || dBlocked.PromptContext.IsClaimable || dBlocked.PromptContext.Review == nil || dBlocked.PromptContext.Review.ReviewClaimable {
		t.Fatalf("blocked detail prompt_context = %+v", dBlocked.PromptContext)
	}
}

func TestBoardPromptsTruncatedHistoryAndResumeEligibility(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	db, _ := openMigratedInternalTestDB(t)
	reviews, err := NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := NewBoardSnapshotRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	// Truncated history: review request pushed beyond first 20 activity items.
	truncReviewIssue := makeTestULID(200)
	seedPromptTestIssue(t, db, truncReviewIssue, 1, domain.TypeTask, domain.StatusReview, "Truncated review", 1, nil, now)
	ev := seedPromptTestEvent(t, db, truncReviewIssue, "issue_updated", `{"fields":["status"]}`, now)
	req := createPromptTestReview(t, reviews, makeTestULID(201), makeTestULID(202), truncReviewIssue, 1, ev, now)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		for i := 0; i < 25; i++ {
			ts := formatStorageTime(now.Add(time.Duration(i+1) * time.Second))
			if _, err := tx.ExecContext(ctx, `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, ?, ?)`,
				makeTestULID(210+i), truncReviewIssue, fmt.Sprintf("comment %d", i), ts); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dTrunc, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
		Identifier: domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: truncReviewIssue},
		Now:        now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if dTrunc.OpenReview == nil || dTrunc.OpenReview.ID != req.ID {
		t.Fatalf("expected authoritative OpenReview %s despite truncated activity, got %+v", req.ID, dTrunc.OpenReview)
	}
	if dTrunc.OpenReviewState == nil || dTrunc.OpenReviewState.TargetFreshness != domain.ReviewTargetFreshnessFresh || !dTrunc.OpenReviewState.ReviewClaimable {
		t.Fatalf("expected fresh claimable OpenReviewState, got %+v", dTrunc.OpenReviewState)
	}
	if dTrunc.PromptContext.Review == nil || dTrunc.PromptContext.Review.Request.ID != req.ID || !dTrunc.PromptContext.Review.ReviewClaimable {
		t.Fatalf("expected prompt_context.review to find open request %s despite truncated activity, got %+v", req.ID, dTrunc.PromptContext.Review)
	}

	// Resume case 1: matching checkpoint on latest interrupted work attempt, even pushed past 20 activity items.
	resumeOK := makeTestULID(300)
	resumeAttempt := makeTestULID(301)
	seedPromptTestIssue(t, db, resumeOK, 2, domain.TypeTask, domain.StatusReady, "Resumable", 1, nil, now)
	fin1 := now.Add(time.Minute)
	seedPromptTestAttempt(t, db, resumeAttempt, resumeOK, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now, now.Add(10*time.Minute), &fin1)
	seedPromptTestCheckpoint(t, db, makeTestULID(302), resumeAttempt, fin1)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		for i := 0; i < 25; i++ {
			ts := formatStorageTime(now.Add(time.Duration(i+120) * time.Second))
			if _, err := tx.ExecContext(ctx, `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, ?, ?)`,
				makeTestULID(310+i), resumeOK, fmt.Sprintf("comment %d", i), ts); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Resume case 2: interrupted work attempt WITHOUT checkpoint.
	resumeNoCP := makeTestULID(400)
	seedPromptTestIssue(t, db, resumeNoCP, 3, domain.TypeTask, domain.StatusReady, "No checkpoint", 1, nil, now)
	seedPromptTestAttempt(t, db, makeTestULID(401), resumeNoCP, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now, now.Add(10*time.Minute), &fin1)

	// Resume case 3: checkpoint belongs only to an OLDER interrupted attempt; newer interrupted attempt has none.
	resumeOlderCP := makeTestULID(410)
	seedPromptTestIssue(t, db, resumeOlderCP, 4, domain.TypeTask, domain.StatusReady, "Older checkpoint", 1, nil, now)
	fin2 := now.Add(2 * time.Minute)
	olderAttempt := makeTestULID(411)
	seedPromptTestAttempt(t, db, olderAttempt, resumeOlderCP, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now, now.Add(10*time.Minute), &fin1)
	seedPromptTestCheckpoint(t, db, makeTestULID(412), olderAttempt, fin1)
	seedPromptTestAttempt(t, db, makeTestULID(413), resumeOlderCP, domain.AttemptKindWork, domain.AttemptStatusInterrupted, fin1, now.Add(10*time.Minute), &fin2)

	// Resume case 4: superseding newer attempt (failed, completed, cancelled, expired, un-swept expired active, review).
	supersedeCases := []struct {
		name      string
		seq       int64
		kind      domain.AttemptKind
		status    domain.AttemptStatus
		expiresAt time.Time
		fin       *time.Time
	}{
		{"failed", 5, domain.AttemptKindWork, domain.AttemptStatusFailed, now.Add(10 * time.Minute), &fin2},
		{"completed", 6, domain.AttemptKindWork, domain.AttemptStatusCompleted, now.Add(10 * time.Minute), &fin2},
		{"cancelled", 7, domain.AttemptKindWork, domain.AttemptStatusCancelled, now.Add(10 * time.Minute), &fin2},
		{"expired", 8, domain.AttemptKindWork, domain.AttemptStatusExpired, now.Add(10 * time.Minute), &fin2},
		{"unswept_expired", 9, domain.AttemptKindWork, domain.AttemptStatusActive, now.Add(2 * time.Minute), nil},
		{"review_interrupted", 10, domain.AttemptKindReview, domain.AttemptStatusInterrupted, now.Add(10 * time.Minute), &fin2},
	}
	checkNow := now.Add(5 * time.Minute)
	for idx, tc := range supersedeCases {
		id := makeTestULID(500 + idx*10)
		seedPromptTestIssue(t, db, id, tc.seq, domain.TypeTask, domain.StatusReady, tc.name, 1, nil, now)
		prev := makeTestULID(501 + idx*10)
		seedPromptTestAttempt(t, db, prev, id, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now, now.Add(10*time.Minute), &fin1)
		seedPromptTestCheckpoint(t, db, makeTestULID(502+idx*10), prev, fin1)
		newer := makeTestULID(503 + idx*10)
		seedPromptTestAttempt(t, db, newer, id, tc.kind, tc.status, fin1, tc.expiresAt, tc.fin)
		if tc.kind == domain.AttemptKindReview {
			seedPromptTestCheckpoint(t, db, makeTestULID(504+idx*10), newer, fin2)
		}
		d, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
			Identifier: domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: id},
			Now:        checkNow,
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if d.PromptContext.ResumeAttemptID != nil {
			t.Fatalf("%s: ResumeAttemptID = %q, want nil", tc.name, *d.PromptContext.ResumeAttemptID)
		}
	}

	// Resume case 5: blocked Ready issue with interrupted checkpoint.
	blockedReady := makeTestULID(600)
	blocker := makeTestULID(601)
	seedPromptTestIssue(t, db, blocker, 11, domain.TypeTask, domain.StatusOpen, "Blocker", 1, nil, now)
	seedPromptTestIssue(t, db, blockedReady, 12, domain.TypeTask, domain.StatusReady, "Blocked ready", 1, nil, now)
	seedPromptTestAttempt(t, db, makeTestULID(602), blockedReady, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now, now.Add(10*time.Minute), &fin1)
	seedPromptTestCheckpoint(t, db, makeTestULID(603), makeTestULID(602), fin1)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_at) VALUES (?, ?, ?, 'blocks', ?)`,
			makeTestULID(604), blocker, blockedReady, formatStorageTime(now))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Resume case 6: active lease on ready issue with interrupted checkpoint.
	leasedReady := makeTestULID(610)
	seedPromptTestIssue(t, db, leasedReady, 13, domain.TypeTask, domain.StatusReady, "Leased ready", 1, nil, now)
	seedPromptTestAttempt(t, db, makeTestULID(611), leasedReady, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now, now.Add(10*time.Minute), &fin1)
	seedPromptTestCheckpoint(t, db, makeTestULID(612), makeTestULID(611), fin1)
	seedPromptTestAttempt(t, db, makeTestULID(613), leasedReady, domain.AttemptKindWork, domain.AttemptStatusActive, fin1, now.Add(15*time.Minute), nil)

	for _, tc := range []struct {
		id     string
		wantID *string
		wantB  bool
		wantC  bool
	}{
		{resumeOK, &resumeAttempt, false, true},
		{resumeNoCP, nil, false, true},
		{resumeOlderCP, nil, false, true},
		{blockedReady, nil, true, false},
		{leasedReady, nil, false, false},
	} {
		d, err := repo.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
			Identifier: domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: tc.id},
			Now:        checkNow,
		})
		if err != nil {
			t.Fatal(err)
		}
		if d.PromptContext.IsBlocked != tc.wantB || d.PromptContext.IsClaimable != tc.wantC {
			t.Fatalf("issue %s: blocked=%v claimable=%v, want blocked=%v claimable=%v", tc.id, d.PromptContext.IsBlocked, d.PromptContext.IsClaimable, tc.wantB, tc.wantC)
		}
		got := ""
		if d.PromptContext.ResumeAttemptID != nil {
			got = *d.PromptContext.ResumeAttemptID
		}
		want := ""
		if tc.wantID != nil {
			want = *tc.wantID
		}
		if got != want {
			t.Fatalf("issue %s: ResumeAttemptID = %q, want %q", tc.id, got, want)
		}
	}
}

func TestEvaluateBoardReviewRequestsBoundedQueryCount(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	db, _ := openMigratedInternalTestDB(t)
	reviews, err := NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	var all []domain.ReviewRequest
	for i := 0; i < 25; i++ {
		issueID := makeTestULID(100 + i*3)
		seedPromptTestIssue(t, db, issueID, int64(i+1), domain.TypeTask, domain.StatusReview, fmt.Sprintf("Review %d", i), 1, nil, now)
		ev := seedPromptTestEvent(t, db, issueID, "issue_updated", `{"fields":["status"]}`, now)
		req := createPromptTestReview(t, reviews, makeTestULID(101+i*3), makeTestULID(102+i*3), issueID, 1, ev, now)
		all = append(all, req)
	}

	for _, count := range []int{1, 25} {
		var queryCount int
		if err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
			rec := &recordingReviewQueryer{inner: query}
			states, err := evaluateBoardReviewRequests(ctx, rec, all[:count], now)
			if err != nil {
				return err
			}
			if len(states) != count {
				t.Fatalf("len(states) = %d, want %d", len(states), count)
			}
			queryCount = len(rec.queries)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if queryCount != 2 {
			t.Fatalf("evaluateBoardReviewRequests(%d) ran %d queries, want 2 constant batched queries", count, queryCount)
		}
	}
}

func TestLoadBoardEntryPointPromptsSnapshotAndBoundedQueries(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	db, _ := openMigratedInternalTestDB(t)
	reviews, err := NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Plain claimable ready task.
	plainID := makeTestULID(500)
	seedPromptTestIssue(t, db, plainID, 1, domain.TypeTask, domain.StatusReady, "Plain", 1, nil, now)

	// 2. Resumable ready task (interrupted work attempt with checkpoint).
	resumableID := makeTestULID(501)
	resumableAttemptID := makeTestULID(502)
	seedPromptTestIssue(t, db, resumableID, 2, domain.TypeTask, domain.StatusReady, "Resumable", 1, nil, now)
	fin := now.Add(-time.Minute)
	seedPromptTestAttempt(t, db, resumableAttemptID, resumableID, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now.Add(-10*time.Minute), now.Add(10*time.Minute), &fin)
	seedPromptTestCheckpoint(t, db, makeTestULID(503), resumableAttemptID, fin)

	// 3. Ready task whose newer un-swept expired active attempt masks an older interrupted attempt.
	maskedID := makeTestULID(504)
	olderInterruptedID := makeTestULID(505)
	expiredActiveID := makeTestULID(506)
	seedPromptTestIssue(t, db, maskedID, 3, domain.TypeTask, domain.StatusReady, "Masked", 1, nil, now)
	olderFin := now.Add(-5 * time.Minute)
	seedPromptTestAttempt(t, db, olderInterruptedID, maskedID, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now.Add(-15*time.Minute), now.Add(5*time.Minute), &olderFin)
	seedPromptTestCheckpoint(t, db, makeTestULID(507), olderInterruptedID, olderFin)
	seedPromptTestAttempt(t, db, expiredActiveID, maskedID, domain.AttemptKindWork, domain.AttemptStatusActive, now.Add(-4*time.Minute), now.Add(-time.Minute), nil)

	// 4. Interrupted work attempt with only a progress note (no checkpoint) is not resumable.
	noCheckpointID := makeTestULID(508)
	noCheckpointAttemptID := makeTestULID(509)
	seedPromptTestIssue(t, db, noCheckpointID, 4, domain.TypeTask, domain.StatusReady, "No checkpoint", 1, nil, now)
	seedPromptTestAttempt(t, db, noCheckpointAttemptID, noCheckpointID, domain.AttemptKindWork, domain.AttemptStatusInterrupted, now.Add(-10*time.Minute), now.Add(10*time.Minute), &fin)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO attempt_notes(id, attempt_id, kind, content, important, created_at)
			VALUES (?, ?, 'progress', 'SECRET_PROGRESS_BODY', 0, ?)`, makeTestULID(510), noCheckpointAttemptID, formatStorageTime(fin))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 5. Review task with fresh open review.
	freshReviewIssueID := makeTestULID(511)
	seedPromptTestIssue(t, db, freshReviewIssueID, 5, domain.TypeTask, domain.StatusReview, "Fresh Review", 1, nil, now)
	freshEvent := seedPromptTestEvent(t, db, freshReviewIssueID, "issue_updated", `{"fields":["status"]}`, now)
	freshReq := createPromptTestReview(t, reviews, makeTestULID(512), makeTestULID(513), freshReviewIssueID, 1, freshEvent, now)

	// 6. Review task with stale open review.
	staleReviewIssueID := makeTestULID(514)
	seedPromptTestIssue(t, db, staleReviewIssueID, 6, domain.TypeTask, domain.StatusReview, "Stale Review", 1, nil, now)
	staleEvent := seedPromptTestEvent(t, db, staleReviewIssueID, "issue_updated", `{"fields":["status"]}`, now)
	staleReq := createPromptTestReview(t, reviews, makeTestULID(515), makeTestULID(516), staleReviewIssueID, 1, staleEvent, now)
	seedPromptTestEvent(t, db, staleReviewIssueID, "issue_updated", `{"fields":["title"]}`, now.Add(time.Second))

	order := []string{staleReviewIssueID, resumableID, plainID, maskedID, noCheckpointID, freshReviewIssueID}
	var prompts []domain.BoardEntryPointPrompt
	if err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		var err error
		prompts, err = loadBoardEntryPointPromptsSnapshot(ctx, query, order, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != len(order) {
		t.Fatalf("len(prompts) = %d, want %d", len(prompts), len(order))
	}
	for i, wantID := range order {
		if prompts[i].IssueID != wantID {
			t.Fatalf("prompts[%d].IssueID = %q, want %q", i, prompts[i].IssueID, wantID)
		}
	}
	if prompts[0].Review == nil || prompts[0].Review.Request.ID != staleReq.ID || prompts[0].Review.TargetFreshness != domain.ReviewTargetFreshnessStale || prompts[0].Review.ReviewClaimable {
		t.Fatalf("stale review entry point = %#v", prompts[0])
	}
	if !prompts[1].IsClaimable || prompts[1].ResumeAttemptID == nil || *prompts[1].ResumeAttemptID != resumableAttemptID {
		t.Fatalf("resumable entry point = %#v, want resume %q", prompts[1], resumableAttemptID)
	}
	if !prompts[2].IsClaimable || prompts[2].ResumeAttemptID != nil || prompts[2].Review != nil {
		t.Fatalf("plain entry point = %#v", prompts[2])
	}
	if prompts[3].ResumeAttemptID != nil {
		t.Fatalf("masked entry point unexpectedly resumable: %#v", prompts[3])
	}
	if prompts[4].ResumeAttemptID != nil {
		t.Fatalf("progress-only entry point unexpectedly resumable: %#v", prompts[4])
	}
	if prompts[5].Review == nil || prompts[5].Review.Request.ID != freshReq.ID || prompts[5].Review.TargetFreshness != domain.ReviewTargetFreshnessFresh || !prompts[5].Review.ReviewClaimable {
		t.Fatalf("fresh review entry point = %#v", prompts[5])
	}

	// Verify constant query count across 1 vs 6 entry points (no N+1).
	var q1, q6 int
	if err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		rec1 := &recordingReviewQueryer{inner: query}
		if _, err := loadBoardEntryPointPromptsSnapshot(ctx, rec1, order[:2], now); err != nil {
			return err
		}
		q1 = len(rec1.queries)
		rec6 := &recordingReviewQueryer{inner: query}
		if _, err := loadBoardEntryPointPromptsSnapshot(ctx, rec6, order, now); err != nil {
			return err
		}
		q6 = len(rec6.queries)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if q1 != q6 || q6 > 6 {
		t.Fatalf("loadBoardEntryPointPromptsSnapshot query count scaled: q(2)=%d q(6)=%d", q1, q6)
	}
}

func TestEnrichActiveAttemptCheckpointProgressBoundedQueryCount(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 2, 13, 0, 0, 0, time.UTC)
	db, _ := openMigratedInternalTestDB(t)

	attempts := make([]domain.ActiveAttemptSummary, 0, 15)
	for i := 0; i < 15; i++ {
		issueID := makeTestULID(700 + i*3)
		attemptID := makeTestULID(701 + i*3)
		seedPromptTestIssue(t, db, issueID, int64(i+1), domain.TypeTask, domain.StatusReady, fmt.Sprintf("Task %d", i), 1, nil, now)
		seedPromptTestAttempt(t, db, attemptID, issueID, domain.AttemptKindWork, domain.AttemptStatusActive, now, now.Add(time.Hour), nil)
		seedPromptTestCheckpoint(t, db, makeTestULID(702+i*3), attemptID, now.Add(time.Duration(i)*time.Second))
		attempts = append(attempts, domain.ActiveAttemptSummary{AttemptID: attemptID, IssueID: issueID})
	}

	var q1, q15 int
	if err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		one := append([]domain.ActiveAttemptSummary(nil), attempts[:1]...)
		rec1 := &recordingReviewQueryer{inner: query}
		if err := enrichActiveAttemptCheckpointProgress(ctx, rec1, one); err != nil {
			return err
		}
		q1 = len(rec1.queries)

		all := append([]domain.ActiveAttemptSummary(nil), attempts...)
		rec15 := &recordingReviewQueryer{inner: query}
		if err := enrichActiveAttemptCheckpointProgress(ctx, rec15, all); err != nil {
			return err
		}
		q15 = len(rec15.queries)
		if all[14].CheckpointCount != 1 || all[14].LastCheckpointAt == nil || !all[14].LastCheckpointAt.Equal(now.Add(14*time.Second)) {
			t.Fatalf("unexpected progress on attempt 14: %#v", all[14])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if q1 != 1 || q15 != 1 {
		t.Fatalf("enrichActiveAttemptCheckpointProgress queries: q(1)=%d q(15)=%d, want 1", q1, q15)
	}
}
