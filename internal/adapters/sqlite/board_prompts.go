package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
)

// readBoardProjectID reads the canonical project ULID from projects using
// readProjectRow. It returns an empty string when the project table has no
// row so minimal test fixtures without project initialization continue to
// load, while propagating CodeStorageCorrupt and all other storage errors.
func readBoardProjectID(ctx context.Context, query Queryer) (string, error) {
	project, err := readProjectRow(ctx, query)
	if err != nil {
		if errors.Is(err, &domain.Error{Code: domain.CodeProjectNotInitialized}) {
			return "", nil
		}
		return "", err
	}
	return project.ID, nil
}

const issueReviewClaimableJoinedSQL = `(CASE
	WHEN issues.archived_at IS NULL
		AND issues.type IN ('task', 'bug')
		AND issues.status = 'review'
		AND active_attempt.id IS NULL
		AND NOT ` + issueUnresolvedBlockerExistsSQL + `
	THEN 1 ELSE 0 END)`

// evaluateBoardReviewRequests computes event-aware target freshness and review
// claimability for the retained review requests inside the caller's read
// snapshot using two constant batched queries (zero per-row reads).
func evaluateBoardReviewRequests(ctx context.Context, query Queryer, items []domain.ReviewRequest, now time.Time) (map[string]domain.BoardReviewState, error) {
	states := make(map[string]domain.BoardReviewState, len(items))
	if len(items) == 0 {
		return states, nil
	}
	staleTargets := make(map[string]bool, len(items))
	if err := batchReviewTargetStaleness(ctx, query, items, staleTargets); err != nil {
		return nil, err
	}

	uniqueIssueIDs := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, request := range items {
		if _, exists := seen[request.IssueID]; !exists {
			seen[request.IssueID] = struct{}{}
			uniqueIssueIDs = append(uniqueIssueIDs, request.IssueID)
		}
	}
	eligibleIssues, err := loadReviewIssueEligibilityBatch(ctx, query, uniqueIssueIDs, now)
	if err != nil {
		return nil, err
	}

	for _, request := range items {
		freshness := domain.ReviewTargetFreshnessFresh
		if staleTargets[request.ID] {
			freshness = domain.ReviewTargetFreshnessStale
		}
		claimable := request.Status == domain.ReviewRequestStatusOpen &&
			freshness == domain.ReviewTargetFreshnessFresh &&
			eligibleIssues[request.IssueID]
		states[request.ID] = domain.BoardReviewState{
			TargetFreshness: freshness,
			ReviewClaimable: claimable,
		}
	}
	return states, nil
}

func loadReviewIssueEligibilityBatch(ctx context.Context, query Queryer, issueIDs []string, now time.Time) (map[string]bool, error) {
	eligible := make(map[string]bool, len(issueIDs))
	if len(issueIDs) == 0 {
		return eligible, nil
	}
	nowText := formatStorageTime(now.UTC())
	err := forEachSQLiteChunk(issueIDs, func(chunk []string) error {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, nowText)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := query.QueryContext(ctx, `SELECT issues.id, `+issueReviewClaimableJoinedSQL+`
			FROM issues
			LEFT JOIN work_attempts AS active_attempt
				ON active_attempt.issue_id = issues.id
				AND active_attempt.status = 'active'
				AND active_attempt.lease_expires_at > ?
			WHERE issues.id IN (`+graphPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var issueID string
			var claimable bool
			if err := rows.Scan(&issueID, &claimable); err != nil {
				return err
			}
			eligible[issueID] = claimable
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return eligible, nil
}

// loadIssuePromptContextSnapshot computes prompt eligibility, the owning
// issue's current open review request (independent of bounded activity), and
// any resumable interrupted work attempt ID inside the caller's read snapshot.
func loadIssuePromptContextSnapshot(ctx context.Context, query Queryer, issue domain.Issue, now time.Time) (*domain.IssuePromptContext, error) {
	var isBlocked, isClaimable bool
	var activeAttemptID sql.NullString
	err := query.QueryRowContext(ctx, `SELECT `+issueBlockedJoinedSQL+`, `+issueClaimableJoinedSQL+`, active_attempt.id
		FROM issues
		LEFT JOIN work_attempts AS active_attempt
			ON active_attempt.issue_id = issues.id
			AND active_attempt.status = 'active'
			AND active_attempt.lease_expires_at > ?
		WHERE issues.id = ?`, formatStorageTime(now.UTC()), issue.ID).Scan(&isBlocked, &isClaimable, &activeAttemptID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
		}
		return nil, err
	}

	var promptReview *domain.IssuePromptReview
	if issue.ArchivedAt == nil {
		review, found, err := loadOpenReviewRequestForIssue(ctx, query, issue.ID)
		if err != nil {
			return nil, err
		}
		if found {
			if review.IssueID != issue.ID {
				return nil, domain.NewError(domain.CodeStorageCorrupt, "review request issue mismatch", false)
			}
			staleTargets := make(map[string]bool, 1)
			if err := batchReviewTargetStaleness(ctx, query, []domain.ReviewRequest{review}, staleTargets); err != nil {
				return nil, err
			}
			freshness := domain.ReviewTargetFreshnessFresh
			if staleTargets[review.ID] {
				freshness = domain.ReviewTargetFreshnessStale
			}
			displayID := strings.TrimSpace(issue.DisplayID)
			if displayID == "" && issue.SequenceNo > 0 {
				identifier, err := domain.ParseIssueIdentifier(fmt.Sprintf("ISSUE-%d", issue.SequenceNo))
				if err != nil {
					return nil, err
				}
				displayID = identifier.Value
			}
			claimable := review.Status == domain.ReviewRequestStatusOpen &&
				freshness == domain.ReviewTargetFreshnessFresh &&
				isClaimable &&
				issue.Status == domain.StatusReview
			promptReview = &domain.IssuePromptReview{
				Request:         review,
				IssueDisplayID:  displayID,
				IssueTitle:      issue.Title,
				TargetFreshness: freshness,
				ReviewClaimable: claimable,
			}
		}
	}

	var resumeAttemptID *string
	if isClaimable && !isBlocked && issue.Status == domain.StatusReady && !activeAttemptID.Valid {
		resumeAttemptID, err = loadIssueResumeAttemptID(ctx, query, issue.ID, now)
		if err != nil {
			return nil, err
		}
	}

	return &domain.IssuePromptContext{
		IsClaimable:     isClaimable,
		IsBlocked:       isBlocked,
		Review:          promptReview,
		ResumeAttemptID: resumeAttemptID,
	}, nil
}

func loadOpenReviewRequestForIssue(ctx context.Context, query Queryer, issueID string) (domain.ReviewRequest, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT `+reviewRequestColumnsQualified+`
		FROM review_requests
		WHERE review_requests.issue_id = ?
			AND review_requests.status = 'open'
			AND EXISTS (SELECT 1 FROM issues WHERE issues.id = review_requests.issue_id AND issues.archived_at IS NULL)
		ORDER BY review_requests.created_at DESC, review_requests.id DESC
		LIMIT 1`, issueID)
	if err != nil {
		return domain.ReviewRequest{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return domain.ReviewRequest{}, false, err
		}
		return domain.ReviewRequest{}, false, nil
	}
	request, err := scanReviewRequestRow(rows)
	if err != nil {
		return domain.ReviewRequest{}, false, err
	}
	if err := rows.Err(); err != nil {
		return domain.ReviewRequest{}, false, err
	}
	if err := rows.Close(); err != nil {
		return domain.ReviewRequest{}, false, err
	}
	return request, true, nil
}

// loadIssueResumeAttemptID returns the latest ended attempt's ID only when
// it is an interrupted work attempt with at least one checkpoint note. It
// treats un-swept expired active attempts as ended at lease_expires_at so a
// newer expired attempt never reveals an older interrupted attempt.
func loadIssueResumeAttemptID(ctx context.Context, query Queryer, issueID string, now time.Time) (*string, error) {
	var attemptID, kind, status string
	err := query.QueryRowContext(ctx, `SELECT id, kind, status
		FROM work_attempts
		WHERE issue_id = ?
			AND (
				status IN ('completed', 'failed', 'interrupted', 'expired', 'cancelled')
				OR (status = 'active' AND lease_expires_at <= ?)
			)
		ORDER BY
			CASE WHEN status = 'active' THEN lease_expires_at ELSE finished_at END DESC,
			id ASC
		LIMIT 1`, issueID, formatStorageTime(now.UTC())).Scan(&attemptID, &kind, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if kind != string(domain.AttemptKindWork) || status != string(domain.AttemptStatusInterrupted) {
		return nil, nil
	}
	if _, err := ids.ParseStrict(attemptID); err != nil {
		return nil, domain.NewError(domain.CodeStorageCorrupt, "stored attempt projection is invalid", false)
	}
	var hasCheckpoint bool
	if err := query.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1
			FROM attempt_notes
			WHERE attempt_id = ? AND kind = 'checkpoint'
		)`, attemptID).Scan(&hasCheckpoint); err != nil {
		return nil, err
	}
	if !hasCheckpoint {
		return nil, nil
	}
	return &attemptID, nil
}
