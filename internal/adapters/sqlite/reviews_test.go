package sqlite_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/ports"
)

func TestReviewListKeysetKeepsTimestampTiesAndAcceptsLegacyOffsets(t *testing.T) {
	fixture := newReviewFixture(t, "review-keyset")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "review pagination")
	created := sqlite.FormatStorageTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET version=6 WHERE id=?`, issueID); err != nil {
			return err
		}
		for i := 1; i <= 6; i++ {
			targetID, requestID := fmt.Sprintf("%026d", i+10), fmt.Sprintf("%026d", i+20)
			if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
				VALUES (?, ?, ?, 0, '[]', '["implementation"]', 1, ?)`, targetID, issueID, i, created); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
				VALUES (?, ?, ?, ?, 0, '[]', '["implementation"]', 'approved', 1, ?, ?)`, requestID, targetID, issueID, i, created, created); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	issues, err := sqlite.NewIssueRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewReviewService(fixture.repository, issues,
		clock.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), fixture.generator)
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2})
	if err != nil || first.NextCursor == nil || len(first.Items) != 2 ||
		first.Items[0].Request.ID != fmt.Sprintf("%026d", 26) || first.Items[1].Request.ID != fmt.Sprintf("%026d", 25) {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	legacy := "2"
	oldPage, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2, Cursor: &legacy})
	if err != nil || len(oldPage.Items) != 2 || oldPage.Items[0].Request.ID != fmt.Sprintf("%026d", 24) {
		t.Fatalf("legacy offset page: %+v, %v", oldPage, err)
	}
	second, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2, Cursor: first.NextCursor})
	if err != nil || len(second.Items) != 2 || second.Items[0].Request.ID != oldPage.Items[0].Request.ID {
		t.Fatalf("keyset page: %+v, %v", second, err)
	}
	// A new head row must not shift an already-issued keyset cursor.
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		targetID, requestID := fmt.Sprintf("%026d", 100), fmt.Sprintf("%026d", 101)
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
			VALUES (?, ?, 7, 0, '[]', '["implementation"]', 1, ?)`, targetID, issueID, created); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at)
			VALUES (?, ?, ?, 7, 0, '[]', '["implementation"]', 'open', 1, ?, NULL)`, requestID, targetID, issueID, created)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	again, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2, Cursor: first.NextCursor})
	if err != nil || len(again.Items) != 2 || again.Items[0].Request.ID != second.Items[0].Request.ID {
		t.Fatalf("keyset shifted after insertion: %+v, %v", again, err)
	}
	open := "open"
	claimable := true
	filtered, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2, Status: &open, Claimable: &claimable})
	if err != nil || len(filtered.Items) != 0 || filtered.HasMore {
		t.Fatalf("stale open request was claimable: %+v, %v", filtered, err)
	}
	claimable = false
	filtered, err = service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2, Status: &open, Claimable: &claimable})
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].Request.ID != fmt.Sprintf("%026d", 101) {
		t.Fatalf("status/claimability filter: %+v, %v", filtered, err)
	}
	for _, invalid := range []string{"k1:", "k1:e30", "k1:%%%%", "-1", "not-a-cursor"} {
		if _, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2, Cursor: &invalid}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
			t.Fatalf("cursor %q error = %v", invalid, err)
		}
	}
	for _, payload := range []string{
		`{"t":"2026-01-01T00:00:00.000000000Z","i":"00000000000000000000000026"}`,
		`{"t":"2026-01-01T00:00:00.000000000Z","i":"00000000000000000000000026","o":2,"unexpected":1}`,
		fmt.Sprintf(`{"t":"2026-01-01T00:00:00.000000000Z","i":"00000000000000000000000026","o":%d}`, int(^uint(0)>>1)),
		fmt.Sprintf(`{"t":"2026-01-01T00:00:00.000000000Z","i":"00000000000000000000000026","o":%d}`, int(^uint(0)>>1)-2),
	} {
		invalid := "k1:" + base64.RawURLEncoding.EncodeToString([]byte(payload))
		if _, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{Limit: 2, Cursor: &invalid}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
			t.Errorf("cursor payload %q error = %v, want invalid argument", payload, err)
		}
	}
}

func TestReviewClaimabilityFiltersBeforePagination(t *testing.T) {
	fixture := newReviewFixture(t, "review-filtered-pages")
	defer fixture.close()
	created := sqlite.FormatStorageTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		for i := 1; i <= 8; i++ {
			issueID, targetID, requestID := fmt.Sprintf("%026d", 100+i), fmt.Sprintf("%026d", 200+i), fmt.Sprintf("%026d", 300+i)
			if _, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
				VALUES (?, ?, 'task', 'review', 'review', 'medium', 1, ?, ?)`, issueID, i, created, created); err != nil {
				return err
			}
			targetVersion := 1
			if i%2 == 0 {
				targetVersion = 2
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
				VALUES (?, ?, ?, 0, '[]', '["implementation"]', 1, ?)`, targetID, issueID, targetVersion, created); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at)
				VALUES (?, ?, ?, ?, 0, '[]', '["implementation"]', 'open', 1, ?)`, requestID, targetID, issueID, targetVersion, created); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	issues, err := sqlite.NewIssueRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewReviewService(fixture.repository, issues, clock.NewFakeClock(time.Now().UTC()), fixture.generator)
	if err != nil {
		t.Fatal(err)
	}
	for _, claimable := range []bool{true, false} {
		input := application.ListReviewRequestsInput{Limit: 2, Claimable: &claimable}
		first, err := service.ListReviewRequests(fixture.ctx, input)
		wantFirst := 307
		if !claimable {
			wantFirst = 308
		}
		if err != nil || len(first.Items) != 2 || !first.HasMore || first.NextCursor == nil || first.Items[0].Request.ID != fmt.Sprintf("%026d", wantFirst) {
			t.Fatalf("claimable=%v first page: %+v, %v", claimable, first, err)
		}
		input.Cursor = first.NextCursor
		second, err := service.ListReviewRequests(fixture.ctx, input)
		if err != nil || len(second.Items) != 2 || second.HasMore || second.NextCursor != nil || second.Items[0].Request.ID != fmt.Sprintf("%026d", wantFirst-4) {
			t.Fatalf("claimable=%v second page: %+v, %v", claimable, second, err)
		}
		legacy := "2"
		input.Cursor = &legacy
		oldPage, err := service.ListReviewRequests(fixture.ctx, input)
		if err != nil || len(oldPage.Items) != 2 || !oldPage.HasMore || oldPage.Items[0].Request.ID != fmt.Sprintf("%026d", wantFirst-2) {
			t.Fatalf("claimable=%v legacy offset: %+v, %v", claimable, oldPage, err)
		}
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET archived_at = ? WHERE id = ?`, created, fmt.Sprintf("%026d", 108))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cursor, status, claimable := "2", "open", true
	page, err := service.ListReviewRequests(fixture.ctx, application.ListReviewRequestsInput{
		Limit: 2, Cursor: &cursor, Status: &status, Claimable: &claimable,
	})
	if err != nil || len(page.Items) != 2 || page.Items[0].Request.ID != fmt.Sprintf("%026d", 305) {
		t.Fatalf("legacy offset after archive: %+v, %v", page, err)
	}
}

func TestReviewReadsRejectCorruptStoredFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		table string
		field string
		value string
	}{
		{"request artifacts", "review_requests", "artifact_ids_json", "{}"},
		{"target artifacts", "review_targets", "artifact_ids_json", "{}"},
		{"target purposes", "review_targets", "purposes_json", "[1]"},
		{"request null purpose", "review_requests", "purposes_json", "[null]"},
		{"target null purpose", "review_targets", "purposes_json", "[null]"},
		{"request blank purpose", "review_requests", "purposes_json", `[""]`},
		{"request duplicate purposes", "review_requests", "purposes_json", `["security","security"]`},
		{"target unnormalized purpose", "review_targets", "purposes_json", `[" security "]`},
		{"request timestamp", "review_requests", "created_at", "invalid"},
		{"target timestamp", "review_targets", "created_at", "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newReviewFixture(t, "review-corrupt-fields")
			defer fixture.close()
			issueID := fixture.insertIssue(t, "review corruption")
			created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
				Purposes: []string{"implementation"}, RequestID: fixture.newID(t), TargetID: fixture.newID(t),
				IssueID: issueID, TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
				OccurredAt: time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
			})
			if err != nil {
				t.Fatal(err)
			}
			id := created.Request.ID
			if tc.table == "review_targets" {
				id = created.Target.ID
			}
			if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
				_, err := tx.ExecContext(ctx, `UPDATE `+tc.table+` SET `+tc.field+` = ? WHERE id = ?`, tc.value, id)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			_, err = fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
			if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
				t.Errorf("GetReviewRequest() error = %v, want STORAGE_CORRUPT", err)
			}
			if tc.table == "review_requests" {
				_, err = fixture.repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 10})
				if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
					t.Errorf("ListReviewRequests() error = %v, want STORAGE_CORRUPT", err)
				}
			}
			attemptID := fixture.newID(t)
			_, err = fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
				RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
				ActiveAttemptID: &attemptID, OccurredAt: time.Date(2026, 7, 17, 12, 1, 0, 0, time.UTC),
			})
			if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
				t.Errorf("ClaimReviewRequest() error = %v, want STORAGE_CORRUPT", err)
			}
		})
	}
}

func TestReviewRejectsMismatchedTargetBeforeClaim(t *testing.T) {
	for _, field := range []string{"issue_id", "issue_version", "latest_event_id", "artifact_ids_json", "artifact_null_element"} {
		t.Run(field, func(t *testing.T) {
			fixture := newAttemptTestFixture(t, "review-target-before-claim")
			defer fixture.close()
			issue := createAttemptIssue(t, fixture, "reviewed issue", domain.StatusReview)
			otherIssue := createAttemptIssue(t, fixture, "other issue", domain.StatusReady)
			repository, err := sqlite.NewReviewRepository(fixture.db)
			if err != nil {
				t.Fatal(err)
			}
			command := ports.CreateReviewRequestCommand{
				RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
				TargetIssueVersion: issue.Issue.Version, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
				ArtifactIDs: []string{"artifact"}, Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
			}
			if field == "artifact_null_element" {
				command.ArtifactIDs = []string{""}
			}
			created, err := repository.CreateReviewRequest(fixture.ctx, command)
			if err != nil {
				t.Fatal(err)
			}
			var value any
			switch field {
			case "issue_id":
				value = otherIssue.ID
			case "issue_version":
				value = created.Target.IssueVersion + 1
			case "latest_event_id":
				value = created.Target.LatestEventID + 1
			case "artifact_ids_json":
				value = "null"
			case "artifact_null_element":
				field, value = "artifact_ids_json", "[null]"
			}
			if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
				_, err := tx.ExecContext(ctx, `UPDATE review_targets SET `+field+` = ? WHERE id = ?`, value, created.Target.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			checkCorrupt := func(operation string, err error) {
				t.Helper()
				if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
					t.Errorf("%s error = %v, want STORAGE_CORRUPT", operation, err)
				}
			}
			_, err = repository.GetReviewRequest(fixture.ctx, created.Request.ID)
			checkCorrupt("GetReviewRequest", err)
			_, err = repository.CreateReviewRequest(fixture.ctx, command)
			checkCorrupt("duplicate CreateReviewRequest", err)
			_, err = repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 10})
			checkCorrupt("ListReviewRequests", err)
			claimable := true
			page, err := repository.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 10, Claimable: &claimable})
			if err == nil && len(page.Items) != 0 {
				t.Errorf("claimable list advertised mismatched target: %+v", page.Items)
			} else if err != nil {
				checkCorrupt("claimable ListReviewRequests", err)
			}
			attemptID := fixture.newID(t)
			_, err = repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
				RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
				ActiveAttemptID: &attemptID, OccurredAt: fixture.clock.Now(),
			})
			checkCorrupt("ClaimReviewRequest", err)
			_, err = fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			checkCorrupt("ClaimIssue", err)
		})
	}
}

func TestReviewRejectsMissingFrozenTarget(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-missing-target")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "reviewed issue", domain.StatusReview)
	repository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
		TargetIssueVersion: issue.Issue.Version, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", fixture.path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	conn, err := raw.Conn(fixture.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(fixture.ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(fixture.ctx, `DELETE FROM review_targets WHERE id = ?`, created.Target.ID); err != nil {
		t.Fatal(err)
	}
	_, err = repository.GetReviewRequest(fixture.ctx, created.Request.ID)
	if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("GetReviewRequest() error = %v, want STORAGE_CORRUPT", err)
	}
}

func TestReviewAcceptsLegacyNullEmptyArtifacts(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-legacy-null-artifacts")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "legacy review", domain.StatusReview)
	repository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
		TargetIssueVersion: issue.Issue.Version, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET artifact_ids_json = 'null' WHERE id = ?`, created.Target.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET artifact_ids_json = 'null' WHERE id = ?`, created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.GetReviewRequest(fixture.ctx, created.Request.ID); err != nil {
		t.Fatal(err)
	}
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatal(err)
	}
}

func TestReviewRepositoryLifecycleCreatesEventsAndOutcome(t *testing.T) {
	fixture := newReviewFixture(t, "review-lifecycle")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "review issue")
	attemptID := fixture.insertReviewAttempt(t, issueID)

	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      current,
		ArtifactIDs:        []string{"artifact-1", "artifact-2"},
		OccurredAt:         time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}
	if created.Request.Status != domain.ReviewRequestStatusOpen {
		t.Fatalf("created status = %q, want open", created.Request.Status)
	}

	claimed, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &attemptID,
		OccurredAt:      time.Date(2026, 7, 17, 12, 1, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("ClaimReviewRequest() error = %v", err)
	}
	if claimed.Request.Status != domain.ReviewRequestStatusClaimed || claimed.Request.ActiveAttemptID == nil || *claimed.Request.ActiveAttemptID != attemptID {
		t.Fatalf("claimed request = %+v", claimed.Request)
	}

	resolved := fixture.finishReview(t, claimed.Request.ID, attemptID, domain.ReviewOutcomeApproved, nil, time.Date(2026, 7, 17, 12, 2, 0, 0, time.UTC))
	if resolved.Request.Status != domain.ReviewRequestStatusApproved {
		t.Fatalf("resolved status = %q, want approved", resolved.Request.Status)
	}

	var count int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE source = 'review' AND json_extract(payload, '$.request_id') = ?`, created.Request.ID).Scan(&count)
	}); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("review event count = %d, want 3", count)
	}
}

func TestReviewRepositoryRejectsDirectResolution(t *testing.T) {
	fixture := newReviewFixture(t, "review-direct-resolution")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "direct resolution")
	attemptID := fixture.insertReviewAttempt(t, issueID)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issueID,
		TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &attemptID, OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range []domain.ReviewOutcome{domain.ReviewOutcomeApproved, domain.ReviewOutcomeChangesRequested, domain.ReviewOutcomeBlocked} {
		_, err := fixture.repository.ResolveReviewRequest(fixture.ctx, ports.ResolveReviewRequestCommand{
			RequestID: claimed.Request.ID, ExpectedVersion: claimed.Request.Version,
			OutcomeID: fixture.newID(t), AttemptID: attemptID, Outcome: outcome, OccurredAt: time.Now().UTC(),
		})
		if !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
			t.Fatalf("direct %s resolution error = %v, want invalid argument", outcome, err)
		}
	}
	got, err := fixture.repository.GetReviewRequest(fixture.ctx, claimed.Request.ID)
	if err != nil || got.Request.Status != domain.ReviewRequestStatusClaimed || got.Request.ActiveAttemptID == nil || *got.Request.ActiveAttemptID != attemptID {
		t.Fatalf("request changed after direct resolution: %+v, %v", got.Request, err)
	}
}

func TestReviewRepositoryGetUsesOneSnapshotDuringConcurrentChanges(t *testing.T) {
	fixture := newReviewFixture(t, "review-get-snapshot")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "snapshot consistency")
	now := time.Now().UTC()
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issueID,
		TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	writesDone := make(chan error, 1)
	go func() {
		<-start
		for i := 0; i < 300; i++ {
			version, status := 1, "open"
			var resolvedAt any
			if i%2 == 0 {
				version, status, resolvedAt = 2, "cancelled", sqlite.FormatStorageTime(now)
			}
			err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
				if _, err := tx.ExecContext(ctx, `UPDATE issues SET version = ? WHERE id = ?`, version, issueID); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, resolved_at = ? WHERE id = ?`, status, resolvedAt, created.Request.ID)
				return err
			})
			if err != nil {
				writesDone <- err
				return
			}
		}
		writesDone <- nil
	}()
	close(start)
	var readErr error
	for i := 0; i < 600; i++ {
		result, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
		if err != nil {
			readErr = err
			break
		}
		if (result.Request.Status == domain.ReviewRequestStatusOpen && result.TargetStale) ||
			(result.Request.Status == domain.ReviewRequestStatusCancelled && !result.TargetStale) {
			readErr = fmt.Errorf("inconsistent request status %s and stale=%t", result.Request.Status, result.TargetStale)
			break
		}
	}
	if err := <-writesDone; err != nil {
		t.Fatal(err)
	}
	if readErr != nil {
		t.Fatal(readErr)
	}
}

func TestReviewRepositorySupportsChangesRequestedFollowUpAndReReview(t *testing.T) {
	fixture := newReviewFixture(t, "review-follow-up")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "follow-up review")
	attemptID := fixture.insertReviewAttempt(t, issueID)
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      current,
		ArtifactIDs:        []string{"artifact-1"},
		OccurredAt:         time.Date(2026, 7, 17, 17, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &attemptID,
		OccurredAt:      time.Date(2026, 7, 17, 17, 1, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	resolved := fixture.finishReview(t, claimed.Request.ID, attemptID, domain.ReviewOutcomeChangesRequested, nil, time.Date(2026, 7, 17, 17, 2, 0, 0, time.UTC))
	if resolved.Request.Status != domain.ReviewRequestStatusChangesRequested {
		t.Fatalf("changes requested status = %q, want changes_requested", resolved.Request.Status)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO review_follow_ups(id, request_id, attempt_id, outcome, reason, version, created_at) VALUES (?, ?, ?, 'changes_requested', ?, 1, ?)`, "00000000000000000000000003", resolved.Request.ID, attemptID, "needs follow-up", sqlite.FormatStorageTime(time.Date(2026, 7, 17, 17, 3, 0, 0, time.UTC)))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	setReviewedIssueVersion(t, fixture.ctx, fixture.db, issueID, 2)
	reviewedCurrent := currentEventPosition(t, fixture.ctx, fixture.db)
	reviewed, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 2,
		TargetEventID:      reviewedCurrent,
		ArtifactIDs:        []string{"artifact-2"},
		OccurredAt:         time.Date(2026, 7, 17, 17, 4, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if reviewed.Request.TargetIssueVersion != 2 || reviewed.Request.Status != domain.ReviewRequestStatusOpen {
		t.Fatalf("re-review request = %+v", reviewed.Request)
	}

	var followUpCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_follow_ups WHERE request_id = ?`, resolved.Request.ID).Scan(&followUpCount)
	}); err != nil {
		t.Fatal(err)
	}
	if followUpCount != 1 {
		t.Fatalf("follow-up count = %d, want 1", followUpCount)
	}
}

func TestReviewRepositoryBlockedOutcomeKeepsReason(t *testing.T) {
	fixture := newReviewFixture(t, "review-blocked")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "blocked review")
	attemptID := fixture.insertReviewAttempt(t, issueID)
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      current,
		ArtifactIDs:        []string{"artifact-1"},
		OccurredAt:         time.Date(2026, 7, 17, 18, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &attemptID,
		OccurredAt:      time.Date(2026, 7, 17, 18, 1, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	resolved := fixture.finishReview(t, claimed.Request.ID, attemptID, domain.ReviewOutcomeBlocked, reviewStringPtr("needs design"), time.Date(2026, 7, 17, 18, 2, 0, 0, time.UTC))
	if resolved.Request.Status != domain.ReviewRequestStatusBlocked {
		t.Fatalf("blocked status = %q, want blocked", resolved.Request.Status)
	}
	var reason string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT reason FROM review_outcomes WHERE request_id = ?`, claimed.Request.ID).Scan(&reason)
	}); err != nil || reason != "needs design" {
		t.Fatalf("blocked reason = %q, error = %v", reason, err)
	}
}

func TestReviewRepositoryCreateIsIdempotentForConcurrentDuplicates(t *testing.T) {
	fixture := newReviewFixture(t, "review-duplicates")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "duplicate review")
	current := currentEventPosition(t, fixture.ctx, fixture.db)

	command := ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      current,
		ArtifactIDs:        []string{"same-artifact"},
		OccurredAt:         time.Date(2026, 7, 17, 13, 0, 0, 0, time.UTC),
	}

	start := make(chan struct{})
	results := make(chan struct {
		result ports.CreateReviewRequestResult
		err    error
	}, 2)
	var group sync.WaitGroup
	for i := 0; i < 2; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			result, err := fixture.repository.CreateReviewRequest(context.Background(), command)
			results <- struct {
				result ports.CreateReviewRequestResult
				err    error
			}{result: result, err: err}
		}()
	}
	close(start)
	group.Wait()
	close(results)

	var successes int
	var firstID string
	for outcome := range results {
		if outcome.err != nil {
			t.Fatalf("concurrent create error = %v", outcome.err)
		}
		successes++
		if firstID == "" {
			firstID = outcome.result.Request.ID
		} else if outcome.result.Request.ID != firstID {
			t.Fatalf("concurrent create produced mismatched request IDs %q and %q", firstID, outcome.result.Request.ID)
		}
	}
	if successes != 2 {
		t.Fatalf("concurrent create success count = %d, want 2", successes)
	}

	conflicting, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      current,
		ArtifactIDs:        []string{"different-artifact"},
		OccurredAt:         time.Date(2026, 7, 17, 13, 10, 0, 0, time.UTC),
	})
	if err == nil {
		t.Fatalf("conflicting create unexpectedly succeeded: %+v", conflicting)
	}
	if !errors.Is(err, &domain.Error{Code: domain.CodeReviewAlreadyExists}) {
		t.Fatalf("conflicting create error = %v, want REVIEW_ALREADY_EXISTS", err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET version = 2 WHERE id = ?`, issueID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before := currentEventPosition(t, fixture.ctx, fixture.db)
	if _, err := fixture.repository.CreateReviewRequest(fixture.ctx, command); !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("stale duplicate create error = %v, want STALE_REVIEW_TARGET", err)
	}
	if after := currentEventPosition(t, fixture.ctx, fixture.db); after != before {
		t.Fatalf("stale duplicate wrote events: before=%d after=%d", before, after)
	}
}

func TestReviewRepositoryRecreateSnapshotsCurrentPolicy(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-recreate-policy")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "review current policy", domain.StatusReview)
	repository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	command := ports.CreateReviewRequestCommand{
		Purposes: []string{"implementation"}, RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture), OccurredAt: fixture.clock.Now(),
	}
	original, err := repository.CreateReviewRequest(fixture.ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	var originalSnapshot string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT requirements_json FROM review_target_gate_snapshots WHERE target_id = ?`, original.Target.ID).Scan(&originalSnapshot)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CancelReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: original.Request.ID, ExpectedVersion: original.Request.Version, OccurredAt: fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	createWorkflowPolicy(t, fixture, allTasksSelector(), []domain.PolicyRequirementInput{
		{Key: "security", Kind: domain.RequirementKindReviewApproval, Purpose: "security"},
	})
	command.RequestID, command.TargetID = fixture.newID(t), fixture.newID(t)
	if _, err := repository.CreateReviewRequest(fixture.ctx, command); !errors.Is(err, &domain.Error{Code: domain.CodeReviewPurposeRequired}) {
		t.Fatalf("recreate missing current policy purpose = %v", err)
	}
	var targetCount, snapshotCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_targets WHERE issue_id = ?`, issue.ID).Scan(&targetCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_target_gate_snapshots WHERE target_id IN (SELECT id FROM review_targets WHERE issue_id = ?)`, issue.ID).Scan(&snapshotCount)
	}); err != nil {
		t.Fatal(err)
	}
	if targetCount != 1 || snapshotCount != 1 {
		t.Fatalf("rejected create leaked target/snapshot = %d/%d", targetCount, snapshotCount)
	}
	command.Purposes = []string{"implementation", "security"}
	fresh, err := repository.CreateReviewRequest(fixture.ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Target.ID == original.Target.ID || fresh.Target.LatestEventID != original.Target.LatestEventID || fresh.Target.IssueVersion != original.Target.IssueVersion {
		t.Fatalf("new same-position request reused historical target: %#v", fresh.Target)
	}
	var historicalSnapshot string
	var securityRequirements int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT requirements_json FROM review_target_gate_snapshots WHERE target_id = ?`, original.Target.ID).Scan(&historicalSnapshot); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_target_gate_snapshots, json_each(requirements_json)
			WHERE target_id = ? AND json_extract(json_each.value, '$.purpose') = 'security'`, fresh.Target.ID).Scan(&securityRequirements)
	}); err != nil {
		t.Fatal(err)
	}
	if historicalSnapshot != originalSnapshot || securityRequirements != 1 {
		t.Fatalf("snapshot preservation/current coverage = %q/%d", historicalSnapshot, securityRequirements)
	}
	command.RequestID, command.TargetID = fixture.newID(t), fixture.newID(t)
	replayed, err := repository.CreateReviewRequest(fixture.ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.Request.ID != fresh.Request.ID || replayed.Target.ID != fresh.Target.ID {
		t.Fatalf("identical active create did not replay: %#v", replayed)
	}
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("approve current policy snapshot: %v", err)
	}
}

func TestReviewRepositoryConcurrentClaimsHaveOneWinner(t *testing.T) {
	fixture := newReviewFixture(t, "review-claim-concurrency")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "concurrent review claim")
	attemptID := fixture.insertReviewAttempt(t, issueID)
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 1,
		TargetEventID:      current,
		ArtifactIDs:        []string{"artifact"},
		OccurredAt:         time.Date(2026, 7, 17, 15, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			_, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
				RequestID:       created.Request.ID,
				ExpectedVersion: created.Request.Version,
				ActiveAttemptID: &attemptID,
				OccurredAt:      time.Date(2026, 7, 17, 15, 1, 0, 0, time.UTC),
			})
			results <- err
		}()
	}
	close(start)
	group.Wait()
	close(results)

	var success, versionConflicts int
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, &domain.Error{Code: domain.CodeVersionConflict}):
			versionConflicts++
		default:
			t.Fatalf("concurrent claim error = %v", err)
		}
	}
	if success != 1 || versionConflicts != 1 {
		t.Fatalf("concurrent claim outcomes = success %d version_conflicts %d", success, versionConflicts)
	}
}

func TestReviewRepositoryVersionConflictRollsBackMutations(t *testing.T) {
	fixture := newReviewFixture(t, "review-version-conflict")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "version conflict")
	attemptID := fixture.insertReviewAttempt(t, issueID)
	setReviewedIssueVersion(t, fixture.ctx, fixture.db, issueID, 2)
	current := currentEventPosition(t, fixture.ctx, fixture.db)

	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issueID,
		TargetIssueVersion: 2,
		TargetEventID:      current,
		ArtifactIDs:        []string{"one"},
		OccurredAt:         time.Date(2026, 7, 17, 14, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &attemptID,
		OccurredAt:      time.Date(2026, 7, 17, 14, 1, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &attemptID,
		OccurredAt:      time.Date(2026, 7, 17, 14, 2, 0, 0, time.UTC),
	}); !errors.Is(err, &domain.Error{Code: domain.CodeVersionConflict}) {
		t.Fatalf("stale claim error = %v, want VERSION_CONFLICT", err)
	}

	var count int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE source = 'review' AND event_type = 'review_claimed' AND json_extract(payload, '$.request_id') = ?`, created.Request.ID).Scan(&count)
	}); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("claim event count = %d, want 1", count)
	}
}

func TestReviewRepositoryReplaceSupersedesPredecessorAndCreatesSuccessor(t *testing.T) {
	fixture := newReviewFixture(t, "review-replace-success")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "replace target issue")
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issueID, TargetIssueVersion: 1, TargetEventID: current, ArtifactIDs: []string{"artifact-1"},
		OccurredAt: time.Date(2026, 7, 24, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}

	setReviewedIssueVersion(t, fixture.ctx, fixture.db, issueID, 2)
	nextCurrent := currentEventPosition(t, fixture.ctx, fixture.db)
	replaced, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		SuccessorID:          fixture.newID(t),
		SuccessorTargetID:    fixture.newID(t),
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
		TargetIssueVersion: 2, TargetEventID: nextCurrent, ArtifactIDs: []string{"artifact-2"},
		OccurredAt:     time.Date(2026, 7, 24, 9, 1, 0, 0, time.UTC),
		IdempotencyKey: "replace-once", RequestHash: []byte("hash-1"),
	})
	if err != nil {
		t.Fatalf("ReplaceReviewRequest() error = %v", err)
	}
	if replaced.Predecessor.Status != domain.ReviewRequestStatusSuperseded {
		t.Fatalf("predecessor status = %q, want superseded", replaced.Predecessor.Status)
	}
	if replaced.Successor.Status != domain.ReviewRequestStatusOpen || replaced.Successor.TargetIssueVersion != 2 ||
		replaced.Successor.SupersedesID == nil || *replaced.Successor.SupersedesID != created.Request.ID {
		t.Fatalf("successor = %+v", replaced.Successor)
	}
	if replaced.Successor.ID == created.Request.ID {
		t.Fatalf("successor reused predecessor ID")
	}

	// Predecessor is truly closed, not left claimable.
	predecessor, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if predecessor.Request.Status != domain.ReviewRequestStatusSuperseded {
		t.Fatalf("stored predecessor status = %q, want superseded", predecessor.Request.Status)
	}

	// One review_requested event from the original create, plus one
	// review_superseded (predecessor) and one review_requested (successor)
	// from the replace itself.
	var eventCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE source = 'review' AND json_extract(payload, '$.request_id') IN (?, ?)`, created.Request.ID, replaced.Successor.ID).Scan(&eventCount)
	}); err != nil {
		t.Fatal(err)
	}
	if eventCount != 3 {
		t.Fatalf("review event count = %d, want 3", eventCount)
	}

	// Repeating the same idempotency key replays the original result with no
	// new writes.
	replayed, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		SuccessorID:          fixture.newID(t),
		SuccessorTargetID:    fixture.newID(t),
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
		TargetIssueVersion: 2, TargetEventID: nextCurrent, ArtifactIDs: []string{"artifact-2"},
		OccurredAt:     time.Date(2026, 7, 24, 9, 2, 0, 0, time.UTC),
		IdempotencyKey: "replace-once", RequestHash: []byte("hash-1"),
	})
	if err != nil {
		t.Fatalf("replayed ReplaceReviewRequest() error = %v", err)
	}
	if replayed.Successor.ID != replaced.Successor.ID {
		t.Fatalf("replay produced a different successor: %+v", replayed.Successor)
	}
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE source = 'review' AND json_extract(payload, '$.request_id') IN (?, ?)`, created.Request.ID, replaced.Successor.ID).Scan(&eventCount)
	}); err != nil {
		t.Fatal(err)
	}
	if eventCount != 3 {
		t.Fatalf("review event count after replay = %d, want 3 (unchanged)", eventCount)
	}

	// A different request under the same key is a stable conflict, not silent overwrite.
	if _, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		SuccessorID:          fixture.newID(t),
		SuccessorTargetID:    fixture.newID(t),
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
		TargetIssueVersion: 2, TargetEventID: nextCurrent, ArtifactIDs: []string{"different-artifact"},
		OccurredAt:     time.Date(2026, 7, 24, 9, 3, 0, 0, time.UTC),
		IdempotencyKey: "replace-once", RequestHash: []byte("hash-2"),
	}); !errors.Is(err, &domain.Error{Code: domain.CodeIdempotencyConflict}) {
		t.Fatalf("conflicting idempotency key error = %v, want IDEMPOTENCY_CONFLICT", err)
	}
}

func TestReviewRepositoryReplaceRejectsClaimedPredecessorWithZeroWrites(t *testing.T) {
	fixture := newReviewFixture(t, "review-replace-claimed")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "claimed predecessor issue")
	attemptID := fixture.insertReviewAttempt(t, issueID)
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issueID, TargetIssueVersion: 1, TargetEventID: current, ArtifactIDs: []string{"artifact-1"},
		OccurredAt: time.Date(2026, 7, 24, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := fixture.repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version, ActiveAttemptID: &attemptID,
		OccurredAt: time.Date(2026, 7, 24, 10, 1, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		SuccessorID:          fixture.newID(t),
		SuccessorTargetID:    fixture.newID(t),
		PredecessorRequestID: claimed.Request.ID, PredecessorExpectedVersion: claimed.Request.Version,
		TargetIssueVersion: 2, TargetEventID: current, ArtifactIDs: []string{"artifact-2"},
		OccurredAt: time.Date(2026, 7, 24, 10, 2, 0, 0, time.UTC),
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeReviewRequestClaimed}) {
		t.Fatalf("claimed predecessor replace error = %v, want REVIEW_REQUEST_CLAIMED", err)
	}

	reloaded, err := fixture.repository.GetReviewRequest(fixture.ctx, claimed.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Request.Status != domain.ReviewRequestStatusClaimed || reloaded.Request.Version != claimed.Request.Version ||
		reloaded.Request.ActiveAttemptID == nil || *reloaded.Request.ActiveAttemptID != attemptID {
		t.Fatalf("claimed predecessor changed after rejected replace: %+v", reloaded.Request)
	}
	var requestCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_requests WHERE issue_id = ?`, issueID).Scan(&requestCount)
	}); err != nil {
		t.Fatal(err)
	}
	if requestCount != 1 {
		t.Fatalf("review_requests count after rejected replace = %d, want 1 (no successor written)", requestCount)
	}
}

func TestReviewRepositoryReplaceRejectsTerminalPredecessor(t *testing.T) {
	fixture := newReviewFixture(t, "review-replace-terminal")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "terminal predecessor issue")
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issueID, TargetIssueVersion: 1, TargetEventID: current, ArtifactIDs: []string{"artifact-1"},
		OccurredAt: time.Date(2026, 7, 24, 11, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := fixture.repository.CancelReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
		OccurredAt: time.Date(2026, 7, 24, 11, 1, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		SuccessorID:          fixture.newID(t),
		SuccessorTargetID:    fixture.newID(t),
		PredecessorRequestID: cancelled.Request.ID, PredecessorExpectedVersion: cancelled.Request.Version,
		TargetIssueVersion: 2, TargetEventID: current, ArtifactIDs: []string{"artifact-2"},
		OccurredAt: time.Date(2026, 7, 24, 11, 2, 0, 0, time.UTC),
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeReviewRequestNotReplaceable}) {
		t.Fatalf("terminal predecessor replace error = %v, want REVIEW_REQUEST_NOT_REPLACEABLE", err)
	}
}

func TestReviewRepositoryReplaceVersionConflictRollsBackAllWrites(t *testing.T) {
	fixture := newReviewFixture(t, "review-replace-version-conflict")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "version conflict predecessor")
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issueID, TargetIssueVersion: 1, TargetEventID: current, ArtifactIDs: []string{"artifact-1"},
		OccurredAt: time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		SuccessorID:          fixture.newID(t),
		SuccessorTargetID:    fixture.newID(t),
		PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version + 1,
		TargetIssueVersion: 2, TargetEventID: current, ArtifactIDs: []string{"artifact-2"},
		OccurredAt: time.Date(2026, 7, 24, 12, 1, 0, 0, time.UTC),
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeVersionConflict}) {
		t.Fatalf("stale version replace error = %v, want VERSION_CONFLICT", err)
	}

	var requestCount, eventCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_requests WHERE issue_id = ?`, issueID).Scan(&requestCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE source = 'review' AND json_extract(payload, '$.request_id') = ?`, created.Request.ID).Scan(&eventCount)
	}); err != nil {
		t.Fatal(err)
	}
	if requestCount != 1 {
		t.Fatalf("review_requests count after rolled-back replace = %d, want 1", requestCount)
	}
	if eventCount != 1 {
		t.Fatalf("review event count after rolled-back replace = %d, want 1 (only the original review_requested)", eventCount)
	}

	reloaded, err := fixture.repository.GetReviewRequest(fixture.ctx, created.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Request.Status != domain.ReviewRequestStatusOpen || reloaded.Request.Version != created.Request.Version {
		t.Fatalf("predecessor changed after rolled-back replace: %+v", reloaded.Request)
	}
}

func TestReviewRepositoryConcurrentReplaceHaveOneWinner(t *testing.T) {
	fixture := newReviewFixture(t, "review-replace-concurrency")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "concurrent replace issue")
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issueID, TargetIssueVersion: 1, TargetEventID: current, ArtifactIDs: []string{"artifact-1"},
		OccurredAt: time.Date(2026, 7, 24, 13, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	setReviewedIssueVersion(t, fixture.ctx, fixture.db, issueID, 2)

	start := make(chan struct{})
	results := make(chan error, 2)
	var group sync.WaitGroup
	for i := range 2 {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			<-start
			_, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
				SuccessorID:          fixture.newID(t),
				SuccessorTargetID:    fixture.newID(t),
				PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
				TargetIssueVersion: 2, TargetEventID: current, ArtifactIDs: []string{"artifact-2"},
				OccurredAt:     time.Date(2026, 7, 24, 13, 1, 0, 0, time.UTC),
				IdempotencyKey: "concurrent-replace", RequestHash: []byte("same-hash"),
			})
			_ = index
			results <- err
		}(i)
	}
	close(start)
	group.Wait()
	close(results)

	var success int
	for err := range results {
		if err != nil {
			t.Fatalf("concurrent replace error = %v", err)
		}
		success++
	}
	if success != 2 {
		t.Fatalf("concurrent replace success count = %d, want 2 (second call replays via the shared idempotency key)", success)
	}

	var successorCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_requests WHERE supersedes_id = ?`, created.Request.ID).Scan(&successorCount)
	}); err != nil {
		t.Fatal(err)
	}
	if successorCount != 1 {
		t.Fatalf("successor count = %d, want exactly 1 active successor despite 2 concurrent callers", successorCount)
	}
}

// TestReviewRepositoryConcurrentReplaceByIndependentCallersHaveOneWinner
// covers two callers who don't know about each other and use distinct
// idempotency keys, unlike TestReviewRepositoryConcurrentReplaceHaveOneWinner
// above where both share one key. The loser must see its own now-stale
// PredecessorExpectedVersion rejected with VERSION_CONFLICT, not a false
// success — mirroring TestReviewRepositoryConcurrentClaimsHaveOneWinner.
func TestReviewRepositoryConcurrentReplaceByIndependentCallersHaveOneWinner(t *testing.T) {
	fixture := newReviewFixture(t, "review-replace-concurrency-independent")
	defer fixture.close()

	issueID := fixture.insertIssue(t, "concurrent independent replace issue")
	current := currentEventPosition(t, fixture.ctx, fixture.db)
	created, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issueID, TargetIssueVersion: 1, TargetEventID: current, ArtifactIDs: []string{"artifact-1"},
		OccurredAt: time.Date(2026, 7, 24, 14, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	setReviewedIssueVersion(t, fixture.ctx, fixture.db, issueID, 2)

	start := make(chan struct{})
	results := make(chan error, 2)
	var group sync.WaitGroup
	for i := range 2 {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			<-start
			_, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
				SuccessorID:          fixture.newID(t),
				SuccessorTargetID:    fixture.newID(t),
				PredecessorRequestID: created.Request.ID, PredecessorExpectedVersion: created.Request.Version,
				TargetIssueVersion: 2, TargetEventID: current, ArtifactIDs: []string{"artifact-2"},
				OccurredAt:     time.Date(2026, 7, 24, 14, 1, 0, 0, time.UTC),
				IdempotencyKey: fmt.Sprintf("independent-caller-%d", index), RequestHash: []byte{byte(index)},
			})
			results <- err
		}(i)
	}
	close(start)
	group.Wait()
	close(results)

	var success, versionConflicts int
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, &domain.Error{Code: domain.CodeVersionConflict}):
			versionConflicts++
		default:
			t.Fatalf("concurrent independent replace error = %v", err)
		}
	}
	if success != 1 || versionConflicts != 1 {
		t.Fatalf("concurrent independent replace outcomes = success %d version_conflicts %d, want 1 and 1", success, versionConflicts)
	}

	var successorCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_requests WHERE supersedes_id = ?`, created.Request.ID).Scan(&successorCount)
	}); err != nil {
		t.Fatal(err)
	}
	if successorCount != 1 {
		t.Fatalf("successor count = %d, want exactly 1 active successor", successorCount)
	}
}

// setReviewedIssueVersion moves an issue row to the version a later review
// target claims to freeze. Review targets are now checked against the issue's
// real version when a request is created or replaced (ISSUE-188), so a test
// that reviews "version 2" has to put the issue at version 2 first.
func setReviewedIssueVersion(t *testing.T, ctx context.Context, db *sqlite.DB, issueID string, version int64) {
	t.Helper()
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET version = ? WHERE id = ?`, version, issueID)
		return err
	}); err != nil {
		t.Fatalf("set reviewed issue version: %v", err)
	}
}

// advanceReviewedIssue applies the state change a real implementation edit
// produces -- a version bump plus one ordinary issue event -- and returns the
// issue's new version and the client-visible event position a caller would
// freeze into the next review target.
func advanceReviewedIssue(t *testing.T, ctx context.Context, db *sqlite.DB, issueID string, now time.Time) (int64, int64) {
	t.Helper()
	var version, latestEventID int64
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET version = version + 1, updated_at = ? WHERE id = ?`,
			sqlite.FormatStorageTime(now), issueID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, 'issue_updated', NULL, NULL, '{}', ?)`, issueID, sqlite.FormatStorageTime(now)); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT version FROM issues WHERE id = ?`, issueID).Scan(&version); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatalf("advance reviewed issue: %v", err)
	}
	return version, latestEventID
}

// currentEventPosition returns the unfiltered MAX(id) a client would read as
// latest_event_id and freeze into a review target.
func currentEventPosition(t *testing.T, ctx context.Context, db *sqlite.DB) int64 {
	t.Helper()
	var latestEventID int64
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatalf("read latest event position: %v", err)
	}
	return latestEventID
}

func reviewStringPtr(value string) *string {
	return &value
}

type reviewRepositoryFixture struct {
	t          *testing.T
	ctx        context.Context
	db         *sqlite.DB
	repository *sqlite.ReviewRepository
	generator  *ids.Generator
}

func newReviewFixture(t *testing.T, name string) *reviewRepositoryFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".db")
	db, err := sqlite.Open(context.Background(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open(): %v", err)
	}
	fakeClock := clock.NewFakeClock(time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC))
	if _, err := migrations.Migrate(context.Background(), db, fakeClock); err != nil {
		t.Fatalf("migrations.Migrate(): %v", err)
	}
	repository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatalf("NewReviewRepository(): %v", err)
	}
	generator, err := ids.NewGenerator(fakeClock, rand.Reader)
	if err != nil {
		t.Fatalf("ids.NewGenerator(): %v", err)
	}
	return &reviewRepositoryFixture{t: t, ctx: context.Background(), db: db, repository: repository, generator: generator}
}

func (fixture *reviewRepositoryFixture) close() {
	if err := fixture.db.Close(fixture.ctx); err != nil {
		fixture.t.Fatalf("Close() error = %v", err)
	}
}

func (fixture *reviewRepositoryFixture) insertIssue(t *testing.T, title string) string {
	t.Helper()
	issueID := "00000000000000000000000001"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
            VALUES (?, 1, 'task', ?, 'ready', 'medium', 1, ?, ?)`, issueID, title, sqlite.FormatStorageTime(time.Now().UTC()), sqlite.FormatStorageTime(time.Now().UTC()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return issueID
}

func (fixture *reviewRepositoryFixture) insertReviewAttempt(t *testing.T, issueID string) string {
	t.Helper()
	attemptID := "00000000000000000000000002"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(
            id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start,
            lease_token_hash, lease_expires_at, started_at, last_heartbeat_at
        ) VALUES (?, ?, 'review', 'active', 1, 0, X'01', ?, ?, ?)`, attemptID, issueID, sqlite.FormatStorageTime(time.Now().UTC().Add(time.Hour)), sqlite.FormatStorageTime(time.Now().UTC()), sqlite.FormatStorageTime(time.Now().UTC()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return attemptID
}

func (fixture *reviewRepositoryFixture) finishReview(t *testing.T, requestID, attemptID string, outcome domain.ReviewOutcome, reason *string, now time.Time) ports.GetReviewRequestResult {
	t.Helper()
	const token = "review-fixture-token"
	hash := sha256.Sum256([]byte(token))
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE work_attempts SET lease_token_hash = ? WHERE id = ?`, hash[:], attemptID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE issues SET status = 'review' WHERE id = (SELECT issue_id FROM work_attempts WHERE id = ?)`, attemptID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewAttemptService(repository, clock.NewFakeClock(now), fixture.generator)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.FinishAttempt(fixture.ctx, domain.FinishAttemptInput{
		AttemptID: attemptID, LeaseToken: token, Outcome: domain.AttemptOutcomeCompleted,
		ResultSummary: "review complete", ReviewOutcome: &outcome, BlockedReason: reason,
	})
	if err != nil {
		t.Fatalf("FinishAttempt() error = %v", err)
	}
	result, err := fixture.repository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (fixture *reviewRepositoryFixture) newID(t *testing.T) string {
	t.Helper()
	id, err := fixture.generator.New()
	if err != nil {
		t.Fatalf("generator.New(): %v", err)
	}
	return id
}

func TestReplaceReviewRequestIdempotencyCorruptConflictAndRollback(t *testing.T) {
	fixture := newReviewFixture(t, "replace-idempotency-r1")
	defer fixture.close()
	issueID := fixture.insertIssue(t, "replace idempotency")
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	predecessor, err := fixture.repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issueID,
		TargetIssueVersion: 1, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	nextVersion, nextEventID := advanceReviewedIssue(t, fixture.ctx, fixture.db, issueID, now)

	// 1. Corrupt stored response_json returns CodeStorageCorrupt in both preflight and in-tx paths.
	corruptKey := "replace-corrupt"
	hashA := []byte("0123456789abcdef0123456789abcdef")
	hashB := []byte("fedcba9876543210fedcba9876543210")
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO idempotency_records(idempotency_key, operation, request_hash, response_json, created_at)
			VALUES (?, 'replace_review_request', ?, '[]', ?)`, corruptKey, hashA, sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fixture.repository.LookupReplaceReviewRequest(fixture.ctx, corruptKey, hashA); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("preflight corrupt error = %v, want CodeStorageCorrupt", err)
	}
	if _, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: predecessor.Request.ID, PredecessorExpectedVersion: predecessor.Request.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t),
		TargetIssueVersion: nextVersion, TargetEventID: nextEventID,
		OccurredAt: now, IdempotencyKey: corruptKey, RequestHash: hashA,
	}); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("in-tx corrupt error = %v, want CodeStorageCorrupt", err)
	}

	// 2. Conflicting hash returns CodeIdempotencyConflict.
	if _, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: predecessor.Request.ID, PredecessorExpectedVersion: predecessor.Request.Version,
		SuccessorID: fixture.newID(t), SuccessorTargetID: fixture.newID(t),
		TargetIssueVersion: nextVersion, TargetEventID: nextEventID,
		OccurredAt: now, IdempotencyKey: corruptKey, RequestHash: hashB,
	}); !errors.Is(err, &domain.Error{Code: domain.CodeIdempotencyConflict}) {
		t.Fatalf("in-tx conflict error = %v, want CodeIdempotencyConflict", err)
	}

	// 3. Failed idempotency insert rolls back the replacement.
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER fail_replace_idempotency
			BEFORE INSERT ON idempotency_records
			WHEN NEW.operation = 'replace_review_request'
			BEGIN SELECT RAISE(ABORT, 'injected idempotency failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	successorID := fixture.newID(t)
	if _, err := fixture.repository.ReplaceReviewRequest(fixture.ctx, ports.ReplaceReviewRequestCommand{
		PredecessorRequestID: predecessor.Request.ID, PredecessorExpectedVersion: predecessor.Request.Version,
		SuccessorID: successorID, SuccessorTargetID: fixture.newID(t),
		TargetIssueVersion: nextVersion, TargetEventID: nextEventID,
		OccurredAt: now, IdempotencyKey: "replace-rollback", RequestHash: hashB,
	}); err == nil {
		t.Fatal("ReplaceReviewRequest succeeded despite failing idempotency insert")
	}
	gotPred, err := fixture.repository.GetReviewRequest(fixture.ctx, predecessor.Request.ID)
	if err != nil || gotPred.Request.Status != domain.ReviewRequestStatusOpen {
		t.Fatalf("predecessor after rollback = %+v, err=%v; want open", gotPred.Request, err)
	}
	var successorCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COUNT(*) FROM review_requests WHERE id = ?`, successorID).Scan(&successorCount)
	}); err != nil || successorCount != 0 {
		t.Fatalf("successor count after rollback = %d, err=%v; want 0", successorCount, err)
	}
}
