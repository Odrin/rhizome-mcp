package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

// ReviewRepository persists review workflow requests and their transitions.
type ReviewRepository struct {
	db *DB
}

const replaceReviewRequestOperation = "replace_review_request"

var _ ports.ReviewRepository = (*ReviewRepository)(nil)

// NewReviewRepository constructs a review repository.
func NewReviewRepository(db *DB) (*ReviewRepository, error) {
	if db == nil {
		return nil, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	return &ReviewRepository{db: db}, nil
}

type reviewFreshnessHeadKey struct{}

func reviewFreshnessHead(ctx context.Context) (int64, bool) {
	head, ok := ctx.Value(reviewFreshnessHeadKey{}).(int64)
	return head, ok
}

// captureReviewFreshnessHead unconditionally records the current event head at
// the start of a write transaction retry so later appends inside the same
// transaction cannot conceal a legacy future target position.
func captureReviewFreshnessHead(ctx context.Context, queryer Queryer) (context.Context, error) {
	var head int64
	if err := queryer.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&head); err != nil {
		return nil, err
	}
	return context.WithValue(ctx, reviewFreshnessHeadKey{}, head), nil
}

// withReviewFreshnessHead preserves an already-captured retry head, or
// captures one when called directly by an inner helper.
func withReviewFreshnessHead(ctx context.Context, queryer Queryer) (context.Context, error) {
	if _, ok := reviewFreshnessHead(ctx); ok {
		return ctx, nil
	}
	return captureReviewFreshnessHead(ctx, queryer)
}

// reviewTargetStale reports whether a frozen review target still describes
// the issue as it is right now. Two independent questions, both of which
// docs/09 "Staleness and concurrency" treats as staleness:
//
//   - the reviewed work changed after the target's event position, judged by
//     reviewedWorkChangedSince (attempts.go) so the answer is issue-scoped
//     and position-based, never an equality test against a recomputed
//     maximum event id (ISSUE-189), and
//   - the issue record itself moved on, in a way that work check cannot
//     already account for.
//
// The second question used to be a plain version equality test, which
// contradicted the same section's promise that a priority-only change does
// not invalidate a target: every update increments issues.version, so
// re-prioritising a queue silently superseded every review in it
// (ISSUE-229). A version gap is now accepted exactly when priority-only
// updates account for all of it, one version step each. Anything else that
// moved the version -- an edit, a status change, a relabelling, a new
// implementation attempt's own completion -- leaves the arithmetic short and
// the target stale, so this stays a conservative test rather than a
// heuristic: the version must be explained, not merely be plausible.
//
// Both are asked inside the caller's own write transaction, so a request can
// neither be born stale (create/replace) nor be handed to a reviewer after it
// went stale (claim).
func reviewTargetStale(ctx context.Context, queryer Queryer, issueID string, targetIssueVersion, targetEventID int64, requestID string) (bool, error) {
	head, hasHead := reviewFreshnessHead(ctx)
	hasHeadFlag := 0
	if hasHead {
		hasHeadFlag = 1
	}
	var stale bool
	err := queryer.QueryRowContext(ctx, `WITH target(issue_id, target_version, event_id, request_id) AS (VALUES (?, ?, ?, ?))
		SELECT CASE
			WHEN (? = 1 AND target.event_id > ?) THEN 1
			ELSE `+reviewTargetStalenessSQL("target.issue_id", "target.target_version", "target.event_id", "target.request_id")+`
		END
		FROM target
		JOIN issues ON issues.id = target.issue_id`,
		issueID, targetIssueVersion, targetEventID, requestID, hasHeadFlag, head).Scan(&stale)
	if err != nil {
		if isNoRowsError(err) {
			return false, domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
		}
		return false, err
	}
	return stale, nil
}

func requireUnarchivedReviewIssue(ctx context.Context, queryer Queryer, issueID string) error {
	var archivedAt sql.NullString
	if err := queryer.QueryRowContext(ctx, `SELECT archived_at FROM issues WHERE id = ?`, issueID).Scan(&archivedAt); err != nil {
		if isNoRowsError(err) {
			return domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
		}
		return err
	}
	if archivedAt.Valid {
		return domain.NewError(domain.CodeIssueArchived, "issue is archived", false)
	}
	return nil
}

func staleReviewTargetError() *domain.Error {
	return domain.NewError(domain.CodeReviewTargetStale, "review target is stale", false)
}

func (repository *ReviewRepository) CreateReviewRequest(ctx context.Context, command ports.CreateReviewRequestCommand) (ports.CreateReviewRequestResult, error) {
	if repository == nil || repository.db == nil {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	if stringsTrimmed(command.RequestID) == "" {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "request_id is required", false)
	}
	if _, err := ids.ParseStrict(command.RequestID); err != nil {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "request_id is invalid", false)
	}
	if stringsTrimmed(command.TargetID) == "" {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "target_id is required", false)
	}
	if _, err := ids.ParseStrict(command.TargetID); err != nil {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "target_id is invalid", false)
	}
	if stringsTrimmed(command.IssueID) == "" {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "issue_id is required", false)
	}
	if command.TargetIssueVersion < 1 {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "target_issue_version must be >= 1", false)
	}
	if command.TargetEventID < 0 {
		return ports.CreateReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "target_event_id must be >= 0", false)
	}
	purposes, err := domain.ValidateReviewPurposes(command.Purposes)
	if err != nil {
		return ports.CreateReviewRequestResult{}, err
	}
	command.Purposes = purposes
	var result ports.CreateReviewRequestResult
	err = repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.CreateReviewRequestResult{}
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		if err := requireUnarchivedReviewIssue(ctx, tx, command.IssueID); err != nil {
			return err
		}
		activeRequest, err := repository.loadActiveRequestForIssueVersion(ctx, tx, command.IssueID, command.TargetIssueVersion)
		if err != nil {
			return err
		}
		if activeRequest != nil {
			if sameArtifactIDs(activeRequest.ArtifactIDs, command.ArtifactIDs) && sameSupersedesID(activeRequest.SupersedesID, command.SupersedesID) && activeRequest.TargetIssueVersion == command.TargetIssueVersion && activeRequest.TargetEventID == command.TargetEventID && activeRequest.IssueID == command.IssueID && samePurposes(activeRequest.Purposes, command.Purposes) {
				_, target, err := loadReviewRequestAndTarget(ctx, tx, activeRequest.ID)
				if err != nil {
					return err
				}
				stale, err := reviewTargetStale(ctx, tx, activeRequest.IssueID, activeRequest.TargetIssueVersion, activeRequest.TargetEventID, activeRequest.ID)
				if err != nil {
					return err
				}
				if stale {
					return staleReviewTargetError()
				}
				result.Request = *activeRequest
				result.Target = target
				return nil
			}
			return domain.NewError(domain.CodeReviewAlreadyExists, "review request already exists for target", false)
		}
		target, err := repository.ensureTarget(ctx, tx, command)
		if err != nil {
			return err
		}
		// A request whose target no longer matches the issue must never be
		// born: it would be advertised as claimable, consume a reviewer's
		// attempt, and only fail at finish (ISSUE-188).
		stale, err := reviewTargetStale(ctx, tx, command.IssueID, command.TargetIssueVersion, command.TargetEventID, "")
		if err != nil {
			return err
		}
		if stale {
			return staleReviewTargetError()
		}
		if err := requireReviewPurposeCoverage(ctx, tx, target.ID, command.Purposes); err != nil {
			return err
		}
		requestID := command.RequestID
		artifactIDsJSON, err := jsonMarshalArtifacts(command.ArtifactIDs)
		if err != nil {
			return err
		}
		purposesJSON, err := marshalReviewPurposes(command.Purposes)
		if err != nil {
			return err
		}
		requestVersion := int64(1)
		createdAt := formatStorageTime(command.OccurredAt)
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(
            id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json,
            status, supersedes_id, active_attempt_id, version, created_at, resolved_at
        ) VALUES (?, ?, ?, ?, ?, ?, ?, 'open', ?, NULL, ?, ?, NULL)`,
			requestID, target.ID, command.IssueID, command.TargetIssueVersion, command.TargetEventID, string(artifactIDsJSON), string(purposesJSON),
			stringOrNil(command.SupersedesID), requestVersion, createdAt,
		); err != nil {
			return err
		}
		if err := appendReviewEvent(ctx, tx, command.IssueID, "review_requested", command.SessionID, nil, payloadForReviewEvent(requestID, target.ID, nil, nil, nil), createdAt); err != nil {
			return err
		}
		result.Request = domain.ReviewRequest{
			ID:                 requestID,
			IssueID:            command.IssueID,
			TargetID:           target.ID,
			TargetIssueVersion: command.TargetIssueVersion,
			TargetEventID:      command.TargetEventID,
			ArtifactIDs:        append([]string(nil), command.ArtifactIDs...),
			Purposes:           append([]string(nil), command.Purposes...),
			Status:             domain.ReviewRequestStatusOpen,
			SupersedesID:       copyOptionalString(command.SupersedesID),
			Version:            requestVersion,
			CreatedAt:          parseTimestamp(createdAt),
		}
		result.Target = target
		return nil
	})
	if err != nil {
		return ports.CreateReviewRequestResult{}, err
	}
	return result, nil
}

// GetReviewRequest loads one review request and its target snapshot.
func (repository *ReviewRepository) GetReviewRequest(ctx context.Context, requestID string) (ports.GetReviewRequestResult, error) {
	if repository == nil || repository.db == nil {
		return ports.GetReviewRequestResult{}, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	var request domain.ReviewRequest
	var target domain.ReviewTarget
	var stale bool
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, queryer Queryer) error {
		var err error
		request, target, err = loadReviewRequestAndTarget(ctx, queryer, requestID)
		if err != nil {
			return err
		}
		stale, err = reviewTargetStale(ctx, queryer, request.IssueID, request.TargetIssueVersion, request.TargetEventID, request.ID)
		return err
	})
	if err != nil {
		return ports.GetReviewRequestResult{}, err
	}
	return ports.GetReviewRequestResult{Request: request, Target: target, TargetStale: stale}, nil
}

// ListReviewRequests loads a deterministic page, accepting legacy offsets and
// continuing with an ordering-key cursor.
func (repository *ReviewRepository) ListReviewRequests(ctx context.Context, query ports.ListReviewRequestsQuery) (ports.ListReviewRequestsResult, error) {
	if repository == nil || repository.db == nil {
		return ports.ListReviewRequestsResult{}, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	if query.Offset < 0 {
		query.Offset = 0
	}
	where := `WHERE (review_requests.status NOT IN ('open', 'claimed') OR NOT EXISTS (
		SELECT 1 FROM issues WHERE issues.id = review_requests.issue_id AND issues.archived_at IS NOT NULL))`
	var args []any
	if query.Status != nil {
		where += " AND review_requests.status = ?"
		args = append(args, string(*query.Status))
	}
	if query.Claimable != nil {
		where += ` AND (review_requests.status = 'open' AND EXISTS (
			SELECT 1 FROM issues WHERE issues.id = review_requests.issue_id AND (` +
			reviewTargetStalenessSQL("review_requests.issue_id", "review_requests.target_issue_version", "review_requests.target_event_id", "review_requests.id") +
			`) = 0)) = ?`
		args = append(args, *query.Claimable)
	}
	var items []domain.ReviewRequest
	staleTargets := map[string]bool{}
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, queryer Queryer) error {
		pageWhere := where
		pageArgs := append([]any(nil), args...)
		afterCreatedAt, afterID := query.AfterCreatedAt, query.AfterID
		if afterID == "" && query.Offset > 0 {
			legacyWhere := ""
			var legacyArgs []any
			if query.Status != nil {
				legacyWhere = " WHERE status = ?"
				legacyArgs = append(legacyArgs, string(*query.Status))
			}
			legacyArgs = append(legacyArgs, query.Offset-1)
			err := queryer.QueryRowContext(ctx, `SELECT created_at, id FROM review_requests`+legacyWhere+
				` ORDER BY created_at DESC, id DESC LIMIT 1 OFFSET ?`, legacyArgs...).Scan(&afterCreatedAt, &afterID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		if afterID != "" {
			pageWhere += " AND (review_requests.created_at, review_requests.id) < (?, ?)"
			pageArgs = append(pageArgs, afterCreatedAt, afterID)
		}
		rows, err := queryer.QueryContext(ctx, `SELECT `+reviewRequestColumnsQualified+`
            FROM review_requests
            `+pageWhere+` ORDER BY review_requests.created_at DESC, review_requests.id DESC LIMIT ?`, append(pageArgs, query.Limit+1)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			request, err := scanReviewRequestRow(rows)
			if err != nil {
				return err
			}
			items = append(items, request)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		// Release the page cursor before the batch freshness query reuses
		// this connection within the same read snapshot.
		if err := rows.Close(); err != nil {
			return err
		}
		return batchReviewTargetStaleness(ctx, queryer, items[:min(len(items), query.Limit)], staleTargets)
	})
	if err != nil {
		return ports.ListReviewRequestsResult{}, err
	}
	hasMore := len(items) > query.Limit
	if hasMore {
		items = items[:query.Limit]
	}
	result := ports.ListReviewRequestsResult{Items: items, HasMore: hasMore, NextOffset: query.Offset + len(items), StaleTargets: staleTargets}
	if len(items) > 0 {
		result.LastCreatedAt, result.LastID = items[len(items)-1].CreatedAt, items[len(items)-1].ID
	}
	return result, nil
}

func batchReviewTargetStaleness(ctx context.Context, queryer Queryer, items []domain.ReviewRequest, staleTargets map[string]bool) error {
	if len(items) == 0 {
		return nil
	}
	values := make([]string, len(items))
	args := make([]any, 0, len(items)*4)
	requests := make(map[string]domain.ReviewRequest, len(items))
	for index, request := range items {
		values[index] = "(?, ?, ?, ?)"
		args = append(args, request.ID, request.IssueID, request.TargetIssueVersion, request.TargetEventID)
		requests[request.ID] = request
	}
	rows, err := queryer.QueryContext(ctx, `WITH page(id, issue_id, target_version, event_id) AS (VALUES `+strings.Join(values, ",")+`)
		SELECT page.id, issues.id IS NULL, `+reviewTargetStalenessSQL("page.issue_id", "page.target_version", "page.event_id", "page.id")+`,
			`+reviewTargetColumnsQualified+`
		FROM page LEFT JOIN issues ON issues.id = page.issue_id
		JOIN review_requests ON review_requests.id = page.id
		JOIN review_targets ON review_targets.id = review_requests.target_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id string
		var missing, stale bool
		var row reviewTargetRow
		if err := rows.Scan(&id, &missing, &stale, &row.ID, &row.IssueID, &row.IssueVersion,
			&row.LatestEventID, &row.ArtifactIDsJSON, &row.PurposesJSON, &row.Version, &row.CreatedAtText); err != nil {
			return err
		}
		if missing {
			return domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
		}
		target, err := reviewTargetFromRow(row)
		if err != nil {
			return err
		}
		if err := validateReviewTarget(requests[id], target); err != nil {
			return err
		}
		seen++
		if stale {
			staleTargets[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if seen != len(items) {
		return domain.NewError(domain.CodeStorageCorrupt, "review request target is missing", false)
	}
	return nil
}

func validateBatchReviewTargets(ctx context.Context, queryer Queryer, items []domain.ReviewRequest) error {
	if len(items) == 0 {
		return nil
	}
	values := make([]string, len(items))
	args := make([]any, 0, len(items)*2)
	requests := make(map[string]domain.ReviewRequest, len(items))
	for index, request := range items {
		values[index] = "(?, ?)"
		args = append(args, request.ID, request.IssueID)
		requests[request.ID] = request
	}
	rows, err := queryer.QueryContext(ctx, `WITH page(id, issue_id) AS (VALUES `+strings.Join(values, ",")+`)
		SELECT page.id, issues.id IS NULL, `+reviewTargetColumnsQualified+`
		FROM page LEFT JOIN issues ON issues.id = page.issue_id
		JOIN review_requests ON review_requests.id = page.id
		JOIN review_targets ON review_targets.id = review_requests.target_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id string
		var missing bool
		var row reviewTargetRow
		if err := rows.Scan(&id, &missing, &row.ID, &row.IssueID, &row.IssueVersion,
			&row.LatestEventID, &row.ArtifactIDsJSON, &row.PurposesJSON, &row.Version, &row.CreatedAtText); err != nil {
			return err
		}
		if missing {
			return domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
		}
		target, err := reviewTargetFromRow(row)
		if err != nil {
			return err
		}
		if err := validateReviewTarget(requests[id], target); err != nil {
			return err
		}
		seen++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if seen != len(items) {
		return domain.NewError(domain.CodeStorageCorrupt, "review request target is missing", false)
	}
	return nil
}

func invalidReviewTargetPositionSQL(issueID, eventID, requestID string) string {
	return `(` + eventID + ` > (SELECT COALESCE(MAX(id), 0) FROM issue_events)
		OR EXISTS (SELECT 1 FROM issue_events AS requested WHERE requested.issue_id = ` + issueID + `
			AND requested.event_type = 'review_requested' AND requested.id <= ` + eventID + `
			AND json_extract(requested.payload, '$.request_id') = NULLIF(` + requestID + `, '')))`
}

func reviewApprovalStalenessSQL(issueID, eventID, requestID string) string {
	return `(review_requests.approval_stale = 1 OR ` + invalidReviewTargetPositionSQL(issueID, eventID, requestID) + `)`
}

func batchReviewExportStaleness(ctx context.Context, queryer Queryer, items []domain.ReviewRequest, staleTargets, staleApprovals map[string]bool) error {
	if len(items) == 0 {
		return nil
	}
	values := make([]string, len(items))
	args := make([]any, 0, len(items)*4)
	for index, request := range items {
		values[index] = "(?, ?, ?, ?)"
		args = append(args, request.ID, request.IssueID, request.TargetIssueVersion, request.TargetEventID)
	}
	rows, err := queryer.QueryContext(ctx, `WITH page(id, issue_id, target_version, event_id) AS (VALUES `+strings.Join(values, ",")+`)
		SELECT page.id, issues.id IS NULL,
			`+reviewTargetStalenessSQL("page.issue_id", "page.target_version", "page.event_id", "page.id")+`,
			`+reviewApprovalStalenessSQL("page.issue_id", "page.event_id", "page.id")+`
		FROM page
		LEFT JOIN issues ON issues.id = page.issue_id
		JOIN review_requests ON review_requests.id = page.id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id string
		var missing, requestStale, approvalStale bool
		if err := rows.Scan(&id, &missing, &requestStale, &approvalStale); err != nil {
			return err
		}
		if missing {
			return domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
		}
		if requestStale {
			staleTargets[id] = true
		}
		if approvalStale {
			staleApprovals[id] = true
		}
		seen++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if seen != len(items) {
		return domain.NewError(domain.CodeStorageCorrupt, "review request is missing", false)
	}
	return nil
}

func reviewTargetStalenessSQL(issueID, version, eventID, requestID string) string {
	return `CASE
		WHEN issues.archived_at IS NOT NULL THEN 1
		WHEN EXISTS (SELECT 1 FROM review_requests AS marked WHERE marked.id = NULLIF(` + requestID + `, '') AND marked.known_stale = 1) THEN 1
		WHEN ` + invalidReviewTargetPositionSQL(issueID, eventID, requestID) + ` THEN 1
		WHEN EXISTS (SELECT 1 FROM issue_events AS event WHERE event.issue_id = ` + issueID + `
			AND event.id > ` + eventID + ` AND ` + reviewedWorkEventScopeSQL + `
			AND NOT (` + priorityOnlyIssueUpdateSQL + `)) THEN 1
		WHEN issues.version = ` + version + ` THEN 0
		ELSE issues.version != ` + version + ` + (SELECT COUNT(*) FROM issue_events AS event
			WHERE event.issue_id = ` + issueID + ` AND event.id > ` + eventID + `
			AND ` + reviewedWorkEventScopeSQL + ` AND ` + priorityOnlyIssueUpdateSQL + `)
		END`
}

// CancelReviewRequest transitions an open or claimed request to cancelled.
func (repository *ReviewRepository) CancelReviewRequest(ctx context.Context, command ports.ReviewMutationCommand) (ports.ReviewMutationResult, error) {
	if repository == nil || repository.db == nil {
		return ports.ReviewMutationResult{}, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	var result ports.ReviewMutationResult
	err := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ReviewMutationResult{}
		request, target, err := loadReviewRequestAndTarget(ctx, tx, command.RequestID)
		if err != nil {
			return err
		}
		if request.Version != command.ExpectedVersion {
			return domain.NewError(domain.CodeVersionConflict, "review request version conflict", true)
		}
		if request.Status != domain.ReviewRequestStatusOpen && request.Status != domain.ReviewRequestStatusClaimed {
			return domain.NewError(domain.CodeInvalidArgument, "review request cannot be cancelled", false)
		}
		resolvedAt := formatStorageTime(command.OccurredAt)
		// Cancelling a claimed request must end the review attempt it bound,
		// not merely detach it. A detached-but-active review lease keeps its
		// full authority: FinishAttempt reads an unbound review attempt whose
		// issue has no unresolved request as an *optional* review and accepts
		// review_outcome=approved, so a cancelled reviewer could still drive
		// the reviewed issue to done (ISSUE-228). Terminating the attempt in
		// this same transaction revokes that authority irrevocably, because
		// every attempt operation authenticates against status = 'active'
		// first (authenticateActiveAttempt in attempts.go).
		terminatedAttemptID := copyOptionalString(request.ActiveAttemptID)
		if terminatedAttemptID != nil {
			bound, err := loadActiveReviewRequestForAttempt(ctx, tx, *terminatedAttemptID)
			if err != nil {
				return err
			}
			if bound == nil || bound.ID != request.ID {
				return domain.NewError(domain.CodeStorageCorrupt, "review request attempt binding is inconsistent", false)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, active_attempt_id = NULL, resolved_at = ?, version = version + 1 WHERE id = ? AND version = ?`, domain.ReviewRequestStatusCancelled, resolvedAt, request.ID, request.Version); err != nil {
			return err
		}
		if terminatedAttemptID != nil {
			// AttemptStatusCancelled deliberately does not abandon a review
			// claim (terminalStatusAbandonsReviewClaim): the request is
			// already resolved as cancelled above and must not be handed back
			// to the next reviewer as open. Review attempts hold no
			// reservations (docs/12 §12.3), so the release reason only
			// matters if that rule is ever relaxed; force_released matches
			// the other termination a party outside the lease performs.
			terminated, err := terminateAttempt(ctx, tx, *terminatedAttemptID, domain.AttemptStatusCancelled,
				terminateAttemptReason{SessionID: command.SessionID, ReservationReleaseReason: domain.ReservationReleaseReasonForceReleased}, command.OccurredAt)
			if err != nil {
				return err
			}
			// A bound attempt that was not active is already terminal; its
			// authority is gone and there is nothing to record.
			if !terminated {
				terminatedAttemptID = nil
			}
		}
		if err := appendReviewEvent(ctx, tx, request.IssueID, "review_cancelled", command.SessionID, terminatedAttemptID, payloadForReviewEvent(request.ID, request.TargetID, terminatedAttemptID, nil, nil), resolvedAt); err != nil {
			return err
		}
		if terminatedAttemptID != nil {
			if err := appendAttemptCancelledEvent(ctx, tx, request.IssueID, *terminatedAttemptID, resolvedAt, command.SessionID); err != nil {
				return err
			}
		}
		request.Status = domain.ReviewRequestStatusCancelled
		request.ActiveAttemptID = nil
		request.ResolvedAt = pointerTime(parseTimestamp(resolvedAt))
		request.Version += 1
		result.Request = request
		result.Target = target
		return nil
	})
	if err != nil {
		return ports.ReviewMutationResult{}, err
	}
	return result, nil
}

// LookupReplaceReviewRequest serves a replay before any write is attempted.
// ReplaceReviewRequest still repeats this check in its writer transaction to
// close the lookup/write race.
func (repository *ReviewRepository) LookupReplaceReviewRequest(ctx context.Context, key string, hash []byte) (ports.ReplaceReviewRequestResult, bool, error) {
	return readIdempotencyJSON[ports.ReplaceReviewRequestResult](ctx, repository.db, replaceReviewRequestOperation, key, hash)
}

// ReplaceReviewRequest atomically supersedes a predecessor review request and
// creates its open successor. Rejecting a claimed predecessor here (rather
// than detaching its active attempt) is deliberate: this operation does not
// hold the attempt's lease token, so the lease holder must finish or
// interrupt its own attempt first.
func (repository *ReviewRepository) ReplaceReviewRequest(ctx context.Context, command ports.ReplaceReviewRequestCommand) (ports.ReplaceReviewRequestResult, error) {
	if repository == nil || repository.db == nil {
		return ports.ReplaceReviewRequestResult{}, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	if stringsTrimmed(command.SuccessorID) == "" {
		return ports.ReplaceReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "successor_id is required", false)
	}
	if _, err := ids.ParseStrict(command.SuccessorID); err != nil {
		return ports.ReplaceReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "successor_id is invalid", false)
	}
	if stringsTrimmed(command.SuccessorTargetID) == "" {
		return ports.ReplaceReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "successor_target_id is required", false)
	}
	if _, err := ids.ParseStrict(command.SuccessorTargetID); err != nil {
		return ports.ReplaceReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "successor_target_id is invalid", false)
	}
	var result ports.ReplaceReviewRequestResult
	err := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ReplaceReviewRequestResult{}
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		if command.IdempotencyKey != "" {
			saved, found, err := lookupIdempotencyJSON[ports.ReplaceReviewRequestResult](ctx, tx, replaceReviewRequestOperation, command.IdempotencyKey, command.RequestHash)
			if err != nil {
				return err
			}
			if found {
				result = saved
				return nil
			}
		}

		predecessor, _, err := loadReviewRequestAndTarget(ctx, tx, command.PredecessorRequestID)
		if err != nil {
			return err
		}
		if err := requireUnarchivedReviewIssue(ctx, tx, predecessor.IssueID); err != nil {
			return err
		}
		if predecessor.Version != command.PredecessorExpectedVersion {
			return domain.NewError(domain.CodeVersionConflict, "review request version conflict", true)
		}
		switch predecessor.Status {
		case domain.ReviewRequestStatusOpen:
			// only a currently open predecessor can be replaced.
		case domain.ReviewRequestStatusClaimed:
			return domain.NewError(domain.CodeReviewRequestClaimed,
				"review request is claimed; finish or interrupt the active attempt before replacing it", false)
		default:
			return domain.NewError(domain.CodeReviewRequestNotReplaceable, "review request cannot be replaced", false)
		}

		// The successor freezes a new target, so it is held to the same rule
		// as a fresh create: replacing a stale request with another stale
		// one just moves the eventual finish-time failure (ISSUE-188).
		stale, err := reviewTargetStale(ctx, tx, predecessor.IssueID, command.TargetIssueVersion, command.TargetEventID, "")
		if err != nil {
			return err
		}
		if stale {
			return staleReviewTargetError()
		}

		// A caller that names no purposes inherits the predecessor's --
		// there is nothing else to inherit from at this layer (domain
		// validation has no predecessor to read), and re-review typically
		// continues covering the same scope. A caller that does name
		// purposes gets exactly those, already validated and normalized.
		purposes := command.Purposes
		if len(purposes) == 0 {
			purposes = predecessor.Purposes
		}

		activeForVersion, err := repository.loadActiveRequestForIssueVersion(ctx, tx, predecessor.IssueID, command.TargetIssueVersion)
		if err != nil {
			return err
		}
		if activeForVersion != nil && activeForVersion.ID != predecessor.ID {
			return domain.NewError(domain.CodeReviewAlreadyExists, "review request already exists for target", false)
		}
		target, err := repository.ensureTarget(ctx, tx, ports.CreateReviewRequestCommand{
			RequestID:          "",
			TargetID:           command.SuccessorTargetID,
			IssueID:            predecessor.IssueID,
			TargetIssueVersion: command.TargetIssueVersion,
			TargetEventID:      command.TargetEventID,
			ArtifactIDs:        command.ArtifactIDs,
			Purposes:           purposes,
			OccurredAt:         command.OccurredAt,
		})
		if err != nil {
			return err
		}
		if err := requireReviewPurposeCoverage(ctx, tx, target.ID, purposes); err != nil {
			return err
		}

		occurredAt := formatStorageTime(command.OccurredAt)
		if _, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, active_attempt_id = NULL, resolved_at = ?, version = version + 1 WHERE id = ? AND version = ?`,
			domain.ReviewRequestStatusSuperseded, occurredAt, predecessor.ID, predecessor.Version); err != nil {
			return err
		}

		successorID := command.SuccessorID
		artifactIDsJSON, err := jsonMarshalArtifacts(command.ArtifactIDs)
		if err != nil {
			return err
		}
		purposesJSON, err := marshalReviewPurposes(purposes)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_requests(
            id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json,
            status, supersedes_id, active_attempt_id, version, created_at, resolved_at
        ) VALUES (?, ?, ?, ?, ?, ?, ?, 'open', ?, NULL, 1, ?, NULL)`,
			successorID, target.ID, predecessor.IssueID, command.TargetIssueVersion, command.TargetEventID, string(artifactIDsJSON), string(purposesJSON),
			predecessor.ID, occurredAt,
		); err != nil {
			return err
		}

		if err := appendReviewEvent(ctx, tx, predecessor.IssueID, "review_superseded", command.SessionID, nil,
			payloadForReplaceReviewEvent(predecessor.ID, predecessor.TargetID, successorID, ""), occurredAt); err != nil {
			return err
		}
		if err := appendReviewEvent(ctx, tx, predecessor.IssueID, "review_requested", command.SessionID, nil,
			payloadForReplaceReviewEvent(successorID, target.ID, "", predecessor.ID), occurredAt); err != nil {
			return err
		}

		latestEventID, err := latestIssueEventIDInTransaction(ctx, tx)
		if err != nil {
			return err
		}

		predecessor.Status = domain.ReviewRequestStatusSuperseded
		predecessor.ActiveAttemptID = nil
		predecessor.ResolvedAt = pointerTime(parseTimestamp(occurredAt))
		predecessor.Version++

		supersedesID := predecessor.ID
		result = ports.ReplaceReviewRequestResult{
			Predecessor: predecessor,
			Successor: domain.ReviewRequest{
				ID:                 successorID,
				IssueID:            predecessor.IssueID,
				TargetID:           target.ID,
				TargetIssueVersion: command.TargetIssueVersion,
				TargetEventID:      command.TargetEventID,
				ArtifactIDs:        append([]string(nil), command.ArtifactIDs...),
				Purposes:           append([]string(nil), purposes...),
				Status:             domain.ReviewRequestStatusOpen,
				SupersedesID:       &supersedesID,
				Version:            1,
				CreatedAt:          parseTimestamp(occurredAt),
			},
			SuccessorTarget: target,
			LatestEventID:   latestEventID,
		}

		if command.IdempotencyKey != "" {
			if err := storeIdempotencyJSON(ctx, tx, replaceReviewRequestOperation, command.IdempotencyKey, command.RequestHash, result, command.OccurredAt, "cannot encode replace review request response"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ports.ReplaceReviewRequestResult{}, err
	}
	return result, nil
}

// ClaimReviewRequest transitions an open request to claimed with a review attempt.
func (repository *ReviewRepository) ClaimReviewRequest(ctx context.Context, command ports.ReviewMutationCommand) (ports.ReviewMutationResult, error) {
	if repository == nil || repository.db == nil {
		return ports.ReviewMutationResult{}, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	if command.ActiveAttemptID == nil || stringsTrimmed(*command.ActiveAttemptID) == "" {
		return ports.ReviewMutationResult{}, domain.NewError(domain.CodeInvalidArgument, "active_attempt_id is required", false)
	}
	var result ports.ReviewMutationResult
	// staleReviewTargetErr is reported to the caller after the transaction
	// commits, not returned from inside it: the supersede this path performs
	// is the point of the call and must survive, exactly as FinishAttempt's
	// own stale-target handling does (attempts.go).
	var staleReviewTargetErr error
	err := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ReviewMutationResult{}
		staleReviewTargetErr = nil
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		request, target, err := loadReviewRequestAndTarget(ctx, tx, command.RequestID)
		if err != nil {
			return err
		}
		if request.Version != command.ExpectedVersion {
			return domain.NewError(domain.CodeVersionConflict, "review request version conflict", true)
		}
		if request.Status != domain.ReviewRequestStatusOpen {
			return domain.NewError(domain.CodeInvalidArgument, "review request cannot be claimed", false)
		}
		// A stale request is not claimable (docs/09): supersede it here
		// rather than letting a reviewer spend an attempt discovering the
		// staleness at finish.
		stale, err := reviewTargetStale(ctx, tx, request.IssueID, request.TargetIssueVersion, request.TargetEventID, request.ID)
		if err != nil {
			return err
		}
		if stale {
			if err := supersedeOpenReviewRequest(ctx, tx, request, command.OccurredAt, command.SessionID); err != nil {
				return err
			}
			staleReviewTargetErr = staleReviewTargetError()
			return nil
		}
		var attemptIssueID, attemptKind, attemptStatus, leaseExpiresAtText string
		if err := tx.QueryRowContext(ctx, `SELECT issue_id, kind, status, lease_expires_at FROM work_attempts WHERE id = ?`, *command.ActiveAttemptID).Scan(&attemptIssueID, &attemptKind, &attemptStatus, &leaseExpiresAtText); err != nil {
			if isNoRowsError(err) {
				return domain.NewError(domain.CodeAttemptNotFound, "review attempt not found", false)
			}
			return err
		}
		if attemptStatus != string(domain.AttemptStatusActive) {
			return domain.NewError(domain.CodeAttemptNotActive, "review attempt is not active", false)
		}
		if attemptKind != string(domain.AttemptKindReview) {
			return domain.NewError(domain.CodeInvalidArgument, "attempt is not a review attempt", false)
		}
		if attemptIssueID != request.IssueID {
			return domain.NewError(domain.CodeInvalidArgument, "attempt does not belong to the review request issue", false)
		}
		leaseExpiresAt, err := parseIssueTimestamp("lease_expires_at", leaseExpiresAtText)
		if err != nil {
			return err
		}
		if !leaseExpiresAt.After(command.OccurredAt.UTC()) {
			return domain.NewError(domain.CodeLeaseExpired, "review attempt lease has expired", false)
		}
		var assignedRequestID string
		err = tx.QueryRowContext(ctx, `SELECT id FROM review_requests WHERE active_attempt_id = ? AND id <> ? AND status IN ('open','claimed')`, *command.ActiveAttemptID, request.ID).Scan(&assignedRequestID)
		switch {
		case err == nil:
			return domain.NewError(domain.CodeActiveAttemptExists, "review attempt is already assigned to another review request", false)
		case !isNoRowsError(err):
			return err
		}
		claimedAt := formatStorageTime(command.OccurredAt)
		if _, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, active_attempt_id = ?, resolved_at = NULL, version = version + 1 WHERE id = ? AND version = ?`, domain.ReviewRequestStatusClaimed, *command.ActiveAttemptID, request.ID, request.Version); err != nil {
			return err
		}
		if err := appendReviewEvent(ctx, tx, request.IssueID, "review_claimed", command.SessionID, command.ActiveAttemptID,
			payloadForReviewEvent(request.ID, request.TargetID, command.ActiveAttemptID, nil, nil), claimedAt); err != nil {
			return err
		}
		request.Status = domain.ReviewRequestStatusClaimed
		request.ActiveAttemptID = copyOptionalString(command.ActiveAttemptID)
		request.ResolvedAt = nil
		request.Version += 1
		result.Request = request
		result.Target = target
		return nil
	})
	if err != nil {
		return ports.ReviewMutationResult{}, err
	}
	if staleReviewTargetErr != nil {
		return ports.ReviewMutationResult{}, staleReviewTargetErr
	}
	return result, nil
}

// supersedeOpenReviewRequest resolves an open request as superseded and
// records the matching review event. Used wherever an open request is found
// to have gone stale (claim time, and the claim-time binding in attempts.go).
func supersedeOpenReviewRequest(ctx context.Context, tx Executor, request domain.ReviewRequest, occurredAt time.Time, sessionID *string) error {
	resolvedAt := formatStorageTime(occurredAt)
	res, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, active_attempt_id = NULL, resolved_at = ?, version = version + 1
		WHERE id = ? AND status = 'open'`, domain.ReviewRequestStatusSuperseded, resolvedAt, request.ID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return nil
	}
	return appendReviewEvent(ctx, tx, request.IssueID, "review_superseded", sessionID, nil,
		payloadForReviewEvent(request.ID, request.TargetID, nil, nil, nil), resolvedAt)
}

// ResolveReviewRequest cannot safely resolve without an authenticated attempt.
func (repository *ReviewRepository) ResolveReviewRequest(ctx context.Context, command ports.ResolveReviewRequestCommand) (ports.ResolveReviewRequestResult, error) {
	if repository == nil || repository.db == nil {
		return ports.ResolveReviewRequestResult{}, domain.NewError(domain.CodeStorageConfiguration, "SQLite database is required", false)
	}
	return ports.ResolveReviewRequestResult{}, domain.NewError(domain.CodeInvalidArgument, "resolve review requests through finish_attempt", false)
}

const reviewRequestColumns = `id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, supersedes_id, active_attempt_id, version, created_at, resolved_at`

const reviewRequestColumnsQualified = `review_requests.id, review_requests.target_id, review_requests.issue_id, review_requests.target_issue_version, review_requests.target_event_id, review_requests.artifact_ids_json, review_requests.purposes_json, review_requests.status, review_requests.supersedes_id, review_requests.active_attempt_id, review_requests.version, review_requests.created_at, review_requests.resolved_at`

// scanReviewRequestRow scans one row shaped like reviewRequestColumns (or its
// qualified counterpart) into a domain.ReviewRequest.
func scanReviewRequestRow(row scanner) (domain.ReviewRequest, error) {
	var request domain.ReviewRequest
	var artifactIDsJSON, purposesJSON []byte
	var status string
	var supersedesID, activeAttemptID sql.NullString
	var createdAtText string
	var resolvedAtText sql.NullString
	if err := row.Scan(&request.ID, &request.TargetID, &request.IssueID, &request.TargetIssueVersion, &request.TargetEventID,
		&artifactIDsJSON, &purposesJSON, &status, &supersedesID, &activeAttemptID, &request.Version, &createdAtText, &resolvedAtText); err != nil {
		return domain.ReviewRequest{}, err
	}
	if err := populateReviewRequest(&request, artifactIDsJSON, purposesJSON, status, supersedesID, activeAttemptID, createdAtText, resolvedAtText); err != nil {
		return domain.ReviewRequest{}, err
	}
	return request, nil
}

func populateReviewRequest(request *domain.ReviewRequest, artifactIDsJSON, purposesJSON []byte, status string, supersedesID, activeAttemptID sql.NullString, createdAtText string, resolvedAtText sql.NullString) error {
	artifactIDs, err := unmarshalArtifactIDs(artifactIDsJSON)
	if err != nil {
		return err
	}
	purposes, err := unmarshalReviewPurposes(purposesJSON)
	if err != nil {
		return err
	}
	request.ArtifactIDs = artifactIDs
	request.Purposes = purposes
	request.Status = domain.ReviewRequestStatus(status)
	if supersedesID.Valid {
		value := supersedesID.String
		request.SupersedesID = &value
	}
	if activeAttemptID.Valid {
		value := activeAttemptID.String
		request.ActiveAttemptID = &value
	}
	request.CreatedAt, err = parseIssueTimestamp("created_at", createdAtText)
	if err != nil {
		return err
	}
	if resolvedAtText.Valid {
		value, err := parseIssueTimestamp("resolved_at", resolvedAtText.String)
		if err != nil {
			return err
		}
		request.ResolvedAt = &value
	}
	return nil
}

const reviewTargetColumns = `id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at`

const reviewTargetColumnsQualified = `review_targets.id, review_targets.issue_id, review_targets.issue_version, review_targets.latest_event_id, review_targets.artifact_ids_json, review_targets.purposes_json, review_targets.version, review_targets.created_at`

func scanReviewTargetRow(row scanner) (reviewTargetRow, error) {
	var target reviewTargetRow
	err := row.Scan(&target.ID, &target.IssueID, &target.IssueVersion, &target.LatestEventID,
		&target.ArtifactIDsJSON, &target.PurposesJSON, &target.Version, &target.CreatedAtText)
	return target, err
}

// ensureTarget returns the review target for (command.IssueID,
// command.TargetIssueVersion), creating it -- together with its immutable
// review_approval gate snapshot (docs/02 §17.6, ISSUE-173) -- the first time
// any request names that issue version. A target is frozen once and reused
// by every later request against the same issue version (the existing-row
// branch below), so its own purposes and snapshot never change after
// creation; callers must instead check their OWN purposes against the
// target's frozen snapshot (done by CreateReviewRequest/ReplaceReviewRequest
// right after this returns), not re-derive requirements here.
func (repository *ReviewRepository) ensureTarget(ctx context.Context, tx Executor, command ports.CreateReviewRequestCommand) (domain.ReviewTarget, error) {
	artifactIDsJSON, err := jsonMarshalArtifacts(command.ArtifactIDs)
	if err != nil {
		return domain.ReviewTarget{}, err
	}
	createdAt := formatStorageTime(command.OccurredAt)

	purposesJSON, err := marshalReviewPurposes(command.Purposes)
	if err != nil {
		return domain.ReviewTarget{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?)`, command.TargetID, command.IssueID, command.TargetIssueVersion, command.TargetEventID,
		string(artifactIDsJSON), string(purposesJSON), createdAt); err != nil {
		return domain.ReviewTarget{}, err
	}
	if err := freezeReviewTargetGateSnapshot(ctx, tx, command.TargetID, command.IssueID, command.TargetIssueVersion, command.OccurredAt); err != nil {
		return domain.ReviewTarget{}, err
	}
	return domain.ReviewTarget{
		ID: command.TargetID, IssueID: command.IssueID, IssueVersion: command.TargetIssueVersion,
		LatestEventID: command.TargetEventID, ArtifactIDs: append([]string(nil), command.ArtifactIDs...),
		Purposes: append([]string(nil), command.Purposes...), Version: 1, CreatedAt: parseTimestamp(createdAt),
	}, nil
}

// freezeReviewTargetGateSnapshot resolves every currently active
// review_approval requirement matching issueID's type/labels and freezes it
// onto targetID's immutable gate snapshot (docs/02 §17.6), the review-target
// counterpart of the full-requirement-set snapshot claim_work freezes onto a
// work attempt. Unlike that full snapshot, this one is deliberately narrowed
// to review_approval requirements: no other requirement kind ever applies at
// approve_review (docs/02 §17.4), and complete_work_to_done -- the kind's
// other applicable point -- re-evaluates against a live issue-scoped
// approval lookup, not this snapshot.
func freezeReviewTargetGateSnapshot(ctx context.Context, tx Executor, targetID, issueID string, issueVersion int64, now time.Time) error {
	issue, err := loadIssueForMutation(ctx, tx, domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: issueID})
	if err != nil {
		return err
	}
	policies, err := loadActiveWorkflowPolicies(ctx, tx)
	if err != nil {
		return err
	}
	matched := domain.MatchWorkflowPolicies(policies, issue.Type, labelNames(issue.Labels))
	sourcePolicies := matchingSourcePolicies(policies, issue.Type, labelNames(issue.Labels))
	requirements := make([]domain.PolicyRequirement, 0, len(matched))
	for _, requirement := range matched {
		if requirement.Kind == domain.RequirementKindReviewApproval {
			requirements = append(requirements, requirement)
		}
	}
	snapshot, err := domain.NewGateSnapshot(requirements, sourcePolicies, issueVersion, now)
	if err != nil {
		return err
	}
	return insertReviewTargetGateSnapshot(ctx, tx, targetID, snapshot)
}

// reviewApprovalPurposesRequired returns the distinct, sorted set of
// purposes a frozen review_approval requirement snapshot requires. Every
// requirement in a review-target snapshot is review_approval-kind by
// construction (freezeReviewTargetGateSnapshot never stores any other
// kind), so this does not re-filter by kind.
func reviewApprovalPurposesRequired(requirements []domain.PolicyRequirement) []string {
	seen := make(map[string]bool, len(requirements))
	var purposes []string
	for _, requirement := range requirements {
		if seen[requirement.Purpose] {
			continue
		}
		seen[requirement.Purpose] = true
		purposes = append(purposes, requirement.Purpose)
	}
	sort.Strings(purposes)
	return purposes
}

// missingReviewPurposes returns the entries of required not present in
// covered, sorted, for a deterministic error detail order.
func missingReviewPurposes(required, covered []string) []string {
	have := make(map[string]bool, len(covered))
	for _, purpose := range covered {
		have[purpose] = true
	}
	var missing []string
	for _, purpose := range required {
		if !have[purpose] {
			missing = append(missing, purpose)
		}
	}
	sort.Strings(missing)
	return missing
}

// requireReviewPurposeCoverage loads targetID's frozen review_approval
// snapshot and rejects with CodeReviewPurposeRequired if purposes omits any
// requirement it lists (docs/02 §17.5's "resolves current approve_review
// requirements and rejects a request that does not include every required
// purpose for its target"). A missing snapshot is treated as no
// requirements, not an error, mirroring evaluateGateAgainstAttemptSnapshot's
// same defensive handling -- every target created through ensureTarget
// always has one, so this only guards against a target that somehow
// predates this code path.
func requireReviewPurposeCoverage(ctx context.Context, tx Executor, targetID string, purposes []string) error {
	snapshot, err := loadGateSnapshot(ctx, tx, "review_target_gate_snapshots", "target_id", targetID)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) && domainErr.Code == domain.CodeGateSnapshotNotFound {
			return nil
		}
		return err
	}
	required := reviewApprovalPurposesRequired(snapshot.Requirements)
	missing := missingReviewPurposes(required, purposes)
	if len(missing) == 0 {
		return nil
	}
	details := make([]domain.Detail, len(missing))
	for index, purpose := range missing {
		details[index] = domain.Detail{Field: "purposes", Code: domain.CodeReviewPurposeRequired,
			Message: fmt.Sprintf("purpose %q is required by an active review_approval policy for this target", purpose)}
	}
	return domain.NewError(domain.CodeReviewPurposeRequired, "review request purposes do not cover every required purpose", false, details...)
}

func (repository *ReviewRepository) loadActiveRequestForIssueVersion(ctx context.Context, queryer Queryer, issueID string, issueVersion int64) (*domain.ReviewRequest, error) {
	request, err := scanReviewRequestRow(queryer.QueryRowContext(ctx, `SELECT `+reviewRequestColumns+`
	FROM review_requests WHERE issue_id = ? AND target_issue_version = ? AND status IN ('open','claimed') LIMIT 1`, issueID, issueVersion))
	if err != nil {
		if isNoRowsError(err) {
			return nil, nil
		}
		return nil, err
	}
	return &request, nil
}

func loadReviewRequestAndTarget(ctx context.Context, queryer Queryer, requestID string) (domain.ReviewRequest, domain.ReviewTarget, error) {
	row := queryer.QueryRowContext(ctx, `SELECT `+reviewRequestColumnsQualified+`,
        `+reviewTargetColumnsQualified+`
        FROM review_requests
        LEFT JOIN review_targets ON review_targets.id = review_requests.target_id
        WHERE review_requests.id = ?`, requestID)
	request, target, err := scanReviewRequestAndTargetRow(row)
	if err != nil {
		if isNoRowsError(err) {
			return domain.ReviewRequest{}, domain.ReviewTarget{}, domain.NewError(domain.CodeIssueNotFound, "review request not found", false)
		}
		return domain.ReviewRequest{}, domain.ReviewTarget{}, err
	}
	if err := validateReviewTarget(request, target); err != nil {
		return domain.ReviewRequest{}, domain.ReviewTarget{}, err
	}
	return request, target, nil
}

func validateReviewTarget(request domain.ReviewRequest, target domain.ReviewTarget) error {
	if target.ID != request.TargetID || target.IssueID != request.IssueID ||
		target.IssueVersion != request.TargetIssueVersion || target.LatestEventID != request.TargetEventID ||
		!sameArtifactIDs(target.ArtifactIDs, request.ArtifactIDs) {
		return domain.NewError(domain.CodeStorageCorrupt, "review request does not match its frozen target", false)
	}
	return nil
}

// scanReviewRequestAndTargetRow scans one row shaped like
// reviewRequestColumnsQualified followed by reviewTargetColumnsQualified --
// the LEFT JOIN loadReviewRequestAndTarget runs to load a request with its
// target in one round trip.
func scanReviewRequestAndTargetRow(row scanner) (domain.ReviewRequest, domain.ReviewTarget, error) {
	var request domain.ReviewRequest
	var target reviewTargetRow
	var targetID, targetIssueID, targetCreatedAt sql.NullString
	var targetIssueVersion, targetEventID, targetVersion sql.NullInt64
	var artifactIDsJSON, purposesJSON []byte
	var status string
	var supersedesID, activeAttemptID sql.NullString
	var createdAtText string
	var resolvedAtText sql.NullString
	if err := row.Scan(&request.ID, &request.TargetID, &request.IssueID, &request.TargetIssueVersion, &request.TargetEventID,
		&artifactIDsJSON, &purposesJSON, &status, &supersedesID, &activeAttemptID, &request.Version, &createdAtText, &resolvedAtText,
		&targetID, &targetIssueID, &targetIssueVersion, &targetEventID, &target.ArtifactIDsJSON, &target.PurposesJSON, &targetVersion, &targetCreatedAt,
	); err != nil {
		return domain.ReviewRequest{}, domain.ReviewTarget{}, err
	}
	if !targetID.Valid || !targetIssueID.Valid || !targetIssueVersion.Valid || !targetEventID.Valid || !targetVersion.Valid || !targetCreatedAt.Valid {
		return domain.ReviewRequest{}, domain.ReviewTarget{}, domain.NewError(domain.CodeStorageCorrupt, "review target is missing or incomplete", false)
	}
	target.ID, target.IssueID, target.CreatedAtText = targetID.String, targetIssueID.String, targetCreatedAt.String
	target.IssueVersion, target.LatestEventID, target.Version = targetIssueVersion.Int64, targetEventID.Int64, targetVersion.Int64
	if err := populateReviewRequest(&request, artifactIDsJSON, purposesJSON, status, supersedesID, activeAttemptID, createdAtText, resolvedAtText); err != nil {
		return domain.ReviewRequest{}, domain.ReviewTarget{}, err
	}
	parsedTarget, err := reviewTargetFromRow(target)
	if err != nil {
		return domain.ReviewRequest{}, domain.ReviewTarget{}, err
	}
	return request, parsedTarget, nil
}

// newReviewApprovalID mints a fresh ULID for one review_approvals row. Every
// other write command's IDs are generated at the application layer (the
// implementation baseline decision: "generate ULIDs from injected time and
// cryptographic entropy" -- describing the mechanism, not literally
// forbidding this), but the number of approvals one approve_review
// resolution writes -- one per request.Purposes entry -- is discovered only
// after loading, mid-transaction, the review request bound to the resolving
// attempt (internal/adapters/sqlite/attempts.go's
// loadActiveReviewRequestForAttempt). Unlike finish_attempt's artifact IDs,
// whose count the caller's own input already fixes before the transaction
// starts, no pre-transaction read can supply this count without adding a
// speculative extra round trip and a TOCTOU window against the very request
// this resolution is about to mutate. now is the same injected transaction
// timestamp used everywhere else; only the entropy source (crypto/rand,
// matching every other ID in this codebase) is sourced locally.
func newReviewApprovalID(now time.Time) (string, error) {
	id, err := ulid.New(ulid.Timestamp(now), rand.Reader)
	if err != nil {
		return "", domain.WrapError(err, domain.CodeIDGeneration, "cannot generate review approval identifier", false)
	}
	return id.String(), nil
}

// insertReviewApprovals writes one immutable review_approvals row per
// purpose in request.Purposes, granted by attemptID's approval of request
// (docs/02 §17.5, ISSUE-173). Called only for the approved outcome, in the
// same transaction that resolves the request -- an approval is durable proof
// tied to the exact target version/event position the request was bound to,
// never re-derived later.
func insertReviewApprovals(ctx context.Context, tx Executor, request domain.ReviewRequest, attemptID string, now time.Time) error {
	timestamp := formatStorageTime(now)
	for _, purpose := range request.Purposes {
		id, err := newReviewApprovalID(now)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_approvals(
			id, issue_id, target_id, request_id, attempt_id, purpose, target_issue_version, target_event_id, version, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
			id, request.IssueID, request.TargetID, request.ID, attemptID, purpose, request.TargetIssueVersion, request.TargetEventID, timestamp,
		); err != nil {
			return err
		}
	}
	return nil
}

// loadIssueReviewApprovalPurposes returns the set of purposes issueID holds
// at least one *still-fresh* approval for. An approval contributes its
// purpose only while nothing disqualifying has happened to the issue after
// the target_event_id it was granted against -- the same
// reviewedWorkChangedSince predicate approve_review applies to its own
// frozen target (docs/02 §17.5). Used to populate
// GateEvidence.ReviewApprovalPurposes at complete_work_to_done, and by the
// work-context summary and the evaluate_gates diagnostic, so all three
// report the same freshness.
//
// ISSUE-223: the lookup used to be plain existence. That made the
// reviewer-free path laxer than the reviewer-involving one, which is
// backwards for a gate whose whole point is that a human looked: an issue
// approved for `security`, reopened (done -> ready is an ordinary
// transition), then modified and completed straight to done with no new
// review, satisfied the gate with an approval granted for code nobody had
// reviewed. "Ever signed off" is a legitimately weaker check, but it must
// not be the invisible default meaning of review_approval.
//
// Freshness is monotone in target_event_id: if nothing disqualifying
// happened after position E, nothing happened after any later position
// either. So the distinct positions are probed in ascending order and the
// first fresh one makes every later position fresh too, bounding the probes
// to the number of distinct approval positions -- in practice one.
func loadIssueReviewApprovalPurposes(ctx context.Context, tx Executor, issueID string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT approval.target_event_id, approval.purpose, request.purposes_json
		FROM review_approvals AS approval
		JOIN review_requests AS request ON request.id = approval.request_id
		JOIN review_targets AS target ON target.id = approval.target_id
		JOIN work_attempts AS attempt ON attempt.id = approval.attempt_id
		WHERE approval.issue_id = ?
		AND request.status = 'approved'
		AND request.issue_id = approval.issue_id
		AND request.target_id = approval.target_id
		AND target.issue_id = approval.issue_id
		AND attempt.issue_id = approval.issue_id
		AND request.approval_stale = 0
		AND NOT EXISTS (SELECT 1 FROM review_approval_staleness WHERE approval_id = approval.id)
		AND NOT `+
		invalidReviewTargetPositionSQL("request.issue_id", "request.target_event_id", "request.id")+
		` ORDER BY approval.target_event_id ASC`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var positions []int64
	purposesAt := make(map[int64][]string)
	for rows.Next() {
		var targetEventID int64
		var purpose string
		var purposesJSON []byte
		if err := rows.Scan(&targetEventID, &purpose, &purposesJSON); err != nil {
			return nil, err
		}
		requestPurposes, err := unmarshalReviewPurposes(purposesJSON)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(requestPurposes, purpose) {
			continue
		}
		if _, seen := purposesAt[targetEventID]; !seen {
			positions = append(positions, targetEventID)
		}
		purposesAt[targetEventID] = append(purposesAt[targetEventID], purpose)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	purposes := make(map[string]bool)
	fresh := false
	for _, position := range positions {
		if !fresh {
			changed, err := reviewedWorkChangedSince(ctx, tx, issueID, position)
			if err != nil {
				return nil, err
			}
			if changed {
				continue
			}
			fresh = true
		}
		for _, purpose := range purposesAt[position] {
			purposes[purpose] = true
		}
	}
	return purposes, nil
}

// loadIssueReviewApprovalPurposesBatch loads fresh review-approval purposes for
// multiple issues in at most 2 queries (one candidate approval query and one
// grouped MAX(id) freshness query over issue_events).
func loadIssueReviewApprovalPurposesBatch(ctx context.Context, query Queryer, issueIDs []string) (map[string]map[string]bool, error) {
	result := make(map[string]map[string]bool, len(issueIDs))
	if len(issueIDs) == 0 {
		return result, nil
	}
	type candidateApproval struct {
		issueID       string
		targetEventID int64
		purpose       string
	}
	var candidates []candidateApproval
	issueHasCandidates := make(map[string]bool)
	var candidateIssueIDs []string
	if err := forEachSQLiteChunk(issueIDs, func(chunk []string) error {
		args := make([]any, len(chunk))
		for index, id := range chunk {
			args[index] = id
		}
		rows, err := query.QueryContext(ctx, `SELECT approval.issue_id, approval.target_event_id, approval.purpose, request.purposes_json
			FROM review_approvals AS approval
			JOIN review_requests AS request ON request.id = approval.request_id
			JOIN review_targets AS target ON target.id = approval.target_id
			JOIN work_attempts AS attempt ON attempt.id = approval.attempt_id
			WHERE approval.issue_id IN (`+graphPlaceholders(len(chunk))+`)
			AND request.status = 'approved'
			AND request.issue_id = approval.issue_id
			AND request.target_id = approval.target_id
			AND target.issue_id = approval.issue_id
			AND attempt.issue_id = approval.issue_id
			AND request.approval_stale = 0
			AND NOT EXISTS (SELECT 1 FROM review_approval_staleness WHERE approval_id = approval.id)
			AND NOT `+
			invalidReviewTargetPositionSQL("request.issue_id", "request.target_event_id", "request.id")+
			` ORDER BY approval.issue_id ASC, approval.target_event_id ASC`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var issueID, purpose string
			var targetEventID int64
			var purposesJSON []byte
			if err := rows.Scan(&issueID, &targetEventID, &purpose, &purposesJSON); err != nil {
				_ = rows.Close()
				return err
			}
			requestPurposes, err := unmarshalReviewPurposes(purposesJSON)
			if err != nil {
				_ = rows.Close()
				return err
			}
			if !slices.Contains(requestPurposes, purpose) {
				continue
			}
			candidates = append(candidates, candidateApproval{
				issueID: issueID, targetEventID: targetEventID, purpose: purpose,
			})
			if !issueHasCandidates[issueID] {
				issueHasCandidates[issueID] = true
				candidateIssueIDs = append(candidateIssueIDs, issueID)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		return rows.Close()
	}); err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return result, nil
	}

	maxChangedEventID := make(map[string]int64, len(candidateIssueIDs))
	if err := forEachSQLiteChunk(candidateIssueIDs, func(chunk []string) error {
		headArgs := make([]any, len(chunk))
		for index, id := range chunk {
			headArgs[index] = id
		}
		headRows, err := query.QueryContext(ctx, `SELECT event.issue_id, COALESCE(MAX(event.id), 0)
			FROM issue_events AS event
			WHERE event.issue_id IN (`+graphPlaceholders(len(chunk))+`)
			AND `+reviewedWorkEventScopeSQL+`
			AND NOT (`+priorityOnlyIssueUpdateSQL+`)
			GROUP BY event.issue_id`, headArgs...)
		if err != nil {
			return err
		}
		for headRows.Next() {
			var issueID string
			var maxID int64
			if err := headRows.Scan(&issueID, &maxID); err != nil {
				_ = headRows.Close()
				return err
			}
			maxChangedEventID[issueID] = maxID
		}
		if err := headRows.Err(); err != nil {
			_ = headRows.Close()
			return err
		}
		return headRows.Close()
	}); err != nil {
		return nil, err
	}

	for _, candidate := range candidates {
		if candidate.targetEventID < maxChangedEventID[candidate.issueID] {
			continue
		}
		purposes := result[candidate.issueID]
		if purposes == nil {
			purposes = make(map[string]bool)
			result[candidate.issueID] = purposes
		}
		purposes[candidate.purpose] = true
	}
	return result, nil
}

// reviewPurposeSet converts a purposes list to the set shape
// domain.GateEvidence.ReviewApprovalPurposes expects.
func reviewPurposeSet(purposes []string) map[string]bool {
	set := make(map[string]bool, len(purposes))
	for _, purpose := range purposes {
		set[purpose] = true
	}
	return set
}

func reviewRequestStatusForOutcome(outcome domain.ReviewOutcome) domain.ReviewRequestStatus {
	switch outcome {
	case domain.ReviewOutcomeApproved:
		return domain.ReviewRequestStatusApproved
	case domain.ReviewOutcomeChangesRequested:
		return domain.ReviewRequestStatusChangesRequested
	case domain.ReviewOutcomeBlocked:
		return domain.ReviewRequestStatusBlocked
	default:
		return domain.ReviewRequestStatusCancelled
	}
}

func reviewEventTypeForOutcome(outcome domain.ReviewOutcome) domain.ReviewEventType {
	switch outcome {
	case domain.ReviewOutcomeApproved:
		return domain.ReviewEventTypeApproved
	case domain.ReviewOutcomeChangesRequested:
		return domain.ReviewEventTypeChangesRequested
	case domain.ReviewOutcomeBlocked:
		return domain.ReviewEventTypeBlocked
	default:
		return domain.ReviewEventTypeCancelled
	}
}

// appendReviewEvent inserts one review-lifecycle event into the unified
// issue_events table (source='review'). This is the single insertion point
// every review event append site in this package uses, so review events
// fully participate in GetChanges, staleness, and activity alongside plain
// issue events (docs/02, docs/04 §7.1, ISSUE-190) -- there is no longer a
// second, independently-sequenced review_events table to fall out of sync
// with issue_events' AUTOINCREMENT sequence. requestID/targetID are not
// separate columns; they are already embedded in payload by
// payloadForReviewEvent, the same place they were always recorded.
func appendReviewEvent(ctx context.Context, tx Executor, issueID, eventType string, sessionID, attemptID *string, payload []byte, createdAt string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at, source)
		VALUES (?, ?, ?, ?, ?, ?, 'review')`, issueID, eventType, nullableStringValuePtr(sessionID), nullableStringValuePtr(attemptID), string(payload), createdAt)
	return err
}

func payloadForReviewEvent(requestID, targetID string, attemptID *string, outcome *domain.ReviewOutcome, reason *string) []byte {
	payload := struct {
		RequestID string  `json:"request_id"`
		TargetID  string  `json:"target_id"`
		AttemptID *string `json:"attempt_id,omitempty"`
		Outcome   *string `json:"outcome,omitempty"`
		Reason    *string `json:"reason,omitempty"`
	}{
		RequestID: requestID,
		TargetID:  targetID,
		AttemptID: copyReviewOptionalString(attemptID),
	}
	if outcome != nil {
		value := string(*outcome)
		payload.Outcome = &value
	}
	if reason != nil {
		payload.Reason = copyReviewOptionalString(reason)
	}
	data, _ := json.Marshal(payload)
	return data
}

// payloadForReplaceReviewEvent builds the review_events payload for one side
// of an atomic replacement, cross-referencing the other request so the event
// stream alone shows which request replaced (or was replaced by) which.
// Exactly one of successorID/predecessorID is set per call.
func payloadForReplaceReviewEvent(requestID, targetID, successorID, predecessorID string) []byte {
	payload := struct {
		RequestID     string  `json:"request_id"`
		TargetID      string  `json:"target_id"`
		SuccessorID   *string `json:"successor_id,omitempty"`
		PredecessorID *string `json:"predecessor_id,omitempty"`
	}{RequestID: requestID, TargetID: targetID}
	if successorID != "" {
		payload.SuccessorID = &successorID
	}
	if predecessorID != "" {
		payload.PredecessorID = &predecessorID
	}
	data, _ := json.Marshal(payload)
	return data
}

func sameArtifactIDs(left []string, right []string) bool {
	return slices.Equal(left, right)
}

// samePurposes compares two already-normalized (ValidateReviewPurposes)
// purposes lists. Both sides are canonically sorted before storage, so
// order-sensitive equality is correct here, matching sameArtifactIDs.
func samePurposes(left, right []string) bool {
	return reflect.DeepEqual(left, right)
}

func sameSupersedesID(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func jsonMarshalArtifacts(values []string) ([]byte, error) {
	if values == nil {
		values = []string{}
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return nil, domain.WrapError(err, domain.CodeStorageFailure, "cannot encode artifact identifiers", false)
	}
	return encoded, nil
}

func unmarshalArtifactIDs(data []byte) ([]string, error) {
	if len(data) == 0 {
		return []string{}, nil
	}
	var nullableValues []*string
	if err := json.Unmarshal(data, &nullableValues); err != nil {
		return nil, domain.WrapError(err, domain.CodeStorageCorrupt, "stored artifact identifiers are invalid", false)
	}
	if nullableValues == nil {
		return nil, nil
	}
	values := make([]string, len(nullableValues))
	for i, value := range nullableValues {
		if value == nil {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "stored artifact identifiers contain null", false)
		}
		values[i] = *value
	}
	return values, nil
}

func stringOrNil(value *string) any {
	if value == nil {
		return nil
	}
	copyValue := *value
	return copyValue
}

func copyReviewOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	copyValue := *value
	return &copyValue
}

func pointerTime(value time.Time) *time.Time {
	return &value
}

func parseTimestamp(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	parsed, err := parseStorageTime(value)
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}

func stringsTrimmed(value string) string {
	return strings.TrimSpace(value)
}

func isNoRowsError(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || err != nil && err.Error() == sql.ErrNoRows.Error()
}

type reviewTargetRow struct {
	ID              string
	IssueID         string
	IssueVersion    int64
	LatestEventID   int64
	ArtifactIDsJSON []byte
	PurposesJSON    []byte
	Version         int64
	CreatedAtText   string
}

func reviewTargetFromRow(row reviewTargetRow) (domain.ReviewTarget, error) {
	artifactIDs, err := unmarshalArtifactIDs(row.ArtifactIDsJSON)
	if err != nil {
		return domain.ReviewTarget{}, err
	}
	purposes, err := unmarshalReviewPurposes(row.PurposesJSON)
	if err != nil {
		return domain.ReviewTarget{}, err
	}
	createdAt, err := parseIssueTimestamp("created_at", row.CreatedAtText)
	if err != nil {
		return domain.ReviewTarget{}, err
	}
	return domain.ReviewTarget{
		ID:            row.ID,
		IssueID:       row.IssueID,
		IssueVersion:  row.IssueVersion,
		LatestEventID: row.LatestEventID,
		ArtifactIDs:   artifactIDs,
		Purposes:      purposes,
		Version:       row.Version,
		CreatedAt:     createdAt,
	}, nil
}

// unmarshalReviewPurposes decodes one purposes_json column. A nil/empty
// payload (only possible for a pre-migration-012 row read through some path
// that does not select the column) decodes to nil, matching
// unmarshalArtifactIDs' own leniency.
func unmarshalReviewPurposes(data []byte) ([]string, error) {
	if len(data) == 0 {
		return nil, nil
	}
	purposes, err := unmarshalArtifactIDs(data)
	if err != nil {
		return nil, domain.WrapError(err, domain.CodeStorageCorrupt, "stored review purposes are invalid", false)
	}
	if err := validateStoredReviewPurposes(purposes); err != nil {
		return nil, err
	}
	return purposes, nil
}

func validateStoredReviewPurposes(purposes []string) error {
	normalized, err := domain.ValidateReviewPurposes(purposes)
	if err != nil {
		return domain.WrapError(err, domain.CodeStorageCorrupt, "stored review purposes are invalid", false)
	}
	if !slices.Equal(purposes, normalized) {
		return domain.NewError(domain.CodeStorageCorrupt, "stored review purposes are not normalized", false)
	}
	return nil
}

func marshalReviewPurposes(purposes []string) ([]byte, error) {
	encoded, err := json.Marshal(purposes)
	if err != nil {
		return nil, domain.WrapError(err, domain.CodeStorageFailure, "cannot encode review purposes", false)
	}
	return encoded, nil
}
