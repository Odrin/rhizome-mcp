package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

func (repository *AttemptRepository) ClaimIssue(ctx context.Context, command ports.ClaimIssueCommand) (ports.ClaimIssueResult, error) {
	if !validAttemptSessionID(command.SessionID) {
		return ports.ClaimIssueResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt claim command is invalid", false)
	}
	if _, err := ids.ParseStrict(command.AttemptID); err != nil || len(command.TokenHash) != 32 || command.LeaseDuration <= 0 {
		return ports.ClaimIssueResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt claim command is invalid", false)
	}
	preparedResources, err := prepareClaimResources(command.Resources)
	if err != nil {
		return ports.ClaimIssueResult{}, err
	}
	now := command.OccurredAt.UTC()
	timestamp := formatStorageTime(now)
	expires := now.Add(command.LeaseDuration).UTC()
	expiresTimestamp := formatStorageTime(expires)
	var result ports.ClaimIssueResult
	var replayAttemptNotActive bool
	err = repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ClaimIssueResult{}
		replayAttemptNotActive = false
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		if command.IdempotencyKey != "" {
			replayed, found, notActive, err := replayClaimIssue(ctx, tx, command, now, expires, expiresTimestamp)
			if err != nil {
				return err
			}
			if found {
				result = replayed
				replayAttemptNotActive = notActive
				return nil
			}
		}
		issue, err := loadIssueForMutation(ctx, tx, command.Identifier)
		if err != nil {
			return err
		}
		if err := expireAttemptsForIssue(ctx, tx, issue.ID, now); err != nil {
			return err
		}
		var blockerCount int64
		if err := tx.QueryRowContext(ctx, `SELECT `+issueUnresolvedBlockerCountSQL+` FROM issues WHERE id = ?`, issue.ID).Scan(&blockerCount); err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM work_attempts WHERE issue_id = ? AND status = 'active')`, issue.ID).Scan(&active); err != nil {
			return err
		}
		kind, err := domain.EvaluateClaim(issue, blockerCount, active)
		if err != nil {
			return err
		}
		claimEvidence := domain.GateEvidence{AcceptanceCriteriaBlank: acceptanceCriteriaBlank(issue.AcceptanceCriteria)}
		gateRequirements, gateSourcePolicies, err := evaluateGateAgainstLivePolicies(
			ctx, tx, domain.EnforcementPointClaimWork, issue.Type, labelNames(issue.Labels), claimEvidence)
		if err != nil {
			return err
		}
		var latestEventID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(
			id, issue_id, session_id, agent_label, kind, status, issue_version_at_start,
			context_event_id_at_start, lease_token_hash, lease_expires_at, started_at,
			last_heartbeat_at, finished_at
		) VALUES (?, ?, ?, NULL, ?, 'active', ?, ?, ?, ?, ?, ?, NULL)`,
			command.AttemptID, issue.ID, nullableStringValuePtr(command.SessionID), kind, issue.Version, latestEventID, command.TokenHash,
			expiresTimestamp, timestamp, timestamp); err != nil {
			if isActiveAttemptConstraint(err) {
				return domain.NewError(domain.CodeActiveAttemptExists, "issue has an active work attempt", false)
			}
			return err
		}
		gateSnapshot, err := domain.NewGateSnapshot(gateRequirements, gateSourcePolicies, issue.Version, now)
		if err != nil {
			return err
		}
		if err := insertAttemptGateSnapshot(ctx, tx, command.AttemptID, gateSnapshot); err != nil {
			return err
		}
		payload, err := json.Marshal(struct {
			AttemptID string             `json:"attempt_id"`
			Kind      domain.AttemptKind `json:"kind"`
		}{AttemptID: command.AttemptID, Kind: kind})
		if err != nil {
			return domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt start event", false)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(
			issue_id, event_type, session_id, attempt_id, payload, created_at
		) VALUES (?, 'attempt_started', ?, ?, ?, ?)`, issue.ID, nullableStringValuePtr(command.SessionID), command.AttemptID, string(payload), timestamp); err != nil {
			return err
		}
		var txResult ports.ClaimIssueResult
		if kind == domain.AttemptKindReview {
			// ISSUE-179's locked lifecycle: only work attempts may own
			// reservations. A resource request against a review claim
			// (e.g. an issue that happened to already be in review) is
			// rejected outright rather than silently ignored, so a caller
			// gets a clear signal instead of a claim that quietly dropped
			// half its request.
			if len(command.Resources) > 0 {
				return domain.NewError(domain.CodeInvalidArgument, "review attempts cannot hold reservations", false,
					domain.Detail{Field: "resources", Code: "REVIEW_ATTEMPT_NOT_ELIGIBLE"})
			}
			if err := bindOpenReviewRequestForAttempt(ctx, tx, issue.ID, command.AttemptID, command.SessionID, now); err != nil {
				return err
			}
		} else if len(command.Resources) > 0 {
			// Claim plus every requested reservation happen in this same
			// transaction (ISSUE-180): a conflict here aborts the whole
			// claim, including the work_attempts insert above, so a caller
			// never ends up with an attempt and no reservations.
			reservations, err := acquireReservationsForAttempt(
				ctx, tx, preparedResources, command.Resources, issue.ID, command.AttemptID, command.SessionID, now)
			if err != nil {
				return err
			}
			txResult.Reservations = reservations
		}
		txResult.Issue = issue
		txResult.Attempt = domain.WorkAttempt{
			ID: command.AttemptID, IssueID: issue.ID, SessionID: copyOptionalString(command.SessionID), Kind: kind, Status: domain.AttemptStatusActive,
			IssueVersionAtStart: issue.Version, ContextEventIDAtStart: latestEventID,
			LeaseExpiresAt: expires, StartedAt: now, LastHeartbeatAt: now,
		}
		txResult.LeaseToken = command.LeaseToken
		// Read the real post-claim projection inside this same transaction
		// rather than asserting values that are merely true under today's
		// claim preconditions -- see ISSUE-208.
		projection, err := queryIssueProjectionByID(ctx, tx, issue.ID, now)
		if err != nil {
			return err
		}
		txResult.Projection = projection
		if command.IdempotencyKey != "" {
			if err := storeIdempotencyJSON(ctx, tx, claimIssueOperation, command.IdempotencyKey, command.RequestHash, txResult, now, "cannot encode claim response"); err != nil {
				return err
			}
		}
		result = txResult
		return nil
	})
	if err != nil {
		return ports.ClaimIssueResult{}, err
	}
	if replayAttemptNotActive {
		return ports.ClaimIssueResult{}, domain.NewError(domain.CodeAttemptNotActive, "claimed attempt is no longer active; the original claim response was not retained", false,
			domain.Detail{Field: "attempt_id", Code: "NOT_ACTIVE"})
	}
	return result, nil
}

func prepareClaimResources(resources []ports.ReservationResourceInput) ([]domain.PreparedResource, error) {
	if len(resources) == 0 {
		return nil, nil
	}
	rawResources := make([]domain.Resource, len(resources))
	for index, item := range resources {
		if _, err := ids.ParseStrict(item.ID); err != nil {
			return nil, domain.WrapError(err, domain.CodeIDGeneration, "cannot generate reservation identifier", false)
		}
		rawResources[index] = item.Resource
	}
	return domain.PrepareReservationRequest(rawResources)
}

func replayClaimIssue(ctx context.Context, tx Executor, command ports.ClaimIssueCommand, now, expires time.Time, expiresTimestamp string) (ports.ClaimIssueResult, bool, bool, error) {
	savedHash, savedResponse, found, err := lookupIdempotencyRecord(ctx, tx, claimIssueOperation, command.IdempotencyKey)
	if err != nil || !found {
		return ports.ClaimIssueResult{}, false, false, err
	}
	if !bytes.Equal(savedHash, command.RequestHash) {
		if len(command.LegacyHash) != 32 || !bytes.Equal(savedHash, command.LegacyHash) {
			return ports.ClaimIssueResult{}, false, false, idempotencyConflictError()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE idempotency_records SET request_hash = ? WHERE operation = ? AND idempotency_key = ?`,
			command.RequestHash, claimIssueOperation, command.IdempotencyKey); err != nil {
			return ports.ClaimIssueResult{}, false, false, err
		}
	}
	replayed, err := decodeIdempotencyResponse[ports.ClaimIssueResult](savedResponse)
	if err != nil {
		return ports.ClaimIssueResult{}, false, false, err
	}
	// The persisted response never carries a lease token (see
	// ports.ClaimIssueResult.LeaseToken), so replay cannot serve
	// the original secret. If the attempt is still active,
	// rotate the lease and issue this call's freshly generated
	// token instead; the previous token, if the original caller
	// ever received it, stops working the moment this succeeds.
	var attemptStatus, leaseExpiresAt string
	scanErr := tx.QueryRowContext(ctx, `SELECT status, lease_expires_at FROM work_attempts WHERE id = ?`, replayed.Attempt.ID).
		Scan(&attemptStatus, &leaseExpiresAt)
	if scanErr == sql.ErrNoRows {
		return ports.ClaimIssueResult{}, false, false, domain.WrapError(scanErr, domain.CodeStorageCorrupt, "idempotency record references a missing attempt", false)
	}
	if scanErr != nil {
		return ports.ClaimIssueResult{}, false, false, scanErr
	}
	if attemptStatus != string(domain.AttemptStatusActive) {
		return replayed, true, true, nil
	}
	expiry, err := parseIssueTimestamp("lease_expires_at", leaseExpiresAt)
	if err != nil {
		return ports.ClaimIssueResult{}, false, false, err
	}
	if !expiry.After(now) {
		expired, expireErr := expireAttempt(ctx, tx, replayed.Attempt.ID, now)
		if expireErr != nil {
			return ports.ClaimIssueResult{}, false, false, expireErr
		}
		if expired {
			return replayed, true, true, nil
		}
	}
	res, updateErr := tx.ExecContext(ctx, `UPDATE work_attempts SET lease_token_hash = ?, lease_expires_at = ?
			WHERE id = ? AND status = 'active'`, command.TokenHash, expiresTimestamp, replayed.Attempt.ID)
	if updateErr != nil {
		return ports.ClaimIssueResult{}, false, false, updateErr
	}
	if affected, rowsErr := res.RowsAffected(); rowsErr != nil {
		return ports.ClaimIssueResult{}, false, false, rowsErr
	} else if affected != 1 {
		return replayed, true, true, nil
	}
	replayed.Attempt.LeaseExpiresAt = expires
	replayed.LeaseToken = command.LeaseToken
	return replayed, true, false, nil
}
