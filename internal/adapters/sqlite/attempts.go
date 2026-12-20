package sqlite

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

// AttemptRepository is the SQLite implementation of ports.AttemptRepository.
type AttemptRepository struct{ db *DB }

const (
	claimIssueOperation       = "claim_issue"
	finishAttemptOperation    = "finish_attempt"
	saveAttemptNoteOperation  = "save_attempt_note"
	reserveResourcesOperation = "reserve_resources"
	releaseResourcesOperation = "release_resources"
)

func NewAttemptRepository(database *DB) (*AttemptRepository, error) {
	if database == nil {
		return nil, domain.NewError(domain.CodeStorageConfiguration, "attempt database is required", false)
	}
	return &AttemptRepository{db: database}, nil
}

// authenticateActiveAttempt is the lease-authenticated attempt gate shared
// by RenewAttempt, SaveAttemptNote, FinishAttempt and ForceReleaseAttempt.
// It loads the attempt's current issue_id, kind, status and lease, verifies
// the attempt is still active, lazily expires it (via expireAttempt, in
// this same transaction) if its lease has already passed now, and verifies
// the caller's token against the stored hash in constant time. If
// requireKind is non-nil, the attempt's kind must match it exactly.
//
// On success, returns the attempt's issueID and kind with expired=false. If
// the lease had already expired, expireAttempt has already run in this
// transaction (status is now 'expired', any claimed review request already
// released) and this returns expired=true — the caller must treat the
// overall operation as a no-op and report LEASE_EXPIRED, exactly like the
// three call sites this centralizes already did.
func authenticateActiveAttempt(ctx context.Context, tx Executor, attemptID string, tokenHash []byte, now time.Time, requireKind *domain.AttemptKind) (issueID string, kind domain.AttemptKind, expired bool, err error) {
	var status, leaseExpiresAt, kindText string
	var storedHash []byte
	err = tx.QueryRowContext(ctx, `SELECT issue_id, kind, status, lease_token_hash, lease_expires_at FROM work_attempts WHERE id = ?`, attemptID).
		Scan(&issueID, &kindText, &status, &storedHash, &leaseExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, domain.NewError(domain.CodeAttemptNotFound, "attempt not found", false)
	}
	if err != nil {
		return "", "", false, err
	}
	if status != string(domain.AttemptStatusActive) {
		return "", "", false, domain.NewError(domain.CodeAttemptNotActive, "attempt is not active", false)
	}
	expiry, err := parseIssueTimestamp("lease_expires_at", leaseExpiresAt)
	if err != nil {
		return "", "", false, err
	}
	if !expiry.After(now) {
		wasExpired, err := expireAttempt(ctx, tx, attemptID, now)
		if err != nil {
			return "", "", false, err
		}
		if !wasExpired {
			return "", "", false, domain.NewError(domain.CodeStorageCorrupt,
				"attempt lease expiry state disagreed between the caller's read and expireAttempt's own guard", false)
		}
		return "", "", true, nil
	}
	if subtle.ConstantTimeCompare(storedHash, tokenHash) != 1 {
		return "", "", false, domain.NewError(domain.CodeInvalidLeaseToken, "lease token is invalid", false)
	}
	kind = domain.AttemptKind(kindText)
	if requireKind != nil && kind != *requireKind {
		return "", "", false, domain.NewError(domain.CodeInvalidArgument, "attempt kind does not match the required kind", false,
			domain.Detail{Field: "attempt_id", Code: "WRONG_KIND"})
	}
	return issueID, kind, false, nil
}

// terminateAttemptReason carries the optional failure/interruption reason
// codes terminateAttempt persists alongside a terminal status, plus the
// reservation release reason its termination implies. The latter cannot be
// derived from finalStatus alone: ForceReleaseAttempt sets the same
// AttemptStatusInterrupted a plain interrupted finish does, but the two mean
// different things for reservations (force_released vs interrupted), so each
// call site states its own.
type terminateAttemptReason struct {
	SessionID                *string
	FailureReasonCode        *domain.FailureReasonCode
	InterruptionReasonCode   *domain.InterruptionReasonCode
	ReservationReleaseReason domain.ReservationReleaseReason
}

// terminateAttempt is the shared terminal-status primitive used by
// ForceReleaseAttempt and FinishAttempt (for all three outcomes: the
// completed outcome's review resolution is already handled separately by
// resolveReviewRequestForAttempt/supersedeReviewRequestForAttempt before
// this runs, so this is a correct no-op on review_requests for completed).
// expireAttempt keeps its own UPDATE, since it additionally guards on
// lease_expires_at rather than relying on a prior authenticateActiveAttempt
// call, but shares releaseClaimedReviewRequest in attempt_review.go.
//
// Sets work_attempts to finalStatus with the given reason codes, releases
// every reservation attemptID still holds (ISSUE-179: this and expireAttempt
// are the complete set of attempt-termination write sites, so a released
// attempt never retains reservation authority outside the transaction that
// ended it), and, for a status that abandons a review claim (failed,
// interrupted, expired -- never completed or cancelled), returns any claimed
// review request back to open (docs/09's promise that losing the review
// attempt returns the request to open, previously true only for lease
// expiry). Returns whether the attempt was found active and terminated.
func terminateAttempt(ctx context.Context, tx Executor, attemptID string, finalStatus domain.AttemptStatus, reason terminateAttemptReason, now time.Time) (bool, error) {
	ctx, err := withReviewFreshnessHead(ctx, tx)
	if err != nil {
		return false, err
	}
	timestamp := formatStorageTime(now)
	var failure, interruption any
	if reason.FailureReasonCode != nil {
		failure = string(*reason.FailureReasonCode)
	}
	if reason.InterruptionReasonCode != nil {
		interruption = string(*reason.InterruptionReasonCode)
	}
	res, err := tx.ExecContext(ctx, `UPDATE work_attempts SET status = ?, finished_at = ?, failure_reason_code = ?, interruption_reason_code = ?
		WHERE id = ? AND status = 'active'`, string(finalStatus), timestamp, failure, interruption, attemptID)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		return false, nil
	}
	if err := releaseReservationsForAttempt(ctx, tx, attemptID, reason.ReservationReleaseReason, now); err != nil {
		return false, err
	}
	if !terminalStatusAbandonsReviewClaim(finalStatus) {
		return true, nil
	}
	if err := releaseClaimedReviewRequest(ctx, tx, attemptID, now, reason.SessionID); err != nil {
		return false, err
	}
	return true, nil
}

func terminalStatusAbandonsReviewClaim(status domain.AttemptStatus) bool {
	switch status {
	case domain.AttemptStatusFailed, domain.AttemptStatusInterrupted, domain.AttemptStatusExpired:
		return true
	default:
		return false
	}
}

// reservationReleaseReasonForOutcome maps a FinishAttempt outcome to the
// reservation release reason terminateAttempt should record. Kept as its own
// mapping (rather than a string cast between the two enums) so the two types
// stay free to diverge.
func reservationReleaseReasonForOutcome(outcome domain.AttemptOutcome) domain.ReservationReleaseReason {
	switch outcome {
	case domain.AttemptOutcomeFailed:
		return domain.ReservationReleaseReasonFailed
	case domain.AttemptOutcomeInterrupted:
		return domain.ReservationReleaseReasonInterrupted
	default:
		return domain.ReservationReleaseReasonCompleted
	}
}

func (repository *AttemptRepository) RenewAttempt(ctx context.Context, command ports.RenewAttemptCommand) (ports.RenewAttemptResult, error) {
	if !validAttemptSessionID(command.SessionID) {
		return ports.RenewAttemptResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt renewal command is invalid", false)
	}
	if _, err := ids.ParseStrict(command.AttemptID); err != nil || len(command.TokenHash) != 32 || command.LeaseDuration <= 0 {
		return ports.RenewAttemptResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt renewal command is invalid", false)
	}
	now := command.OccurredAt.UTC()
	timestamp := formatStorageTime(now)
	expires := now.Add(command.LeaseDuration).UTC()
	var result ports.RenewAttemptResult
	var leaseExpired bool
	err := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.RenewAttemptResult{}
		leaseExpired = false
		_, _, expired, err := authenticateActiveAttempt(ctx, tx, command.AttemptID, command.TokenHash, now, nil)
		if err != nil {
			return err
		}
		if expired {
			leaseExpired = true
			return nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE work_attempts
			SET lease_expires_at = ?, last_heartbeat_at = ?
			WHERE id = ? AND status = 'active'`, formatStorageTime(expires), timestamp, command.AttemptID)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return domain.NewError(domain.CodeAttemptNotActive, "attempt is not active", false)
		}
		result = ports.RenewAttemptResult{LeaseExpiresAt: expires, ServerTime: now}
		return nil
	})
	if err != nil {
		return ports.RenewAttemptResult{}, err
	}
	if leaseExpired {
		return ports.RenewAttemptResult{}, domain.NewError(domain.CodeLeaseExpired, "attempt lease has expired", false)
	}
	return result, nil
}

// ListActiveAttempts returns a bounded, project-wide projection of currently
// active (leased, unexpired) attempts joined with their issue and, when
// present, the claiming session's label. The result is capped at command.Limit
// regardless of how many issues or attempts exist. HasMore is set when more
// results were available than the limit, mirroring domain.IssueList.
func (repository *AttemptRepository) ListActiveAttempts(ctx context.Context, command ports.ListActiveAttemptsCommand) (domain.ActiveAttemptList, error) {
	effectiveLimit := command.Limit
	if effectiveLimit <= 0 || effectiveLimit > domain.MaxBoardCollectionLimit {
		effectiveLimit = domain.MaxBoardCollectionLimit
	}
	now := command.Now.UTC()
	var result domain.ActiveAttemptList
	err := repository.db.Read(ctx, func(ctx context.Context, query Queryer) error {
		loaded, err := listActiveAttemptsSnapshot(ctx, query, now, effectiveLimit)
		if err != nil {
			return err
		}
		result = loaded
		return nil
	})
	if err != nil {
		return domain.ActiveAttemptList{}, err
	}
	return result, nil
}

func listActiveAttemptsSnapshot(ctx context.Context, query Queryer, now time.Time, effectiveLimit int) (domain.ActiveAttemptList, error) {
	rows, err := query.QueryContext(ctx, `SELECT wa.id, wa.issue_id, i.sequence_no, i.title, wa.kind,
			wa.session_id, s.agent_label, wa.started_at, wa.lease_expires_at
		FROM work_attempts AS wa
		JOIN issues AS i ON i.id = wa.issue_id
		LEFT JOIN agent_sessions AS s ON s.id = wa.session_id
		WHERE wa.status = 'active' AND wa.lease_expires_at > ?
		ORDER BY wa.lease_expires_at ASC, wa.id ASC
		LIMIT ?`, formatStorageTime(now.UTC()), effectiveLimit+1)
	if err != nil {
		return domain.ActiveAttemptList{}, err
	}
	defer rows.Close()

	var items []domain.ActiveAttemptSummary
	for rows.Next() {
		var (
			id, issueID, title, kindText, startedAt, leaseExpiresAt string
			sequenceNo                                              int64
			sessionID, agentLabel                                   sql.NullString
		)
		if err := rows.Scan(&id, &issueID, &sequenceNo, &title, &kindText, &sessionID, &agentLabel, &startedAt, &leaseExpiresAt); err != nil {
			return domain.ActiveAttemptList{}, wrapProjectionCorrupt(err, "stored active attempt projection is invalid")
		}
		started, err := parseIssueTimestamp("started_at", startedAt)
		if err != nil {
			return domain.ActiveAttemptList{}, err
		}
		leaseExpires, err := parseIssueTimestamp("lease_expires_at", leaseExpiresAt)
		if err != nil {
			return domain.ActiveAttemptList{}, err
		}
		items = append(items, domain.ActiveAttemptSummary{
			AttemptID:      id,
			IssueID:        issueID,
			IssueDisplayID: fmt.Sprintf("ISSUE-%d", sequenceNo),
			IssueTitle:     title,
			Kind:           domain.AttemptKind(kindText),
			SessionID:      nullableStringScan(sessionID),
			SessionLabel:   nullableStringScan(agentLabel),
			StartedAt:      started,
			LeaseExpiresAt: leaseExpires,
		})
	}
	if err := rows.Err(); err != nil {
		return domain.ActiveAttemptList{}, err
	}

	result := domain.ActiveAttemptList{Items: items}
	if len(items) > effectiveLimit {
		result.HasMore = true
		result.Items = items[:effectiveLimit]
	}
	if result.Items == nil {
		result.Items = []domain.ActiveAttemptSummary{}
	}
	return result, nil
}

// LookupSaveAttemptNote serves a replay before the note ID and artifact IDs
// are allocated. SaveAttemptNote still repeats this check in its writer
// transaction to close the lookup/write race.
func (repository *AttemptRepository) LookupSaveAttemptNote(ctx context.Context, key string, hash []byte) (ports.SaveAttemptNoteResult, bool, error) {
	return readIdempotencyJSON[ports.SaveAttemptNoteResult](ctx, repository.db, saveAttemptNoteOperation, key, hash)
}

func (repository *AttemptRepository) SaveAttemptNote(ctx context.Context, command ports.SaveAttemptNoteCommand) (ports.SaveAttemptNoteResult, error) {
	if !validAttemptSessionID(command.SessionID) {
		return ports.SaveAttemptNoteResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt note command is invalid", false)
	}
	if _, err := ids.ParseStrict(command.NoteID); err != nil {
		return ports.SaveAttemptNoteResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt note command is invalid", false)
	}

	if _, err := ids.ParseStrict(command.AttemptID); err != nil || len(command.TokenHash) != 32 || !command.Kind.Valid() {
		return ports.SaveAttemptNoteResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt note command is invalid", false)
	}
	now := command.OccurredAt.UTC()
	artifacts, err := validateAttemptArtifacts(command.Artifacts, now)
	if err != nil {
		return ports.SaveAttemptNoteResult{}, err
	}
	timestamp := formatStorageTime(now)
	var result ports.SaveAttemptNoteResult
	var leaseExpired bool
	err = repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.SaveAttemptNoteResult{}
		leaseExpired = false
		if command.IdempotencyKey != "" {
			saved, found, err := lookupIdempotencyJSON[ports.SaveAttemptNoteResult](ctx, tx, saveAttemptNoteOperation, command.IdempotencyKey, command.RequestHash)
			if err != nil {
				return err
			}
			if found {
				result = saved
				return nil
			}
		}
		issueID, _, expired, err := authenticateActiveAttempt(ctx, tx, command.AttemptID, command.TokenHash, now, nil)
		if err != nil {
			return err
		}
		if expired {
			leaseExpired = true
			return nil
		}
		var nextStepsJSON *string
		if command.NextSteps != nil {
			encoded, err := json.Marshal(command.NextSteps)
			if err != nil {
				return domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt note next steps", false)
			}
			value := string(encoded)
			nextStepsJSON = &value
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO attempt_notes(
			id, attempt_id, kind, content, next_steps_json, important, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)`, command.NoteID, command.AttemptID, command.Kind,
			command.Content, nextStepsJSON, command.Important, timestamp); err != nil {
			return err
		}
		txResult := ports.SaveAttemptNoteResult{
			Artifacts: make([]domain.Artifact, len(artifacts)),
		}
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
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, artifact.ID, issueID, command.AttemptID,
				artifact.Type, artifact.URI, title, metadata, timestamp); err != nil {
				return err
			}
			attemptID := command.AttemptID
			txResult.Artifacts[index] = domain.Artifact{
				ID: artifact.ID, IssueID: issueID, AttemptID: &attemptID, Type: artifact.Type,
				URI: artifact.URI, Title: domain.CloneArtifact(artifact).Title,
				Metadata: append([]byte(nil), artifact.Metadata...), CreatedAt: now,
			}
		}
		eventType := "attempt_note_saved"
		if command.Kind == domain.AttemptNoteKindCheckpoint {
			eventType = "checkpoint_saved"
		}
		payload, err := json.Marshal(struct {
			NoteID string                 `json:"note_id"`
			Kind   domain.AttemptNoteKind `json:"kind"`
		}{NoteID: command.NoteID, Kind: command.Kind})
		if err != nil {
			return domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt note event", false)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(
			issue_id, event_type, session_id, attempt_id, payload, created_at
		) VALUES (?, ?, ?, ?, ?, ?)`, issueID, eventType, nullableStringValuePtr(command.SessionID), command.AttemptID, string(payload), timestamp); err != nil {
			return err
		}
		txResult.Note = domain.AttemptNote{
			ID: command.NoteID, AttemptID: command.AttemptID, Kind: command.Kind, Content: command.Content,
			NextSteps: append([]string(nil), command.NextSteps...), Important: command.Important, CreatedAt: now,
		}
		if command.IdempotencyKey != "" {
			if err := storeIdempotencyJSON(ctx, tx, saveAttemptNoteOperation, command.IdempotencyKey, command.RequestHash, txResult, now, "cannot encode attempt note response"); err != nil {
				return err
			}
		}
		result = txResult
		return nil
	})
	if err != nil {
		return ports.SaveAttemptNoteResult{}, err
	}
	if leaseExpired {
		return ports.SaveAttemptNoteResult{}, domain.NewError(domain.CodeLeaseExpired, "attempt lease has expired", false)
	}
	return result, nil
}

func (repository *AttemptRepository) LookupReserveResources(ctx context.Context, key string, hash []byte) (ports.ReserveResourcesResult, bool, error) {
	return readIdempotencyJSON[ports.ReserveResourcesResult](ctx, repository.db, reserveResourcesOperation, key, hash)
}

// ReserveResources authenticates AttemptID's lease, requiring a work-kind
// attempt (ISSUE-179's locked lifecycle: only work attempts may hold
// reservations -- a review attempt's lease fails WRONG_KIND here, the same
// way ClaimIssue rejects resources outright for a claim that resolves to a
// review attempt), then acquires every requested resource against the live
// active set, all-or-nothing, in the same transaction (ISSUE-180).
func (repository *AttemptRepository) ReserveResources(ctx context.Context, command ports.ReserveResourcesCommand) (ports.ReserveResourcesResult, error) {
	if !validAttemptSessionID(command.SessionID) {
		return ports.ReserveResourcesResult{}, domain.NewError(domain.CodeInvalidArgument, "reserve resources command is invalid", false)
	}
	if _, err := ids.ParseStrict(command.AttemptID); err != nil || len(command.TokenHash) != 32 {
		return ports.ReserveResourcesResult{}, domain.NewError(domain.CodeInvalidArgument, "reserve resources command is invalid", false)
	}
	rawResources := make([]domain.Resource, len(command.Resources))
	for index, item := range command.Resources {
		if _, err := ids.ParseStrict(item.ID); err != nil {
			return ports.ReserveResourcesResult{}, domain.WrapError(err, domain.CodeIDGeneration, "cannot generate reservation identifier", false)
		}
		rawResources[index] = item.Resource
	}
	prepared, err := domain.PrepareReservationRequest(rawResources)
	if err != nil {
		return ports.ReserveResourcesResult{}, err
	}
	now := command.OccurredAt.UTC()
	var result ports.ReserveResourcesResult
	var leaseExpired bool
	writeErr := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ReserveResourcesResult{}
		leaseExpired = false
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		if command.IdempotencyKey != "" {
			saved, found, err := lookupIdempotencyJSON[ports.ReserveResourcesResult](ctx, tx, reserveResourcesOperation, command.IdempotencyKey, command.RequestHash)
			if err != nil {
				return err
			}
			if found {
				result = saved
				return nil
			}
		}
		workKind := domain.AttemptKindWork
		issueID, _, expired, err := authenticateActiveAttempt(ctx, tx, command.AttemptID, command.TokenHash, now, &workKind)
		if err != nil {
			return err
		}
		if expired {
			leaseExpired = true
			return nil
		}
		reservations, err := acquireReservationsForAttempt(ctx, tx, prepared, command.Resources, issueID, command.AttemptID, command.SessionID, now)
		if err != nil {
			return err
		}
		txResult := ports.ReserveResourcesResult{Reservations: reservations}
		if command.IdempotencyKey != "" {
			if err := storeIdempotencyJSON(ctx, tx, reserveResourcesOperation, command.IdempotencyKey, command.RequestHash, txResult, now, "cannot encode reserve resources response"); err != nil {
				return err
			}
		}
		result = txResult
		return nil
	})
	if writeErr != nil {
		return ports.ReserveResourcesResult{}, writeErr
	}
	if leaseExpired {
		return ports.ReserveResourcesResult{}, domain.NewError(domain.CodeLeaseExpired, "attempt lease has expired", false)
	}
	return result, nil
}

func (repository *AttemptRepository) LookupReleaseResources(ctx context.Context, key string, hash []byte) (ports.ReleaseResourcesResult, bool, error) {
	return readIdempotencyJSON[ports.ReleaseResourcesResult](ctx, repository.db, releaseResourcesOperation, key, hash)
}

// ReleaseResources authenticates AttemptID's lease, requiring a work-kind
// attempt (mirroring ReserveResources), then releases the named
// reservations -- or, when ReservationIDs is empty, every active
// reservation the attempt currently owns -- inside one transaction
// (ISSUE-180). Every named ID must be active and owned by AttemptID or the
// whole call fails naming the offending id (releaseResourcesForAttempt).
func (repository *AttemptRepository) ReleaseResources(ctx context.Context, command ports.ReleaseResourcesCommand) (ports.ReleaseResourcesResult, error) {
	if !validAttemptSessionID(command.SessionID) {
		return ports.ReleaseResourcesResult{}, domain.NewError(domain.CodeInvalidArgument, "release resources command is invalid", false)
	}
	if _, err := ids.ParseStrict(command.AttemptID); err != nil || len(command.TokenHash) != 32 {
		return ports.ReleaseResourcesResult{}, domain.NewError(domain.CodeInvalidArgument, "release resources command is invalid", false)
	}
	now := command.OccurredAt.UTC()
	var result ports.ReleaseResourcesResult
	var leaseExpired bool
	writeErr := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ReleaseResourcesResult{}
		leaseExpired = false
		if command.IdempotencyKey != "" {
			saved, found, err := lookupIdempotencyJSON[ports.ReleaseResourcesResult](ctx, tx, releaseResourcesOperation, command.IdempotencyKey, command.RequestHash)
			if err != nil {
				return err
			}
			if found {
				result = saved
				return nil
			}
		}
		workKind := domain.AttemptKindWork
		_, _, expired, err := authenticateActiveAttempt(ctx, tx, command.AttemptID, command.TokenHash, now, &workKind)
		if err != nil {
			return err
		}
		if expired {
			leaseExpired = true
			return nil
		}
		released, err := releaseResourcesForAttempt(ctx, tx, command.AttemptID, command.ReservationIDs, command.SessionID, domain.ReservationReleaseReasonExplicit, now)
		if err != nil {
			return err
		}
		txResult := ports.ReleaseResourcesResult{Reservations: released}
		if command.IdempotencyKey != "" {
			if err := storeIdempotencyJSON(ctx, tx, releaseResourcesOperation, command.IdempotencyKey, command.RequestHash, txResult, now, "cannot encode release resources response"); err != nil {
				return err
			}
		}
		result = txResult
		return nil
	})
	if writeErr != nil {
		return ports.ReleaseResourcesResult{}, writeErr
	}
	if leaseExpired {
		return ports.ReleaseResourcesResult{}, domain.NewError(domain.CodeLeaseExpired, "attempt lease has expired", false)
	}
	return result, nil
}

func (repository *AttemptRepository) ForceReleaseAttempt(ctx context.Context, command ports.ForceReleaseAttemptCommand) (ports.ForceReleaseAttemptResult, error) {
	if _, err := ids.ParseStrict(command.AttemptID); err != nil || command.OccurredAt.IsZero() {
		return ports.ForceReleaseAttemptResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt release command is invalid", false)
	}
	now := command.OccurredAt.UTC()
	timestamp := formatStorageTime(now)
	var result ports.ForceReleaseAttemptResult
	err := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ForceReleaseAttemptResult{}
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		var issueID, status string
		err = tx.QueryRowContext(ctx, `SELECT issue_id, status FROM work_attempts WHERE id = ?`, command.AttemptID).Scan(&issueID, &status)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.NewError(domain.CodeAttemptNotFound, "attempt not found", false)
		}
		if err != nil {
			return err
		}
		if status != string(domain.AttemptStatusActive) {
			return domain.NewError(domain.CodeAttemptNotActive, "attempt is not active", false)
		}
		reason := domain.InterruptionReasonUserRequest
		terminated, err := terminateAttempt(ctx, tx, command.AttemptID, domain.AttemptStatusInterrupted,
			terminateAttemptReason{InterruptionReasonCode: &reason, ReservationReleaseReason: domain.ReservationReleaseReasonForceReleased}, now)
		if err != nil {
			return err
		}
		if !terminated {
			return domain.NewError(domain.CodeAttemptNotActive, "attempt is not active", false)
		}
		payload, err := json.Marshal(struct {
			AttemptID              string                        `json:"attempt_id"`
			Outcome                domain.AttemptOutcome         `json:"outcome"`
			InterruptionReasonCode domain.InterruptionReasonCode `json:"interruption_reason_code"`
		}{AttemptID: command.AttemptID, Outcome: domain.AttemptOutcomeInterrupted, InterruptionReasonCode: domain.InterruptionReasonUserRequest})
		if err != nil {
			return domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt interruption event", false)
		}
		var latestEventID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, 'attempt_interrupted', NULL, ?, ?, ?) RETURNING id`, issueID, command.AttemptID, string(payload), timestamp).Scan(&latestEventID); err != nil {
			return err
		}
		attempt, err := scanActivityAttempt(tx.QueryRowContext(ctx, `SELECT id, issue_id, session_id, agent_label, kind, status,
				issue_version_at_start, context_event_id_at_start, lease_expires_at,
				started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json, verification_json,
				failure_reason_code, interruption_reason_code, reason_details
				FROM work_attempts WHERE id = ?`, command.AttemptID))
		if err != nil {
			return err
		}
		result = ports.ForceReleaseAttemptResult{Attempt: attempt, LatestEventID: latestEventID}
		return nil
	})
	if err != nil {
		return ports.ForceReleaseAttemptResult{}, err
	}
	return result, nil
}

func validateAttemptArtifacts(values []domain.Artifact, occurredAt time.Time) ([]domain.Artifact, error) {
	if len(values) > domain.MaxArtifactsPerAttemptMutation {
		return nil, domain.NewError(domain.CodeLimitExceeded, "artifacts exceeds the maximum count of 20", false,
			domain.Detail{Field: "artifacts", Code: "MAX_ITEMS", Message: "maximum 20"})
	}
	inputs := make([]domain.ArtifactInput, len(values))
	for index, artifact := range values {
		if _, err := ids.ParseStrict(artifact.ID); err != nil || artifact.IssueID != "" || artifact.AttemptID != nil ||
			!artifact.CreatedAt.Equal(occurredAt) || artifact.CreatedAt.Location() != time.UTC {
			return nil, domain.NewError(domain.CodeInvalidArgument, "attempt artifact command is invalid", false,
				domain.Detail{Field: "artifacts[" + strconv.Itoa(index) + "]", Code: "INVALID_VALUE"})
		}
		inputs[index] = domain.ArtifactInput{
			Type: artifact.Type, URI: artifact.URI, Title: artifact.Title, Metadata: artifact.Metadata,
		}
	}
	normalized, err := domain.ValidateArtifactInputs("artifacts", inputs)
	if err != nil {
		return nil, err
	}
	result := make([]domain.Artifact, len(values))
	for index, artifact := range values {
		result[index] = domain.Artifact{
			ID: artifact.ID, Type: normalized[index].Type, URI: normalized[index].URI,
			Title: normalized[index].Title, Metadata: normalized[index].Metadata, CreatedAt: occurredAt,
		}
	}
	return result, nil
}

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
func nullableStringValue(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func nullableAttemptString(v string) *string {
	if v == "" {
		return nil
	}
	x := v
	return &x
}
func nullableStringValuePtr(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func validAttemptSessionID(v *string) bool {
	if v == nil {
		return true
	}
	_, err := ids.ParseStrict(*v)
	return err == nil && len(*v) == 26
}

func parseNullableAttemptTimestamp(v sql.NullString) (time.Time, error) {
	if !v.Valid {
		return time.Time{}, nil
	}
	return parseIssueTimestamp("attempt_timestamp", v.String)
}
func nullableStringScan(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	x := v.String
	return &x
}
func nullableFailure(v sql.NullString) *domain.FailureReasonCode {
	if !v.Valid {
		return nil
	}
	x := domain.FailureReasonCode(v.String)
	return &x
}
func nullableInterruption(v sql.NullString) *domain.InterruptionReasonCode {
	if !v.Valid {
		return nil
	}
	x := domain.InterruptionReasonCode(v.String)
	return &x
}

// appendAttemptCancelledEvent records that a review attempt was terminated
// because the review request it was bound to was cancelled. It is the
// attempt-side counterpart of the attempt_expired event expireAttempt writes,
// and is attributed to the cancelled review attempt so review staleness
// ignores it (reviewedWorkChangedSince skips events owned by review
// attempts): cancelling one request must not invalidate another issue's
// pending review target.
func appendAttemptCancelledEvent(ctx context.Context, tx Executor, issueID, attemptID, timestamp string, sessionID *string) error {
	payload, err := json.Marshal(struct {
		AttemptID string `json:"attempt_id"`
		Reason    string `json:"reason"`
	}{AttemptID: attemptID, Reason: "review_request_cancelled"})
	if err != nil {
		return domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt cancellation event", false)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
		VALUES (?, 'attempt_cancelled', ?, ?, ?, ?)`, issueID, nullableStringValuePtr(sessionID), attemptID, string(payload), timestamp)
	return err
}

func isActiveAttemptConstraint(err error) bool {
	code, ok := sqliteCode(err)
	return ok && code&0xff == 19
}

var _ ports.AttemptRepository = (*AttemptRepository)(nil)
