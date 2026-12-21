package sqlite_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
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
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/ports"

	_ "modernc.org/sqlite"
)

const activityTestProjectID = "01ARZ3NDEKTSV4RRFFQ69G5FAV"

type activityTestCursor struct {
	OccurredAt string `json:"occurred_at"`
	TypeRank   int    `json:"type_rank"`
	SortID     string `json:"sort_id"`
}

func TestNewActivityRepositoryRejectsNilDatabase(t *testing.T) {
	_, err := sqlite.NewActivityRepository(nil)
	assertDomainCode(t, err, domain.CodeStorageConfiguration)
}

// TestActivityRepositoryLoadsReviewRequestEntry covers the "review" arm of
// the unified activity feed (loadActivityReview/scanActivityReview),
// exercised through a real review_requests row created via
// ReviewRepository rather than a hand-seeded fixture, since a review
// request has foreign-key dependencies (review_targets) not otherwise
// worth reproducing by hand.
func TestActivityRepositoryLoadsReviewRequestEntry(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	activityRepository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(context.Background(), ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation", "security"},
		RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1",
		TargetID:  "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		IssueID:   issue.ID, TargetIssueVersion: issue.Version,
		TargetEventID: currentEventPosition(t, context.Background(), db),
		ArtifactIDs:   []string{}, OccurredAt: now,
	})
	if err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	result, err := activityRepository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
		Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryReviews}, Limit: 20},
	})
	if err != nil {
		t.Fatalf("GetIssueActivity() error = %v", err)
	}
	if len(result.Items) != 1 || result.Items[0].EntityType != domain.ActivityEntityTypeReview {
		t.Fatalf("items = %#v, want exactly one review entry", result.Items)
	}
	review := result.Items[0].Review
	if review == nil {
		t.Fatal("Review field is nil")
	}
	if review.ID != created.Request.ID || review.IssueID != issue.ID || review.TargetID != created.Target.ID {
		t.Fatalf("review = %#v, want the created request %s (target %s) on issue %s", review, created.Request.ID, created.Target.ID, issue.ID)
	}
	if review.Status != domain.ReviewRequestStatusOpen {
		t.Fatalf("review status = %q, want open", review.Status)
	}
	if !reflect.DeepEqual(review.Purposes, []string{"implementation", "security"}) {
		t.Fatalf("review purposes = %#v, want [implementation security]", review.Purposes)
	}
	if review.CreatedAt.IsZero() {
		t.Fatal("review CreatedAt is zero")
	}
}

func TestActivityRejectsCorruptResolvedReviewTarget(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	reviews, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviews.CreateReviewRequest(context.Background(), ports.CreateReviewRequestCommand{
		RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", TargetID: "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		IssueID: issue.ID, TargetIssueVersion: issue.Version, TargetEventID: currentEventPosition(t, context.Background(), db),
		ArtifactIDs: []string{"artifact"}, Purposes: []string{"implementation"}, OccurredAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = 'approved', resolved_at = ? WHERE id = ?`, sqlite.FormatStorageTime(now), created.Request.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE review_targets SET artifact_ids_json = 'null' WHERE id = ?`, created.Target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	activity, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = activity.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
		Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryReviews}, Limit: 20},
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("GetIssueActivity() error = %v, want STORAGE_CORRUPT", err)
	}
}

// TestActivityRepositoryUnfilteredFeedIncludesReviews proves the documented
// default (docs/03 10.4: "when omitted or empty, all categories are
// returned... reviews" among them) actually matches domain.AllActivityCategories
// (ISSUE-216 AC2): an unfiltered GetIssueActivity call (no Types) includes a
// review request alongside another category's entry.
func TestActivityRepositoryUnfilteredFeedIncludesReviews(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	activityRepository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewRepository.CreateReviewRequest(context.Background(), ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1",
		TargetID:  "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		IssueID:   issue.ID, TargetIssueVersion: issue.Version,
		TargetEventID: currentEventPosition(t, context.Background(), db),
		ArtifactIDs:   []string{}, OccurredAt: now,
	}); err != nil {
		t.Fatalf("CreateReviewRequest() error = %v", err)
	}

	result, err := activityRepository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
		Input: domain.GetIssueActivityInput{IssueID: issue.ID, Limit: 20},
	})
	if err != nil {
		t.Fatalf("GetIssueActivity() error = %v", err)
	}
	found := false
	for _, item := range result.Items {
		if item.EntityType == domain.ActivityEntityTypeReview {
			found = true
		}
	}
	if !found {
		t.Fatalf("unfiltered activity feed = %#v, want a review entry included by default", result.Items)
	}
}

func TestActivityRepositoryReturnsUnifiedIssueActivity(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: nil, Limit: 20}})
	if err != nil {
		t.Fatalf("GetIssueActivity() error = %v", err)
	}
	if result.Items == nil {
		t.Fatal("result.Items is nil")
	}
	if len(result.Items) != 7 {
		t.Fatalf("len(items) = %d, want 7", len(result.Items))
	}
	if result.HasMore || result.NextCursor != nil {
		t.Fatalf("unexpected pagination state: has_more=%v next=%v", result.HasMore, result.NextCursor)
	}

	want := []domain.ActivityEntityType{domain.ActivityEntityTypeComment, domain.ActivityEntityTypeDecision, domain.ActivityEntityTypeAttempt, domain.ActivityEntityTypeAttemptNote, domain.ActivityEntityTypeEvent, domain.ActivityEntityTypeEvent, domain.ActivityEntityTypeArtifact}
	if got := activityEntityTypes(result.Items); !reflect.DeepEqual(got, want) {
		t.Fatalf("entity types = %v, want %v", got, want)
	}
	for _, item := range result.Items {
		if item.IssueID != issue.ID {
			t.Fatalf("item issue id = %q, want %q", item.IssueID, issue.ID)
		}
		if item.OccurredAt.Location() != time.UTC {
			t.Fatalf("occurred_at location = %v, want UTC", item.OccurredAt.Location())
		}
		if !item.OccurredAt.Equal(now) {
			t.Fatalf("occurred_at = %v, want %v", item.OccurredAt, now)
		}
	}
	if result.Items[0].Comment == nil || result.Items[0].Comment.ID != "01ARZ3NDEKTSV4RRFFQ69G5FA2" {
		t.Fatalf("comment item = %#v", result.Items[0])
	}
	if result.Items[1].Decision == nil || result.Items[1].Decision.ID != "01ARZ3NDEKTSV4RRFFQ69G5FA3" {
		t.Fatalf("decision item = %#v", result.Items[1])
	}
	if result.Items[2].Attempt == nil || result.Items[2].Attempt.ID != "01ARZ3NDEKTSV4RRFFQ69G5FA4" {
		t.Fatalf("attempt item = %#v", result.Items[2])
	}
	if result.Items[3].AttemptNote == nil || result.Items[3].AttemptNote.ID != "01ARZ3NDEKTSV4RRFFQ69G5FA5" {
		t.Fatalf("attempt note item = %#v", result.Items[3])
	}
	if result.Items[4].Event == nil || result.Items[4].Event.EventType != "issue_created" {
		t.Fatalf("first event item = %#v", result.Items[4])
	}
	if result.Items[5].Event == nil || result.Items[5].Event.EventType != "activity_event" {
		t.Fatalf("second event item = %#v", result.Items[5])
	}
	if result.Items[6].Artifact == nil || result.Items[6].Artifact.ID != "01ARZ3NDEKTSV4RRFFQ69G5FA6" {
		t.Fatalf("artifact item = %#v", result.Items[6])
	}
	if _, ok := reflect.TypeOf(result.Items[2].Attempt).Elem().FieldByName("LeaseToken"); ok {
		t.Fatalf("attempt type unexpectedly has LeaseToken field")
	}
}

func TestActivityRepositoryFiltersAndSkipsOutOfScopeRows(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO decisions(id, issue_id, title, summary, content, status, created_by_session_id, created_at) VALUES (?, NULL, 'global', 'global', 'global', 'active', NULL, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FBB", sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at) VALUES (NULL, 'global_event', '{}', ?)`, sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for _, category := range []domain.ActivityCategory{domain.ActivityCategoryComments, domain.ActivityCategoryDecisions, domain.ActivityCategoryAttempts, domain.ActivityCategoryAttemptNotes, domain.ActivityCategoryEvents, domain.ActivityCategoryArtifacts} {
		result, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{category}, Limit: 20}})
		if err != nil {
			t.Fatalf("category %s error = %v", category, err)
		}
		expectedCount := 1
		if category == domain.ActivityCategoryEvents {
			expectedCount = 2
		}
		if len(result.Items) != expectedCount {
			t.Fatalf("category %s len(items) = %d, want %d", category, len(result.Items), expectedCount)
		}
		if got := result.Items[0].EntityType; got != expectedActivityEntityTypeByCategory(category) {
			t.Fatalf("category %s entity type = %s, want %s", category, got, expectedActivityEntityTypeByCategory(category))
		}
		if category == domain.ActivityCategoryEvents {
			if got := []string{result.Items[0].Event.EventType, result.Items[1].Event.EventType}; !reflect.DeepEqual(got, []string{"issue_created", "activity_event"}) {
				t.Fatalf("event types = %v, want %v", got, []string{"issue_created", "activity_event"})
			}
		}
	}

	result, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: nil, Limit: 20}})
	if err != nil {
		t.Fatalf("GetIssueActivity() default error = %v", err)
	}
	if len(result.Items) != 7 {
		t.Fatalf("default len(items) = %d, want 7", len(result.Items))
	}
	for _, item := range result.Items {
		if item.EntityType == domain.ActivityEntityTypeDecision && item.Decision != nil && item.Decision.ID == "01ARZ3NDEKTSV4RRFFQ69G5FBB" {
			t.Fatalf("global decision leaked into page: %#v", item)
		}
		if item.EntityType == domain.ActivityEntityTypeEvent && item.Event != nil && item.Event.EventType == "global_event" {
			t.Fatalf("global event leaked into page: %#v", item)
		}
	}
}

func TestActivityRepositoryResolvesIssueIdentifiers(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}
	for _, identifier := range []string{issue.ID, issue.DisplayID} {
		result, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: identifier, Limit: 20}})
		if err != nil {
			t.Fatalf("GetIssueActivity(%q) error = %v", identifier, err)
		}
		if len(result.Items) != 7 {
			t.Fatalf("GetIssueActivity(%q) len(items) = %d, want 7", identifier, len(result.Items))
		}
	}
	_, err = repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: "ISSUE-999", Limit: 20}})
	assertDomainCode(t, err, domain.CodeIssueNotFound)
}

func TestActivityRepositoryPaginationTraversesEveryItemOnce(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}
	var seenEntityIDs []string
	var seenEntityTypes []domain.ActivityEntityType
	var cursor *string
	for page := 0; page < 7; page++ {
		result, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Limit: 1, Cursor: valueOrEmpty(cursor)}})
		if err != nil {
			t.Fatalf("page %d error = %v", page, err)
		}
		if len(result.Items) != 1 {
			t.Fatalf("page %d len(items) = %d, want 1", page, len(result.Items))
		}
		seenEntityIDs = append(seenEntityIDs, result.Items[0].EntityID)
		seenEntityTypes = append(seenEntityTypes, result.Items[0].EntityType)
		if page < 6 {
			if result.NextCursor == nil {
				t.Fatalf("page %d missing next cursor", page)
			}
			cursor = result.NextCursor
		} else if result.NextCursor != nil {
			t.Fatalf("page %d unexpected next cursor %v", page, result.NextCursor)
		}
	}
	wantEntityIDs := []string{"01ARZ3NDEKTSV4RRFFQ69G5FA2", "01ARZ3NDEKTSV4RRFFQ69G5FA3", "01ARZ3NDEKTSV4RRFFQ69G5FA4", "01ARZ3NDEKTSV4RRFFQ69G5FA5", "1", "2", "01ARZ3NDEKTSV4RRFFQ69G5FA6"}
	wantEntityTypes := []domain.ActivityEntityType{domain.ActivityEntityTypeComment, domain.ActivityEntityTypeDecision, domain.ActivityEntityTypeAttempt, domain.ActivityEntityTypeAttemptNote, domain.ActivityEntityTypeEvent, domain.ActivityEntityTypeEvent, domain.ActivityEntityTypeArtifact}
	if !reflect.DeepEqual(seenEntityIDs, wantEntityIDs) {
		t.Fatalf("seen IDs = %v, want %v", seenEntityIDs, wantEntityIDs)
	}
	if !reflect.DeepEqual(seenEntityTypes, wantEntityTypes) {
		t.Fatalf("seen types = %v, want %v", seenEntityTypes, wantEntityTypes)
	}
}

func TestActivityRepositoryBatchPreservesTiedCursorAndPayloadOrder(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		for i := 0; i < 25; i++ {
			id := fmt.Sprintf("%026d", i+1)
			if _, err := tx.ExecContext(ctx, `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, ?, ?)`,
				id, issue.ID, fmt.Sprintf("payload %d", i), sqlite.FormatStorageTime(now)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var cursor string
	for page, size := range []int{20, 5} {
		result, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
			Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryComments}, Limit: 20, Cursor: cursor},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != size {
			t.Fatalf("page %d has %d items, want %d", page, len(result.Items), size)
		}
		for i, item := range result.Items {
			index := page*20 + i
			if item.EntityID != fmt.Sprintf("%026d", index+1) || item.Comment == nil || item.Comment.Content != fmt.Sprintf("payload %d", index) {
				t.Fatalf("page %d item %d = %#v", page, i, item)
			}
		}
		if page == 0 {
			if !result.HasMore || result.NextCursor == nil {
				t.Fatalf("first page cursor = %#v", result)
			}
			cursor = *result.NextCursor
		} else if result.HasMore || result.NextCursor != nil {
			t.Fatalf("last page cursor = %#v", result)
		}
	}
}

func TestActivityRepositoryPaginationAcceptsArtifactCursor(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}
	newer := now.Add(time.Hour)
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE artifacts SET created_at = ? WHERE id = ?`, sqlite.FormatStorageTime(newer), "01ARZ3NDEKTSV4RRFFQ69G5FA6")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	first, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Limit: 1}})
	if err != nil {
		t.Fatalf("first page error = %v", err)
	}
	if len(first.Items) != 1 || first.Items[0].EntityType != domain.ActivityEntityTypeArtifact {
		t.Fatalf("first page = %#v, want single artifact item", first.Items)
	}
	if !first.HasMore || first.NextCursor == nil {
		t.Fatalf("first page has_more=%v next_cursor=%v, want has_more=true and a cursor", first.HasMore, first.NextCursor)
	}

	second, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Limit: 1, Cursor: *first.NextCursor}})
	if err != nil {
		t.Fatalf("second page error = %v, want success (this is the regression)", err)
	}
	if len(second.Items) != 1 {
		t.Fatalf("second page len(items) = %d, want 1", len(second.Items))
	}
}

func TestActivityRepositoryCursorValidation(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		cursor    string
		wantCode  string
		wantField string
	}{
		{name: "malformed", cursor: "not-base64", wantCode: "MALFORMED_CURSOR", wantField: "cursor"},
		{name: "oversize", cursor: strings.Repeat("a", 4097), wantCode: "CURSOR_TOO_LARGE", wantField: "cursor"},
		{name: "unsupported version", cursor: encodeCursor(t, activityTestCursor{OccurredAt: sqlite.FormatStorageTime(now), TypeRank: 1, SortID: "01ARZ3NDEKTSV4RRFFQ69G5FA2"}, 2), wantCode: "UNSUPPORTED_CURSOR_VERSION", wantField: "cursor"},
		{name: "invalid payload", cursor: encodeCursor(t, activityTestCursor{OccurredAt: sqlite.FormatStorageTime(now), TypeRank: 0, SortID: "01ARZ3NDEKTSV4RRFFQ69G5FA2"}, 1), wantCode: "MALFORMED_CURSOR", wantField: "cursor"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Limit: 20, Cursor: test.cursor}})
			if err == nil {
				t.Fatalf("expected error")
			}
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) {
				t.Fatalf("error = %v, want *domain.Error", err)
			}
			if domainErr.Code != domain.CodeInvalidArgument {
				t.Fatalf("code = %s, want %s", domainErr.Code, domain.CodeInvalidArgument)
			}
			if len(domainErr.Details) != 1 || domainErr.Details[0].Field != test.wantField || domainErr.Details[0].Code != test.wantCode {
				t.Fatalf("details = %+v, want field=%s code=%s", domainErr.Details, test.wantField, test.wantCode)
			}
		})
	}
}

func TestActivityRepositoryReturnsStorageCorruptForInvalidRows(t *testing.T) {
	db, dbPath, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}

	rawConn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := rawConn.Conn(context.Background())
	if err != nil {
		rawConn.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
		conn.Close()
		rawConn.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA ignore_check_constraints = ON`); err != nil {
		conn.Close()
		rawConn.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `INSERT INTO issue_events(issue_id, event_type, payload, created_at) VALUES (?, 'activity_event', '{bad json', ?)`, issue.ID, sqlite.FormatStorageTime(now)); err != nil {
		conn.Close()
		rawConn.Close()
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		rawConn.Close()
		t.Fatal(err)
	}
	if err := rawConn.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryEvents}, Limit: 20}})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)

	rawConn, err = sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	conn, err = rawConn.Conn(context.Background())
	if err != nil {
		rawConn.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
		conn.Close()
		rawConn.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA ignore_check_constraints = ON`); err != nil {
		conn.Close()
		rawConn.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `UPDATE work_attempts SET status = 'invalid_status' WHERE id = ?`, "01ARZ3NDEKTSV4RRFFQ69G5FA4"); err != nil {
		conn.Close()
		rawConn.Close()
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		rawConn.Close()
		t.Fatal(err)
	}
	if err := rawConn.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryAttempts}, Limit: 20}})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
}

func TestActivityRepositoryPersistsAcrossCloseReopenAndSnapshot(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "activity-persist.db")
	db := openTestDB(t, dbPath, false)
	now := time.Date(2026, 7, 14, 10, 11, 12, 123_000_000, time.FixedZone("test", 2*60*60)).UTC()
	fakeClock := clock.NewFakeClock(now)
	if _, err := migrations.Migrate(context.Background(), db, fakeClock); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`, activityTestProjectID, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(fakeClock, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewIssueService(repository, fakeClock, generator)
	if err != nil {
		t.Fatal(err)
	}
	issueResult, err := service.CreateIssue(context.Background(), domain.CreateIssueInput{Type: domain.TypeTask, Title: "activity"})
	if err != nil {
		t.Fatal(err)
	}
	if err := seedActivityFixture(t, db, issueResult.Issue.ID, now); err != nil {
		t.Fatal(err)
	}
	activityRepository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	issueActivity, err := activityRepository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issueResult.Issue.ID, Limit: 20}})
	if err != nil {
		t.Fatalf("initial query error = %v", err)
	}
	if len(issueActivity.Items) != 7 {
		t.Fatalf("initial len(items) = %d, want 7", len(issueActivity.Items))
	}
	if err := db.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	reopened, err := sqlite.Open(context.Background(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(context.Background())
	reopenedRepository, err := sqlite.NewActivityRepository(reopened)
	if err != nil {
		t.Fatal(err)
	}
	issueActivity, err = reopenedRepository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issueResult.Issue.ID, Limit: 20}})
	if err != nil {
		t.Fatalf("reopened query error = %v", err)
	}
	if len(issueActivity.Items) != 7 {
		t.Fatalf("reopened len(items) = %d, want 7", len(issueActivity.Items))
	}

	writerConn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer writerConn.Close()
	if _, err := writerConn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := writerConn.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	if _, err := writerConn.ExecContext(context.Background(), `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, ?, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FBC", issueResult.Issue.ID, "uncommitted", sqlite.FormatStorageTime(now)); err != nil {
		t.Fatal(err)
	}
	issueActivity, err = reopenedRepository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{Input: domain.GetIssueActivityInput{IssueID: issueResult.Issue.ID, Limit: 20}})
	if err != nil {
		t.Fatalf("snapshot query error = %v", err)
	}
	if len(issueActivity.Items) != 7 {
		t.Fatalf("snapshot len(items) = %d, want 7", len(issueActivity.Items))
	}
	if _, err := writerConn.ExecContext(context.Background(), `COMMIT`); err != nil {
		t.Fatal(err)
	}
}

// TestActivityRepositoryOrdersAndPaginatesAcrossFractionalBoundary is a
// regression test for ISSUE-192 AC4's "activity ... ordering plus cursor
// continuation" case. GetIssueActivity orders by `occurred_at DESC` and its
// keyset cursor predicate is `occurred_at < ?` -- both compare the stored
// TEXT column directly in SQL. Before the fixed-width storage format, a
// whole-second occurred_at value (no fractional digits) memcmp-sorted AFTER
// a chronologically later value that carried a fraction, so the newer
// comment could be ordered behind the older one and cursor continuation
// could skip or duplicate rows. This seeds one whole-second comment and one
// 500ms-later comment and checks both single-page ordering and keyset
// pagination agree with chronological order.
func TestActivityRepositoryOrdersAndPaginatesAcrossFractionalBoundary(t *testing.T) {
	db, _, issue, _ := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	wholeSecond := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	fractionalNewer := wholeSecond.Add(500 * time.Millisecond)
	olderID := "01ARZ3NDEKTSV4RRFFQ69G5FD1"
	newerID := "01ARZ3NDEKTSV4RRFFQ69G5FD2"
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, 'older whole-second comment', ?)`,
			olderID, issue.ID, sqlite.FormatStorageTime(wholeSecond)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, 'newer fractional comment', ?)`,
			newerID, issue.ID, sqlite.FormatStorageTime(fractionalNewer))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	full, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
		Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryComments}, Limit: 20},
	})
	if err != nil {
		t.Fatalf("GetIssueActivity() error = %v", err)
	}
	if len(full.Items) != 2 || full.Items[0].Comment == nil || full.Items[0].Comment.ID != newerID || full.Items[1].Comment == nil || full.Items[1].Comment.ID != olderID {
		t.Fatalf("comment order = %#v, want newer (chronologically later) before older under ORDER BY occurred_at DESC", full.Items)
	}

	first, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
		Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryComments}, Limit: 1},
	})
	if err != nil {
		t.Fatalf("first page error = %v", err)
	}
	if len(first.Items) != 1 || first.Items[0].Comment == nil || first.Items[0].Comment.ID != newerID {
		t.Fatalf("first page = %#v, want the newer fractional comment", first.Items)
	}
	if !first.HasMore || first.NextCursor == nil {
		t.Fatalf("first page has_more=%v next_cursor=%v, want has_more=true and a cursor", first.HasMore, first.NextCursor)
	}

	second, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
		Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryComments}, Limit: 1, Cursor: *first.NextCursor},
	})
	if err != nil {
		t.Fatalf("second page error = %v", err)
	}
	if len(second.Items) != 1 || second.Items[0].Comment == nil || second.Items[0].Comment.ID != olderID {
		t.Fatalf("second page = %#v, want the older whole-second comment (cursor continuation must not skip or repeat it)", second.Items)
	}
	if second.HasMore || second.NextCursor != nil {
		t.Fatalf("second page has_more=%v next_cursor=%v, want no further page", second.HasMore, second.NextCursor)
	}
}

func TestActivityFullUnionPlanScopesArtifactsAndNotes(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	if err := seedActivityFixture(t, db, issue.ID, now); err != nil {
		t.Fatal(err)
	}
	arms := []string{
		`SELECT 'comment' AS entity_type, comments.id AS entity_id, comments.created_at AS occurred_at, 1 AS type_rank, comments.id AS sort_id FROM comments WHERE comments.issue_id = ?`,
		`SELECT 'decision' AS entity_type, decisions.id AS entity_id, decisions.created_at AS occurred_at, 2 AS type_rank, decisions.id AS sort_id FROM decisions WHERE decisions.issue_id = ?`,
		`SELECT 'review' AS entity_type, review_requests.id AS entity_id, review_requests.created_at AS occurred_at, 3 AS type_rank, review_requests.id AS sort_id FROM review_requests WHERE review_requests.issue_id = ?`,
		`SELECT 'attempt' AS entity_type, work_attempts.id AS entity_id, work_attempts.started_at AS occurred_at, 4 AS type_rank, work_attempts.id AS sort_id FROM work_attempts WHERE work_attempts.issue_id = ?`,
		`SELECT 'attempt_note' AS entity_type, attempt_notes.id AS entity_id, attempt_notes.created_at AS occurred_at, 5 AS type_rank, attempt_notes.id AS sort_id FROM work_attempts CROSS JOIN attempt_notes ON attempt_notes.attempt_id = work_attempts.id WHERE work_attempts.issue_id = ?`,
		`SELECT 'event' AS entity_type, CAST(issue_events.id AS TEXT) AS entity_id, issue_events.created_at AS occurred_at, 6 AS type_rank, printf('%020d', issue_events.id) AS sort_id FROM issue_events WHERE issue_events.issue_id = ?`,
		`SELECT 'artifact' AS entity_type, artifacts.id AS entity_id, artifacts.created_at AS occurred_at, 7 AS type_rank, artifacts.id AS sort_id FROM artifacts WHERE artifacts.issue_id = ?`,
		`SELECT 'gate_evidence' AS entity_type, gate_evidence.id AS entity_id, gate_evidence.updated_at AS occurred_at, 8 AS type_rank, gate_evidence.id AS sort_id FROM gate_evidence WHERE gate_evidence.issue_id = ?`,
		`SELECT 'reservation' AS entity_type, resource_reservations.id AS entity_id, COALESCE(resource_reservations.released_at, resource_reservations.created_at) AS occurred_at, 9 AS type_rank, resource_reservations.id AS sort_id FROM resource_reservations WHERE resource_reservations.issue_id = ?`,
	}
	statement := "EXPLAIN QUERY PLAN SELECT entity_type, entity_id, occurred_at, type_rank, sort_id FROM (" +
		strings.Join(arms, " UNION ALL ") + ") AS activity ORDER BY occurred_at DESC, type_rank ASC, sort_id ASC LIMIT ?"
	args := make([]any, len(arms)+1)
	for i := range arms {
		args[i] = issue.ID
	}
	args[len(arms)] = 21
	var plan strings.Builder
	if err := db.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		rows, err := query.QueryContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				return err
			}
			plan.WriteString(detail)
			plan.WriteByte('\n')
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	for _, index := range []string{"idx_artifacts_issue_created_id", "idx_attempts_issue_started", "idx_attempt_notes_attempt_created_id"} {
		if !strings.Contains(plan.String(), index) {
			t.Errorf("full UNION plan missing %s:\n%s", index, plan.String())
		}
	}
	for _, scan := range []string{"SCAN artifacts", "SCAN attempt_notes"} {
		if strings.Contains(plan.String(), scan) {
			t.Errorf("full UNION plan contains unscoped %s:\n%s", scan, plan.String())
		}
	}
}

func TestActivityIndexedNotesAcrossAttemptsAndArtifactTieCursors(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	stamp := sqlite.FormatStorageTime(now)
	attempts := []string{"01ARZ3NDEKTSV4RRFFQ69G5FD1", "01ARZ3NDEKTSV4RRFFQ69G5FD2"}
	notes := []string{"01ARZ3NDEKTSV4RRFFQ69G5FD3", "01ARZ3NDEKTSV4RRFFQ69G5FD4"}
	artifacts := []string{"01ARZ3NDEKTSV4RRFFQ69G5FD5", "01ARZ3NDEKTSV4RRFFQ69G5FD6"}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		for i := range attempts {
			if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start,
				lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at)
				VALUES (?, ?, 'work', 'completed', 1, 0, X'01', ?, ?, ?, ?)`, attempts[i], issue.ID, stamp, stamp, stamp, stamp); err != nil {
				return err
			}
			// Reverse note-to-attempt identity order to exercise sorting across attempts.
			if _, err := tx.ExecContext(ctx, `INSERT INTO attempt_notes(id, attempt_id, kind, content, important, created_at)
				VALUES (?, ?, 'progress', 'note', 0, ?)`, notes[1-i], attempts[i], stamp); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(id, issue_id, type, uri, created_at)
				VALUES (?, ?, 'file', 'uri', ?)`, artifacts[i], issue.ID, stamp); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var cursor string
	var got []string
	for i := 0; i < 4; i++ {
		page, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
			Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{
				domain.ActivityCategoryAttemptNotes, domain.ActivityCategoryArtifacts,
			}, Limit: 1, Cursor: cursor},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("page %d = %+v", i, page)
		}
		got = append(got, page.Items[0].EntityID)
		if i < 3 {
			if !page.HasMore || page.NextCursor == nil {
				t.Fatalf("page %d missing continuation: %+v", i, page)
			}
			cursor = *page.NextCursor
		} else if page.HasMore || page.NextCursor != nil {
			t.Fatalf("final page has continuation: %+v", page)
		}
	}
	if want := []string{notes[0], notes[1], artifacts[0], artifacts[1]}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tied activity ids = %v, want %v", got, want)
	}
}

func TestActivityEventCursorUsesNumericSequenceAtEqualTime(t *testing.T) {
	db, _, issue, now := newActivityTestFixture(t)
	repository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		for i := 0; i < 10; i++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at)
				VALUES (?, 'activity_event', '{}', ?)`, issue.ID, sqlite.FormatStorageTime(now)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var cursor string
	var ids []int
	for {
		page, err := repository.GetIssueActivity(context.Background(), ports.GetIssueActivityCommand{
			Input: domain.GetIssueActivityInput{IssueID: issue.ID, Types: []domain.ActivityCategory{domain.ActivityCategoryEvents}, Limit: 1, Cursor: cursor},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 || page.Items[0].Event == nil {
			t.Fatalf("event page = %+v", page)
		}
		ids = append(ids, int(page.Items[0].Event.ID))
		if !page.HasMore {
			if page.NextCursor != nil {
				t.Fatalf("terminal event page has cursor: %+v", page)
			}
			break
		}
		if page.NextCursor == nil {
			t.Fatalf("event page missing cursor: %+v", page)
		}
		cursor = *page.NextCursor
	}
	if len(ids) < 10 {
		t.Fatalf("event ids = %v, want at least 10", ids)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] != ids[i-1]+1 {
			t.Fatalf("event ids = %v, want numeric ascending order", ids)
		}
	}
}

func seedActivityFixture(t *testing.T, db *sqlite.DB, issueID string, now time.Time) error {
	t.Helper()
	timestamp := sqlite.FormatStorageTime(now)
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, ?, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FA2", issueID, "first", timestamp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO decisions(id, issue_id, title, summary, content, status, created_at) VALUES (?, ?, 'decision', 'decision', 'decision', 'active', ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FA3", issueID, timestamp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary) VALUES (?, ?, 'work', 'completed', 1, 0, ?, ?, ?, ?, ?, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FA4", issueID, []byte{1, 2, 3}, timestamp, timestamp, timestamp, timestamp, "done", "finished"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO attempt_notes(id, attempt_id, kind, content, important, created_at) VALUES (?, ?, 'progress', 'note', 1, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FA5", "01ARZ3NDEKTSV4RRFFQ69G5FA4", timestamp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at) VALUES (?, 'activity_event', ?, ?)`, issueID, `{"kind":"event"}`, timestamp); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO artifacts(id, issue_id, attempt_id, type, uri, title, metadata, created_at) VALUES (?, ?, ?, 'file', 'artifact.txt', 'title', ?, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FA6", issueID, "01ARZ3NDEKTSV4RRFFQ69G5FA4", `{"name":"artifact"}`, timestamp)
		return err
	})
}

func newActivityTestFixture(t *testing.T) (*sqlite.DB, string, domain.Issue, time.Time) {
	t.Helper()
	now := time.Date(2026, 7, 14, 10, 11, 12, 123_000_000, time.FixedZone("test", 2*60*60)).UTC()
	dbPath := filepath.Join(t.TempDir(), "activity.db")
	db := openTestDB(t, dbPath, true)
	fakeClock := clock.NewFakeClock(now)
	if _, err := migrations.Migrate(context.Background(), db, fakeClock); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`, activityTestProjectID, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	repository, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatalf("sqlite.NewIssueRepository() error = %v", err)
	}
	generator, err := ids.NewGenerator(fakeClock, rand.Reader)
	if err != nil {
		t.Fatalf("NewGenerator() error = %v", err)
	}
	service, err := application.NewIssueService(repository, fakeClock, generator)
	if err != nil {
		t.Fatalf("NewIssueService() error = %v", err)
	}
	result, err := service.CreateIssue(context.Background(), domain.CreateIssueInput{Type: domain.TypeTask, Title: "activity"})
	if err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	return db, dbPath, result.Issue, now
}

func openTestDB(t *testing.T, path string, addCleanup bool) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if addCleanup {
		t.Cleanup(func() {
			if err := db.Close(context.Background()); err != nil {
				t.Errorf("Close() error = %v", err)
			}
		})
	}
	return db
}

func activityEntityTypes(items []domain.ActivityItem) []domain.ActivityEntityType {
	result := make([]domain.ActivityEntityType, len(items))
	for index, item := range items {
		result[index] = item.EntityType
	}
	return result
}

func expectedActivityEntityTypeByCategory(category domain.ActivityCategory) domain.ActivityEntityType {
	switch category {
	case domain.ActivityCategoryComments:
		return domain.ActivityEntityTypeComment
	case domain.ActivityCategoryDecisions:
		return domain.ActivityEntityTypeDecision
	case domain.ActivityCategoryAttempts:
		return domain.ActivityEntityTypeAttempt
	case domain.ActivityCategoryAttemptNotes:
		return domain.ActivityEntityTypeAttemptNote
	case domain.ActivityCategoryEvents:
		return domain.ActivityEntityTypeEvent
	case domain.ActivityCategoryArtifacts:
		return domain.ActivityEntityTypeArtifact
	default:
		return ""
	}
}

func encodeCursor(t *testing.T, payload activityTestCursor, version int) string {
	t.Helper()
	raw, err := json.Marshal(struct {
		Version int                `json:"version"`
		Payload activityTestCursor `json:"payload"`
	}{Version: version, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func TestActivityCursorPushdownParityAcrossAllNineTypesAndEventIDOrder(t *testing.T) {
	ctx := context.Background()
	db, _, issue, now := newActivityTestFixture(t)
	issueID := issue.ID
	stamp := sqlite.FormatStorageTime(now)
	targetID := "01ARZ3NDEKTSV4RRFFQ69G5E01"
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5E02"
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, 'c1', ?)`, []any{"01ARZ3NDEKTSV4RRFFQ69G5E11", issueID, stamp}},
			{`INSERT INTO decisions(id, issue_id, title, summary, content, status, created_at) VALUES (?, ?, 'd1', 's', 'c', 'active', ?)`, []any{"01ARZ3NDEKTSV4RRFFQ69G5E12", issueID, stamp}},
			{`INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary) VALUES (?, ?, 'work', 'completed', 1, 0, X'01', ?, ?, ?, ?, 'done')`, []any{attemptID, issueID, stamp, stamp, stamp, stamp}},
			{`INSERT INTO attempt_notes(id, attempt_id, kind, content, important, created_at) VALUES (?, ?, 'progress', 'n1', 0, ?)`, []any{"01ARZ3NDEKTSV4RRFFQ69G5E13", attemptID, stamp}},
			{`INSERT INTO artifacts(id, issue_id, attempt_id, type, uri, created_at) VALUES (?, ?, ?, 'file', 'a.go', ?)`, []any{"01ARZ3NDEKTSV4RRFFQ69G5E14", issueID, attemptID, stamp}},
			{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at) VALUES (?, ?, 1, 0, '[]', '["implementation"]', 1, ?)`, []any{targetID, issueID, stamp}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at) VALUES (?, ?, ?, 1, 0, '[]', '["implementation"]', 'open', 1, ?)`, []any{"01ARZ3NDEKTSV4RRFFQ69G5E15", targetID, issueID, stamp}},
			{`INSERT INTO gate_evidence(id, attempt_id, issue_id, key, result, summary, artifact_ids_json, version, created_at, updated_at) VALUES (?, ?, ?, 'tests', 'satisfied', 'ok', '[]', 1, ?, ?)`, []any{"01ARZ3NDEKTSV4RRFFQ69G5E16", attemptID, issueID, stamp, stamp}},
			{`INSERT INTO resource_reservations(id, issue_id, attempt_id, kind, display_value, comparison_value, normalized_json, status, version, created_at, released_at, release_reason) VALUES (?, ?, ?, 'file', 'f.go', 'f.go', '{"kind":"file","path":"f.go"}', 'released', 1, ?, ?, 'explicit')`, []any{"01ARZ3NDEKTSV4RRFFQ69G5E17", issueID, attemptID, stamp, stamp}},
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s.q, s.args...); err != nil {
				return err
			}
		}
		// Seed 12 events at the same timestamp to verify integer ID comparison across 9 -> 10.
		for i := 1; i <= 12; i++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at, source) VALUES (?, 'issue_updated', '{}', ?, 'issue')`, issueID, stamp); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	repo, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	full, err := repo.GetIssueActivity(ctx, ports.GetIssueActivityCommand{
		Input: domain.GetIssueActivityInput{IssueID: issueID, Limit: 50},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Items) != 21 {
		t.Fatalf("full activity count = %d, want 21 (8 non-event + 13 events)", len(full.Items))
	}
	itemKey := func(item domain.ActivityItem) string {
		switch item.EntityType {
		case domain.ActivityEntityTypeComment:
			return "comment:" + item.Comment.ID
		case domain.ActivityEntityTypeDecision:
			return "decision:" + item.Decision.ID
		case domain.ActivityEntityTypeReview:
			return "review:" + item.Review.ID
		case domain.ActivityEntityTypeAttempt:
			return "attempt:" + item.Attempt.ID
		case domain.ActivityEntityTypeAttemptNote:
			return "attempt_note:" + item.AttemptNote.ID
		case domain.ActivityEntityTypeEvent:
			return fmt.Sprintf("event:%d", item.Event.ID)
		case domain.ActivityEntityTypeArtifact:
			return "artifact:" + item.Artifact.ID
		case domain.ActivityEntityTypeGateEvidence:
			return "gate_evidence:" + item.GateEvidence.ID
		case domain.ActivityEntityTypeReservation:
			return "reservation:" + item.Reservation.ID
		default:
			return string(item.EntityType)
		}
	}
	want := make([]string, len(full.Items))
	for i, item := range full.Items {
		want[i] = itemKey(item)
	}
	for _, pageSize := range []int{1, 2, 5} {
		var got []string
		cursor := ""
		for {
			page, err := repo.GetIssueActivity(ctx, ports.GetIssueActivityCommand{
				Input: domain.GetIssueActivityInput{IssueID: issueID, Limit: pageSize, Cursor: cursor},
			})
			if err != nil {
				t.Fatalf("pageSize=%d cursor=%q error = %v", pageSize, cursor, err)
			}
			for _, item := range page.Items {
				got = append(got, itemKey(item))
			}
			if !page.HasMore {
				break
			}
			if page.NextCursor == nil || *page.NextCursor == "" {
				t.Fatalf("pageSize=%d missing next cursor", pageSize)
			}
			cursor = *page.NextCursor
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("pageSize=%d order mismatch:\ngot:  %v\nwant: %v", pageSize, got, want)
		}
	}
}
