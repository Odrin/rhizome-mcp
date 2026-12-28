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

// readBoardProjectMetadata reads the canonical project ULID and optional
// display name from projects using readProjectRow. It returns ("", nil, nil)
// when the project table has no row so minimal test fixtures without project
// initialization continue to load, while propagating CodeStorageCorrupt and
// all other storage errors.
func readBoardProjectMetadata(ctx context.Context, query Queryer) (string, *string, error) {
	project, err := readProjectRow(ctx, query)
	if err != nil {
		if errors.Is(err, &domain.Error{Code: domain.CodeProjectNotInitialized}) {
			return "", nil, nil
		}
		return "", nil, err
	}
	var projectName *string
	if project.Name != nil && strings.TrimSpace(*project.Name) != "" {
		projectName = copyOptionalString(project.Name)
	}
	return project.ID, projectName, nil
}

// readBoardProjectID reads the canonical project ULID from projects using
// readBoardProjectMetadata.
func readBoardProjectID(ctx context.Context, query Queryer) (string, error) {
	projectID, _, err := readBoardProjectMetadata(ctx, query)
	return projectID, err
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

type entryPointIssueRow struct {
	id              string
	displayID       string
	issueType       domain.Type
	status          domain.Status
	title           string
	archived        bool
	isBlocked       bool
	isClaimable     bool
	activeAttemptID *string
}

// loadBoardEntryPointPromptsSnapshot loads safe, server-computed prompt
// eligibility for planningGraph.EntryPoints in the caller's single read
// snapshot using a constant number of batched queries (zero N+1 reads). It
// never reads checkpoint bodies, lease tokens, or token hashes.
func loadBoardEntryPointPromptsSnapshot(ctx context.Context, query Queryer, entryPointIDs []string, now time.Time) ([]domain.BoardEntryPointPrompt, error) {
	if len(entryPointIDs) == 0 {
		return []domain.BoardEntryPointPrompt{}, nil
	}

	uniqueIDs := make([]string, 0, len(entryPointIDs))
	seen := make(map[string]struct{}, len(entryPointIDs))
	for _, issueID := range entryPointIDs {
		if _, exists := seen[issueID]; exists {
			continue
		}
		seen[issueID] = struct{}{}
		uniqueIDs = append(uniqueIDs, issueID)
	}

	nowText := formatStorageTime(now.UTC())
	issueRows := make(map[string]entryPointIssueRow, len(uniqueIDs))
	unarchivedIDs := make([]string, 0, len(uniqueIDs))
	resumeCandidateIDs := make([]string, 0, len(uniqueIDs))

	if err := forEachSQLiteChunk(uniqueIDs, func(chunk []string) error {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, nowText)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := query.QueryContext(ctx, `SELECT
				issues.id, issues.sequence_no, issues.type, issues.status, issues.title, issues.archived_at,
				`+issueBlockedJoinedSQL+`, `+issueClaimableJoinedSQL+`, active_attempt.id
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
			var (
				id, typeText, statusText, title string
				sequenceNo                      int64
				archivedAt, activeAttemptID     sql.NullString
				isBlocked, isClaimable          bool
			)
			if err := rows.Scan(&id, &sequenceNo, &typeText, &statusText, &title, &archivedAt, &isBlocked, &isClaimable, &activeAttemptID); err != nil {
				return corruptIssueProjection(err)
			}
			issueType, err := domain.ParseType(typeText)
			if err != nil {
				return corruptIssueProjection(err)
			}
			issueStatus, err := domain.ParseStatus(statusText)
			if err != nil {
				return corruptIssueProjection(err)
			}
			identifier, err := domain.ParseIssueIdentifier(fmt.Sprintf("ISSUE-%d", sequenceNo))
			if err != nil {
				return corruptIssueProjection(err)
			}
			row := entryPointIssueRow{
				id:              id,
				displayID:       identifier.Value,
				issueType:       issueType,
				status:          issueStatus,
				title:           title,
				archived:        archivedAt.Valid,
				isBlocked:       isBlocked,
				isClaimable:     isClaimable,
				activeAttemptID: nullableStringPointer(activeAttemptID),
			}
			issueRows[id] = row
			if !row.archived {
				unarchivedIDs = append(unarchivedIDs, id)
			}
			if row.isClaimable && !row.isBlocked && row.status == domain.StatusReady && row.activeAttemptID == nil {
				resumeCandidateIDs = append(resumeCandidateIDs, id)
			}
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}

	reviewsByIssue := make(map[string]*domain.IssuePromptReview)
	if len(unarchivedIDs) > 0 {
		openReviews := make([]domain.ReviewRequest, 0)
		if err := forEachSQLiteChunk(unarchivedIDs, func(chunk []string) error {
			args := make([]any, len(chunk))
			for i, id := range chunk {
				args[i] = id
			}
			rows, err := query.QueryContext(ctx, `WITH ranked_reviews AS (
					SELECT `+reviewRequestColumnsQualified+`,
						ROW_NUMBER() OVER (
							PARTITION BY review_requests.issue_id
							ORDER BY review_requests.created_at DESC, review_requests.id DESC
						) AS rn
					FROM review_requests
					JOIN issues ON issues.id = review_requests.issue_id
					WHERE review_requests.status = 'open'
						AND issues.archived_at IS NULL
						AND review_requests.issue_id IN (`+graphPlaceholders(len(chunk))+`)
				)
				SELECT id, target_id, issue_id, target_issue_version, target_event_id,
					artifact_ids_json, purposes_json, status, supersedes_id,
					active_attempt_id, version, created_at, resolved_at
				FROM ranked_reviews
				WHERE rn = 1`, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				review, err := scanReviewRequestRow(rows)
				if err != nil {
					return err
				}
				openReviews = append(openReviews, review)
			}
			return rows.Err()
		}); err != nil {
			return nil, err
		}

		if len(openReviews) > 0 {
			reviewStates, err := evaluateBoardReviewRequests(ctx, query, openReviews, now)
			if err != nil {
				return nil, err
			}
			for _, review := range openReviews {
				row, ok := issueRows[review.IssueID]
				if !ok {
					return nil, domain.NewError(domain.CodeStorageCorrupt, "review request issue mismatch", false)
				}
				state := reviewStates[review.ID]
				freshness := state.TargetFreshness
				if !freshness.Valid() {
					freshness = domain.ReviewTargetFreshnessUnknown
				}
				claimable := review.Status == domain.ReviewRequestStatusOpen &&
					freshness == domain.ReviewTargetFreshnessFresh &&
					row.isClaimable &&
					row.status == domain.StatusReview
				reviewsByIssue[review.IssueID] = &domain.IssuePromptReview{
					Request:         review,
					IssueDisplayID:  row.displayID,
					IssueTitle:      row.title,
					TargetFreshness: freshness,
					ReviewClaimable: claimable,
				}
			}
		}
	}

	interruptedAttemptByIssue := make(map[string]string)
	hasCheckpoint := make(map[string]bool)
	if len(resumeCandidateIDs) > 0 {
		interruptedAttemptIDs := make([]string, 0)
		if err := forEachSQLiteChunk(resumeCandidateIDs, func(chunk []string) error {
			args := make([]any, 0, len(chunk)+1)
			for _, id := range chunk {
				args = append(args, id)
			}
			args = append(args, nowText)
			rows, err := query.QueryContext(ctx, `WITH ranked_attempts AS (
					SELECT issue_id, id, kind, status,
						ROW_NUMBER() OVER (
							PARTITION BY issue_id
							ORDER BY
								CASE WHEN status = 'active' THEN lease_expires_at ELSE finished_at END DESC,
								id ASC
						) AS rn
					FROM work_attempts
					WHERE issue_id IN (`+graphPlaceholders(len(chunk))+`)
						AND (
							status IN ('completed', 'failed', 'interrupted', 'expired', 'cancelled')
							OR (status = 'active' AND lease_expires_at <= ?)
						)
				)
				SELECT issue_id, id, kind, status
				FROM ranked_attempts
				WHERE rn = 1`, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var issueID, attemptID, kind, status string
				if err := rows.Scan(&issueID, &attemptID, &kind, &status); err != nil {
					return err
				}
				if kind != string(domain.AttemptKindWork) || status != string(domain.AttemptStatusInterrupted) {
					continue
				}
				if _, err := ids.ParseStrict(attemptID); err != nil {
					return domain.NewError(domain.CodeStorageCorrupt, "stored attempt projection is invalid", false)
				}
				interruptedAttemptByIssue[issueID] = attemptID
				interruptedAttemptIDs = append(interruptedAttemptIDs, attemptID)
			}
			return rows.Err()
		}); err != nil {
			return nil, err
		}

		if len(interruptedAttemptIDs) > 0 {
			if err := forEachSQLiteChunk(interruptedAttemptIDs, func(chunk []string) error {
				args := make([]any, len(chunk))
				for i, id := range chunk {
					args[i] = id
				}
				rows, err := query.QueryContext(ctx, `SELECT DISTINCT attempt_id
					FROM attempt_notes
					WHERE kind = 'checkpoint' AND attempt_id IN (`+graphPlaceholders(len(chunk))+`)`, args...)
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					var attemptID string
					if err := rows.Scan(&attemptID); err != nil {
						return err
					}
					hasCheckpoint[attemptID] = true
				}
				return rows.Err()
			}); err != nil {
				return nil, err
			}
		}
	}

	prompts := make([]domain.BoardEntryPointPrompt, 0, len(entryPointIDs))
	for _, issueID := range entryPointIDs {
		row, ok := issueRows[issueID]
		if !ok {
			continue
		}
		var resumeAttemptID *string
		if attemptID, ok := interruptedAttemptByIssue[issueID]; ok && hasCheckpoint[attemptID] {
			copied := attemptID
			resumeAttemptID = &copied
		}
		var review *domain.IssuePromptReview
		if src := reviewsByIssue[issueID]; src != nil {
			cloned := *src
			if src.Request.ArtifactIDs != nil {
				cloned.Request.ArtifactIDs = append([]string(nil), src.Request.ArtifactIDs...)
			}
			if src.Request.Purposes != nil {
				cloned.Request.Purposes = append([]string(nil), src.Request.Purposes...)
			}
			cloned.Request.SupersedesID = copyOptionalString(src.Request.SupersedesID)
			cloned.Request.ActiveAttemptID = copyOptionalString(src.Request.ActiveAttemptID)
			if src.Request.ResolvedAt != nil {
				t := src.Request.ResolvedAt.UTC()
				cloned.Request.ResolvedAt = &t
			}
			review = &cloned
		}
		prompts = append(prompts, domain.BoardEntryPointPrompt{
			IssueID:         row.id,
			DisplayID:       row.displayID,
			IssueType:       row.issueType,
			IsClaimable:     row.isClaimable,
			IsBlocked:       row.isBlocked,
			ResumeAttemptID: resumeAttemptID,
			Review:          review,
		})
	}
	return prompts, nil
}
