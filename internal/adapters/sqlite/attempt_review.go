package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"rhizome-mcp/internal/domain"
)

// releaseClaimedReviewRequest returns attemptID's claimed review request (if
// any) to open and appends a review_requested event -- the recovery
// expireAttempt already performed on lease expiry, now shared by every path
// that ends a review attempt without it completing (failed, interrupted,
// force-released).
func releaseClaimedReviewRequest(ctx context.Context, tx Executor, attemptID string, now time.Time, sessionID *string) error {
	request, err := loadActiveReviewRequestForAttempt(ctx, tx, attemptID)
	if err != nil {
		return err
	}
	if request == nil {
		return nil
	}
	if _, _, err := loadReviewRequestAndTarget(ctx, tx, request.ID); err != nil {
		return err
	}
	timestamp := formatStorageTime(now)
	// docs/09: releasing a claimed request returns it to open *unless it has
	// become stale*. A stale one is resolved as superseded instead, so the
	// next reviewer is never handed a request that can only fail at finish
	// (ISSUE-188).
	stale, err := reviewTargetStale(ctx, tx, request.IssueID, request.TargetIssueVersion, request.TargetEventID, request.ID)
	if err != nil {
		return err
	}
	status, eventType, resolvedAt := domain.ReviewRequestStatusOpen, "review_requested", any(nil)
	if stale {
		status, eventType, resolvedAt = domain.ReviewRequestStatusSuperseded, "review_superseded", any(timestamp)
	}
	res, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, active_attempt_id = NULL, resolved_at = ?, version = version + 1
		WHERE id = ? AND status = 'claimed' AND active_attempt_id = ?`, status, resolvedAt, request.ID, attemptID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return nil
	}
	return appendReviewEvent(ctx, tx, request.IssueID, eventType, sessionID, &attemptID,
		payloadForReviewEvent(request.ID, request.TargetID, &attemptID, nil, nil), timestamp)
}

// bindOpenReviewRequestForAttempt looks up issueID's open review request (if
// any) and transitions it to claimed with active_attempt_id = attemptID,
// appending a review_claimed event -- the claim-time half of the binding
// ClaimReviewRequest performs explicitly; ClaimIssue calls this
// automatically whenever it starts a review attempt. No-op (returns nil,
// nil) when no open request exists for the issue.
func bindOpenReviewRequestForAttempt(ctx context.Context, tx Executor, issueID, attemptID string, sessionID *string, now time.Time) error {
	var requestID string
	err := tx.QueryRowContext(ctx, `SELECT id FROM review_requests
		WHERE issue_id = ? AND status = 'open' ORDER BY created_at DESC, id DESC LIMIT 1`, issueID).
		Scan(&requestID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	request, _, err := loadReviewRequestAndTarget(ctx, tx, requestID)
	if err != nil {
		return err
	}
	// A stale request is not claimable (docs/09), so the attempt starts
	// unbound and the request is left open for an explicit replace. Binding
	// it anyway would spend a reviewer on work that can only fail at finish,
	// and superseding it here would let the unbound attempt approve the issue
	// with no request at all (ISSUE-188).
	stale, err := reviewTargetStale(ctx, tx, issueID, request.TargetIssueVersion, request.TargetEventID, request.ID)
	if err != nil {
		return err
	}
	if stale {
		return nil
	}
	claimedAt := formatStorageTime(now)
	res, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = 'claimed', active_attempt_id = ?, resolved_at = NULL, version = version + 1
		WHERE id = ? AND version = ? AND status = 'open'`, attemptID, requestID, request.Version)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return domain.NewError(domain.CodeStorageCorrupt, "review request claim-time binding lost a race inside its own write transaction", false)
	}
	return appendReviewEvent(ctx, tx, issueID, "review_claimed", sessionID, &attemptID,
		payloadForReviewEvent(requestID, request.TargetID, &attemptID, nil, nil), claimedAt)
}

// reviewedWorkChangedSince reports whether issueID's own work changed after
// event position afterEventID -- the question review-target staleness
// actually asks. See docs/09 "Staleness and concurrency" for the contract
// this implements.
//
// Three properties, each of which a previous shape got wrong (ISSUE-189 AC3):
//
// Scoped to the issue under review. A review target freezes one issue's
// work, so an event on some other issue says nothing about whether this
// review is still valid. A project-global comparison made every in-flight
// review stale as soon as any agent touched any issue -- unusable once
// claim-time binding became routine.
//
// Excludes source='review' rows, attempt_started rows, the two reservation
// event types, and every event emitted by a review attempt. The review's own
// lifecycle (its request, its claim) and an attempt's own start are the
// workflow progressing, not the reviewed work changing -- and so is a review
// attempt failing, being interrupted, force-released, or expiring
// (ISSUE-188: counting those made a request permanently stale after its first
// abandoned review, invisible while only completion enforced staleness and
// unrecoverable once claim and release enforce it too) -- and so is a
// reservation acquired or released against the reviewed issue
// (ISSUE-179/ISSUE-178 review): reservations track resource ownership among
// concurrent attempts, not the issue's content, so counting them here would
// make claim-time acquisition (ISSUE-180) invalidate a reviewer's own
// in-flight review the moment they claimed it. The exclusions are by
// event_type and owning attempt kind, not by widening issue_events.source
// (docs/04 §7.1 documents source as a closed two-value legacy-provenance
// enum).
//
// Asks "did anything disqualifying happen after this position" rather than
// comparing afterEventID against a recomputed maximum. target_event_id is a
// client-supplied position, read from the latest_event_id that read tools
// report as an unfiltered log cursor; equality against any filtered maximum
// compares two different quantities, and marked a request stale from the
// moment it was created whenever the newest event happened to be one of the
// excluded kinds (every claim_issue on any issue emits an attempt_started).
func reviewedWorkChangedSince(ctx context.Context, tx Queryer, issueID string, afterEventID int64) (bool, error) {
	var changed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM issue_events AS event
		WHERE event.issue_id = ? AND event.id > ? AND `+reviewedWorkEventScopeSQL+`
		AND NOT (`+priorityOnlyIssueUpdateSQL+`))`,
		issueID, afterEventID).Scan(&changed); err != nil {
		return false, err
	}
	return changed, nil
}

// reviewedWorkEventScopeSQL is the event set reviewedWorkChangedSince and
// priorityOnlyIssueUpdatesSince both range over, factored out so the two
// partition exactly the same rows: the count the second returns is only a
// valid explanation of a version gap if it covers the events the first
// deliberately ignored, and nothing else.
const reviewedWorkEventScopeSQL = `event.source != 'review'
		AND event.event_type NOT IN ('attempt_started', 'reservation_reserved', 'reservation_released')
		AND NOT EXISTS (SELECT 1 FROM work_attempts AS attempt
			WHERE attempt.id = event.attempt_id AND attempt.kind = 'review')`

// priorityOnlyIssueUpdateSQL matches an update that changed the issue's
// priority and nothing else: exactly the change docs/09 promises does not
// invalidate a review target. update_issue writes one event per update with
// the changed field names in its payload, and downgrades the type from
// issue_updated to status_changed or labels_changed whenever status or
// labels were part of the same call -- so an issue_updated whose
// changed_fields holds nothing but "priority" is the whole of the exemption.
// An update that changed nothing is not exempt (it should not exist, and
// treating an empty field list as "only priority" would be a silent
// widening).
const priorityOnlyIssueUpdateSQL = `event.event_type = 'issue_updated'
		AND EXISTS (SELECT 1 FROM json_each(event.payload, '$.changed_fields'))
		AND NOT EXISTS (SELECT 1 FROM json_each(event.payload, '$.changed_fields') AS changed
			WHERE changed.value <> 'priority')`

func loadActiveReviewRequestForAttempt(ctx context.Context, tx Queryer, attemptID string) (*domain.ReviewRequest, error) {
	request, err := scanReviewRequestRow(tx.QueryRowContext(ctx, `SELECT `+reviewRequestColumns+`
		FROM review_requests WHERE active_attempt_id = ? AND status = 'claimed'`, attemptID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var issueID, kind string
	if err := tx.QueryRowContext(ctx, `SELECT issue_id, kind FROM work_attempts WHERE id = ?`, attemptID).Scan(&issueID, &kind); err != nil {
		if isNoRowsError(err) {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "review request attempt is missing", false)
		}
		return nil, err
	}
	if request.IssueID != issueID {
		return nil, domain.NewError(domain.CodeStorageCorrupt, "review request is bound to an attempt for another issue", false)
	}
	if kind != string(domain.AttemptKindReview) {
		return nil, domain.NewError(domain.CodeStorageCorrupt, "review request is bound to a non-review attempt", false)
	}
	return &request, nil
}

func supersedeReviewRequestForAttempt(ctx context.Context, tx Executor, request domain.ReviewRequest, attemptID string, occurredAt time.Time, sessionID *string) error {
	resolvedAt := formatStorageTime(occurredAt)
	res, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, active_attempt_id = NULL, resolved_at = ?, version = version + 1
		WHERE id = ? AND status = 'claimed' AND active_attempt_id = ?`, domain.ReviewRequestStatusSuperseded, resolvedAt, request.ID, attemptID)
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
	if err := appendReviewEvent(ctx, tx, request.IssueID, "review_superseded", sessionID, &attemptID,
		payloadForReviewEvent(request.ID, request.TargetID, &attemptID, nil, nil), resolvedAt); err != nil {
		return err
	}
	return nil
}

func resolveReviewRequestForAttempt(ctx context.Context, tx Executor, request domain.ReviewRequest, attemptID string, occurredAt time.Time, outcome domain.ReviewOutcome, reason *string, sessionID *string) error {
	nextStatus := reviewRequestStatusForOutcome(outcome)
	resolvedAt := formatStorageTime(occurredAt)
	res, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = ?, active_attempt_id = NULL, resolved_at = ?, version = version + 1
		WHERE id = ? AND status = 'claimed' AND active_attempt_id = ?`, nextStatus, resolvedAt, request.ID, attemptID)
	if err != nil {
		return fmt.Errorf("update review request: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return domain.NewError(domain.CodeInvalidArgument, "review request is not active", false)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO review_outcomes(id, request_id, attempt_id, outcome, reason, version, created_at)
		VALUES (?, ?, ?, ?, ?, 1, ?)`, attemptID, request.ID, attemptID, outcome, stringOrNil(reason), resolvedAt); err != nil {
		return fmt.Errorf("insert review outcome: %w", err)
	}
	if err := appendReviewEvent(ctx, tx, request.IssueID, string(reviewEventTypeForOutcome(outcome)), sessionID, &attemptID,
		payloadForReviewEvent(request.ID, request.TargetID, &attemptID, &outcome, reason), resolvedAt); err != nil {
		return fmt.Errorf("insert review event: %w", err)
	}
	if outcome == domain.ReviewOutcomeApproved {
		if err := insertReviewApprovals(ctx, tx, request, attemptID, occurredAt); err != nil {
			return fmt.Errorf("insert review approvals: %w", err)
		}
	}
	return nil
}
