package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

func (repository *AttemptRepository) ExpireAttempts(ctx context.Context, command ports.ExpireAttemptsCommand) (ports.ExpireAttemptsResult, error) {
	if command.OccurredAt.IsZero() {
		return ports.ExpireAttemptsResult{}, domain.NewError(domain.CodeInvalidArgument, "attempt expiry cleanup command timestamp is required", false)
	}
	now := command.OccurredAt.UTC()
	var result ports.ExpireAttemptsResult
	var corruptions []error
	// The count accumulator lives inside the callback, not in the result
	// variable captured from the enclosing scope: DB.Write retries this
	// whole callback from scratch on SQLite BUSY/LOCKED (see
	// ports.Transactor's retry-contract doc comment), and a count declared
	// outside it would double-count across a retried attempt.
	err := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ExpireAttemptsResult{}
		corruptions = nil
		ctx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM work_attempts
			WHERE status = 'active' AND lease_expires_at <= ? ORDER BY id ASC`, formatStorageTime(now))
		if err != nil {
			return err
		}
		var attemptIDs []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			attemptIDs = append(attemptIDs, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		var expiredCount int
		for _, id := range attemptIDs {
			if _, err := tx.ExecContext(ctx, `SAVEPOINT expire_attempt`); err != nil {
				return err
			}
			expired, err := expireAttempt(ctx, tx, id, now)
			if err != nil {
				if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
					return err
				}
				if _, rollbackErr := tx.ExecContext(ctx, `ROLLBACK TO expire_attempt`); rollbackErr != nil {
					return rollbackErr
				}
				corruptions = append(corruptions, fmt.Errorf("expire attempt %s: %w", id, err))
				expired = false
			}
			if _, err := tx.ExecContext(ctx, `RELEASE expire_attempt`); err != nil {
				return err
			}
			if expired {
				expiredCount++
			}
		}
		result = ports.ExpireAttemptsResult{ExpiredAttemptCount: expiredCount}
		return nil
	})
	if err != nil {
		return ports.ExpireAttemptsResult{}, err
	}
	return result, errors.Join(corruptions...)
}

// expireAttemptsForIssue releases only expired active attempts. Its conditional
// update makes repeated lazy cleanup safe and ensures exactly one expiry event.
func expireAttemptsForIssue(ctx context.Context, tx Executor, issueID string, now time.Time) error {
	ctx, err := withReviewFreshnessHead(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM work_attempts
		WHERE issue_id = ? AND status = 'active' AND lease_expires_at <= ?`, issueID, formatStorageTime(now))
	if err != nil {
		return err
	}
	var attemptIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		attemptIDs = append(attemptIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range attemptIDs {
		expired, err := expireAttempt(ctx, tx, id, now)
		if err != nil {
			return err
		}
		if !expired {
			return domain.NewError(domain.CodeStorageCorrupt,
				"attempt lease expiry state disagreed between the sweep's own select and expireAttempt's guard", false)
		}
	}
	return nil
}

func expireAttempt(ctx context.Context, tx Executor, attemptID string, now time.Time) (bool, error) {
	ctx, err := withReviewFreshnessHead(ctx, tx)
	if err != nil {
		return false, err
	}
	timestamp := formatStorageTime(now)
	res, err := tx.ExecContext(ctx, `UPDATE work_attempts SET status = 'expired', finished_at = ?
		WHERE id = ? AND status = 'active' AND lease_expires_at <= ?`, timestamp, attemptID, timestamp)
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
	var issueID string
	if err := tx.QueryRowContext(ctx, `SELECT issue_id FROM work_attempts WHERE id = ?`, attemptID).Scan(&issueID); err != nil {
		return false, err
	}
	if err := releaseReservationsForAttempt(ctx, tx, attemptID, domain.ReservationReleaseReasonExpired, now); err != nil {
		return false, err
	}
	if err := releaseClaimedReviewRequest(ctx, tx, attemptID, now, nil); err != nil {
		return false, err
	}
	payload, err := json.Marshal(struct {
		AttemptID string `json:"attempt_id"`
	}{AttemptID: attemptID})
	if err != nil {
		return false, domain.WrapError(err, domain.CodeStorageFailure, "cannot encode attempt expiry event", false)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
		VALUES (?, 'attempt_expired', NULL, ?, ?, ?)`, issueID, attemptID, string(payload), timestamp)
	return true, err
}
