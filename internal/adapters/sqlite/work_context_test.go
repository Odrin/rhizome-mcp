package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/ports"

	_ "modernc.org/sqlite"
)

func TestWorkContextRepositoryRejectsNilDatabase(t *testing.T) {
	_, err := sqlite.NewWorkContextRepository(nil)
	assertDomainCode(t, err, domain.CodeStorageConfiguration)
}

func TestWorkContextRepositoryUsesCanonicalAndDisplayIssueIDs(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	canonicalResult, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if canonicalResult.Issue.ID != target.ID {
		t.Fatalf("issue id = %q, want %q", canonicalResult.Issue.ID, target.ID)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: fmt.Sprintf("ISSUE-%d", target.SequenceNo)}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.Issue.ID != target.ID {
		t.Fatalf("issue id = %q, want %q", result.Issue.ID, target.ID)
	}
	if result.Issue.DisplayID != fmt.Sprintf("ISSUE-%d", target.SequenceNo) {
		t.Fatalf("display id = %q, want %q", result.Issue.DisplayID, fmt.Sprintf("ISSUE-%d", target.SequenceNo))
	}

	_, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: "ISSUE-999"}, Now: now})
	assertDomainCode(t, err, domain.CodeIssueNotFound)
}

func TestWorkContextRepositoryCompactDefaultProjection(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	description := "target description"
	acceptance := "target acceptance"
	if err := seedIssueWithContent(t, db, target.ID, target.SequenceNo, domain.StatusReady, target.Title, &description, &acceptance, now); err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", 2, domain.StatusReady, "blocker", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedBlocksRelation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", target.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := seedActiveAttempt(t, db, target.ID, now.Add(1*time.Minute), now.Add(2*time.Minute), now); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.Issue.Description == nil || *result.Issue.Description != description {
		t.Fatalf("issue description = %#v, want %q", result.Issue.Description, description)
	}
	if result.Issue.AcceptanceCriteria == nil || *result.Issue.AcceptanceCriteria != acceptance {
		t.Fatalf("issue acceptance criteria = %#v, want %q", result.Issue.AcceptanceCriteria, acceptance)
	}
	if result.Issue.EffectiveStatus != domain.EffectiveStatusInProgress {
		t.Fatalf("effective status = %q, want %q", result.Issue.EffectiveStatus, domain.EffectiveStatusInProgress)
	}
	if result.Issue.UnresolvedBlockerCount != 1 {
		t.Fatalf("unresolved blocker count = %d, want 1", result.Issue.UnresolvedBlockerCount)
	}
	if !result.Issue.IsBlocked {
		t.Fatal("issue should be blocked")
	}
	if result.Blockers == nil || len(result.Blockers) != 1 {
		t.Fatalf("len(blockers) = %d, want 1", len(result.Blockers))
	}
	if result.Decisions == nil || len(result.Decisions) != 0 {
		t.Fatalf("len(decisions) = %d, want 0", len(result.Decisions))
	}
	if result.Warnings == nil || len(result.Warnings) != 0 {
		t.Fatalf("len(warnings) = %d, want 0", len(result.Warnings))
	}
	if result.ParentEpic != nil {
		t.Fatalf("parent epic = %#v, want nil", result.ParentEpic)
	}
	if result.ProjectInstructions != nil {
		t.Fatalf("project instructions = %#v, want nil", result.ProjectInstructions)
	}
	if result.PreviousAttempt != nil {
		t.Fatalf("previous attempt = %#v, want nil", result.PreviousAttempt)
	}
	if result.Checkpoint != nil {
		t.Fatalf("checkpoint = %#v, want nil", result.Checkpoint)
	}
	if result.Relations == nil || len(result.Relations) != 0 {
		t.Fatalf("len(relations) = %d, want 0", len(result.Relations))
	}
	if result.RecentComments == nil || len(result.RecentComments) != 0 {
		t.Fatalf("len(recent comments) = %d, want 0", len(result.RecentComments))
	}
	if result.RecentAttemptNotes == nil || len(result.RecentAttemptNotes) != 0 {
		t.Fatalf("len(recent attempt notes) = %d, want 0", len(result.RecentAttemptNotes))
	}
	if result.TruncatedSections == nil || len(result.TruncatedSections) != 0 {
		t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
	}
}

func TestWorkContextRepositoryLoadsRelationsWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	generator := newTestULIDGenerator(t, now)
	nextID := func() string {
		id, err := generator.New()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	relatedIssueAID := nextID()
	relatedIssueBID := nextID()
	relatedIssueCID := nextID()
	parentEpicID := nextID()
	for _, issue := range []struct {
		id         string
		sequenceNo int64
		title      string
	}{
		{id: relatedIssueAID, sequenceNo: 2, title: "alpha"},
		{id: relatedIssueBID, sequenceNo: 3, title: "beta"},
		{id: relatedIssueCID, sequenceNo: 4, title: "gamma"},
		{id: parentEpicID, sequenceNo: 5, title: "parent epic"},
	} {
		if err := seedIssue(t, db, issue.id, issue.sequenceNo, domain.StatusReady, issue.title, nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, parentEpicID, target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, target.ID, relatedIssueAID, domain.RelationTypeBlocks, nextID(), now); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, relatedIssueBID, target.ID, domain.RelationTypeRelatedTo, nextID(), now); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, target.ID, relatedIssueCID, domain.RelationTypeDuplicates, nextID(), now); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Relations) != 0 {
		t.Fatalf("len(relations) = %d, want 0", len(result.Relations))
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeRelations}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Relations) != 3 {
		t.Fatalf("len(relations) = %d, want 3", len(result.Relations))
	}
	wantTypes := []domain.RelationType{domain.RelationTypeBlocks, domain.RelationTypeDuplicates, domain.RelationTypeRelatedTo}
	gotTypes := make([]domain.RelationType, len(result.Relations))
	for index, relation := range result.Relations {
		gotTypes[index] = relation.Type
	}
	if !reflect.DeepEqual(gotTypes, wantTypes) {
		t.Fatalf("relation types = %v, want %v", gotTypes, wantTypes)
	}
	if result.Relations[0].SourceIssueID != target.ID || result.Relations[0].TargetIssueID != relatedIssueAID {
		t.Fatalf("first relation endpoints = %q -> %q, want %q -> %q", result.Relations[0].SourceIssueID, result.Relations[0].TargetIssueID, target.ID, relatedIssueAID)
	}
	if result.Relations[1].SourceIssueID != target.ID || result.Relations[1].TargetIssueID != relatedIssueCID {
		t.Fatalf("second relation endpoints = %q -> %q, want %q -> %q", result.Relations[1].SourceIssueID, result.Relations[1].TargetIssueID, target.ID, relatedIssueCID)
	}
	wantSourceID, wantTargetID := relatedIssueBID, target.ID
	if wantSourceID > wantTargetID {
		wantSourceID, wantTargetID = wantTargetID, wantSourceID
	}
	if result.Relations[2].SourceIssueID != wantSourceID || result.Relations[2].TargetIssueID != wantTargetID {
		t.Fatalf("third relation endpoints = %q -> %q, want %q -> %q", result.Relations[2].SourceIssueID, result.Relations[2].TargetIssueID, wantSourceID, wantTargetID)
	}
	if result.Relations[0].CreatedAt.IsZero() || result.Relations[1].CreatedAt.IsZero() || result.Relations[2].CreatedAt.IsZero() {
		t.Fatal("relations should preserve created_at timestamps")
	}
	if result.ParentEpic != nil {
		t.Fatalf("parent epic = %#v, want nil", result.ParentEpic)
	}
}

func TestWorkContextRepositoryReturnsCorruptOnMalformedRelation(t *testing.T) {
	db, dbPath, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	generator := newTestULIDGenerator(t, now)
	relatedIssueID, err := generator.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, db, relatedIssueID, 2, domain.StatusReady, "related", nil, nil, now); err != nil {
		t.Fatal(err)
	}

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	if _, err := rawDB.ExecContext(context.Background(), `INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_at) VALUES (?, ?, ?, ?, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FB1", "not-a-ulid", target.ID, domain.RelationTypeBlocks, sqlite.FormatStorageTime(now)); err != nil {
		t.Fatal(err)
	}

	_, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeRelations}}, Now: now})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
}

func TestWorkContextRepositoryLoadsRelatedIssueSummariesWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	generator := newTestULIDGenerator(t, now)
	nextID := func() string {
		id, err := generator.New()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	relatedIssueAID := nextID()
	relatedIssueBID := nextID()
	relatedIssueCID := nextID()
	relatedIssueDID := nextID()
	parentEpicID := nextID()
	for _, issue := range []struct {
		id         string
		sequenceNo int64
		title      string
	}{
		{id: relatedIssueAID, sequenceNo: 3, title: "alpha"},
		{id: relatedIssueBID, sequenceNo: 2, title: "beta"},
		{id: relatedIssueCID, sequenceNo: 4, title: "gamma"},
		{id: relatedIssueDID, sequenceNo: 5, title: "delta"},
		{id: parentEpicID, sequenceNo: 6, title: "parent epic"},
	} {
		if err := seedIssue(t, db, issue.id, issue.sequenceNo, domain.StatusReady, issue.title, nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := seedActiveAttempt(t, db, relatedIssueBID, now.Add(2*time.Minute), now.Add(1*time.Minute), now); err != nil {
		t.Fatal(err)
	}
	if err := seedArchivedIssue(t, db, relatedIssueDID, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, parentEpicID, target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, relatedIssueAID, target.ID, domain.RelationTypeBlocks, nextID(), now); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, target.ID, relatedIssueBID, domain.RelationTypeRelatedTo, nextID(), now); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, target.ID, relatedIssueCID, domain.RelationTypeDuplicates, nextID(), now); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, target.ID, relatedIssueDID, domain.RelationTypeBlocks, nextID(), now); err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, target.ID, relatedIssueAID, domain.RelationTypeRelatedTo, nextID(), now); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.RelatedIssueSummaries) != 0 {
		t.Fatalf("len(related issue summaries) = %d, want 0", len(result.RelatedIssueSummaries))
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.RelatedIssueSummaries) != 4 {
		t.Fatalf("len(related issue summaries) = %d, want 4", len(result.RelatedIssueSummaries))
	}
	wantIDs := []string{relatedIssueBID, relatedIssueAID, relatedIssueCID, relatedIssueDID}
	gotIDs := make([]string, len(result.RelatedIssueSummaries))
	for index, summary := range result.RelatedIssueSummaries {
		gotIDs[index] = summary.ID
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("related summary ids = %v, want %v", gotIDs, wantIDs)
	}
	if result.RelatedIssueSummaries[0].EffectiveStatus != domain.EffectiveStatusInProgress {
		t.Fatalf("effective status = %q, want %q", result.RelatedIssueSummaries[0].EffectiveStatus, domain.EffectiveStatusInProgress)
	}
	for _, summary := range result.RelatedIssueSummaries {
		if summary.ID == target.ID || summary.ID == parentEpicID {
			t.Fatalf("summary should not include target or parent epic: %#v", summary)
		}
	}
}

func TestWorkContextRepositoryBoundsRelatedIssueSummaries(t *testing.T) {
	generator := newTestULIDGenerator(t, time.Date(2026, 7, 14, 10, 11, 12, 123_000_000, time.UTC))
	nextID := func() string {
		id, err := generator.New()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	t.Run("custom limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		for index := 0; index < 2; index++ {
			issueID := nextID()
			if err := seedIssue(t, db, issueID, int64(index+2), domain.StatusReady, fmt.Sprintf("issue-%d", index), nil, nil, now); err != nil {
				t.Fatal(err)
			}
			if err := seedRelation(t, db, target.ID, issueID, domain.RelationTypeRelatedTo, nextID(), now); err != nil {
				t.Fatal(err)
			}
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries}, Limits: map[domain.WorkContextInclude]int{domain.WorkContextIncludeRelatedIssueSummaries: 1}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.RelatedIssueSummaries) != 1 {
			t.Fatalf("len(related issue summaries) = %d, want 1", len(result.RelatedIssueSummaries))
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries}) {
			t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries})
		}
	})

	t.Run("default limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		for index := 0; index < 21; index++ {
			issueID := nextID()
			if err := seedIssue(t, db, issueID, int64(index+2), domain.StatusReady, fmt.Sprintf("issue-%d", index), nil, nil, now); err != nil {
				t.Fatal(err)
			}
			if err := seedRelation(t, db, target.ID, issueID, domain.RelationTypeRelatedTo, nextID(), now); err != nil {
				t.Fatal(err)
			}
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.RelatedIssueSummaries) != 20 {
			t.Fatalf("len(related issue summaries) = %d, want 20", len(result.RelatedIssueSummaries))
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries}) {
			t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries})
		}
	})

	t.Run("at limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		for index := 0; index < 20; index++ {
			issueID := nextID()
			if err := seedIssue(t, db, issueID, int64(index+2), domain.StatusReady, fmt.Sprintf("issue-%d", index), nil, nil, now); err != nil {
				t.Fatal(err)
			}
			if err := seedRelation(t, db, target.ID, issueID, domain.RelationTypeRelatedTo, nextID(), now); err != nil {
				t.Fatal(err)
			}
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeRelatedIssueSummaries}, Limits: map[domain.WorkContextInclude]int{domain.WorkContextIncludeRelatedIssueSummaries: 20}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.RelatedIssueSummaries) != 20 {
			t.Fatalf("len(related issue summaries) = %d, want 20", len(result.RelatedIssueSummaries))
		}
		if result.Truncated {
			t.Fatal("truncated should be false")
		}
		if len(result.TruncatedSections) != 0 {
			t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
		}
	})
}

func TestWorkContextRepositoryLoadsRecentCommentsAndAttemptNotesWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	otherIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	if err := seedIssue(t, db, otherIssueID, 2, domain.StatusReady, "other issue", nil, nil, now); err != nil {
		t.Fatal(err)
	}

	commentIDs := []string{
		"01ARZ3NDEKTSV4RRFFQ69G5FB1",
		"01ARZ3NDEKTSV4RRFFQ69G5FB2",
		"01ARZ3NDEKTSV4RRFFQ69G5FB3",
	}
	if err := seedComment(t, db, commentIDs[2], target.ID, "older comment", now.Add(1*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedComment(t, db, commentIDs[1], target.ID, "second tied comment", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedComment(t, db, commentIDs[0], target.ID, "first tied comment", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedComment(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB4", otherIssueID, "other issue comment", now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}

	statuses := []domain.AttemptStatus{
		domain.AttemptStatusActive,
		domain.AttemptStatusCompleted,
		domain.AttemptStatusFailed,
		domain.AttemptStatusInterrupted,
		domain.AttemptStatusExpired,
		domain.AttemptStatusCancelled,
	}
	attemptIDs := []string{
		"01ARZ3NDEKTSV4RRFFQ69G5FC1",
		"01ARZ3NDEKTSV4RRFFQ69G5FC2",
		"01ARZ3NDEKTSV4RRFFQ69G5FC3",
		"01ARZ3NDEKTSV4RRFFQ69G5FC4",
		"01ARZ3NDEKTSV4RRFFQ69G5FC5",
		"01ARZ3NDEKTSV4RRFFQ69G5FC6",
	}
	noteIDs := []string{
		"01ARZ3NDEKTSV4RRFFQ69G5FD1",
		"01ARZ3NDEKTSV4RRFFQ69G5FD2",
		"01ARZ3NDEKTSV4RRFFQ69G5FD3",
		"01ARZ3NDEKTSV4RRFFQ69G5FD4",
		"01ARZ3NDEKTSV4RRFFQ69G5FD5",
		"01ARZ3NDEKTSV4RRFFQ69G5FD6",
	}
	for index, status := range statuses {
		var finishedAt *time.Time
		if status != domain.AttemptStatusActive {
			finishedAt = timePtr(now.Add(time.Duration(index+1) * time.Minute))
		}
		if err := seedAttempt(t, db, attemptIDs[index], target.ID, status, now.Add(time.Hour), now, finishedAt, now); err != nil {
			t.Fatal(err)
		}
		createdAt := now.Add(time.Duration(6-index) * time.Minute)
		if index == 1 {
			createdAt = now.Add(6 * time.Minute)
		}
		if err := seedNote(t, db, noteIDs[index], attemptIDs[index], domain.AttemptNoteKindProgress, fmt.Sprintf("note-%d", index), createdAt); err != nil {
			t.Fatal(err)
		}
	}
	otherAttemptID := "01ARZ3NDEKTSV4RRFFQ69G5FC7"
	if err := seedAttempt(t, db, otherAttemptID, otherIssueID, domain.AttemptStatusCompleted, now.Add(time.Hour), now, timePtr(now.Add(time.Minute)), now); err != nil {
		t.Fatal(err)
	}
	if err := seedNote(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FD7", otherAttemptID, domain.AttemptNoteKindWarning, "other issue note", now.Add(7*time.Minute)); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.RecentComments) != 0 || len(result.RecentAttemptNotes) != 0 {
		t.Fatalf("default recent sections = %d comments, %d notes; want empty", len(result.RecentComments), len(result.RecentAttemptNotes))
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{
		IssueID: target.ID,
		Include: []domain.WorkContextInclude{domain.WorkContextIncludeRecentComments, domain.WorkContextIncludeRecentAttemptNotes},
	}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	gotCommentIDs := make([]string, len(result.RecentComments))
	for index, comment := range result.RecentComments {
		gotCommentIDs[index] = comment.ID
	}
	if !reflect.DeepEqual(gotCommentIDs, commentIDs) {
		t.Fatalf("recent comment ids = %v, want %v", gotCommentIDs, commentIDs)
	}
	if result.RecentComments[0].Content != "first tied comment" {
		t.Fatalf("first comment content = %q, want %q", result.RecentComments[0].Content, "first tied comment")
	}
	gotNoteIDs := make([]string, len(result.RecentAttemptNotes))
	for index, note := range result.RecentAttemptNotes {
		gotNoteIDs[index] = note.ID
	}
	if !reflect.DeepEqual(gotNoteIDs, noteIDs) {
		t.Fatalf("recent attempt note ids = %v, want %v", gotNoteIDs, noteIDs)
	}
	for index, note := range result.RecentAttemptNotes {
		if note.AttemptID != attemptIDs[index] {
			t.Fatalf("note %d attempt id = %q, want %q", index, note.AttemptID, attemptIDs[index])
		}
	}
}

func TestWorkContextRepositoryBoundsRecentCommentsAndAttemptNotes(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	if err := seedAttempt(t, db, attemptID, target.ID, domain.AttemptStatusCompleted, now.Add(time.Hour), now, timePtr(now.Add(time.Minute)), now); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 3; index++ {
		suffix := index + 1
		if err := seedComment(t, db, fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ69G5FB%d", suffix), target.ID, fmt.Sprintf("comment-%d", index), now.Add(time.Duration(index)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := seedNote(t, db, fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ69G5FC%d", suffix), attemptID, domain.AttemptNoteKindFinding, fmt.Sprintf("note-%d", index), now.Add(time.Duration(index)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{
		IssueID: target.ID,
		Include: []domain.WorkContextInclude{
			domain.WorkContextIncludeRecentAttemptNotes,
			domain.WorkContextIncludeRecentComments,
		},
		Limits: map[domain.WorkContextInclude]int{
			domain.WorkContextIncludeRecentAttemptNotes: 1,
			domain.WorkContextIncludeRecentComments:     2,
		},
	}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.RecentAttemptNotes) != 1 || result.RecentAttemptNotes[0].Content != "note-2" {
		t.Fatalf("recent attempt notes = %#v, want newest note only", result.RecentAttemptNotes)
	}
	if len(result.RecentComments) != 2 || result.RecentComments[0].Content != "comment-2" || result.RecentComments[1].Content != "comment-1" {
		t.Fatalf("recent comments = %#v, want two newest comments", result.RecentComments)
	}
	if !result.Truncated {
		t.Fatal("truncated should be true")
	}
	wantSections := []domain.WorkContextInclude{
		domain.WorkContextIncludeRecentAttemptNotes,
		domain.WorkContextIncludeRecentComments,
	}
	if !reflect.DeepEqual(result.TruncatedSections, wantSections) {
		t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, wantSections)
	}
}

func TestWorkContextRepositoryReturnsCorruptOnMalformedRecentComment(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedComment(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB1", target.ID, "   ", now); err != nil {
		t.Fatal(err)
	}

	_, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{
		IssueID: target.ID,
		Include: []domain.WorkContextInclude{domain.WorkContextIncludeRecentComments},
	}, Now: now})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
}

func TestWorkContextRepositoryReturnsCorruptOnMalformedRecentAttemptNote(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	if err := seedAttempt(t, db, attemptID, target.ID, domain.AttemptStatusCompleted, now.Add(time.Hour), now, timePtr(now.Add(time.Minute)), now); err != nil {
		t.Fatal(err)
	}
	if err := seedNote(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB1", attemptID, domain.AttemptNoteKindProgress, "   ", now); err != nil {
		t.Fatal(err)
	}

	_, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{
		IssueID: target.ID,
		Include: []domain.WorkContextInclude{domain.WorkContextIncludeRecentAttemptNotes},
	}, Now: now})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
}

func TestWorkContextRepositoryLoadsRelationsAndRelatedSummariesTogether(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	generator := newTestULIDGenerator(t, now)
	relatedIssueID, err := generator.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, db, relatedIssueID, 2, domain.StatusReady, "related", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	relationID, err := generator.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := seedRelation(t, db, target.ID, relatedIssueID, domain.RelationTypeRelatedTo, relationID, now); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeRelations, domain.WorkContextIncludeRelatedIssueSummaries}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Relations) != 1 {
		t.Fatalf("len(relations) = %d, want 1", len(result.Relations))
	}
	if len(result.RelatedIssueSummaries) != 1 {
		t.Fatalf("len(related issue summaries) = %d, want 1", len(result.RelatedIssueSummaries))
	}
	if result.ParentEpic != nil {
		t.Fatalf("parent epic = %#v, want nil", result.ParentEpic)
	}
	if result.ProjectInstructions != nil {
		t.Fatalf("project instructions = %#v, want nil", result.ProjectInstructions)
	}
}

func TestWorkContextRepositoryLoadsParentEpicWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	parentID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	parentDescription := "parent description"
	parentAcceptance := "parent acceptance criteria"
	if err := seedIssueWithType(t, db, parentID, 2, domain.TypeEpic, domain.StatusReady, "parent epic", &parentDescription, &parentAcceptance, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, parentID, target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := seedActiveAttempt(t, db, parentID, now.Add(1*time.Minute), now.Add(2*time.Minute), now); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ParentEpic != nil {
		t.Fatalf("parent epic = %#v, want nil", result.ParentEpic)
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeParentEpic}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ParentEpic == nil {
		t.Fatal("parent epic was nil")
	}
	if result.ParentEpic.ID != parentID {
		t.Fatalf("parent epic id = %q, want %q", result.ParentEpic.ID, parentID)
	}
	if result.ParentEpic.Description == nil || *result.ParentEpic.Description != parentDescription {
		t.Fatalf("parent description = %#v, want %q", result.ParentEpic.Description, parentDescription)
	}
	if result.ParentEpic.AcceptanceCriteria == nil || *result.ParentEpic.AcceptanceCriteria != parentAcceptance {
		t.Fatalf("parent acceptance criteria = %#v, want %q", result.ParentEpic.AcceptanceCriteria, parentAcceptance)
	}
	if result.ParentEpic.EffectiveStatus != domain.EffectiveStatusInProgress {
		t.Fatalf("parent effective status = %q, want %q", result.ParentEpic.EffectiveStatus, domain.EffectiveStatusInProgress)
	}

	*result.ParentEpic.Description = "mutated parent description"
	*result.ParentEpic.AcceptanceCriteria = "mutated parent acceptance"
	second, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeParentEpic}}, Now: now})
	if err != nil {
		t.Fatalf("second GetWorkContext() error = %v", err)
	}
	if second.ParentEpic == nil || second.ParentEpic.Description == nil || *second.ParentEpic.Description != parentDescription {
		t.Fatalf("mutated parent description should not leak: %#v", second.ParentEpic)
	}
	if second.ParentEpic == nil || second.ParentEpic.AcceptanceCriteria == nil || *second.ParentEpic.AcceptanceCriteria != parentAcceptance {
		t.Fatalf("mutated parent acceptance should not leak: %#v", second.ParentEpic)
	}
}

func TestWorkContextRepositoryParentEpicIncludeWithNoParentReturnsNil(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeParentEpic}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ParentEpic != nil {
		t.Fatalf("parent epic = %#v, want nil", result.ParentEpic)
	}
}

func TestWorkContextRepositoryRejectsNonEpicParent(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	nonEpicParentID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	if err := seedIssueWithType(t, db, nonEpicParentID, 2, domain.TypeTask, domain.StatusReady, "non epic", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, nonEpicParentID, target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	_, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeParentEpic}}, Now: now})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
}

func TestWorkContextRepositoryLoadsProjectInstructionsWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	instructions := "follow the project instructions"
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE projects SET instructions = ? WHERE id = ?`, instructions, "01ARZ3NDEKTSV4RRFFQ69G5FAV")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ProjectInstructions != nil {
		t.Fatalf("project instructions = %#v, want nil", result.ProjectInstructions)
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeProjectInstructions}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ProjectInstructions == nil || *result.ProjectInstructions != instructions {
		t.Fatalf("project instructions = %#v, want %q", result.ProjectInstructions, instructions)
	}

	*result.ProjectInstructions = "mutated instructions"
	second, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeProjectInstructions}}, Now: now})
	if err != nil {
		t.Fatalf("second GetWorkContext() error = %v", err)
	}
	if second.ProjectInstructions == nil || *second.ProjectInstructions != instructions {
		t.Fatalf("mutated project instructions should not leak: %#v", second.ProjectInstructions)
	}
}

func TestWorkContextRepositoryProjectInstructionsIncludeWithNullInstructions(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE projects SET instructions = NULL WHERE id = ?`, "01ARZ3NDEKTSV4RRFFQ69G5FAV")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeProjectInstructions}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ProjectInstructions != nil {
		t.Fatalf("project instructions = %#v, want nil", result.ProjectInstructions)
	}
}

func TestWorkContextRepositoryLoadsParentEpicAndProjectInstructionsTogether(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	parentID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	parentDescription := "parent description"
	parentAcceptance := "parent acceptance criteria"
	if err := seedIssueWithType(t, db, parentID, 2, domain.TypeEpic, domain.StatusReady, "parent epic", &parentDescription, &parentAcceptance, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, parentID, target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE projects SET instructions = ? WHERE id = ?`, "project instructions", "01ARZ3NDEKTSV4RRFFQ69G5FAV")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeParentEpic, domain.WorkContextIncludeProjectInstructions}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ParentEpic == nil {
		t.Fatal("parent epic was nil")
	}
	if result.ProjectInstructions == nil || *result.ProjectInstructions != "project instructions" {
		t.Fatalf("project instructions = %#v, want %q", result.ProjectInstructions, "project instructions")
	}
}

func TestWorkContextRepositoryFiltersBlockersAndOrdersThem(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	blockerIDs := []string{"01ARZ3NDEKTSV4RRFFQ69G5FA1", "01ARZ3NDEKTSV4RRFFQ69G5FA2", "01ARZ3NDEKTSV4RRFFQ69G5FA3", "01ARZ3NDEKTSV4RRFFQ69G5FA4"}
	for index, id := range blockerIDs {
		sequenceNo := int64(index + 2)
		status := domain.StatusReady
		if id == "01ARZ3NDEKTSV4RRFFQ69G5FA3" {
			status = domain.StatusBlocked
		}
		if err := seedIssue(t, db, id, sequenceNo, status, "blocker", nil, nil, now); err != nil {
			t.Fatal(err)
		}
		if status == domain.StatusBlocked {
			if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
				_, err := tx.ExecContext(ctx, `UPDATE issues SET blocked_reason = ? WHERE id = ?`, "blocked reason", id)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := seedIssue(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA5", 8, domain.StatusReady, "archived", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA6", 9, domain.StatusDone, "done", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA7", 10, domain.StatusCancelled, "cancelled", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedArchivedIssue(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA5", now); err != nil {
		t.Fatal(err)
	}
	for _, sourceID := range []string{"01ARZ3NDEKTSV4RRFFQ69G5FA1", "01ARZ3NDEKTSV4RRFFQ69G5FA2", "01ARZ3NDEKTSV4RRFFQ69G5FA3", "01ARZ3NDEKTSV4RRFFQ69G5FA4", "01ARZ3NDEKTSV4RRFFQ69G5FA5", "01ARZ3NDEKTSV4RRFFQ69G5FA6", "01ARZ3NDEKTSV4RRFFQ69G5FA7"} {
		if err := seedBlocksRelation(t, db, sourceID, target.ID, now); err != nil {
			t.Fatal(err)
		}
	}
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Blockers) != 4 {
		t.Fatalf("len(blockers) = %d, want 4", len(result.Blockers))
	}
	wantIDs := []string{"01ARZ3NDEKTSV4RRFFQ69G5FA1", "01ARZ3NDEKTSV4RRFFQ69G5FA2", "01ARZ3NDEKTSV4RRFFQ69G5FA3", "01ARZ3NDEKTSV4RRFFQ69G5FA4"}
	if got := blockerIDsFrom(result.Blockers); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("blocker ids = %v, want %v", got, wantIDs)
	}
	if result.Issue.UnresolvedBlockerCount != 4 {
		t.Fatalf("unresolved blocker count = %d, want 4", result.Issue.UnresolvedBlockerCount)
	}
	if !result.Issue.IsBlocked {
		t.Fatal("issue should be blocked")
	}
	if result.Blockers[2].IsBlocked != true {
		t.Fatal("blocked blocker should remain blocked")
	}

	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET status = ?, blocked_reason = ? WHERE id = ?`, domain.StatusBlocked, "manual blocked reason", target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if !result.Issue.IsBlocked {
		t.Fatal("issue should remain blocked")
	}
	if result.Issue.UnresolvedBlockerCount != 4 {
		t.Fatalf("unresolved blocker count = %d, want 4", result.Issue.UnresolvedBlockerCount)
	}
}

func TestWorkContextRepositoryLoadsActiveIssueScopedDecisionSummaries(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA6", 2, domain.StatusReady, "other issue", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, stringPtr(target.ID), "01ARZ3NDEKTSV4RRFFQ69G5FA1", "active one", "summary one", "content one", domain.DecisionStatusActive, now.Add(1*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, stringPtr(target.ID), "01ARZ3NDEKTSV4RRFFQ69G5FA2", "active two", "summary two", "content two", domain.DecisionStatusActive, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, stringPtr(target.ID), "01ARZ3NDEKTSV4RRFFQ69G5FA3", "superseded", "summary three", "content three", domain.DecisionStatusSuperseded, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, stringPtr(target.ID), "01ARZ3NDEKTSV4RRFFQ69G5FA4", "rejected", "summary four", "content four", domain.DecisionStatusRejected, now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, nil, "01ARZ3NDEKTSV4RRFFQ69G5FA5", "global", "summary five", "content five", domain.DecisionStatusActive, now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, stringPtr("01ARZ3NDEKTSV4RRFFQ69G5FA6"), "01ARZ3NDEKTSV4RRFFQ69G5FA6", "other issue", "summary six", "content six", domain.DecisionStatusActive, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Decisions) != 2 {
		t.Fatalf("len(decisions) = %d, want 2", len(result.Decisions))
	}
	if got := result.Decisions[0].ID; got != "01ARZ3NDEKTSV4RRFFQ69G5FA2" {
		t.Fatalf("first decision id = %q, want %q", got, "01ARZ3NDEKTSV4RRFFQ69G5FA2")
	}
	if result.Decisions[0].Title != "active two" {
		t.Fatalf("decision title = %q, want %q", result.Decisions[0].Title, "active two")
	}
	if result.Decisions[0].Summary != "summary two" {
		t.Fatalf("decision summary = %q, want %q", result.Decisions[0].Summary, "summary two")
	}
}

func TestWorkContextRepositoryLoadsArtifactsWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	otherIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA6"
	if err := seedIssue(t, db, otherIssueID, 2, domain.StatusReady, "other issue", nil, nil, now); err != nil {
		t.Fatal(err)
	}

	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA7"
	if err := seedAttempt(t, db, attemptID, target.ID, domain.AttemptStatusActive, now.Add(10*time.Minute), now.Add(1*time.Second), nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	artifactAID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	artifactBID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	artifactCID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	artifactDID := "01ARZ3NDEKTSV4RRFFQ69G5FA4"

	createdAtA := now.Add(4 * time.Second)
	createdAtB := now.Add(4 * time.Second)
	createdAtC := now.Add(2 * time.Second)
	createdAtD := now.Add(5 * time.Second)

	titleA := "alpha title"
	titleC := "gamma title"
	metadataA := json.RawMessage(`{"name":"alpha"}`)
	metadataC := json.RawMessage(`{"name":"gamma"}`)
	if err := seedArtifact(t, db, artifactAID, target.ID, &attemptID, domain.ArtifactTypeFile, "notes/alpha.txt", &titleA, metadataA, createdAtA); err != nil {
		t.Fatal(err)
	}
	if err := seedArtifact(t, db, artifactBID, target.ID, nil, domain.ArtifactTypeFile, "notes/beta.txt", nil, nil, createdAtB); err != nil {
		t.Fatal(err)
	}
	if err := seedArtifact(t, db, artifactCID, target.ID, nil, domain.ArtifactTypeFile, "notes/gamma.txt", &titleC, metadataC, createdAtC); err != nil {
		t.Fatal(err)
	}
	if err := seedArtifact(t, db, artifactDID, otherIssueID, nil, domain.ArtifactTypeFile, "notes/other.txt", nil, nil, createdAtD); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Artifacts) != 0 {
		t.Fatalf("len(artifacts) = %d, want 0", len(result.Artifacts))
	}
	if result.Truncated {
		t.Fatal("default context should not be truncated")
	}
	if len(result.TruncatedSections) != 0 {
		t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeArtifacts}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Artifacts) != 3 {
		t.Fatalf("len(artifacts) = %d, want 3", len(result.Artifacts))
	}
	gotIDs := make([]string, len(result.Artifacts))
	for index, artifact := range result.Artifacts {
		gotIDs[index] = artifact.ID
	}
	wantIDs := []string{artifactAID, artifactBID, artifactCID}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("artifact ids = %v, want %v", gotIDs, wantIDs)
	}
	if result.Artifacts[0].AttemptID == nil || *result.Artifacts[0].AttemptID != attemptID {
		t.Fatalf("first artifact attempt id = %#v, want %q", result.Artifacts[0].AttemptID, attemptID)
	}
	if result.Artifacts[1].AttemptID != nil {
		t.Fatalf("second artifact attempt id = %#v, want nil", result.Artifacts[1].AttemptID)
	}
	if result.Artifacts[0].Title == nil || *result.Artifacts[0].Title != titleA {
		t.Fatalf("first artifact title = %#v, want %q", result.Artifacts[0].Title, titleA)
	}
	if !reflect.DeepEqual(result.Artifacts[0].Metadata, metadataA) {
		t.Fatalf("first artifact metadata = %s, want %s", result.Artifacts[0].Metadata, metadataA)
	}
	if result.Artifacts[1].Title != nil || result.Artifacts[1].Metadata != nil {
		t.Fatalf("second artifact should omit optional title and metadata: %#v %#v", result.Artifacts[1].Title, result.Artifacts[1].Metadata)
	}
	if result.Artifacts[2].Title == nil || *result.Artifacts[2].Title != titleC {
		t.Fatalf("third artifact title = %#v, want %q", result.Artifacts[2].Title, titleC)
	}
	if !reflect.DeepEqual(result.Artifacts[2].Metadata, metadataC) {
		t.Fatalf("third artifact metadata = %s, want %s", result.Artifacts[2].Metadata, metadataC)
	}
	if result.Truncated {
		t.Fatal("artifacts should not be truncated for this request")
	}
	if len(result.TruncatedSections) != 0 {
		t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
	}
}

func TestWorkContextRepositoryBoundsArtifacts(t *testing.T) {
	t.Run("custom limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := seedArtifact(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", target.ID, nil, domain.ArtifactTypeFile, "notes/one.txt", nil, nil, now.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := seedArtifact(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA2", target.ID, nil, domain.ArtifactTypeFile, "notes/two.txt", nil, nil, now.Add(1*time.Second)); err != nil {
			t.Fatal(err)
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeArtifacts}, Limits: map[domain.WorkContextInclude]int{domain.WorkContextIncludeArtifacts: 1}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.Artifacts) != 1 {
			t.Fatalf("len(artifacts) = %d, want 1", len(result.Artifacts))
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeArtifacts}) {
			t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeArtifacts})
		}
	})

	t.Run("default limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		generator := newTestULIDGenerator(t, now)
		nextID := func() string {
			id, err := generator.New()
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		for index := 0; index < domain.DefaultWorkContextArtifactLimit+1; index++ {
			createdAt := now.Add(time.Duration(index+1) * time.Second)
			if err := seedArtifact(t, db, nextID(), target.ID, nil, domain.ArtifactTypeFile, fmt.Sprintf("notes/%d.txt", index), nil, nil, createdAt); err != nil {
				t.Fatal(err)
			}
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeArtifacts}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.Artifacts) != domain.DefaultWorkContextArtifactLimit {
			t.Fatalf("len(artifacts) = %d, want %d", len(result.Artifacts), domain.DefaultWorkContextArtifactLimit)
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeArtifacts}) {
			t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeArtifacts})
		}
	})
}

// ISSUE-181: resource_reservations reports the issue's own reservations
// (active and released), newest first, and ActiveReservationCount is
// always populated regardless of include.
func TestWorkContextRepositoryLoadsResourceReservationsWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA7"
	if err := seedAttempt(t, db, attemptID, target.ID, domain.AttemptStatusActive, now.Add(10*time.Minute), now.Add(1*time.Second), nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	releasedAt := now.Add(3 * time.Second)
	releaseReason := domain.ReservationReleaseReasonExplicit
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB1", target.ID, attemptID, domain.ResourceKindFile, "a.go", domain.ReservationStatusReleased, now.Add(1*time.Second), &releasedAt, &releaseReason); err != nil {
		t.Fatal(err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB2", target.ID, attemptID, domain.ResourceKindFile, "b.go", domain.ReservationStatusActive, now.Add(4*time.Second), nil, nil); err != nil {
		t.Fatal(err)
	}

	// Default context: count is always populated, full rows are not.
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ActiveReservationCount != 1 {
		t.Fatalf("ActiveReservationCount = %d, want 1", result.ActiveReservationCount)
	}
	if len(result.ResourceReservations) != 0 {
		t.Fatalf("default context resource_reservations = %+v, want empty", result.ResourceReservations)
	}
	if !containsString(result.Warnings, "ACTIVE_RESERVATIONS_HELD") {
		t.Fatalf("warnings = %v, want ACTIVE_RESERVATIONS_HELD", result.Warnings)
	}

	// Explicit include: both active and released, newest first.
	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeResourceReservations}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.ResourceReservations) != 2 {
		t.Fatalf("len(resource_reservations) = %d, want 2", len(result.ResourceReservations))
	}
	if result.ResourceReservations[0].DisplayValue != "b.go" || result.ResourceReservations[0].Status != domain.ReservationStatusActive {
		t.Fatalf("first reservation = %+v, want active b.go", result.ResourceReservations[0])
	}
	if result.ResourceReservations[1].DisplayValue != "a.go" || result.ResourceReservations[1].Status != domain.ReservationStatusReleased {
		t.Fatalf("second reservation = %+v, want released a.go", result.ResourceReservations[1])
	}
	if result.Truncated {
		t.Fatal("resource_reservations should not be truncated for this request")
	}
}

func TestWorkContextRepositoryBoundsResourceReservations(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA7"
	if err := seedAttempt(t, db, attemptID, target.ID, domain.AttemptStatusActive, now.Add(10*time.Minute), now.Add(1*time.Second), nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	generator := newTestULIDGenerator(t, now)
	for index := 0; index < 3; index++ {
		id, err := generator.New()
		if err != nil {
			t.Fatal(err)
		}
		if err := seedReservation(t, db, id, target.ID, attemptID, domain.ResourceKindFile, fmt.Sprintf("f%d.go", index), domain.ReservationStatusActive, now.Add(time.Duration(index+1)*time.Second), nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeResourceReservations}, Limits: map[domain.WorkContextInclude]int{domain.WorkContextIncludeResourceReservations: 2}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.ResourceReservations) != 2 {
		t.Fatalf("len(resource_reservations) = %d, want 2", len(result.ResourceReservations))
	}
	if !result.Truncated {
		t.Fatal("truncated should be true")
	}
	if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeResourceReservations}) {
		t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeResourceReservations})
	}
}

func TestWorkContextExcludesOverdueReservationsFromActiveProjections(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA7"
	if err := seedAttempt(t, db, attemptID, target.ID, domain.AttemptStatusActive, now, now.Add(-time.Minute), nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB1", target.ID, attemptID, domain.ResourceKindFile, "expired.go", domain.ReservationStatusActive, now, nil, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{
			IssueID:          target.ID,
			Include:          []domain.WorkContextInclude{domain.WorkContextIncludeResourceReservations, domain.WorkContextIncludeReservationConflicts},
			DesiredResources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "expired.go"}},
		},
		Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ActiveReservationCount != 0 || result.ConflictCount != 0 || len(result.ReservationConflicts) != 0 {
		t.Fatalf("overdue active projections: count=%d conflicts=%+v", result.ActiveReservationCount, result.ReservationConflicts)
	}
	if len(result.ResourceReservations) != 1 {
		t.Fatalf("reservation history = %+v, want the unswept row preserved", result.ResourceReservations)
	}
}

// ISSUE-181: reservation_conflicts diagnoses a caller-supplied desired set
// against active reservations elsewhere in the project, without acquiring
// anything, mirroring acquireReservationsForAttempt's own overlap check.
func TestWorkContextRepositoryComputesReservationConflicts(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	otherIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA6"
	if err := seedIssue(t, db, otherIssueID, 2, domain.StatusReady, "other issue", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	otherAttemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA8"
	leaseExpires := now.Add(15 * time.Minute)
	if err := seedAttempt(t, db, otherAttemptID, otherIssueID, domain.AttemptStatusActive, leaseExpires, now.Add(1*time.Second), nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB3", otherIssueID, otherAttemptID, domain.ResourceKindFile, "shared.go", domain.ReservationStatusActive, now.Add(1*time.Second), nil, nil); err != nil {
		t.Fatal(err)
	}

	// No conflict: a desired path that doesn't overlap anything active.
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{IssueID: target.ID, DesiredResources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "unrelated.go"}}}, Now: now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ConflictCount != 0 {
		t.Fatalf("ConflictCount = %d, want 0", result.ConflictCount)
	}
	if containsString(result.Warnings, "RESERVATION_CONFLICTS_DETECTED") {
		t.Fatalf("warnings = %v, want no RESERVATION_CONFLICTS_DETECTED", result.Warnings)
	}

	// Conflict: a desired path that overlaps the other issue's active reservation.
	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{IssueID: target.ID, DesiredResources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "shared.go"}}}, Now: now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ConflictCount != 1 {
		t.Fatalf("ConflictCount = %d, want 1", result.ConflictCount)
	}
	if !containsString(result.Warnings, "RESERVATION_CONFLICTS_DETECTED") {
		t.Fatalf("warnings = %v, want RESERVATION_CONFLICTS_DETECTED", result.Warnings)
	}
	if len(result.ReservationConflicts) != 0 {
		t.Fatalf("default context reservation_conflicts = %+v, want empty (not included)", result.ReservationConflicts)
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{
			IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeReservationConflicts},
			DesiredResources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "shared.go"}},
		}, Now: now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.ReservationConflicts) != 1 {
		t.Fatalf("len(reservation_conflicts) = %d, want 1", len(result.ReservationConflicts))
	}
	conflict := result.ReservationConflicts[0]
	if conflict.DesiredIndex != 0 || conflict.DesiredKind != domain.ResourceKindFile || conflict.DesiredDisplayValue != "shared.go" {
		t.Fatalf("conflict desired fields = %+v", conflict)
	}
	if conflict.Existing.DisplayValue != "shared.go" || conflict.Existing.AttemptID != otherAttemptID {
		t.Fatalf("conflict existing = %+v", conflict.Existing)
	}
	if conflict.IssueDisplayID != "ISSUE-2" || conflict.IssueTitle != "other issue" {
		t.Fatalf("conflict owner = display_id %q title %q, want ISSUE-2/other issue", conflict.IssueDisplayID, conflict.IssueTitle)
	}
	if !conflict.LeaseExpiresAt.Equal(leaseExpires) {
		t.Fatalf("conflict lease expiry = %v, want %v", conflict.LeaseExpiresAt, leaseExpires)
	}
	if conflict.SessionLabel != nil {
		t.Fatalf("conflict session label = %v, want nil (no session on this attempt)", conflict.SessionLabel)
	}
}

// A mix of conflicting and non-conflicting desired resources must report
// the conflict against the correct original index (candidate.Index, not
// its position in a loop over only-conflicting matches) and must not flag
// the non-conflicting entries at all.
func TestWorkContextRepositoryComputesReservationConflictsForMixedDesiredSet(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	otherIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA6"
	if err := seedIssue(t, db, otherIssueID, 2, domain.StatusReady, "other issue", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	otherAttemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA8"
	if err := seedAttempt(t, db, otherAttemptID, otherIssueID, domain.AttemptStatusActive, now.Add(15*time.Minute), now.Add(1*time.Second), nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB3", otherIssueID, otherAttemptID, domain.ResourceKindFile, "taken.go", domain.ReservationStatusActive, now.Add(1*time.Second), nil, nil); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{
			IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeReservationConflicts},
			DesiredResources: []domain.Resource{
				{Kind: domain.ResourceKindFile, Path: "free-one.go"},
				{Kind: domain.ResourceKindFile, Path: "taken.go"},
				{Kind: domain.ResourceKindFile, Path: "free-two.go"},
			},
		}, Now: now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ConflictCount != 1 {
		t.Fatalf("ConflictCount = %d, want 1 (only the middle desired resource conflicts)", result.ConflictCount)
	}
	if len(result.ReservationConflicts) != 1 {
		t.Fatalf("len(reservation_conflicts) = %d, want 1", len(result.ReservationConflicts))
	}
	conflict := result.ReservationConflicts[0]
	if conflict.DesiredIndex != 1 {
		t.Fatalf("conflict desired index = %d, want 1 (the caller's original position of taken.go)", conflict.DesiredIndex)
	}
	if conflict.DesiredDisplayValue != "taken.go" {
		t.Fatalf("conflict desired display value = %q, want taken.go", conflict.DesiredDisplayValue)
	}
}

func TestWorkContextRepositoryBoundsReservationConflicts(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	otherIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA6"
	if err := seedIssue(t, db, otherIssueID, 2, domain.StatusReady, "other issue", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	otherAttemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA8"
	if err := seedAttempt(t, db, otherAttemptID, otherIssueID, domain.AttemptStatusActive, now.Add(15*time.Minute), now.Add(1*time.Second), nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB3", otherIssueID, otherAttemptID, domain.ResourceKindFile, "shared.go", domain.ReservationStatusActive, now.Add(1*time.Second), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := seedReservation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FB4", otherIssueID, otherAttemptID, domain.ResourceKindFile, "shared2.go", domain.ReservationStatusActive, now.Add(2*time.Second), nil, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{
			IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeReservationConflicts},
			Limits:           map[domain.WorkContextInclude]int{domain.WorkContextIncludeReservationConflicts: 1},
			DesiredResources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "shared.go"}, {Kind: domain.ResourceKindFile, Path: "shared2.go"}},
		}, Now: now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ConflictCount != 2 {
		t.Fatalf("ConflictCount = %d, want 2 (unconditional count is not bounded by the section limit)", result.ConflictCount)
	}
	if len(result.ReservationConflicts) != 1 {
		t.Fatalf("len(reservation_conflicts) = %d, want 1 (bounded by limit)", len(result.ReservationConflicts))
	}
	if !result.Truncated {
		t.Fatal("truncated should be true")
	}
	if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeReservationConflicts}) {
		t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeReservationConflicts})
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestWorkContextRepositoryLoadsAttemptHistoryWhenRequested(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	otherIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FA6"
	if err := seedIssue(t, db, otherIssueID, 2, domain.StatusReady, "other issue", nil, nil, now); err != nil {
		t.Fatal(err)
	}

	generator := newTestULIDGenerator(t, now)
	nextID := func() string {
		id, err := generator.New()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	activeID := nextID()
	completedID := nextID()
	failedID := nextID()
	interruptedID := nextID()
	expiredID := nextID()
	cancelledID := nextID()
	otherAttemptID := nextID()

	activeStartedAt := now.Add(6 * time.Second)
	completedStartedAt := now.Add(5 * time.Second)
	failedStartedAt := now.Add(4 * time.Second)
	interruptedStartedAt := now.Add(3 * time.Second)
	expiredStartedAt := now.Add(2 * time.Second)
	cancelledStartedAt := now.Add(2 * time.Second)

	if err := seedAttempt(t, db, activeID, target.ID, domain.AttemptStatusActive, activeStartedAt.Add(10*time.Minute), activeStartedAt, nil, now.Add(1*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, completedID, target.ID, domain.AttemptStatusCompleted, completedStartedAt.Add(10*time.Minute), completedStartedAt, timePtr(completedStartedAt.Add(1*time.Second)), now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, failedID, target.ID, domain.AttemptStatusFailed, failedStartedAt.Add(10*time.Minute), failedStartedAt, timePtr(failedStartedAt.Add(1*time.Second)), now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, interruptedID, target.ID, domain.AttemptStatusInterrupted, interruptedStartedAt.Add(10*time.Minute), interruptedStartedAt, timePtr(interruptedStartedAt.Add(1*time.Second)), now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, expiredID, target.ID, domain.AttemptStatusExpired, expiredStartedAt.Add(10*time.Minute), expiredStartedAt, timePtr(expiredStartedAt.Add(1*time.Second)), now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, cancelledID, target.ID, domain.AttemptStatusCancelled, cancelledStartedAt.Add(10*time.Minute), cancelledStartedAt, timePtr(cancelledStartedAt.Add(1*time.Second)), now.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, otherAttemptID, otherIssueID, domain.AttemptStatusCompleted, now.Add(20*time.Minute), now.Add(20*time.Second), timePtr(now.Add(20*time.Second)), now.Add(7*time.Minute)); err != nil {
		t.Fatal(err)
	}

	agentLabel := "agent"
	resultSummary := "completed result"
	reasonDetails := "details"
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE work_attempts SET agent_label = ?, result_summary = ?, next_steps_json = ?, verification_json = ?, reason_details = ? WHERE id = ?`, agentLabel, resultSummary, `["step one"]`, `["verify one"]`, reasonDetails, completedID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.AttemptHistory == nil || len(result.AttemptHistory) != 0 {
		t.Fatalf("len(attempt history) = %d, want 0", len(result.AttemptHistory))
	}
	if result.Truncated {
		t.Fatal("default context should not be truncated")
	}
	if len(result.TruncatedSections) != 0 {
		t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
	}

	result, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeAttemptHistory}}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.AttemptHistory) != 6 {
		t.Fatalf("len(attempt history) = %d, want 6", len(result.AttemptHistory))
	}
	gotStatuses := make([]domain.AttemptStatus, len(result.AttemptHistory))
	for index, attempt := range result.AttemptHistory {
		gotStatuses[index] = attempt.Status
	}
	wantStatuses := []domain.AttemptStatus{domain.AttemptStatusActive, domain.AttemptStatusCompleted, domain.AttemptStatusFailed, domain.AttemptStatusInterrupted, domain.AttemptStatusExpired, domain.AttemptStatusCancelled}
	if !reflect.DeepEqual(gotStatuses, wantStatuses) {
		t.Fatalf("attempt statuses = %v, want %v", gotStatuses, wantStatuses)
	}
	if result.AttemptHistory[4].ID >= result.AttemptHistory[5].ID {
		t.Fatalf("tied attempts should be ordered by id asc: %q >= %q", result.AttemptHistory[4].ID, result.AttemptHistory[5].ID)
	}
	completedAttempt := result.AttemptHistory[1]
	if completedAttempt.ID != completedID {
		t.Fatalf("completed attempt id = %q, want %q", completedAttempt.ID, completedID)
	}
	wantCompleted := domain.WorkAttempt{
		ID:                    completedID,
		IssueID:               target.ID,
		AgentLabel:            &agentLabel,
		Kind:                  domain.AttemptKindWork,
		Status:                domain.AttemptStatusCompleted,
		IssueVersionAtStart:   1,
		ContextEventIDAtStart: 0,
		LeaseExpiresAt:        completedStartedAt.Add(10 * time.Minute),
		StartedAt:             completedStartedAt,
		LastHeartbeatAt:       now.Add(2 * time.Minute),
		FinishedAt:            timePtr(completedStartedAt.Add(1 * time.Second)),
		ResultSummary:         &resultSummary,
		NextSteps:             []string{"step one"},
		Verification:          []string{"verify one"},
		ReasonDetails:         &reasonDetails,
	}
	if !reflect.DeepEqual(completedAttempt, wantCompleted) {
		t.Fatalf("completed attempt = %#v, want %#v", completedAttempt, wantCompleted)
	}
	if completedAttempt.FailureReasonCode != nil || completedAttempt.InterruptionReasonCode != nil {
		t.Fatalf("completed attempt should not include failure or interruption metadata: %#v, %#v", completedAttempt.FailureReasonCode, completedAttempt.InterruptionReasonCode)
	}
	if result.Truncated {
		t.Fatal("attempt history should not be truncated for this request")
	}
	if len(result.TruncatedSections) != 0 {
		t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
	}
}

func TestWorkContextRepositoryBoundsAttemptHistory(t *testing.T) {
	t.Run("custom limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		generator := newTestULIDGenerator(t, now)
		nextID := func() string {
			id, err := generator.New()
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		for index := 0; index < 2; index++ {
			startedAt := now.Add(time.Duration(index+1) * time.Second)
			if err := seedAttempt(t, db, nextID(), target.ID, domain.AttemptStatusCompleted, startedAt.Add(10*time.Minute), startedAt, timePtr(startedAt.Add(1*time.Second)), now.Add(time.Duration(index+1)*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeAttemptHistory}, Limits: map[domain.WorkContextInclude]int{domain.WorkContextIncludeAttemptHistory: 1}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.AttemptHistory) != 1 {
			t.Fatalf("len(attempt history) = %d, want 1", len(result.AttemptHistory))
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeAttemptHistory}) {
			t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeAttemptHistory})
		}
	})

	t.Run("default limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		generator := newTestULIDGenerator(t, now)
		nextID := func() string {
			id, err := generator.New()
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		for index := 0; index < domain.DefaultWorkContextAttemptHistoryLimit+1; index++ {
			startedAt := now.Add(time.Duration(index+1) * time.Second)
			if err := seedAttempt(t, db, nextID(), target.ID, domain.AttemptStatusCompleted, startedAt.Add(10*time.Minute), startedAt, timePtr(startedAt.Add(1*time.Second)), now.Add(time.Duration(index+1)*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeAttemptHistory}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.AttemptHistory) != domain.DefaultWorkContextAttemptHistoryLimit {
			t.Fatalf("len(attempt history) = %d, want %d", len(result.AttemptHistory), domain.DefaultWorkContextAttemptHistoryLimit)
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !reflect.DeepEqual(result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeAttemptHistory}) {
			t.Fatalf("truncated sections = %#v, want %#v", result.TruncatedSections, []domain.WorkContextInclude{domain.WorkContextIncludeAttemptHistory})
		}
	})
}

func TestWorkContextRepositorySelectsPreviousAttemptAndCheckpoint(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", target.ID, domain.AttemptStatusActive, now.Add(10*time.Minute), now.Add(20*time.Minute), nil, now.Add(1*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA2", target.ID, domain.AttemptStatusCancelled, now.Add(15*time.Minute), now.Add(25*time.Minute), timePtr(now.Add(2*time.Minute)), now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA3", target.ID, domain.AttemptStatusCompleted, now.Add(20*time.Minute), now.Add(30*time.Minute), timePtr(now.Add(3*time.Minute)), now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA4", target.ID, domain.AttemptStatusFailed, now.Add(25*time.Minute), now.Add(35*time.Minute), timePtr(now.Add(4*time.Minute)), now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA5", target.ID, domain.AttemptStatusCompleted, now.Add(30*time.Minute), now.Add(40*time.Minute), timePtr(now.Add(4*time.Minute)), now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedAttemptWithResult(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA4", "result summary", []string{"step one"}, now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedNote(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", "01ARZ3NDEKTSV4RRFFQ69G5FA5", domain.AttemptNoteKindProgress, "old note", now.Add(1*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedNote(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA2", "01ARZ3NDEKTSV4RRFFQ69G5FA4", domain.AttemptNoteKindCheckpoint, "checkpoint one", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := seedNote(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA3", "01ARZ3NDEKTSV4RRFFQ69G5FA4", domain.AttemptNoteKindCheckpoint, "checkpoint two", now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now.Add(6 * time.Hour)})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.PreviousAttempt == nil {
		t.Fatal("previous attempt was nil")
	}
	if result.PreviousAttempt.ID != "01ARZ3NDEKTSV4RRFFQ69G5FA4" {
		t.Fatalf("previous attempt id = %q, want %q", result.PreviousAttempt.ID, "01ARZ3NDEKTSV4RRFFQ69G5FA4")
	}
	if result.PreviousAttempt.ResultSummary == nil || *result.PreviousAttempt.ResultSummary != "result summary" {
		t.Fatalf("result summary = %#v, want %q", result.PreviousAttempt.ResultSummary, "result summary")
	}
	if !reflect.DeepEqual(result.PreviousAttempt.NextSteps, []string{"step one"}) {
		t.Fatalf("next steps = %#v, want %#v", result.PreviousAttempt.NextSteps, []string{"step one"})
	}
	if result.Checkpoint == nil {
		t.Fatal("checkpoint was nil")
	}
	if result.Checkpoint.ID != "01ARZ3NDEKTSV4RRFFQ69G5FA3" {
		t.Fatalf("checkpoint id = %q, want %q", result.Checkpoint.ID, "01ARZ3NDEKTSV4RRFFQ69G5FA3")
	}
}

func TestWorkContextRepositoryEmitsRepeatedFailureWarning(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("warns for three consecutive failures", func(t *testing.T) {
		if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", target.ID, domain.AttemptStatusFailed, now.Add(1*time.Minute), now.Add(2*time.Minute), timePtr(now.Add(3*time.Minute)), now.Add(3*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA2", target.ID, domain.AttemptStatusExpired, now.Add(2*time.Minute), now.Add(3*time.Minute), timePtr(now.Add(4*time.Minute)), now.Add(4*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA3", target.ID, domain.AttemptStatusFailed, now.Add(3*time.Minute), now.Add(4*time.Minute), timePtr(now.Add(5*time.Minute)), now.Add(5*time.Minute)); err != nil {
			t.Fatal(err)
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now.Add(6 * time.Hour)})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if !reflect.DeepEqual(result.Warnings, []string{"REPEATED_ATTEMPT_FAILURES"}) {
			t.Fatalf("warnings = %#v, want %#v", result.Warnings, []string{"REPEATED_ATTEMPT_FAILURES"})
		}
	})

	t.Run("does not warn when a newer terminal attempt breaks the run", func(t *testing.T) {
		if err := seedAttempt(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA4", target.ID, domain.AttemptStatusCompleted, now.Add(4*time.Minute), now.Add(5*time.Minute), timePtr(now.Add(6*time.Minute)), now.Add(6*time.Minute)); err != nil {
			t.Fatal(err)
		}
		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now.Add(7 * time.Hour)})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.Warnings) != 0 {
			t.Fatalf("warnings = %#v, want empty", result.Warnings)
		}
	})
}

func TestWorkContextRepositoryLoadsChangesSincePreviousAttemptWhenRequested(t *testing.T) {
	t.Run("omits section by default", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 1, target.ID, "issue_updated", nil, nil, `{"changed_fields":["title"]}`, now); err != nil {
			t.Fatal(err)
		}

		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.ChangesSincePreviousAttempt) != 0 {
			t.Fatalf("len(changes) = %d, want 0", len(result.ChangesSincePreviousAttempt))
		}
		if result.Truncated {
			t.Fatal("truncated should be false")
		}
		if len(result.TruncatedSections) != 0 {
			t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
		}
	})

	t.Run("returns empty with no recovery-relevant attempt", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		finishedAt := now.Add(1 * time.Hour)
		if err := seedAttemptWithBoundary(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FAA", target.ID, domain.AttemptStatusCancelled, 7, now.Add(1*time.Minute), now, &finishedAt, now); err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 1, target.ID, "issue_updated", nil, nil, `{"changed_fields":["title"]}`, now.Add(1*time.Second)); err != nil {
			t.Fatal(err)
		}

		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeChangesSincePreviousAttempt}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.ChangesSincePreviousAttempt) != 0 {
			t.Fatalf("len(changes) = %d, want 0", len(result.ChangesSincePreviousAttempt))
		}
		if result.Truncated {
			t.Fatal("truncated should be false")
		}
		if len(result.TruncatedSections) != 0 {
			t.Fatalf("len(truncated sections) = %d, want 0", len(result.TruncatedSections))
		}
	})

	t.Run("uses latest terminal boundary and orders events", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		finishedAt := now.Add(2 * time.Hour)
		if err := seedAttemptWithBoundary(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FAA", target.ID, domain.AttemptStatusCompleted, 2, now.Add(1*time.Minute), now, &finishedAt, now); err != nil {
			t.Fatal(err)
		}
		if err := seedAttemptWithBoundary(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FAB", target.ID, domain.AttemptStatusFailed, 5, now.Add(2*time.Minute), now.Add(1*time.Minute), &finishedAt, now.Add(1*time.Minute)); err != nil {
			t.Fatal(err)
		}

		otherIssueID := "01ARZ3NDEKTSV4RRFFQ69G5FAD"
		if err := seedIssue(t, db, otherIssueID, 2, domain.StatusReady, "other", nil, nil, now); err != nil {
			t.Fatal(err)
		}
		if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO agent_sessions(id, client_name, started_at, last_seen_at) VALUES (?, 'client', ?, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 1, target.ID, "issue_updated", nil, nil, `{"changed_fields":["title"]}`, now); err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 2, target.ID, "issue_updated", nil, nil, `{"changed_fields":["description"]}`, now.Add(1*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 3, target.ID, "issue_updated", stringPtr("01ARZ3NDEKTSV4RRFFQ69G5FAV"), stringPtr("01ARZ3NDEKTSV4RRFFQ69G5FAA"), `{"changed_fields":["priority"]}`, now.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 4, target.ID, "issue_updated", nil, nil, `{"changed_fields":["status"]}`, now.Add(3*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 5, otherIssueID, "issue_updated", nil, nil, `{"changed_fields":["priority"]}`, now.Add(4*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := seedIssueEvent(t, db, 6, target.ID, "custom_event", nil, nil, `{"payload":"value"}`, now.Add(5*time.Second)); err != nil {
			t.Fatal(err)
		}

		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeChangesSincePreviousAttempt}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.ChangesSincePreviousAttempt) != 3 {
			t.Fatalf("len(changes) = %d, want 3", len(result.ChangesSincePreviousAttempt))
		}
		wantIDs := []int64{3, 4, 6}
		gotIDs := make([]int64, len(result.ChangesSincePreviousAttempt))
		for index, event := range result.ChangesSincePreviousAttempt {
			gotIDs[index] = event.ID
		}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("event ids = %v, want %v", gotIDs, wantIDs)
		}
		first := result.ChangesSincePreviousAttempt[0]
		if first.IssueID == nil || *first.IssueID != target.ID {
			t.Fatalf("first issue id = %#v, want %q", first.IssueID, target.ID)
		}
		if first.EventType != "issue_updated" {
			t.Fatalf("first event type = %q, want %q", first.EventType, "issue_updated")
		}
		if first.SessionID == nil || *first.SessionID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" {
			t.Fatalf("first session id = %#v, want %q", first.SessionID, "01ARZ3NDEKTSV4RRFFQ69G5FAV")
		}
		if first.AttemptID == nil || *first.AttemptID != "01ARZ3NDEKTSV4RRFFQ69G5FAA" {
			t.Fatalf("first attempt id = %#v, want %q", first.AttemptID, "01ARZ3NDEKTSV4RRFFQ69G5FAA")
		}
		if string(first.Payload) != `{"changed_fields":["priority"]}` {
			t.Fatalf("first payload = %q, want %q", string(first.Payload), `{"changed_fields":["priority"]}`)
		}
		if !first.CreatedAt.Equal(now.Add(2 * time.Second)) {
			t.Fatalf("first created_at = %v, want %v", first.CreatedAt, now.Add(2*time.Second))
		}
		last := result.ChangesSincePreviousAttempt[len(result.ChangesSincePreviousAttempt)-1]
		if last.SessionID != nil || last.AttemptID != nil {
			t.Fatalf("last event should have nil session and attempt ids: %#v %#v", last.SessionID, last.AttemptID)
		}
	})
}

func TestWorkContextRepositoryBoundsChangesSincePreviousAttempt(t *testing.T) {
	t.Run("defaults to 20 and truncates", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		finishedAt := now.Add(1 * time.Hour)
		if err := seedAttemptWithBoundary(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FAA", target.ID, domain.AttemptStatusCompleted, 0, now.Add(1*time.Minute), now, &finishedAt, now); err != nil {
			t.Fatal(err)
		}
		for index := 1; index <= 21; index++ {
			if err := seedIssueEvent(t, db, int64(index), target.ID, "issue_updated", nil, nil, fmt.Sprintf(`{"id":%d}`, index), now.Add(time.Duration(index)*time.Second)); err != nil {
				t.Fatal(err)
			}
		}

		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeChangesSincePreviousAttempt}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.ChangesSincePreviousAttempt) != 20 {
			t.Fatalf("len(changes) = %d, want 20", len(result.ChangesSincePreviousAttempt))
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !includesWorkContextSection(result.TruncatedSections, domain.WorkContextIncludeChangesSincePreviousAttempt) {
			t.Fatalf("truncated sections = %v, want include", result.TruncatedSections)
		}
	})

	t.Run("uses explicit custom limit", func(t *testing.T) {
		db, _, now, target := newWorkContextTestFixture(t)
		repository, err := sqlite.NewWorkContextRepository(db)
		if err != nil {
			t.Fatal(err)
		}
		finishedAt := now.Add(1 * time.Hour)
		if err := seedAttemptWithBoundary(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FAA", target.ID, domain.AttemptStatusCompleted, 0, now.Add(1*time.Minute), now, &finishedAt, now); err != nil {
			t.Fatal(err)
		}
		for index := 1; index <= 3; index++ {
			if err := seedIssueEvent(t, db, int64(index), target.ID, "issue_updated", nil, nil, fmt.Sprintf(`{"id":%d}`, index), now.Add(time.Duration(index)*time.Second)); err != nil {
				t.Fatal(err)
			}
		}

		result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID, Include: []domain.WorkContextInclude{domain.WorkContextIncludeChangesSincePreviousAttempt}, Limits: map[domain.WorkContextInclude]int{domain.WorkContextIncludeChangesSincePreviousAttempt: 2}}, Now: now})
		if err != nil {
			t.Fatalf("GetWorkContext() error = %v", err)
		}
		if len(result.ChangesSincePreviousAttempt) != 2 {
			t.Fatalf("len(changes) = %d, want 2", len(result.ChangesSincePreviousAttempt))
		}
		if !result.Truncated {
			t.Fatal("truncated should be true")
		}
		if !includesWorkContextSection(result.TruncatedSections, domain.WorkContextIncludeChangesSincePreviousAttempt) {
			t.Fatalf("truncated sections = %v, want include", result.TruncatedSections)
		}
	})
}

func TestWorkContextRepositoryMapsCorruption(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, stringPtr(target.ID), "01ARZ3NDEKTSV4RRFFQ69G5FA1", "decision", "   ", "content", domain.DecisionStatusActive, now.Add(1*time.Second)); err != nil {
		t.Fatal(err)
	}

	_, err = repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now.Add(1 * time.Minute)})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
}

func TestWorkContextRepositoryUsesCommittedSnapshotWhileWriterTransactionIsOpen(t *testing.T) {
	db, dbPath, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	conn, err := rawDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
	}()
	if _, err := conn.ExecContext(context.Background(), `INSERT INTO decisions(id, issue_id, title, summary, content, status, created_at) VALUES (?, ?, 'pending', 'pending', 'pending', 'active', ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FA1", target.ID, sqlite.FormatStorageTime(now)); err != nil {
		t.Fatal(err)
	}

	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Decisions) != 0 {
		t.Fatalf("len(decisions) = %d, want 0", len(result.Decisions))
	}
}

func TestWorkContextRepositoryClonesReturnedData(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedIssue(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", 2, domain.StatusReady, "blocker", nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := seedBlocksRelation(t, db, "01ARZ3NDEKTSV4RRFFQ69G5FA1", target.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := seedDecision(t, db, stringPtr(target.ID), "01ARZ3NDEKTSV4RRFFQ69G5FA2", "decision", "summary", "content", domain.DecisionStatusActive, now.Add(1*time.Second)); err != nil {
		t.Fatal(err)
	}
	result, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}

	*result.Issue.Description = "mutated description"
	result.Blockers[0].Title = "mutated blocker"
	result.Decisions[0].Title = "mutated decision"
	result.Warnings = append(result.Warnings, "mutated warning")

	second, err := repository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: now})
	if err != nil {
		t.Fatalf("second GetWorkContext() error = %v", err)
	}
	if second.Issue.Description == nil || *second.Issue.Description == "mutated description" {
		t.Fatalf("description changed unexpectedly: %#v", second.Issue.Description)
	}
	if len(second.Blockers) == 0 || second.Blockers[0].Title == "mutated blocker" {
		t.Fatalf("blocker title changed unexpectedly: %#v", second.Blockers)
	}
	if len(second.Decisions) == 0 || second.Decisions[0].Title == "mutated decision" {
		t.Fatalf("decision title changed unexpectedly: %#v", second.Decisions)
	}
	if len(second.Warnings) != 0 {
		t.Fatalf("warnings changed unexpectedly: %#v", second.Warnings)
	}
}

// TestActiveAttemptProjectionsAgreeAtFractionalLeaseBoundary is a regression
// test for ISSUE-192 AC4's "ListIssues effective status and claimable" and
// "hasActiveAttempt" cases. Both hasActiveAttempt (used by GetWorkContext)
// and ListIssues' claimable/active-attempt projection compare the stored
// lease_expires_at TEXT column against a "now" parameter with SQL's
// `lease_expires_at > ?`. Before the fixed-width storage format, a
// whole-second lease_expires_at value (no fractional digits) compared
// against a fractional "now" via memcmp disagreed with chronological order:
// 500ms before a whole-second boundary was seen as already-expired, and
// 500/550ms after it was seen as still-active. This seeds one active
// attempt with a whole-second lease and checks both call sites agree with
// chronological order on either side of that boundary.
func TestActiveAttemptProjectionsAgreeAtFractionalLeaseBoundary(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	workContextRepository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	issueRepository, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	leaseExpiresAt := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	if leaseExpiresAt.Nanosecond() != 0 {
		t.Fatalf("precondition: lease expiry has a fraction: %s", leaseExpiresAt)
	}
	attemptID := "01ARZ3NDEKTSV4RRFFQ69G5FA9"
	if err := seedAttempt(t, db, attemptID, target.ID, domain.AttemptStatusActive, leaseExpiresAt, now, nil, now); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name       string
		now        time.Time
		wantActive bool
	}{
		{"500ms before whole-second boundary", leaseExpiresAt.Add(-500 * time.Millisecond), true},
		{"500ms after whole-second boundary", leaseExpiresAt.Add(500 * time.Millisecond), false},
		{"550ms after whole-second boundary", leaseExpiresAt.Add(550 * time.Millisecond), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			wantStatus := domain.EffectiveStatusReady
			if test.wantActive {
				wantStatus = domain.EffectiveStatusInProgress
			}

			workContext, err := workContextRepository.GetWorkContext(context.Background(), ports.GetWorkContextCommand{Input: domain.GetWorkContextInput{IssueID: target.ID}, Now: test.now})
			if err != nil {
				t.Fatalf("GetWorkContext() error = %v", err)
			}
			if workContext.Issue.EffectiveStatus != wantStatus {
				t.Fatalf("hasActiveAttempt effective status = %q, want %q", workContext.Issue.EffectiveStatus, wantStatus)
			}

			list, err := issueRepository.ListIssues(context.Background(), ports.ListIssuesCommand{Input: domain.ListIssuesInput{}, Now: test.now})
			if err != nil {
				t.Fatalf("ListIssues() error = %v", err)
			}
			var item *domain.IssueProjection
			for index := range list.Items {
				if list.Items[index].ID == target.ID {
					item = &list.Items[index]
					break
				}
			}
			if item == nil {
				t.Fatal("target issue missing from ListIssues page")
			}
			if item.EffectiveStatus != wantStatus || item.IsClaimable == test.wantActive {
				t.Fatalf("ListIssues projection = effective status %q claimable %t, want status %q claimable %t",
					item.EffectiveStatus, item.IsClaimable, wantStatus, !test.wantActive)
			}
			if (item.ActiveAttemptID != nil) != test.wantActive {
				t.Fatalf("ListIssues active attempt id = %v, want present = %t", item.ActiveAttemptID, test.wantActive)
			}
		})
	}
}

func newWorkContextTestFixture(t *testing.T) (*sqlite.DB, string, time.Time, domain.Issue) {
	t.Helper()
	now := time.Date(2026, 7, 14, 10, 11, 12, 123_000_000, time.UTC)
	dbPath := filepath.Join(t.TempDir(), "work-context.db")
	db := openTestDB(t, dbPath, true)
	fakeClock := clock.NewFakeClock(now)
	if _, err := migrations.Migrate(context.Background(), db, fakeClock); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 2, ?, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	target := domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FA0", DisplayID: "ISSUE-1", SequenceNo: 1, Type: domain.TypeTask, Title: "target", Status: domain.StatusReady, Priority: domain.PriorityMedium, Version: 1, CreatedAt: now, UpdatedAt: now}
	description := "target description"
	acceptanceCriteria := "target acceptance criteria"
	if err := seedIssue(t, db, target.ID, target.SequenceNo, target.Status, target.Title, &description, &acceptanceCriteria, now); err != nil {
		t.Fatal(err)
	}
	return db, dbPath, now, target
}

func seedIssue(t *testing.T, db *sqlite.DB, id string, sequenceNo int64, status domain.Status, title string, description, acceptanceCriteria *string, now time.Time) error {
	t.Helper()
	return seedIssueWithType(t, db, id, sequenceNo, domain.TypeTask, status, title, description, acceptanceCriteria, now)
}

func seedIssueWithType(t *testing.T, db *sqlite.DB, id string, sequenceNo int64, issueType domain.Type, status domain.Status, title string, description, acceptanceCriteria *string, now time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		var descriptionValue any
		if description != nil {
			descriptionValue = *description
		} else {
			descriptionValue = nil
		}
		var acceptanceValue any
		if acceptanceCriteria != nil {
			acceptanceValue = *acceptanceCriteria
		} else {
			acceptanceValue = nil
		}
		blockedReasonValue := any(nil)
		if status == domain.StatusBlocked {
			blockedReasonValue = "blocked reason"
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, description, acceptance_criteria, status, priority, blocked_reason, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'medium', ?, 1, ?, ?) ON CONFLICT(id) DO UPDATE SET sequence_no = excluded.sequence_no, type = excluded.type, title = excluded.title, description = excluded.description, acceptance_criteria = excluded.acceptance_criteria, status = excluded.status, priority = excluded.priority, blocked_reason = excluded.blocked_reason, version = excluded.version, updated_at = excluded.updated_at`, id, sequenceNo, issueType, title, descriptionValue, acceptanceValue, status, blockedReasonValue, sqlite.FormatStorageTime(now), sqlite.FormatStorageTime(now))
		if err != nil {
			return fmt.Errorf("seed issue %s: %w", id, err)
		}
		return nil
	})
}

func seedIssueWithContent(t *testing.T, db *sqlite.DB, id string, sequenceNo int64, status domain.Status, title string, description, acceptanceCriteria *string, now time.Time) error {
	t.Helper()
	return seedIssue(t, db, id, sequenceNo, status, title, description, acceptanceCriteria, now)
}

func seedArchivedIssue(t *testing.T, db *sqlite.DB, id string, now time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET archived_at = ? WHERE id = ?`, sqlite.FormatStorageTime(now), id)
		return err
	})
}

func seedBlocksRelation(t *testing.T, db *sqlite.DB, sourceID, targetID string, now time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_at) VALUES (?, ?, ?, 'blocks', ?)`, sourceID, sourceID, targetID, sqlite.FormatStorageTime(now))
		return err
	})
}

func seedRelation(t *testing.T, db *sqlite.DB, sourceID, targetID string, relationType domain.RelationType, id string, now time.Time) error {
	t.Helper()
	if relationType == domain.RelationTypeRelatedTo && sourceID > targetID {
		sourceID, targetID = targetID, sourceID
	}
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_at) VALUES (?, ?, ?, ?, ?)`, id, sourceID, targetID, relationType, sqlite.FormatStorageTime(now))
		return err
	})
}

func newTestULIDGenerator(t *testing.T, now time.Time) *ids.Generator {
	t.Helper()
	generator, err := ids.NewGenerator(clock.NewFakeClock(now), rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	return generator
}

func seedIssueEvent(t *testing.T, db *sqlite.DB, id int64, issueID string, eventType string, sessionID, attemptID *string, payload string, createdAt time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		var sessionValue any
		if sessionID != nil {
			sessionValue = *sessionID
		} else {
			sessionValue = nil
		}
		var attemptValue any
		if attemptID != nil {
			attemptValue = *attemptID
		} else {
			attemptValue = nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(id, issue_id, event_type, session_id, attempt_id, payload, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, issueID, eventType, sessionValue, attemptValue, payload, sqlite.FormatStorageTime(createdAt))
		return err
	})
}

func seedAttemptWithBoundary(t *testing.T, db *sqlite.DB, id, issueID string, status domain.AttemptStatus, boundary int64, leaseExpiresAt, startedAt time.Time, finishedAt *time.Time, now time.Time) error {
	t.Helper()
	var finishedValue any
	if finishedAt != nil {
		finishedValue = sqlite.FormatStorageTime(*finishedAt)
	}
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		failureReasonCode := any(nil)
		if status == domain.AttemptStatusFailed {
			failureReasonCode = domain.FailureReasonImplementationError
		}
		interruptionReasonCode := any(nil)
		if status == domain.AttemptStatusInterrupted {
			interruptionReasonCode = domain.InterruptionReasonHandoff
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary, failure_reason_code, interruption_reason_code) VALUES (?, ?, 'work', ?, 1, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`, id, issueID, status, boundary, []byte{1, 2, 3}, sqlite.FormatStorageTime(leaseExpiresAt), sqlite.FormatStorageTime(startedAt), sqlite.FormatStorageTime(now), finishedValue, failureReasonCode, interruptionReasonCode)
		return err
	})
}

func seedArtifact(t *testing.T, db *sqlite.DB, id, issueID string, attemptID *string, artifactType domain.ArtifactType, uri string, title *string, metadata json.RawMessage, createdAt time.Time) error {
	t.Helper()
	var attemptValue any
	if attemptID != nil {
		attemptValue = *attemptID
	} else {
		attemptValue = nil
	}
	var titleValue any
	if title != nil {
		titleValue = *title
	} else {
		titleValue = nil
	}
	var metadataValue any
	if metadata != nil {
		metadataValue = string(metadata)
	} else {
		metadataValue = nil
	}
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO artifacts(id, issue_id, attempt_id, type, uri, title, metadata, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, issueID, attemptValue, artifactType, uri, titleValue, metadataValue, sqlite.FormatStorageTime(createdAt))
		return err
	})
}

func seedDecision(t *testing.T, db *sqlite.DB, issueID *string, id, title, summary, content string, status domain.DecisionStatus, createdAt time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		if issueID == nil {
			_, err := tx.ExecContext(ctx, `INSERT INTO decisions(id, issue_id, title, summary, content, status, created_at) VALUES (?, NULL, ?, ?, ?, ?, ?)`, id, title, summary, content, status, sqlite.FormatStorageTime(createdAt))
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO decisions(id, issue_id, title, summary, content, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, *issueID, title, summary, content, status, sqlite.FormatStorageTime(createdAt))
		return err
	})
}

func seedComment(t *testing.T, db *sqlite.DB, id, issueID, content string, createdAt time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO comments(id, issue_id, content, created_at) VALUES (?, ?, ?, ?)`, id, issueID, content, sqlite.FormatStorageTime(createdAt))
		return err
	})
}

func seedAttempt(t *testing.T, db *sqlite.DB, id, issueID string, status domain.AttemptStatus, leaseExpiresAt, startedAt time.Time, finishedAt *time.Time, now time.Time) error {
	t.Helper()
	var finishedValue any
	if finishedAt != nil {
		finishedValue = sqlite.FormatStorageTime(*finishedAt)
	}
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		failureReasonCode := any(nil)
		if status == domain.AttemptStatusFailed {
			failureReasonCode = domain.FailureReasonImplementationError
		}
		interruptionReasonCode := any(nil)
		if status == domain.AttemptStatusInterrupted {
			interruptionReasonCode = domain.InterruptionReasonHandoff
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary, failure_reason_code, interruption_reason_code) VALUES (?, ?, 'work', ?, 1, 0, ?, ?, ?, ?, ?, ?, ?, ?)`, id, issueID, status, []byte{1, 2, 3}, sqlite.FormatStorageTime(leaseExpiresAt), sqlite.FormatStorageTime(startedAt), sqlite.FormatStorageTime(now), finishedValue, nil, failureReasonCode, interruptionReasonCode)
		return err
	})
}

// seedReservation inserts one resource_reservations row directly, computing
// display/comparison values and normalized_json the same way
// acquireReservationsForAttempt does (via domain.Normalize +
// marshalIdentity's {"path": ...} shape) so scanReservationRow's
// re-normalization/comparison-value corruption check passes.
func seedReservation(t *testing.T, db *sqlite.DB, id, issueID, attemptID string, kind domain.ResourceKind, path string, status domain.ReservationStatus, createdAt time.Time, releasedAt *time.Time, releaseReason *domain.ReservationReleaseReason) error {
	t.Helper()
	normalized, err := domain.Normalize(domain.Resource{Kind: kind, Path: path})
	if err != nil {
		t.Fatalf("seedReservation: normalize %q: %v", path, err)
	}
	normalizedJSON := fmt.Sprintf(`{"path":%q}`, normalized.Display())
	displayValue := normalized.Display()
	comparisonValue := normalized.Key()
	var releasedAtValue any
	if releasedAt != nil {
		releasedAtValue = sqlite.FormatStorageTime(*releasedAt)
	}
	var releaseReasonValue any
	if releaseReason != nil {
		releaseReasonValue = string(*releaseReason)
	}
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO resource_reservations(
			id, issue_id, attempt_id, kind, display_value, comparison_value, normalized_json,
			status, version, created_at, released_at, release_reason
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`,
			id, issueID, attemptID, string(kind), displayValue, comparisonValue, normalizedJSON,
			string(status), sqlite.FormatStorageTime(createdAt), releasedAtValue, releaseReasonValue)
		return err
	})
}

func seedAttemptWithResult(t *testing.T, db *sqlite.DB, attemptID string, resultSummary string, nextSteps []string, finishedAt time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		var nextStepsJSON any = nil
		if len(nextSteps) > 0 {
			nextStepsJSON = `[
"step one"
]`
		}
		_, err := tx.ExecContext(ctx, `UPDATE work_attempts SET result_summary = ?, next_steps_json = ?, finished_at = ? WHERE id = ?`, resultSummary, nextStepsJSON, sqlite.FormatStorageTime(finishedAt), attemptID)
		return err
	})
}

func seedActiveAttempt(t *testing.T, db *sqlite.DB, issueID string, leaseExpiresAt, startedAt, finishedAt time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary) VALUES (?, ?, 'work', 'active', 1, 0, ?, ?, ?, ?, NULL, NULL)`, "01ARZ3NDEKTSV4RRFFQ69G5FA9", issueID, []byte{1, 2, 3}, sqlite.FormatStorageTime(leaseExpiresAt), sqlite.FormatStorageTime(startedAt), sqlite.FormatStorageTime(startedAt))
		return err
	})
}

func seedNote(t *testing.T, db *sqlite.DB, id, attemptID string, kind domain.AttemptNoteKind, content string, createdAt time.Time) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO attempt_notes(id, attempt_id, kind, content, important, created_at) VALUES (?, ?, ?, ?, 0, ?)`, id, attemptID, kind, content, sqlite.FormatStorageTime(createdAt))
		return err
	})
}

func blockerIDsFrom(blockers []domain.WorkContextIssue) []string {
	result := make([]string, len(blockers))
	for index, blocker := range blockers {
		result[index] = blocker.ID
	}
	return result
}

func includesWorkContextSection(values []domain.WorkContextInclude, wanted domain.WorkContextInclude) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func timePtr(value time.Time) *time.Time {
	return &value
}

func TestWorkContextBatchedBlockersRelatedAndConflictsParity(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	ctx := context.Background()
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	for i := range 6 {
		id := fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ69G5B%02d", i)
		status := domain.StatusReady
		switch i {
		case 4:
			status = domain.StatusDone
		case 5:
			status = domain.StatusCancelled
		}
		if err := seedIssue(t, db, id, int64(10+i), status, fmt.Sprintf("blocker-%d", i), nil, nil, now); err != nil {
			t.Fatal(err)
		}
		if err := seedBlocksRelation(t, db, id, target.ID, now); err != nil {
			t.Fatal(err)
		}
	}
	// Seed active attempts and overlapping file reservations on the first 2 blockers.
	for i := range 2 {
		issueID := fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ69G5B%02d", i)
		attemptID := fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ69G5C%02d", i)
		if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
			ts := sqlite.FormatStorageTime(now)
			exp := sqlite.FormatStorageTime(now.Add(10 * time.Minute))
			if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(id, issue_id, agent_label, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at)
				VALUES (?, ?, ?, 'work', 'active', 1, 0, X'01', ?, ?, ?)`, attemptID, issueID, fmt.Sprintf("agent-%d", i), exp, ts, ts); err != nil {
				return err
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		resPath := fmt.Sprintf("pkg/file-%d.go", i)
		if err := seedReservation(t, db, fmt.Sprintf("01ARZ3NDEKTSV4RRFFQ69G5D%02d", i), issueID, attemptID, domain.ResourceKindFile, resPath, domain.ReservationStatusActive, now, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	result, err := repository.GetWorkContext(ctx, ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{
			IssueID: target.ID,
			Include: []domain.WorkContextInclude{
				domain.WorkContextIncludeRelatedIssueSummaries,
				domain.WorkContextIncludeReservationConflicts,
			},
			DesiredResources: []domain.Resource{
				{Kind: domain.ResourceKindFile, Path: "pkg/file-0.go"},
				{Kind: domain.ResourceKindFile, Path: "pkg/file-1.go"},
			},
		},
		Now: now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if len(result.Blockers) != 4 {
		t.Fatalf("len(Blockers) = %d, want 4 (done/cancelled excluded)", len(result.Blockers))
	}
	if result.Blockers[0].EffectiveStatus != domain.EffectiveStatusInProgress || result.Blockers[1].EffectiveStatus != domain.EffectiveStatusInProgress {
		t.Fatalf("active blockers effective status = (%q, %q), want in_progress", result.Blockers[0].EffectiveStatus, result.Blockers[1].EffectiveStatus)
	}
	if len(result.RelatedIssueSummaries) != 6 {
		t.Fatalf("len(RelatedIssueSummaries) = %d, want 6", len(result.RelatedIssueSummaries))
	}
	if len(result.ReservationConflicts) != 2 {
		t.Fatalf("len(ReservationConflicts) = %d, want 2", len(result.ReservationConflicts))
	}
	if result.ReservationConflicts[0].IssueDisplayID != "ISSUE-10" || result.ReservationConflicts[1].IssueDisplayID != "ISSUE-11" {
		t.Fatalf("conflict display IDs = (%q, %q), want (ISSUE-10, ISSUE-11)", result.ReservationConflicts[0].IssueDisplayID, result.ReservationConflicts[1].IssueDisplayID)
	}
	if result.ReservationConflicts[0].SessionLabel == nil || *result.ReservationConflicts[0].SessionLabel != "agent-0" {
		t.Fatalf("conflict[0] session label = %#v, want agent-0", result.ReservationConflicts[0].SessionLabel)
	}
}

func TestWorkContextManyClosedBlockers(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	ctx := context.Background()
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	const totalClosedBlockers = 32766
	ts := sqlite.FormatStorageTime(now)
	generator := newTestULIDGenerator(t, now)
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		const batchSize = 500
		for start := 0; start < totalClosedBlockers; start += batchSize {
			end := start + batchSize
			if end > totalClosedBlockers {
				end = totalClosedBlockers
			}
			count := end - start
			issueVals := make([]byte, 0, count*80)
			relVals := make([]byte, 0, count*80)
			issueArgs := make([]any, 0, count*5)
			relArgs := make([]any, 0, count*4)
			for i := start; i < end; i++ {
				blockerID, err := generator.New()
				if err != nil {
					return err
				}
				relID, err := generator.New()
				if err != nil {
					return err
				}
				if i > start {
					issueVals = append(issueVals, ',')
					relVals = append(relVals, ',')
				}
				issueVals = append(issueVals, "(?,?,'task','closed blocker','done','medium',1,?,?,?)"...)
				issueArgs = append(issueArgs, blockerID, int64(100+i), ts, ts, ts)
				relVals = append(relVals, "(?,?,?,'blocks',?)"...)
				relArgs = append(relArgs, relID, blockerID, target.ID, ts)
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at, closed_at) VALUES `+string(issueVals),
				issueArgs...,
			); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_at) VALUES `+string(relVals),
				relArgs...,
			); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed %d closed blockers: %v", totalClosedBlockers, err)
	}

	result, err := repository.GetWorkContext(ctx, ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{IssueID: target.ID},
		Now:   now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() with %d closed blockers error = %v", totalClosedBlockers, err)
	}
	if len(result.Blockers) != 0 || result.Issue.UnresolvedBlockerCount != 0 || result.Issue.IsBlocked {
		t.Fatalf("expected 0 blockers and unblocked target, got len=%d count=%d isBlocked=%v",
			len(result.Blockers), result.Issue.UnresolvedBlockerCount, result.Issue.IsBlocked)
	}
}

func TestWorkContextBlockersCorruptEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name          string
		sourceIssueID string
		wantField     string
		wantCode      string
	}{
		{
			name:          "dangling source issue",
			sourceIssueID: "01ARZ3NDEKTSV4RRFFQ69G5Z99",
		},
		{
			name:          "invalid ULID source issue",
			sourceIssueID: "not-a-valid-ulid",
			wantField:     "source_issue_id",
			wantCode:      "INVALID_ULID",
		},
		{
			name:          "overflow ULID first character",
			sourceIssueID: "81ARZ3NDEKTSV4RRFFQ69G5Z99",
			wantField:     "source_issue_id",
			wantCode:      "INVALID_ULID",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, dbPath, now, target := newWorkContextTestFixture(t)
			ctx := context.Background()
			repository, err := sqlite.NewWorkContextRepository(db)
			if err != nil {
				t.Fatal(err)
			}

			raw, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			conn, err := raw.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_at) VALUES (?, ?, ?, 'blocks', ?)`,
				"01ARZ3NDEKTSV4RRFFQ69G5Z01", tc.sourceIssueID, target.ID, sqlite.FormatStorageTime(now),
			); err != nil {
				t.Fatal(err)
			}

			_, err = repository.GetWorkContext(ctx, ports.GetWorkContextCommand{
				Input: domain.GetWorkContextInput{IssueID: target.ID},
				Now:   now,
			})
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeStorageCorrupt {
				t.Fatalf("GetWorkContext() error = %v, want %s", err, domain.CodeStorageCorrupt)
			}
			if tc.wantField != "" {
				if len(domainErr.Details) != 1 || domainErr.Details[0].Field != tc.wantField || domainErr.Details[0].Code != tc.wantCode {
					t.Fatalf("error details = %#v, want field=%q code=%q", domainErr.Details, tc.wantField, tc.wantCode)
				}
			}
		})
	}
}

func TestWorkContextReservationConflictsExceedsChunkSize(t *testing.T) {
	db, _, now, target := newWorkContextTestFixture(t)
	ctx := context.Background()
	repository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}

	const totalConflicts = 600
	ts := sqlite.FormatStorageTime(now)
	exp := sqlite.FormatStorageTime(now.Add(time.Hour))
	generator := newTestULIDGenerator(t, now)
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		for i := range totalConflicts {
			issueID, err := generator.New()
			if err != nil {
				return err
			}
			attemptID, err := generator.New()
			if err != nil {
				return err
			}
			resID, err := generator.New()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, ?, 'task', ?, 'ready', 'medium', 1, ?, ?)`,
				issueID, int64(100+i), fmt.Sprintf("conflict-issue-%d", i), ts, ts,
			); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO work_attempts(id, issue_id, agent_label, kind, status, issue_version_at_start, context_event_id_at_start, lease_token_hash, lease_expires_at, started_at, last_heartbeat_at) VALUES (?, ?, ?, 'work', 'active', 1, 0, X'01', ?, ?, ?)`,
				attemptID, issueID, fmt.Sprintf("agent-%d", i), exp, ts, ts,
			); err != nil {
				return err
			}
			path := fmt.Sprintf("pkg/file-%04d.go", i)
			normalized, err := domain.Normalize(domain.Resource{Kind: domain.ResourceKindFile, Path: path})
			if err != nil {
				return err
			}
			normalizedJSON := fmt.Sprintf(`{"path":%q}`, normalized.Display())
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO resource_reservations(id, issue_id, attempt_id, kind, display_value, comparison_value, normalized_json, status, version, created_at) VALUES (?, ?, ?, 'file', ?, ?, ?, 'active', 1, ?)`,
				resID, issueID, attemptID, normalized.Display(), normalized.Key(), normalizedJSON, ts,
			); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed %d reservation conflicts: %v", totalConflicts, err)
	}

	result, err := repository.GetWorkContext(ctx, ports.GetWorkContextCommand{
		Input: domain.GetWorkContextInput{
			IssueID: target.ID,
			Include: []domain.WorkContextInclude{domain.WorkContextIncludeReservationConflicts},
			Limits: map[domain.WorkContextInclude]int{
				domain.WorkContextIncludeReservationConflicts: 20,
			},
			DesiredResources: []domain.Resource{
				{Kind: domain.ResourceKindGlob, Path: "pkg/**"},
			},
		},
		Now: now,
	})
	if err != nil {
		t.Fatalf("GetWorkContext() error = %v", err)
	}
	if result.ConflictCount != totalConflicts {
		t.Fatalf("ConflictCount = %d, want %d", result.ConflictCount, totalConflicts)
	}
	if len(result.ReservationConflicts) != 20 {
		t.Fatalf("len(ReservationConflicts) = %d, want 20", len(result.ReservationConflicts))
	}
	if !result.Truncated {
		t.Fatal("expected Truncated = true when conflicts exceed limit")
	}
	for i := 1; i < len(result.ReservationConflicts); i++ {
		if result.ReservationConflicts[i-1].Existing.ID >= result.ReservationConflicts[i].Existing.ID {
			t.Fatalf("conflicts not sorted by existing reservation id at index %d: %q >= %q",
				i, result.ReservationConflicts[i-1].Existing.ID, result.ReservationConflicts[i].Existing.ID)
		}
	}
}
