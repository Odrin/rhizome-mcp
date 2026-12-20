package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

// LookupFinishedAttempt serves a replay before application-side artifact IDs
// and timestamps are allocated.
func (repository *AttemptRepository) LookupFinishedAttempt(ctx context.Context, key string, hash []byte) (ports.FinishAttemptResult, bool, error) {
	if err := validateFinishIdempotency(key, hash); err != nil {
		return ports.FinishAttemptResult{}, false, err
	}
	var result ports.FinishAttemptResult
	var found bool
	err := repository.db.Read(ctx, func(ctx context.Context, query Queryer) error {
		var lookupErr error
		result, found, lookupErr = lookupFinishedAttempt(ctx, query, key, hash)
		return lookupErr
	})
	return result, found, err
}

func validateFinishIdempotency(key string, hash []byte) error {
	if err := domain.ValidateText("idempotency_key", key, domain.MaxIdempotencyKeyRunes); err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" || len(hash) != 32 {
		return domain.NewError(domain.CodeInvalidArgument, "finish idempotency command is invalid", false,
			domain.Detail{Field: "idempotency_key", Code: "REQUIRED"})
	}
	return nil
}

func lookupFinishedAttempt(ctx context.Context, query Queryer, key string, hash []byte) (ports.FinishAttemptResult, bool, error) {
	result, found, err := lookupIdempotencyJSON[ports.FinishAttemptResult](ctx, query, finishAttemptOperation, key, hash)
	if err != nil || !found {
		return ports.FinishAttemptResult{}, false, err
	}
	for index := range result.Artifacts {
		if bytes.Equal(result.Artifacts[index].Metadata, []byte("null")) {
			result.Artifacts[index].Metadata = nil
		}
	}
	if err := validateStoredFinishResult(result); err != nil {
		return ports.FinishAttemptResult{}, false, err
	}
	return cloneFinishResult(result), true, nil
}

func validateStoredFinishResult(result ports.FinishAttemptResult) error {
	if _, err := ids.ParseStrict(result.Attempt.ID); err != nil || result.Attempt.IssueID == "" {
		return corruptFinishResult()
	}
	if _, err := ids.ParseStrict(result.Attempt.IssueID); err != nil {
		return corruptFinishResult()
	}
	if _, err := ids.ParseStrict(result.Issue.ID); err != nil || result.Attempt.IssueID != result.Issue.ID ||
		!result.Attempt.Kind.Valid() || !result.Attempt.Status.Valid() || result.LatestEventID < 0 ||
		result.Attempt.FinishedAt == nil || result.Attempt.LeaseExpiresAt.IsZero() ||
		result.Attempt.StartedAt.IsZero() || result.Attempt.LastHeartbeatAt.IsZero() ||
		result.Issue.CreatedAt.IsZero() || result.Issue.UpdatedAt.IsZero() {
		return corruptFinishResult()
	}
	if !result.Issue.Type.Valid() || !result.Issue.Status.Valid() || !result.Issue.Priority.Valid() {
		return corruptFinishResult()
	}
	for _, timestamp := range []time.Time{result.Attempt.LeaseExpiresAt, result.Attempt.StartedAt,
		result.Attempt.LastHeartbeatAt, *result.Attempt.FinishedAt, result.Issue.CreatedAt, result.Issue.UpdatedAt} {
		if timestamp.IsZero() || timestamp.Location() != time.UTC {
			return corruptFinishResult()
		}
	}
	for _, timestamp := range []*time.Time{result.Issue.ClosedAt, result.Issue.ArchivedAt} {
		if timestamp != nil && (timestamp.IsZero() || timestamp.Location() != time.UTC) {
			return corruptFinishResult()
		}
	}
	for _, artifact := range result.Artifacts {
		if _, err := ids.ParseStrict(artifact.ID); err != nil || artifact.IssueID != result.Issue.ID ||
			artifact.AttemptID == nil || *artifact.AttemptID != result.Attempt.ID || artifact.CreatedAt.IsZero() ||
			artifact.CreatedAt.Location() != time.UTC {
			return corruptFinishResult()
		}
		normalized, err := domain.ValidateArtifactInputs("artifacts", []domain.ArtifactInput{{
			Type: artifact.Type, URI: artifact.URI, Title: artifact.Title, Metadata: artifact.Metadata,
		}})
		if err != nil || len(normalized) != 1 ||
			!bytes.Equal(normalized[0].Metadata, artifact.Metadata) {
			return corruptFinishResult()
		}
	}
	return nil
}

func corruptFinishResult() error {
	return domain.NewError(domain.CodeStorageCorrupt, "stored idempotency response is invalid", false)
}

func cloneFinishResult(result ports.FinishAttemptResult) ports.FinishAttemptResult {
	cloned := result
	cloned.Warnings = cloneAttemptStrings(result.Warnings)
	cloned.Artifacts = domain.CloneArtifacts(result.Artifacts)
	cloned.Attempt.SessionID = cloneAttemptString(result.Attempt.SessionID)
	cloned.Attempt.AgentLabel = cloneAttemptString(result.Attempt.AgentLabel)
	cloned.Attempt.FinishedAt = cloneAttemptTime(result.Attempt.FinishedAt)
	cloned.Attempt.ResultSummary = cloneAttemptString(result.Attempt.ResultSummary)
	cloned.Attempt.NextSteps = cloneAttemptStrings(result.Attempt.NextSteps)
	cloned.Attempt.Verification = cloneAttemptStrings(result.Attempt.Verification)
	cloned.Attempt.FailureReasonCode = cloneAttemptFailure(result.Attempt.FailureReasonCode)
	cloned.Attempt.InterruptionReasonCode = cloneAttemptInterruption(result.Attempt.InterruptionReasonCode)
	cloned.Attempt.ReasonDetails = cloneAttemptString(result.Attempt.ReasonDetails)
	cloned.Issue.Description = cloneAttemptString(result.Issue.Description)
	cloned.Issue.AcceptanceCriteria = cloneAttemptString(result.Issue.AcceptanceCriteria)
	cloned.Issue.ParentID = cloneAttemptString(result.Issue.ParentID)
	cloned.Issue.BlockedReason = cloneAttemptString(result.Issue.BlockedReason)
	cloned.Issue.CreatedBySessionID = cloneAttemptString(result.Issue.CreatedBySessionID)
	cloned.Issue.ClosedAt = cloneAttemptTime(result.Issue.ClosedAt)
	cloned.Issue.ArchivedAt = cloneAttemptTime(result.Issue.ArchivedAt)
	cloned.Issue.ArchivedBySessionID = cloneAttemptString(result.Issue.ArchivedBySessionID)
	if result.Issue.Labels != nil {
		cloned.Issue.Labels = make([]domain.Label, len(result.Issue.Labels))
		copy(cloned.Issue.Labels, result.Issue.Labels)
	}
	for index := range cloned.Issue.Labels {
		cloned.Issue.Labels[index].Description = cloneAttemptString(result.Issue.Labels[index].Description)
	}
	return cloned
}

func cloneAttemptStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string{}, values...)
}

func cloneAttemptString(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneAttemptTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneAttemptFailure(value *domain.FailureReasonCode) *domain.FailureReasonCode {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneAttemptInterruption(value *domain.InterruptionReasonCode) *domain.InterruptionReasonCode {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

type finishAttemptRow struct {
	issueID          string
	kind             domain.AttemptKind
	version          int64
	contextEventID   int64
	expiryTime       time.Time
	sessionID        sql.NullString
	agentLabel       sql.NullString
	started          sql.NullString
	heartbeat        sql.NullString
	finished         sql.NullString
	resultSummary    sql.NullString
	nextJSON         sql.NullString
	verificationJSON sql.NullString
	failureCode      sql.NullString
	interruptionCode sql.NullString
	reasonDetails    sql.NullString
}

func loadFinishAttemptRow(ctx context.Context, query Queryer, attemptID string) (finishAttemptRow, error) {
	var row finishAttemptRow
	var kindText, expiry string
	err := query.QueryRowContext(ctx, `SELECT issue_id, session_id, agent_label, kind,
			issue_version_at_start, context_event_id_at_start, lease_expires_at,
			started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json, verification_json,
			failure_reason_code, interruption_reason_code, reason_details
			FROM work_attempts WHERE id = ?`, attemptID).Scan(
		&row.issueID, &row.sessionID, &row.agentLabel, &kindText,
		&row.version, &row.contextEventID, &expiry,
		&row.started, &row.heartbeat, &row.finished, &row.resultSummary,
		&row.nextJSON, &row.verificationJSON, &row.failureCode, &row.interruptionCode, &row.reasonDetails,
	)
	if err != nil {
		return finishAttemptRow{}, err
	}
	expiryTime, err := parseIssueTimestamp("lease_expires_at", expiry)
	if err != nil {
		return finishAttemptRow{}, err
	}
	row.kind = domain.AttemptKind(kindText)
	row.expiryTime = expiryTime
	return row, nil
}

func (repository *AttemptRepository) FinishAttempt(ctx context.Context, command ports.FinishAttemptCommand) (ports.FinishAttemptResult, error) {
	if !validAttemptSessionID(command.SessionID) {
		return ports.FinishAttemptResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt completion command is invalid", false)
	}
	if _, err := ids.ParseStrict(command.AttemptID); err != nil || len(command.TokenHash) != 32 {
		return ports.FinishAttemptResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt completion command is invalid", false)
	}
	if command.IdempotencyKey != "" {
		if err := validateFinishIdempotency(command.IdempotencyKey, command.RequestHash); err != nil {
			return ports.FinishAttemptResult{}, err
		}
	} else if len(command.RequestHash) != 0 {
		return ports.FinishAttemptResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt completion command is invalid", false)
	}
	input, err := command.Input.Validate()
	if err != nil {
		return ports.FinishAttemptResult{}, err
	}
	now := command.OccurredAt.UTC()
	artifacts, err := validateAttemptArtifacts(command.Artifacts, now)
	if err != nil {
		return ports.FinishAttemptResult{}, err
	}
	timestamp := formatStorageTime(now)
	var result ports.FinishAttemptResult
	var leaseExpired bool
	var staleReviewTargetErr error
	err = repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.FinishAttemptResult{}
		leaseExpired = false
		staleReviewTargetErr = nil

		// 1. Capture transaction-entry review freshness head and replay idempotency.
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		if command.IdempotencyKey != "" {
			saved, found, err := lookupFinishedAttempt(ctx, tx, command.IdempotencyKey, command.RequestHash)
			if err != nil {
				return err
			}
			if found {
				result = saved
				return nil
			}
		}

		// 2. Authenticate active lease (lazy-expiring on deadline and committing nil -> LEASE_EXPIRED).
		_, _, expired, err := authenticateActiveAttempt(ctx, tx, command.AttemptID, command.TokenHash, now, nil)
		if err != nil {
			return err
		}
		if expired {
			leaseExpired = true
			return nil
		}

		// 3. Load attempt/issue state and verify invariants.
		row, err := loadFinishAttemptRow(ctx, tx, command.AttemptID)
		if err != nil {
			return err
		}
		if err := domain.ValidateFinishAttemptForKind(input, row.kind); err != nil {
			return err
		}
		issue, err := loadIssueForMutation(ctx, tx, domain.IssueIdentifier{Kind: domain.IssueIdentifierInternalID, Value: row.issueID})
		if err != nil {
			return err
		}
		if issue.ArchivedAt != nil {
			return domain.NewError(domain.CodeIssueArchived, "issue is archived", false)
		}
		if issue.Status == domain.StatusCancelled {
			return domain.NewError(domain.CodeIssueChangedDuringAttempt, "issue was cancelled during attempt", true, domain.Detail{Field: "status", Code: "CANCELLED"})
		}
		var blockers int64
		if err := tx.QueryRowContext(ctx, `SELECT `+issueUnresolvedBlockerCountSQL+` FROM issues WHERE id = ?`, issue.ID).Scan(&blockers); err != nil {
			return err
		}
		if blockers > 0 {
			return domain.NewError(domain.CodeUnresolvedBlockersAdded, "unresolved blockers were added during attempt", true, domain.Detail{Field: "issue_id", Code: "BLOCKED"})
		}
		// The true event-log position: the same unfiltered MAX(id) every
		// read tool reports as latest_event_id (get_planning_graph, search,
		// get_project, and get_changes' cursor -- docs/03). The
		// change-acknowledgment gate below compares against this, so an
		// agent can satisfy it by echoing back the number it just read.
		//
		// Review-target staleness deliberately does NOT use this value: it
		// asks a different question ("did the reviewed work change") and is
		// answered by reviewedWorkChangedSince. Conflating the two -- one
		// side a client-supplied unfiltered position, the other a
		// recomputed filtered maximum -- is what made review requests stale
		// from the moment they were created (ISSUE-189 AC3).
		var latestEventID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID); err != nil {
			return err
		}

		// 4. Validate bound review target (superseding & cancelling on stale target).
		var reviewRequest *domain.ReviewRequest
		if input.Outcome == domain.AttemptOutcomeCompleted {
			reviewRequest, err = loadActiveReviewRequestForAttempt(ctx, tx, command.AttemptID)
			if err != nil {
				return err
			}
		}
		if row.kind == domain.AttemptKindReview && input.Outcome == domain.AttemptOutcomeCompleted {
			staleErr, err := checkFinishReviewRequest(ctx, tx, issue, command.AttemptID, input, reviewRequest, now, timestamp, command.SessionID)
			if err != nil {
				return err
			}
			if staleErr != nil {
				staleReviewTargetErr = staleErr
				return nil
			}
		}

		// 5. Enforce change acknowledgements, workflow gates, issue transition, and review resolution.
		warnings, required, err := completionIssueChanges(ctx, tx, issue.ID, row.contextEventID)
		if err != nil {
			return err
		}
		if len(required) > 0 {
			ack := input.AcknowledgedChanges
			if ack == nil || ack.IssueVersion != issue.Version || ack.LatestEventID != latestEventID {
				details := make([]domain.Detail, len(required))
				for i, field := range required {
					details[i] = domain.Detail{Field: field, Code: "ACKNOWLEDGEMENT_REQUIRED"}
				}
				return domain.NewError(domain.CodeIssueChangedDuringAttempt, "issue changed during attempt", true, details...)
			}
		}
		target, err := domain.FinishTargetStatus(row.kind, input, issue.Status)
		if err != nil {
			return err
		}
		if input.Outcome == domain.AttemptOutcomeCompleted {
			blockedReason, err := domain.ApplyFinishTransition(issue.Status, target, stringValue(input.BlockedReason))
			if err != nil {
				return err
			}
			if err := evaluateFinishGate(ctx, tx, row.kind, target, input.ReviewOutcome, issue, command.AttemptID, reviewRequest); err != nil {
				return err
			}
			closedAt := domain.NextClosedAt(issue.Status, target, now, issue.ClosedAt)
			res, err := tx.ExecContext(ctx, `UPDATE issues SET status = ?, blocked_reason = ?, version = version + 1, updated_at = ?, closed_at = ?
					WHERE id = ? AND version = ? AND archived_at IS NULL`, target, nullableStringValue(blockedReason), timestamp, nullableTime(closedAt), issue.ID, issue.Version)
			if err != nil {
				return fmt.Errorf("update issue status: %w", err)
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if affected != 1 {
				return classifyConditionalUpdateFailure(ctx, tx, issue.ID)
			}
			issue.Status, issue.Version, issue.UpdatedAt, issue.BlockedReason, issue.ClosedAt = target, issue.Version+1, now, nullableAttemptString(blockedReason), closedAt
			if reviewRequest != nil && reviewRequest.Status == domain.ReviewRequestStatusClaimed && reviewRequest.ActiveAttemptID != nil && *reviewRequest.ActiveAttemptID == command.AttemptID {
				if err := resolveReviewRequestForAttempt(ctx, tx, *reviewRequest, command.AttemptID, now, *input.ReviewOutcome, input.BlockedReason, command.SessionID); err != nil {
					return err
				}
			}
		}

		// 6. Terminate attempt, release reservations, persist details/artifacts, append terminal event, and store idempotency record.
		if err := persistFinishedAttemptDetails(ctx, tx, command, input, now); err != nil {
			return err
		}
		insertedArtifacts, err := insertFinishArtifacts(ctx, tx, issue.ID, command.AttemptID, artifacts, now, timestamp)
		if err != nil {
			return err
		}
		latestEventID, err = appendFinishAttemptEvent(ctx, tx, issue.ID, command.AttemptID, command.SessionID, input, target, timestamp)
		if err != nil {
			return err
		}
		attempt, err := buildFinishedAttempt(row, command, input, now)
		if err != nil {
			return err
		}
		txResult := ports.FinishAttemptResult{Attempt: attempt, Issue: issue, Warnings: warnings, LatestEventID: latestEventID, Artifacts: insertedArtifacts}
		if command.IdempotencyKey != "" {
			if err := storeIdempotencyJSON(ctx, tx, finishAttemptOperation, command.IdempotencyKey, command.RequestHash, txResult, now, "cannot encode finish response"); err != nil {
				return err
			}
		}
		result = txResult
		return nil
	})
	if err != nil {
		return ports.FinishAttemptResult{}, err
	}
	if staleReviewTargetErr != nil {
		return ports.FinishAttemptResult{}, staleReviewTargetErr
	}
	if leaseExpired {
		return ports.FinishAttemptResult{}, domain.NewError(domain.CodeLeaseExpired, "attempt lease has expired", false)
	}
	return result, nil
}

func checkFinishReviewRequest(ctx context.Context, tx Executor, issue domain.Issue, attemptID string, input domain.FinishAttemptInput, reviewRequest *domain.ReviewRequest, now time.Time, timestamp string, sessionID *string) (staleErr error, err error) {
	if reviewRequest != nil && reviewRequest.Status == domain.ReviewRequestStatusClaimed && reviewRequest.ActiveAttemptID != nil && *reviewRequest.ActiveAttemptID == attemptID {
		target, err := scanReviewTargetRow(tx.QueryRowContext(ctx, `SELECT `+reviewTargetColumns+` FROM review_targets WHERE id = ?`, reviewRequest.TargetID))
		if isNoRowsError(err) {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "review target is missing", false)
		}
		if err != nil {
			return nil, err
		}
		parsedTarget, err := reviewTargetFromRow(target)
		if err != nil {
			return nil, err
		}
		if err := validateReviewTarget(*reviewRequest, parsedTarget); err != nil {
			return nil, err
		}
		// The same predicate get/list, claim, and release apply, in
		// this transaction: completion asked the question with its
		// own inlined copy, so the two answers could differ -- and
		// did, once a priority-only update stopped counting as
		// staleness everywhere except here (ISSUE-229).
		stale, err := reviewTargetStale(ctx, tx, issue.ID, reviewRequest.TargetIssueVersion, reviewRequest.TargetEventID, reviewRequest.ID)
		if err != nil {
			return nil, err
		}
		if stale {
			if err := supersedeReviewRequestForAttempt(ctx, tx, *reviewRequest, attemptID, now, sessionID); err != nil {
				return nil, err
			}
			terminated, err := terminateAttempt(ctx, tx, attemptID, domain.AttemptStatusCancelled,
				terminateAttemptReason{SessionID: sessionID, ReservationReleaseReason: domain.ReservationReleaseReasonForceReleased}, now)
			if err != nil {
				return nil, err
			}
			if terminated {
				if err := appendAttemptCancelledEvent(ctx, tx, issue.ID, attemptID, timestamp, sessionID); err != nil {
					return nil, err
				}
			}
			return domain.NewError(domain.CodeReviewTargetStale, "review target is stale", false), nil
		}
	}
	// Validate that an approval attempt is bound to a request, or no
	// unresolved request exists (review is truly optional).
	if reviewRequest == nil && input.ReviewOutcome != nil && *input.ReviewOutcome == domain.ReviewOutcomeApproved {
		var unresolved int64
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_requests WHERE issue_id = ? AND status IN ('open','claimed'))`, issue.ID).Scan(&unresolved); err != nil {
			return nil, err
		}
		if unresolved == 1 {
			return nil, domain.NewError(domain.CodeReviewRequestRequired, "an open review request exists for this issue but is not bound to this attempt", false,
				domain.Detail{Field: "review_request_id", Code: domain.CodeReviewRequestRequired})
		}
	}
	return nil, nil
}

func evaluateFinishGate(ctx context.Context, tx Executor, kind domain.AttemptKind, target domain.Status, reviewOutcome *domain.ReviewOutcome, issue domain.Issue, attemptID string, reviewRequest *domain.ReviewRequest) error {
	point, gated := enforcementPointForFinish(kind, target, reviewOutcome)
	if !gated {
		return nil
	}
	finishEvidence := domain.GateEvidence{AcceptanceCriteriaBlank: acceptanceCriteriaBlank(issue.AcceptanceCriteria)}
	if point == domain.EnforcementPointCompleteWorkToReview || point == domain.EnforcementPointCompleteWorkToDone {
		evidenceKeys, err := loadAttemptEvidenceKeys(ctx, tx, attemptID)
		if err != nil {
			return err
		}
		finishEvidence.AttemptEvidenceKeys = evidenceKeys
	}
	if point == domain.EnforcementPointCompleteWorkToDone {
		approvalPurposes, err := loadIssueReviewApprovalPurposes(ctx, tx, issue.ID)
		if err != nil {
			return err
		}
		finishEvidence.ReviewApprovalPurposes = approvalPurposes
	}
	// approve_review with a request actually bound re-evaluates
	// against that request's own review target snapshot
	// (ISSUE-173, decision 01M0Q4ZVHAAR8ZVGYX33X0V46M), using the
	// purposes the request itself covers as evidence -- a
	// request cannot reach this point without already covering
	// every purpose its target's frozen snapshot requires
	// (requireReviewPurposeCoverage, checked at creation). Every
	// other case, including approve_review with no request
	// bound at all ("review is optional" backward compat, no
	// target ever existed to snapshot), keeps evaluating the
	// resolving attempt's own claim-time snapshot exactly as
	// before.
	if point == domain.EnforcementPointApproveReview && reviewRequest != nil {
		finishEvidence.ReviewApprovalPurposes = reviewPurposeSet(reviewRequest.Purposes)
		return evaluateGateAgainstReviewTargetSnapshot(ctx, tx, reviewRequest.TargetID, finishEvidence)
	}
	return evaluateGateAgainstAttemptSnapshot(ctx, tx, point, attemptID, finishEvidence)
}

func persistFinishedAttemptDetails(ctx context.Context, tx Executor, command ports.FinishAttemptCommand, input domain.FinishAttemptInput, now time.Time) error {
	var nextValue, verificationValue any
	if input.NextSteps != nil {
		encoded, err := json.Marshal(input.NextSteps)
		if err != nil {
			return domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt next steps", false)
		}
		nextValue = string(encoded)
	}
	if input.Verification != nil {
		encoded, err := json.Marshal(input.Verification)
		if err != nil {
			return domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt verification", false)
		}
		verificationValue = string(encoded)
	}
	reason := terminateAttemptReason{
		SessionID: command.SessionID, FailureReasonCode: input.FailureReasonCode,
		InterruptionReasonCode: input.InterruptionReasonCode, ReservationReleaseReason: reservationReleaseReasonForOutcome(input.Outcome),
	}
	terminated, err := terminateAttempt(ctx, tx, command.AttemptID, domain.AttemptStatus(input.Outcome), reason, now)
	if err != nil {
		return fmt.Errorf("update work attempt: %w", err)
	}
	if !terminated {
		return domain.NewError(domain.CodeAttemptNotActive, "attempt is not active", false)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_attempts SET result_summary = ?, next_steps_json = ?, verification_json = ?, reason_details = ?
			WHERE id = ?`, input.ResultSummary, nextValue, verificationValue, nullableStringValuePtr(input.ReasonDetails), command.AttemptID); err != nil {
		return fmt.Errorf("update work attempt: %w", err)
	}
	return nil
}

func insertFinishArtifacts(ctx context.Context, tx Executor, issueID, attemptID string, artifacts []domain.Artifact, now time.Time, timestamp string) ([]domain.Artifact, error) {
	inserted := make([]domain.Artifact, len(artifacts))
	for index, artifact := range artifacts {
		var title any
		if artifact.Title != nil {
			title = *artifact.Title
		}
		var metadata any
		if artifact.Metadata != nil {
			metadata = string(artifact.Metadata)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(
			id, issue_id, attempt_id, type, uri, title, metadata, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, artifact.ID, issueID, attemptID,
			artifact.Type, artifact.URI, title, metadata, timestamp); err != nil {
			return nil, fmt.Errorf("insert artifact: %w", err)
		}
		aid := attemptID
		inserted[index] = domain.Artifact{
			ID: artifact.ID, IssueID: issueID, AttemptID: &aid, Type: artifact.Type,
			URI: artifact.URI, Title: domain.CloneArtifact(artifact).Title,
			Metadata: append([]byte(nil), artifact.Metadata...), CreatedAt: now,
		}
	}
	return inserted, nil
}

func appendFinishAttemptEvent(ctx context.Context, tx Executor, issueID, attemptID string, sessionID *string, input domain.FinishAttemptInput, target domain.Status, timestamp string) (int64, error) {
	eventTarget := domain.Status("")
	if input.Outcome == domain.AttemptOutcomeCompleted {
		eventTarget = target
	}
	payload := struct {
		AttemptID              string                         `json:"attempt_id"`
		Outcome                domain.AttemptOutcome          `json:"outcome"`
		TargetStatus           domain.Status                  `json:"target_status,omitempty"`
		FailureReasonCode      *domain.FailureReasonCode      `json:"failure_reason_code,omitempty"`
		InterruptionReasonCode *domain.InterruptionReasonCode `json:"interruption_reason_code,omitempty"`
	}{AttemptID: attemptID, Outcome: input.Outcome, TargetStatus: eventTarget, FailureReasonCode: input.FailureReasonCode, InterruptionReasonCode: input.InterruptionReasonCode}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 0, domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt completion event", false)
	}
	eventType := "attempt_completed"
	if input.Outcome == domain.AttemptOutcomeFailed {
		eventType = "attempt_failed"
	}
	if input.Outcome == domain.AttemptOutcomeInterrupted {
		eventType = "attempt_interrupted"
	}
	var latestEventID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, ?, ?, ?, ?, ?) RETURNING id`, issueID, eventType, nullableStringValuePtr(sessionID), attemptID, string(encoded), timestamp).Scan(&latestEventID); err != nil {
		return 0, fmt.Errorf("insert issue event: %w", err)
	}
	return latestEventID, nil
}

func buildFinishedAttempt(row finishAttemptRow, command ports.FinishAttemptCommand, input domain.FinishAttemptInput, now time.Time) (domain.WorkAttempt, error) {
	parsedStarted, err := parseNullableAttemptTimestamp(row.started)
	if err != nil {
		return domain.WorkAttempt{}, err
	}
	parsedHeartbeat, err := parseNullableAttemptTimestamp(row.heartbeat)
	if err != nil {
		return domain.WorkAttempt{}, err
	}
	parsedFinished, err := parseNullableAttemptTimestamp(row.finished)
	if err != nil {
		return domain.WorkAttempt{}, err
	}
	attempt := domain.WorkAttempt{
		ID: command.AttemptID, IssueID: row.issueID, SessionID: nullableStringScan(row.sessionID), AgentLabel: nullableStringScan(row.agentLabel),
		Kind: row.kind, Status: domain.AttemptStatus(input.Outcome), IssueVersionAtStart: row.version, ContextEventIDAtStart: row.contextEventID,
		LeaseExpiresAt: row.expiryTime, StartedAt: parsedStarted, LastHeartbeatAt: parsedHeartbeat, FinishedAt: &parsedFinished,
		ResultSummary: nullableStringScan(row.resultSummary), NextSteps: []string{}, Verification: []string{}, FailureReasonCode: nullableFailure(row.failureCode),
		InterruptionReasonCode: nullableInterruption(row.interruptionCode), ReasonDetails: nullableStringScan(row.reasonDetails),
	}
	attempt.FinishedAt = &now
	if input.NextSteps != nil {
		attempt.NextSteps = append([]string{}, input.NextSteps...)
	}
	if input.Verification != nil {
		attempt.Verification = append([]string{}, input.Verification...)
	}
	if input.ResultSummary != "" {
		v := input.ResultSummary
		attempt.ResultSummary = &v
	}
	if input.ReasonDetails != nil {
		v := *input.ReasonDetails
		attempt.ReasonDetails = &v
	}
	if input.FailureReasonCode != nil {
		v := *input.FailureReasonCode
		attempt.FailureReasonCode = &v
	}
	if input.InterruptionReasonCode != nil {
		v := *input.InterruptionReasonCode
		attempt.InterruptionReasonCode = &v
	}
	return attempt, nil
}

func completionIssueChanges(ctx context.Context, tx Queryer, issueID string, startID int64) ([]string, []string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT event_type, payload FROM issue_events WHERE issue_id = ? AND id > ? ORDER BY id ASC`, issueID, startID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var allChangedFields []string
	for rows.Next() {
		var eventType, raw string
		if err := rows.Scan(&eventType, &raw); err != nil {
			return nil, nil, err
		}
		if eventType == "issue_archived" {
			return nil, nil, domain.NewError(domain.CodeIssueArchived, "issue is archived", false)
		}
		if eventType != "issue_updated" && eventType != "status_changed" && eventType != "labels_changed" {
			continue
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return nil, nil, domain.WrapError(err, domain.CodeStorageCorrupt, "stored issue event payload is invalid", false)
		}
		rawFields, ok := payload["changed_fields"]
		if !ok || string(rawFields) == "null" {
			return nil, nil, domain.NewError(domain.CodeStorageCorrupt, "stored issue event payload is invalid", false)
		}
		var changedFields []string
		if err := json.Unmarshal(rawFields, &changedFields); err != nil {
			return nil, nil, domain.WrapError(err, domain.CodeStorageCorrupt, "stored issue event payload is invalid", false)
		}
		allChangedFields = append(allChangedFields, changedFields...)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	warnings, required := domain.ClassifyIssueChanges(allChangedFields)
	return warnings, required, nil
}
