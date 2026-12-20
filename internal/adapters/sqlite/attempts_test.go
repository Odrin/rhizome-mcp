package sqlite_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/ports"
)

func TestClaimIssueIdempotencyNormalizesDisplayIdentifier(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-normalized-idempotency")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "normalized claim", domain.StatusReady)
	key := "normalized-claim"
	first, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: strings.ToLower(issue.DisplayID), IdempotencyKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	second, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.DisplayID, IdempotencyKey: &key})
	if err != nil || second.Attempt.ID != first.Attempt.ID {
		t.Fatalf("normalized replay = %#v, %v", second.Attempt, err)
	}
}

func TestClaimIssueReplaysLegacyNoncanonicalFingerprint(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-legacy-idempotency")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "legacy claim", domain.StatusReady)
	key := "legacy-claim"
	input := domain.ClaimIssueInput{IssueID: strings.ToLower(issue.DisplayID), IdempotencyKey: &key}
	first, err := fixture.attempts.ClaimIssue(fixture.ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := input.Validate()
	if err != nil {
		t.Fatal(err)
	}
	legacy.IssueID = input.IssueID
	canonical, err := domain.CanonicalClaimIssueRequest(legacy)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(canonical)
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE idempotency_records SET request_hash = ? WHERE operation = 'claim_issue' AND idempotency_key = ?`, hash[:], key)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	replayed, err := fixture.attempts.ClaimIssue(fixture.ctx, input)
	if err != nil || replayed.Attempt.ID != first.Attempt.ID || replayed.LeaseToken == first.LeaseToken {
		t.Fatalf("legacy replay = %#v, %v", replayed.Attempt, err)
	}
	input.IssueID = issue.DisplayID
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, input); err != nil {
		t.Fatalf("normalized replay after legacy upgrade: %v", err)
	}
	input.LeaseSeconds = intPointer(60)
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeIdempotencyConflict}) {
		t.Fatalf("changed request = %v", err)
	}
}

func TestClaimIssueIdempotentReplayAndConflict(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-idempotency")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "claim retry", domain.StatusReady)
	key := "claim-retry"
	input := domain.ClaimIssueInput{IssueID: issue.ID, IdempotencyKey: &key}
	first, err := fixture.attempts.ClaimIssue(fixture.ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := fixture.attempts.ClaimIssue(fixture.ctx, input)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	// The persisted idempotency response never carries the raw lease token
	// (it is excluded from JSON), so replay cannot resupply the original
	// secret; instead it rotates the lease and issues a fresh one. Every
	// other field of the response is identical to the first call.
	if second.LeaseToken == "" || second.LeaseToken == first.LeaseToken {
		t.Fatalf("replay lease token = %q, want a fresh non-empty token distinct from %q", second.LeaseToken, first.LeaseToken)
	}
	firstWithRotatedToken := first
	firstWithRotatedToken.LeaseToken = second.LeaseToken
	firstWithRotatedToken.Attempt.LeaseExpiresAt = second.Attempt.LeaseExpiresAt
	if !reflect.DeepEqual(firstWithRotatedToken, second) {
		t.Fatalf("replay = %#v, want %#v (token and lease_expires_at rotated, everything else unchanged)", second, firstWithRotatedToken)
	}
	var storedHash []byte
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT lease_token_hash FROM work_attempts WHERE id = ?`, second.Attempt.ID).Scan(&storedHash)
	}); err != nil {
		t.Fatal(err)
	}
	rotatedHash := sha256.Sum256([]byte(second.LeaseToken))
	if !bytes.Equal(storedHash, rotatedHash[:]) {
		t.Fatal("stored lease_token_hash does not match the rotated token")
	}
	changed := input
	changed.LeaseSeconds = intPointer(60)
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, changed); !errors.Is(err, &domain.Error{Code: domain.CodeIdempotencyConflict}) {
		t.Fatalf("conflict = %v", err)
	}
	var attempts, events, records int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM work_attempts WHERE issue_id = ?`, issue.ID).Scan(&attempts); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ? AND event_type = 'attempt_started'`, issue.ID).Scan(&events); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records WHERE operation = 'claim_issue' AND idempotency_key = ?`, key).Scan(&records)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || events != 1 || records != 1 {
		t.Fatalf("durable state = attempts %d events %d records %d", attempts, events, records)
	}
}

// TestClaimIssueIdempotencyRecordNeverStoresRawLeaseToken is a value-level
// guard (ISSUE-193 AC2): the raw secret must never appear in the persisted
// idempotency response, not merely be absent under its usual JSON key name.
func TestClaimIssueIdempotencyRecordNeverStoresRawLeaseToken(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-idempotency-no-secret")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "claim retry secret", domain.StatusReady)
	key := "claim-retry-secret"
	claimed, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID, IdempotencyKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	if claimed.LeaseToken == "" {
		t.Fatal("claim did not return a lease token")
	}
	var storedResponse string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT response_json FROM idempotency_records WHERE operation = 'claim_issue' AND idempotency_key = ?`, key).Scan(&storedResponse)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedResponse, claimed.LeaseToken) {
		t.Fatalf("idempotency_records.response_json contains the raw lease token: %s", storedResponse)
	}
}

// TestClaimIssueIdempotentReplayAfterAttemptEndedReturnsNotActive covers the
// other half of the rotate-on-replay contract: once the attempt referenced
// by a stored idempotency record is no longer active, there is nothing to
// rotate a lease onto, so replay reports ATTEMPT_NOT_ACTIVE instead of
// fabricating a lease for a finished attempt.
func TestClaimIssueIdempotentReplayAfterAttemptEndedReturnsNotActive(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-idempotency-ended")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "claim retry ended", domain.StatusReady)
	key := "claim-retry-ended"
	input := domain.ClaimIssueInput{IssueID: issue.ID, IdempotencyKey: &key}
	claimed, err := fixture.attempts.ClaimIssue(fixture.ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, domain.FinishAttemptInput{
		AttemptID: claimed.Attempt.ID, LeaseToken: claimed.LeaseToken,
		Outcome: domain.AttemptOutcomeCompleted, TargetIssueStatus: statusPointer(domain.StatusDone),
		ResultSummary: "done",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("replay after finish = %v, want ATTEMPT_NOT_ACTIVE", err)
	}
}

func TestClaimIssueIdempotentReplayAfterLeaseExpiryReturnsNotActive(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-idempotency-expired")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "claim retry expired", domain.StatusReady)
	key := "claim-retry-expired"
	input := domain.ClaimIssueInput{IssueID: issue.ID, IdempotencyKey: &key, LeaseSeconds: intPointer(60)}
	claimed, err := fixture.attempts.ClaimIssue(fixture.ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	originalExpires := claimed.Attempt.LeaseExpiresAt
	fixture.clock.Advance(61 * time.Second)

	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("replay after lease expiry = %v, want ATTEMPT_NOT_ACTIVE", err)
	}

	var status, leaseExpiresAt string
	var storedHash []byte
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status, lease_expires_at, lease_token_hash FROM work_attempts WHERE id = ?`, claimed.Attempt.ID).
			Scan(&status, &leaseExpiresAt, &storedHash); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.AttemptStatusExpired) {
		t.Fatalf("attempt status after replay = %q, want %q", status, domain.AttemptStatusExpired)
	}
	if leaseExpiresAt != sqlite.FormatStorageTime(originalExpires) {
		t.Fatalf("lease_expires_at after replay = %s, want unchanged %s", leaseExpiresAt, sqlite.FormatStorageTime(originalExpires))
	}
	wantHash := sha256.Sum256([]byte(claimed.LeaseToken))
	if !bytes.Equal(storedHash, wantHash[:]) {
		t.Fatal("stored lease_token_hash changed after an expired replay")
	}
	if countAttemptEvents(t, fixture, claimed.Attempt.ID, "attempt_expired") != 1 {
		t.Fatalf("attempt_expired event count = %d, want 1", countAttemptEvents(t, fixture, claimed.Attempt.ID, "attempt_expired"))
	}
}

func TestFinishAttemptIdempotentReplayAndConflict(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-idempotency")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "finish retry", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	key := "finish-retry"
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	input.IdempotencyKey = &key
	input.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeFile, URI: "result.txt"}}
	first, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("replay = %#v, %v; first = %#v", second, err, first)
	}
	changed := input
	changed.ResultSummary = "changed"
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, changed); !errors.Is(err, &domain.Error{Code: domain.CodeIdempotencyConflict}) {
		t.Fatalf("conflict = %v", err)
	}
	var events, artifacts, records int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&events); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifacts); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records WHERE operation = 'finish_attempt' AND idempotency_key = ?`, key).Scan(&records)
	}); err != nil {
		t.Fatal(err)
	}
	if events != 1 || artifacts != 1 || records != 1 {
		t.Fatalf("durable retry state = events %d artifacts %d records %d", events, artifacts, records)
	}
}

func TestFinishAttemptRejectsBlankSummaryWithoutMutation(t *testing.T) {
	for _, summary := range []string{"", " \t\n"} {
		t.Run(fmt.Sprintf("%q", summary), func(t *testing.T) {
			fixture := newAttemptTestFixture(t, "finish-blank-summary")
			defer fixture.close()
			issue := createAttemptIssue(t, fixture, "finish blank summary", domain.StatusReady)
			claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			if err != nil {
				t.Fatal(err)
			}
			repository, err := sqlite.NewAttemptRepository(fixture.db)
			if err != nil {
				t.Fatal(err)
			}
			var initialEvents int
			if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
				return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ?`, issue.ID).Scan(&initialEvents)
			}); err != nil {
				t.Fatal(err)
			}

			input := finishInput(claim, domain.AttemptOutcomeCompleted)
			input.TargetIssueStatus = statusPointer(domain.StatusDone)
			input.ResultSummary = summary
			if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
				t.Fatalf("application FinishAttempt = %v, want INVALID_ARGUMENT", err)
			}
			tokenHash := sha256.Sum256([]byte(claim.LeaseToken))
			if _, err := repository.FinishAttempt(fixture.ctx, ports.FinishAttemptCommand{
				AttemptID: claim.Attempt.ID, TokenHash: tokenHash[:], Input: input, OccurredAt: fixture.clock.Now(),
			}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
				t.Fatalf("repository FinishAttempt = %v, want INVALID_ARGUMENT", err)
			}

			var status string
			var finishedAt, resultSummary sql.NullString
			var events int
			if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
				if err := query.QueryRowContext(ctx, `SELECT status, finished_at, result_summary FROM work_attempts WHERE id = ?`, claim.Attempt.ID).
					Scan(&status, &finishedAt, &resultSummary); err != nil {
					return err
				}
				return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ?`, issue.ID).Scan(&events)
			}); err != nil {
				t.Fatal(err)
			}
			if status != string(domain.AttemptStatusActive) || finishedAt.Valid || resultSummary.Valid || events != initialEvents {
				t.Fatalf("attempt changed: status=%q finished_at=%v result_summary=%v events=%d, initially %d",
					status, finishedAt, resultSummary, events, initialEvents)
			}
		})
	}
}

func TestFinishAttemptIdempotentReplaySurvivesReopen(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-reopen")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "finish reopen", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	key := "finish-reopen-key"
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	input.IdempotencyKey = &key
	input.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeFile, URI: "reopen.txt"}}
	first, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
	if err != nil {
		t.Fatal(err)
	}

	reopenAttemptTestFixture(t, fixture)
	second, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("reopen replay = %#v, %v; first = %#v", second, err, first)
	}

	var events, artifacts, records int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events
			WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&events); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifacts); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records
			WHERE operation = 'finish_attempt' AND idempotency_key = ?`, key).Scan(&records)
	}); err != nil {
		t.Fatal(err)
	}
	if events != 1 || artifacts != 1 || records != 1 {
		t.Fatalf("reopen durable state = events %d artifacts %d records %d", events, artifacts, records)
	}
}

func TestFinishAttemptWithoutKeyRemainsNonIdempotent(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-no-key")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "finish without key", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("duplicate no-key finish = %v", err)
	}

	var events, artifacts, records int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events
			WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&events); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifacts); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records
			WHERE operation = 'finish_attempt'`).Scan(&records)
	}); err != nil {
		t.Fatal(err)
	}
	if events != 1 || artifacts != 0 || records != 0 {
		t.Fatalf("no-key durable state = events %d artifacts %d records %d", events, artifacts, records)
	}
}

func TestFinishAttemptConcurrentSameKeyReplay(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-concurrent-replay")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "finish concurrent replay", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	key := "finish-concurrent-key"
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	input.IdempotencyKey = &key
	input.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeFile, URI: "concurrent.txt"}}

	start := make(chan struct{})
	results := make(chan struct {
		result application.FinishAttemptResult
		err    error
	}, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			result, err := fixture.attempts.FinishAttempt(context.Background(), input)
			results <- struct {
				result application.FinishAttemptResult
				err    error
			}{result: result, err: err}
		}()
	}
	close(start)
	group.Wait()
	close(results)

	var first application.FinishAttemptResult
	for index := 0; index < 2; index++ {
		outcome := <-results
		if outcome.err != nil {
			t.Fatalf("concurrent finish %d = %v", index, outcome.err)
		}
		if index == 0 {
			first = outcome.result
		} else if !reflect.DeepEqual(first, outcome.result) {
			t.Fatalf("concurrent replay = %#v; first = %#v", outcome.result, first)
		}
	}

	var events, records, artifacts int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events
			WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&events); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records
			WHERE operation = 'finish_attempt' AND idempotency_key = ?`, key).Scan(&records); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifacts)
	}); err != nil {
		t.Fatal(err)
	}
	if events != 1 || records != 1 || artifacts != 1 {
		t.Fatalf("concurrent durable state = events %d records %d artifacts %d", events, records, artifacts)
	}
}

func TestFinishAttemptIdempotentReplayAcrossSessionReconnect(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-session-reconnect")
	defer fixture.close()

	sessionA := "01BX5ZZKBKACTAV9WEVGEMMVRZ"
	sessionB := "01BX5ZZKBKACTAV9WEVGEMMVS0"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		timestamp := sqlite.FormatStorageTime(fixture.clock.Now())
		for _, id := range []string{sessionA, sessionB} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_sessions(
				id, client_name, started_at, last_seen_at) VALUES (?, 'test', ?, ?)`,
				id, timestamp, timestamp); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	issue := createAttemptIssue(t, fixture, "finish session reconnect", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{
		IssueID: issue.ID, SessionID: &sessionA,
	})
	if err != nil {
		t.Fatal(err)
	}
	key := "finish-session-key"
	firstInput := finishInput(claim, domain.AttemptOutcomeCompleted)
	firstInput.SessionID = &sessionA
	firstInput.TargetIssueStatus = statusPointer(domain.StatusDone)
	firstInput.IdempotencyKey = &key
	firstInput.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeFile, URI: "session.txt"}}
	first, err := fixture.attempts.FinishAttempt(fixture.ctx, firstInput)
	if err != nil {
		t.Fatal(err)
	}

	retryInput := firstInput
	retryInput.SessionID = &sessionB
	second, err := fixture.attempts.FinishAttempt(fixture.ctx, retryInput)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("session reconnect replay = %#v, %v; first = %#v", second, err, first)
	}

	var events int
	var eventSession sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events
			WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&events); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT session_id FROM issue_events
			WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&eventSession)
	}); err != nil {
		t.Fatal(err)
	}
	if events != 1 || !eventSession.Valid || eventSession.String != sessionA {
		t.Fatalf("session reconnect event = count %d session %#v", events, eventSession)
	}
}

func TestReviewAttemptCompletionUpdatesRequestAndIssue(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-completion")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "review completion", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	var latestEventID int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issue.ID,
		TargetIssueVersion: issue.Issue.Version,
		TargetEventID:      latestEventID,
		OccurredAt:         fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := reviewRepository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &claim.Attempt.ID,
		OccurredAt:      fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	sessionID := "01BX5ZZKBKACTAV9WEVGEMMVRZ"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_sessions(id, client_name, started_at, last_seen_at) VALUES (?, 'review-test', ?, ?)`, sessionID, sqlite.FormatStorageTime(fixture.clock.Now()), sqlite.FormatStorageTime(fixture.clock.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.SessionID = &sessionID
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("finish review attempt: %v (cause=%v)", err, errors.Unwrap(err))
	}

	if claimed.Request.Status != domain.ReviewRequestStatusClaimed {
		t.Fatalf("claimed request status = %q, want claimed", claimed.Request.Status)
	}

	var requestStatus string
	var outcomeCount int
	var outcome string
	var issueStatus string
	var eventSession sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_outcomes WHERE request_id = ?`, created.Request.ID).Scan(&outcomeCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT outcome FROM review_outcomes WHERE request_id = ?`, created.Request.ID).Scan(&outcome); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT session_id FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&eventSession)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusApproved) || outcomeCount != 1 || outcome != string(domain.ReviewOutcomeApproved) || issueStatus != string(domain.StatusDone) {
		t.Fatalf("review completion state = request %q outcome_count %d outcome %q issue %q", requestStatus, outcomeCount, outcome, issueStatus)
	}
	if !eventSession.Valid || eventSession.String != sessionID {
		t.Fatalf("attempt completed session = %#v, want %q", eventSession, sessionID)
	}
}

func TestReviewAttemptRejectsCorruptTargetWithoutCompleting(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-corrupt-target")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "review corrupt target", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
		TargetIssueVersion: issue.Issue.Version, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &claim.Attempt.ID, OccurredAt: fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_targets SET artifact_ids_json = '{}' WHERE id = ?`, created.Target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("FinishAttempt() error = %v, want STORAGE_CORRUPT", err)
	}
	var requestStatus, attemptStatus, issueStatus string
	var outcomes, approvals int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM review_outcomes WHERE request_id = ?), (SELECT COUNT(*) FROM review_approvals WHERE request_id = ?)`, created.Request.ID, created.Request.ID).Scan(&outcomes, &approvals)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != "claimed" || attemptStatus != "active" || issueStatus != "review" || outcomes != 0 || approvals != 0 {
		t.Fatalf("mutated state after corrupt target: request=%s attempt=%s issue=%s outcomes=%d approvals=%d", requestStatus, attemptStatus, issueStatus, outcomes, approvals)
	}
}

func TestReviewAttemptRejectsMismatchedTarget(t *testing.T) {
	for _, field := range []string{"issue_id", "issue_version", "latest_event_id", "artifact_ids_json", "artifact_null_element"} {
		t.Run(field, func(t *testing.T) {
			fixture := newAttemptTestFixture(t, "review-target-mismatch")
			defer fixture.close()
			issue := createAttemptIssue(t, fixture, "review target", domain.StatusReview)
			otherIssue := createAttemptIssue(t, fixture, "other issue", domain.StatusReady)
			claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			if err != nil {
				t.Fatal(err)
			}
			repository, err := sqlite.NewReviewRepository(fixture.db)
			if err != nil {
				t.Fatal(err)
			}
			artifacts := []string{"artifact"}
			if field == "artifact_null_element" {
				artifacts = []string{""}
			}
			created, err := repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
				RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
				TargetIssueVersion: issue.Issue.Version, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
				ArtifactIDs: artifacts, Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := repository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
				RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
				ActiveAttemptID: &claim.Attempt.ID, OccurredAt: fixture.clock.Now(),
			}); err != nil {
				t.Fatal(err)
			}
			var value any
			switch field {
			case "issue_id":
				value = otherIssue.ID
			case "issue_version":
				value = created.Target.IssueVersion + 1
			case "latest_event_id":
				value = created.Target.LatestEventID + 1
			case "artifact_ids_json":
				value = "null"
			case "artifact_null_element":
				field, value = "artifact_ids_json", "[null]"
			}
			if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
				_, err := tx.ExecContext(ctx, `UPDATE review_targets SET `+field+` = ? WHERE id = ?`, value, created.Target.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			input := finishInput(claim, domain.AttemptOutcomeCompleted)
			input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
			if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
				t.Fatalf("FinishAttempt() error = %v, want STORAGE_CORRUPT", err)
			}
			var outcomes, approvals int
			if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
				return query.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM review_outcomes WHERE request_id = ?), (SELECT COUNT(*) FROM review_approvals WHERE request_id = ?)`, created.Request.ID, created.Request.ID).Scan(&outcomes, &approvals)
			}); err != nil {
				t.Fatal(err)
			}
			if outcomes != 0 || approvals != 0 {
				t.Fatalf("mismatched target wrote outcomes=%d approvals=%d", outcomes, approvals)
			}
		})
	}
}

func TestReviewAttemptRejectsRequestBoundToAnotherIssue(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-cross-issue-binding")
	defer fixture.close()
	first := createAttemptIssue(t, fixture, "first issue", domain.StatusReview)
	second := createAttemptIssue(t, fixture, "second issue", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := repository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: second.ID,
		TargetIssueVersion: second.Issue.Version, TargetEventID: currentEventPosition(t, fixture.ctx, fixture.db),
		Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET status = 'claimed', active_attempt_id = ? WHERE id = ?`, claim.Attempt.ID, created.Request.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("FinishAttempt() error = %v, want STORAGE_CORRUPT", err)
	}
	interrupted := finishInput(claim, domain.AttemptOutcomeInterrupted)
	interrupted.InterruptionReasonCode = interruptionPointer(domain.InterruptionReasonCodeHandoff)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, interrupted); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("interrupted FinishAttempt() error = %v, want STORAGE_CORRUPT", err)
	}
	if _, err := repository.CancelReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version, OccurredAt: fixture.clock.Now(),
	}); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("CancelReviewRequest() error = %v, want STORAGE_CORRUPT", err)
	}
	var approvals int
	var attemptStatus, requestStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM review_approvals WHERE request_id = ?),
			(SELECT status FROM work_attempts WHERE id = ?), (SELECT status FROM review_requests WHERE id = ?)`,
			created.Request.ID, claim.Attempt.ID, created.Request.ID).Scan(&approvals, &attemptStatus, &requestStatus)
	}); err != nil || approvals != 0 || attemptStatus != "active" || requestStatus != "claimed" {
		t.Fatalf("approvals=%d attempt=%q request=%q error=%v", approvals, attemptStatus, requestStatus, err)
	}
}

func TestReviewAttemptChangesRequestedCompletesIssueToReady(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-changes-requested")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "review changes requested", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	var latestEventID int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issue.ID,
		TargetIssueVersion: issue.Issue.Version,
		TargetEventID:      latestEventID,
		OccurredAt:         fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewRepository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &claim.Attempt.ID,
		OccurredAt:      fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeChangesRequested)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("finish review changes requested: %v", err)
	}

	var requestStatus, issueStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusChangesRequested) || issueStatus != string(domain.StatusReady) {
		t.Fatalf("review changes requested state = request %q issue %q", requestStatus, issueStatus)
	}
}

func TestReviewAttemptStaleTargetSupersedesRequest(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-stale")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "review stale", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issue.ID,
		TargetIssueVersion: issue.Issue.Version,
		TargetEventID:      captureClientVisibleEventPosition(t, fixture),
		OccurredAt:         fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewRepository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &claim.Attempt.ID,
		OccurredAt:      fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	comments, err := sqlite.NewCommentRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := comments.AddComment(fixture.ctx, ports.AddCommentCommand{
		ID: fixture.newID(t), Input: domain.AddCommentInput{IssueID: issue.ID, Content: "Implementation changed during review"},
		OccurredAt: fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	idempotencyKey := "stale-review-finish"
	input.IdempotencyKey = &idempotencyKey
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER reject_stale_cancellation BEFORE INSERT ON issue_events
			WHEN NEW.event_type = 'attempt_cancelled' BEGIN SELECT RAISE(ABORT, 'injected cancellation failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err == nil || errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("injected cancellation failure = %v", err)
	}
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		var requestStatus, attemptStatus string
		var activeAttemptID sql.NullString
		if err := query.QueryRowContext(ctx, `SELECT status, active_attempt_id FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus, &activeAttemptID); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus); err != nil {
			return err
		}
		if requestStatus != string(domain.ReviewRequestStatusClaimed) || !activeAttemptID.Valid || activeAttemptID.String != claim.Attempt.ID || attemptStatus != string(domain.AttemptStatusActive) {
			t.Fatalf("failed cancellation was not atomic = request %q binding %#v attempt %q", requestStatus, activeAttemptID, attemptStatus)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `DROP TRIGGER reject_stale_cancellation`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("stale review completion error = %v", err)
	}

	var requestStatus, attemptStatus, issueStatus string
	var activeAttemptID, finishedAt sql.NullString
	var outcomeCount, cancelledEvents int
	var issueVersion int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status, active_attempt_id FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus, &activeAttemptID); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status, finished_at FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus, &finishedAt); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status, version FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus, &issueVersion); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_cancelled'`, claim.Attempt.ID).Scan(&cancelledEvents); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM review_outcomes WHERE request_id = ?`, created.Request.ID).Scan(&outcomeCount)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusSuperseded) || outcomeCount != 0 {
		t.Fatalf("stale review request state = status %q outcomes %d", requestStatus, outcomeCount)
	}
	if activeAttemptID.Valid || attemptStatus != string(domain.AttemptStatusCancelled) || !finishedAt.Valid || cancelledEvents != 1 {
		t.Fatalf("revoked review state = binding %#v attempt %q finished %#v cancellation events %d", activeAttemptID, attemptStatus, finishedAt, cancelledEvents)
	}
	if issueStatus != string(domain.StatusReview) || issueVersion != issue.Issue.Version {
		t.Fatalf("event-only change mutated issue = status %q version %d", issueStatus, issueVersion)
	}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("replayed stale review completion error = %v", err)
	}
	input.IdempotencyKey = nil
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("unkeyed stale review completion error = %v", err)
	}
	if _, err := fixture.attempts.RenewAttempt(fixture.ctx, domain.RenewAttemptInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
	}); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("revoked stale review renewal error = %v", err)
	}
	updated, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
		IssueID: issue.ID, ExpectedVersion: issueVersion,
		Changes: domain.IssuePatch{Title: domain.OptionalValue[string]{Set: true, Value: "review corrected implementation"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes: []string{"implementation"}, RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: updated.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture), OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	freshClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	freshInput := finishInput(freshClaim, domain.AttemptOutcomeCompleted)
	freshInput.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, freshInput); err != nil {
		t.Fatalf("fresh review completion: %v", err)
	}
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, fresh.Request.ID).Scan(&requestStatus); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusApproved) || issueStatus != string(domain.StatusDone) {
		t.Fatalf("fresh review state = request %q issue %q", requestStatus, issueStatus)
	}
}

func TestReviewAttemptExpiryReopensRequest(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-expiry")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "review expiry", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          fixture.newID(t),
		TargetID:           fixture.newID(t),
		IssueID:            issue.ID,
		TargetIssueVersion: issue.Issue.Version,
		TargetEventID:      captureClientVisibleEventPosition(t, fixture),
		OccurredAt:         fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewRepository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID:       created.Request.ID,
		ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &claim.Attempt.ID,
		OccurredAt:      fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	fixture.clock.Advance(2 * time.Hour)
	if _, err := fixture.attempts.ExpireAttempts(fixture.ctx); err != nil {
		t.Fatal(err)
	}

	var requestStatus string
	var activeAttemptID sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT active_attempt_id FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&activeAttemptID)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusOpen) || activeAttemptID.Valid {
		t.Fatalf("expired review request state = status %q active_attempt_id %#v", requestStatus, activeAttemptID)
	}
}

// claimedReviewFixture creates a review-status issue, claims it (producing a
// review-kind attempt), creates a review request, and claims that request
// against the attempt. It's the shared setup for the three
// ISSUE-187 AC2/AC3 regression tests below: a review attempt that ends
// without completing (failed, interrupted, force-released) must return its
// claimed review request to open, exactly like lease expiry already does.
func claimedReviewFixture(t *testing.T, fixture *attemptTestFixture, name string) (issue application.CreateIssueResult, claim application.ClaimIssueResult, reviewRepository *sqlite.ReviewRepository, requestID string) {
	t.Helper()
	issue = createAttemptIssue(t, fixture, name, domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	reviewRepository, err = sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture),
		OccurredAt:    fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewRepository.ClaimReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version,
		ActiveAttemptID: &claim.Attempt.ID, OccurredAt: fixture.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	return issue, claim, reviewRepository, created.Request.ID
}

// assertReviewRequestReleasedToOpen is the shared assertion for the three
// tests below: the request must be open with no active claim, exactly one
// new review_requested event recorded for the ended attempt, and a fresh
// claim (against a new review attempt) must succeed -- proving the request
// isn't merely marked open but is genuinely claimable again.
func assertReviewRequestReleasedToOpen(t *testing.T, fixture *attemptTestFixture, issue application.CreateIssueResult, reviewRepository *sqlite.ReviewRepository, requestID, endedAttemptID string) {
	t.Helper()
	var requestStatus string
	var activeAttemptID, resolvedAt sql.NullString
	var requestVersion int64
	var reviewEventCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status, active_attempt_id, resolved_at, version FROM review_requests WHERE id = ?`, requestID).
			Scan(&requestStatus, &activeAttemptID, &resolvedAt, &requestVersion); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE source = 'review' AND attempt_id = ? AND event_type = 'review_requested' AND json_extract(payload, '$.request_id') = ?`,
			endedAttemptID, requestID).Scan(&reviewEventCount)
	}); err != nil {
		t.Fatal(err)
	}
	// version 1 at creation, 2 after the initial claim, 3 after this release.
	if requestStatus != string(domain.ReviewRequestStatusOpen) || activeAttemptID.Valid || resolvedAt.Valid || requestVersion != 3 {
		t.Fatalf("released review request state = status %q active_attempt_id %#v resolved_at %#v version %d",
			requestStatus, activeAttemptID, resolvedAt, requestVersion)
	}
	if reviewEventCount != 1 {
		t.Fatalf("review_requested events for the ended attempt = %d, want 1", reviewEventCount)
	}
	freshClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatalf("claim_issue for a fresh review attempt: %v", err)
	}
	// After claiming a fresh review attempt, the open request should be auto-bound.
	// Verify that it's now claimed and bound to the fresh attempt.
	var claimedStatus string
	var claimedAttemptID sql.NullString
	var claimedVersion int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status, active_attempt_id, version FROM review_requests WHERE id = ?`, requestID).
			Scan(&claimedStatus, &claimedAttemptID, &claimedVersion)
	}); err != nil {
		t.Fatal(err)
	}
	if claimedStatus != string(domain.ReviewRequestStatusClaimed) {
		t.Fatalf("fresh claim request status = %q, want claimed (auto-binding should have happened)", claimedStatus)
	}
	if !claimedAttemptID.Valid || claimedAttemptID.String != freshClaim.Attempt.ID {
		t.Fatalf("fresh claim request active_attempt_id = %#v, want %q", claimedAttemptID, freshClaim.Attempt.ID)
	}
	// Version should have incremented from 3 to 4 due to auto-binding
	if claimedVersion != 4 {
		t.Fatalf("fresh claim request version = %d, want 4 (1 creation + 1 initial bind + 1 release + 1 auto-bind)", claimedVersion)
	}
}

func TestReviewAttemptFailedReturnsClaimedRequestToOpen(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-failed")
	defer fixture.close()

	issue, claim, reviewRepository, requestID := claimedReviewFixture(t, fixture, "review failed")
	input := finishInput(claim, domain.AttemptOutcomeFailed)
	input.FailureReasonCode = failurePointer(domain.FailureReasonTestsFailed)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("finish failed review attempt: %v", err)
	}
	assertReviewRequestReleasedToOpen(t, fixture, issue, reviewRepository, requestID, claim.Attempt.ID)
}

func TestReviewAttemptInterruptedReturnsClaimedRequestToOpen(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-interrupted")
	defer fixture.close()

	issue, claim, reviewRepository, requestID := claimedReviewFixture(t, fixture, "review interrupted")
	input := finishInput(claim, domain.AttemptOutcomeInterrupted)
	input.InterruptionReasonCode = interruptionPointer(domain.InterruptionReasonHandoff)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("finish interrupted review attempt: %v", err)
	}
	assertReviewRequestReleasedToOpen(t, fixture, issue, reviewRepository, requestID, claim.Attempt.ID)
}

func TestReviewAttemptForceReleasedReturnsClaimedRequestToOpen(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-force-released")
	defer fixture.close()

	issue, claim, reviewRepository, requestID := claimedReviewFixture(t, fixture, "review force released")
	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ForceReleaseAttempt(fixture.ctx, ports.ForceReleaseAttemptCommand{AttemptID: claim.Attempt.ID, OccurredAt: fixture.clock.Now()}); err != nil {
		t.Fatalf("force-release review attempt: %v", err)
	}
	assertReviewRequestReleasedToOpen(t, fixture, issue, reviewRepository, requestID, claim.Attempt.ID)
}

func TestReviewAttemptReleaseRejectsCorruptTarget(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-release-corrupt-target")
	defer fixture.close()
	_, claim, _, requestID := claimedReviewFixture(t, fixture, "review force released")
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_targets SET artifact_ids_json = '[null]' WHERE id = (SELECT target_id FROM review_requests WHERE id = ?)`, requestID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ForceReleaseAttempt(fixture.ctx, ports.ForceReleaseAttemptCommand{AttemptID: claim.Attempt.ID, OccurredAt: fixture.clock.Now()}); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("ForceReleaseAttempt() error = %v, want STORAGE_CORRUPT", err)
	}
	var status, requestStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT (SELECT status FROM work_attempts WHERE id = ?), (SELECT status FROM review_requests WHERE id = ?)`, claim.Attempt.ID, requestID).Scan(&status, &requestStatus)
	}); err != nil || status != "active" || requestStatus != "claimed" {
		t.Fatalf("attempt=%q request=%q error=%v, want active/claimed", status, requestStatus, err)
	}
}

func TestCancelReviewRejectsBoundWorkAttempt(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-bound-work-attempt")
	defer fixture.close()
	_, claim, reviews, requestID := claimedReviewFixture(t, fixture, "review attempt")
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE work_attempts SET kind = 'work' WHERE id = ?`, claim.Attempt.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusReady)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("work FinishAttempt() error = %v, want STORAGE_CORRUPT", err)
	}
	request, err := reviews.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviews.CancelReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: requestID, ExpectedVersion: request.Request.Version, OccurredAt: fixture.clock.Now(),
	}); !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("CancelReviewRequest() error = %v, want STORAGE_CORRUPT", err)
	}
}

// ISSUE-189 AC4: auto-binding at claim time binds an open review request
// to the new review attempt in a single transaction.
func TestClaimIssueAutoBindsOpenReviewRequest(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-auto-bind")
	defer fixture.close()

	// Create a review-status issue
	issue := createAttemptIssue(t, fixture, "auto-bind", domain.StatusReview)

	// Create a review repository and add an open request before claiming,
	// capturing the event position exactly the way a client does: the
	// unfiltered MAX(id) that get_planning_graph/search/get_project report
	// as latest_event_id. Using any other query here would test a value no
	// production caller can obtain (ISSUE-189 AC3/AC4).
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	var targetEventID int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&targetEventID)
	}); err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issue.ID, TargetIssueVersion: issue.Issue.Version, TargetEventID: targetEventID,
		OccurredAt: fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	requestID := created.Request.ID

	// Claim the issue - this should auto-bind the open request
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if claim.Attempt.Kind != domain.AttemptKindReview {
		t.Fatalf("claim kind = %v, want review", claim.Attempt.Kind)
	}

	// Verify the request is now claimed and bound to the new attempt
	var requestStatus string
	var activeAttemptID sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status, active_attempt_id FROM review_requests WHERE id = ?`, requestID).
			Scan(&requestStatus, &activeAttemptID)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusClaimed) {
		t.Fatalf("request status = %q, want claimed", requestStatus)
	}
	if !activeAttemptID.Valid || activeAttemptID.String != claim.Attempt.ID {
		t.Fatalf("request active_attempt_id = %#v, want %q", activeAttemptID, claim.Attempt.ID)
	}

	// Verify a review_claimed event was recorded
	var claimedEventCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE source = 'review' AND attempt_id = ? AND event_type = 'review_claimed' AND json_extract(payload, '$.request_id') = ?`,
			claim.Attempt.ID, requestID).Scan(&claimedEventCount)
	}); err != nil {
		t.Fatal(err)
	}
	if claimedEventCount != 1 {
		t.Fatalf("review_claimed events = %d, want 1", claimedEventCount)
	}

	// ISSUE-189 AC4, the rest of the documented claim step end-to-end:
	// finishing the auto-bound attempt as approved resolves the request and
	// completes the issue, with no separate binding call anywhere in this test.
	finishInput := finishInput(claim, domain.AttemptOutcomeCompleted)
	finishInput.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	finishResult, err := fixture.attempts.FinishAttempt(fixture.ctx, finishInput)
	if err != nil {
		t.Fatalf("finish approved on an auto-bound attempt: %v", err)
	}
	if finishResult.Issue.Status != domain.StatusDone {
		t.Fatalf("issue status after approval = %v, want done", finishResult.Issue.Status)
	}
	var resolvedStatus string
	var resolvedActiveAttemptID sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status, active_attempt_id FROM review_requests WHERE id = ?`, requestID).
			Scan(&resolvedStatus, &resolvedActiveAttemptID)
	}); err != nil {
		t.Fatal(err)
	}
	if resolvedStatus != string(domain.ReviewRequestStatusApproved) {
		t.Fatalf("request status after approval = %q, want approved", resolvedStatus)
	}
	if resolvedActiveAttemptID.Valid {
		t.Fatalf("request active_attempt_id after approval = %#v, want null", resolvedActiveAttemptID)
	}
}

// recordImplementationChange appends one ordinary issue event to issueID --
// the kind of event an implementation change produces -- so a review target
// frozen before the call becomes stale. Written directly because the point is
// the event row itself, not the tool that would normally emit it.
func recordImplementationChange(t *testing.T, fixture *attemptTestFixture, issueID string) {
	t.Helper()
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, 'issue_updated', NULL, NULL, '{}', ?)`, issueID, sqlite.FormatStorageTime(fixture.clock.Now()))
		return err
	}); err != nil {
		t.Fatalf("record implementation change: %v", err)
	}
}

// captureClientVisibleEventPosition reads latest_event_id the way every
// production caller does -- get_planning_graph (planning.go), search
// (search.go) and get_project (projects.go) all report this unfiltered
// MAX(id). Review tests must capture target_event_id through this and
// nothing else: a test that computes the position with some private,
// filtered query is testing a value no client can obtain (ISSUE-189 AC3).
func captureClientVisibleEventPosition(t *testing.T, fixture *attemptTestFixture) int64 {
	t.Helper()
	var latestEventID int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatal(err)
	}
	return latestEventID
}

// ISSUE-189 AC3 regression: a review request created from the event position
// clients actually see must be approvable. Before the fix, target_event_id
// was captured from an unfiltered MAX(id) but compared at approval against a
// filtered one, so whenever the newest event was an attempt_started -- which
// every claim_issue on any issue emits -- the request was stale from birth
// and went straight to superseded, unrecoverably.
func TestReviewApprovalAcceptsClientVisibleEventPosition(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-client-position")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "under review", domain.StatusReview)

	// Another agent claims an unrelated issue, so the newest event in the
	// project is an attempt_started -- the case that used to poison the
	// request the moment it was created.
	other := createAttemptIssue(t, fixture, "unrelated work", domain.StatusReady)
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: other.ID}); err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture),
		OccurredAt:    fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("approve with a client-visible target_event_id: %v", err)
	}

	var requestStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusApproved) {
		t.Fatalf("request status = %q, want approved", requestStatus)
	}
}

// ISSUE-189 AC3: staleness is scoped to the issue under review. A review
// target freezes one issue's work, so work recorded against some other issue
// says nothing about whether this review is still valid. Project-global
// scoping made every in-flight review stale as soon as any agent touched
// anything.
func TestReviewStalenessIgnoresOtherIssuesWork(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-scope-other-issue")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "under review", domain.StatusReview)
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture),
		OccurredAt:    fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	// Ordinary, unrelated project activity while the review is in flight:
	// a new issue is filed (issue_created, source='issue') and an unrelated
	// issue is edited. Neither touches the reviewed work.
	unrelated := createAttemptIssue(t, fixture, "filed during the review", domain.StatusReady)
	if _, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
		IssueID: unrelated.ID, ExpectedVersion: unrelated.Issue.Version,
		Changes: domain.IssuePatch{Description: domain.OptionalString{Set: true, Value: pointer("edited elsewhere")}},
	}); err != nil {
		t.Fatal(err)
	}

	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("approve after unrelated project activity: %v", err)
	}

	var requestStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusApproved) {
		t.Fatalf("request status = %q, want approved", requestStatus)
	}
}

// The other half of the scope contract: a change to the reviewed issue
// itself must still supersede the request. Without this, the issue-scoping
// above could be satisfied by never detecting staleness at all.
func TestReviewStalenessDetectsReviewedIssueChange(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-scope-same-issue")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "under review", domain.StatusReview)
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture),
		OccurredAt:    fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	// The reviewed work itself changes underneath the reviewer. Uses a
	// comment so the issue's own version stays put and the event-position
	// check -- not the issue-version check -- is what has to catch it.
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, payload, created_at)
			VALUES (?, 'comment_added', '{}', ?)`, issue.ID, sqlite.FormatStorageTime(fixture.clock.Now().Add(2*time.Minute)))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeReviewTargetStale}) {
		t.Fatalf("approve after the reviewed issue changed: error = %v, want STALE_REVIEW_TARGET", err)
	}

	var requestStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusSuperseded) {
		t.Fatalf("request status = %q, want superseded", requestStatus)
	}
}

// ISSUE-179 (flagged during the ISSUE-178 review): a reservation acquired or
// released against the issue under review must not count as "the reviewed
// work changed". This is not reachable through any wired MCP tool yet --
// nothing calls AcquireReservations until claim-time acquisition (ISSUE-180)
// -- but it becomes live the moment that wiring lands, and unguarded would
// make a reviewer's own reservation on the issue they are reviewing
// immediately and unconditionally supersede their own request.
func TestReviewStalenessIgnoresReservationEvents(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-scope-reservation-events")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "under review", domain.StatusReview)
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture),
		OccurredAt:    fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	// Acquire and then explicitly release a reservation against the reviewed
	// issue, owned by the review attempt itself -- exactly the sequence
	// claim-time acquisition will produce once wired.
	reservationRepository, err := sqlite.NewReservationRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := reservationRepository.AcquireReservations(fixture.ctx, ports.AcquireReservationsCommand{
		IssueID: issue.ID, AttemptID: claim.Attempt.ID,
		Resources: []ports.ReservationResourceInput{
			{ID: fixture.newID(t), Resource: domain.Resource{Kind: domain.ResourceKindFile, Path: "reviewed.go"}},
		},
		OccurredAt: fixture.clock.Now().Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reservationRepository.ReleaseReservation(fixture.ctx, ports.ReleaseReservationCommand{
		ID: reserved[0].ID, ExpectedVersion: reserved[0].Version, Reason: domain.ReservationReleaseReasonExplicit,
		OccurredAt: fixture.clock.Now().Add(3 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatalf("approve after reservation events on the reviewed issue: %v", err)
	}

	var requestStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusApproved) {
		t.Fatalf("request status = %q, want approved", requestStatus)
	}
}

// Test that claiming a review issue with no open request still works
// (review is optional, backward compat).
func TestClaimReviewIssueWithoutRequest(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-no-request")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "no request", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if claim.Attempt.Kind != domain.AttemptKindReview {
		t.Fatalf("claim kind = %v, want review", claim.Attempt.Kind)
	}
}

// ISSUE-189 AC2: finish_attempt with review_outcome=approved fails with
// REVIEW_REQUEST_REQUIRED when the attempt is unbound but an open/claimed
// request exists for the issue (simulating the race where a request was
// created after the attempt already claimed the issue).
func TestFinishAttemptApprovalRequiresRequestWhenUnbound(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-approval-requires-request")
	defer fixture.close()

	// Create and claim a review issue with no request yet
	issue := createAttemptIssue(t, fixture, "unbound approval", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	// Now create a request for the same issue (the race condition)
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}

	// Get the latest event ID to use as the review target
	var targetEventID int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&targetEventID)
	}); err != nil {
		t.Fatal(err)
	}

	_, err = reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t),
		TargetID:  fixture.newID(t),
		IssueID:   issue.ID, TargetIssueVersion: issue.Issue.Version, TargetEventID: targetEventID,
		OccurredAt: fixture.clock.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Try to finish with approval - should fail with REVIEW_REQUEST_REQUIRED
	finishInput := finishInput(claim, domain.AttemptOutcomeCompleted)
	finishInput.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	_, finishErr := fixture.attempts.FinishAttempt(fixture.ctx, finishInput)
	if !errors.Is(finishErr, &domain.Error{Code: domain.CodeReviewRequestRequired}) {
		t.Fatalf("finish error = %v, want REVIEW_REQUEST_REQUIRED", finishErr)
	}

	// Verify no state was mutated
	var issueStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if issueStatus != string(domain.StatusReview) {
		t.Fatalf("issue status after failed finish = %q, want review", issueStatus)
	}
	requireAttemptActive(t, fixture, claim)
}

// Test that changes_requested on an unbound review attempt still succeeds
// (backward compat - only approval requires a bound request).
func TestFinishAttemptChangesRequestedOnUnboundSucceeds(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-changes-unbound")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "unbound changes", domain.StatusReview)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}

	// Finish with changes_requested - should succeed even with no request
	finishInput := finishInput(claim, domain.AttemptOutcomeCompleted)
	finishInput.ReviewOutcome = reviewPointer(domain.ReviewOutcomeChangesRequested)
	result, err := fixture.attempts.FinishAttempt(fixture.ctx, finishInput)
	if err != nil {
		t.Fatalf("finish with changes_requested: %v", err)
	}
	if result.Issue.Status != domain.StatusReady {
		t.Fatalf("issue status after changes_requested = %v, want ready", result.Issue.Status)
	}
}

func TestFinishAttemptCorruptStoredResponses(t *testing.T) {
	tests := []struct {
		name        string
		response    string
		ignoreCheck bool
	}{
		{name: "invalid-json", response: "not-json", ignoreCheck: true},
		{name: "valid-invalid-shape", response: "{}"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAttemptTestFixture(t, "finish-corrupt-"+test.name)
			defer fixture.close()

			issue := createAttemptIssue(t, fixture, "finish corrupt "+test.name, domain.StatusReady)
			claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			if err != nil {
				t.Fatal(err)
			}
			key := "finish-corrupt-" + test.name
			input := finishInput(claim, domain.AttemptOutcomeCompleted)
			input.TargetIssueStatus = statusPointer(domain.StatusDone)
			input.IdempotencyKey = &key
			if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
				t.Fatal(err)
			}
			if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
				if test.ignoreCheck {
					if _, err := tx.ExecContext(ctx, `PRAGMA ignore_check_constraints = ON`); err != nil {
						return err
					}
					defer tx.ExecContext(ctx, `PRAGMA ignore_check_constraints = OFF`)
				}
				_, err := tx.ExecContext(ctx, `UPDATE idempotency_records SET response_json = ?
					WHERE operation = 'finish_attempt' AND idempotency_key = ?`, test.response, key)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			_, err = fixture.attempts.FinishAttempt(fixture.ctx, input)
			if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
				t.Fatalf("corrupt response error = %v", err)
			}
		})
	}
}

func TestFinishAttemptIdempotencyInsertFailureRollsBack(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-idempotency-rollback")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "finish idempotency rollback", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	key := "finish-idempotency-rollback-key"
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	input.IdempotencyKey = &key
	input.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeFile, URI: "rollback.txt"}}
	const triggerName = "test_fail_finish_idempotency_insert"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER `+triggerName+`
			BEFORE INSERT ON idempotency_records
			WHEN NEW.operation = 'finish_attempt'
			BEGIN
				SELECT RAISE(ABORT, 'forced finish idempotency insert failure');
			END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `DROP TRIGGER `+triggerName)
			return err
		}); err != nil {
			t.Errorf("drop test trigger: %v", err)
		}
	}()

	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err == nil {
		t.Fatal("finish succeeded despite idempotency insert failure")
	}

	var attemptStatus, issueStatus string
	var issueVersion int64
	var events, artifacts, records int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`,
			claim.Attempt.ID).Scan(&attemptStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status, version FROM issues WHERE id = ?`,
			issue.ID).Scan(&issueStatus, &issueVersion); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events
			WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&events); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`,
			claim.Attempt.ID).Scan(&artifacts); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records
			WHERE operation = 'finish_attempt' AND idempotency_key = ?`, key).Scan(&records)
	}); err != nil {
		t.Fatal(err)
	}
	if attemptStatus != string(domain.AttemptStatusActive) || issueStatus != string(domain.StatusReady) ||
		issueVersion != issue.Issue.Version || events != 0 || artifacts != 0 || records != 0 {
		t.Fatalf("idempotency rollback state = attempt %q issue %q version %d events %d artifacts %d records %d",
			attemptStatus, issueStatus, issueVersion, events, artifacts, records)
	}
}

func TestClaimIssueIdempotencyInsertFailureRollsBack(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-idempotency-rollback")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "claim idempotency rollback", domain.StatusReady)
	key := "claim-idempotency-rollback-key"
	const triggerName = "test_fail_claim_issue_idempotency_insert"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER `+triggerName+`
			BEFORE INSERT ON idempotency_records
			WHEN NEW.operation = 'claim_issue'
			BEGIN
				SELECT RAISE(ABORT, 'forced claim issue idempotency insert failure');
			END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `DROP TRIGGER `+triggerName)
			return err
		}); err != nil {
			t.Errorf("drop test trigger: %v", err)
		}
	}()

	_, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID, LeaseSeconds: intPointer(60), IdempotencyKey: &key})
	assertDomainCode(t, err, domain.CodeStorageConstraint)

	var attemptCount, eventCount, recordCount int
	var issueStatus string
	var issueVersion int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM work_attempts WHERE issue_id = ?`, issue.ID).Scan(&attemptCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ? AND event_type = 'attempt_started'`, issue.ID).Scan(&eventCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records WHERE operation = 'claim_issue' AND idempotency_key = ?`, key).Scan(&recordCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status, version FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus, &issueVersion); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if attemptCount != 0 || eventCount != 0 || recordCount != 0 || issueStatus != string(domain.StatusReady) || issueVersion != issue.Issue.Version {
		t.Fatalf("claim rollback state = attempts %d events %d records %d issue %q version %d",
			attemptCount, eventCount, recordCount, issueStatus, issueVersion)
	}
}

func TestAttemptClaimRenewExpiryAndTakeover(t *testing.T) {
	ctx := context.Background()
	source := clock.NewFakeClock(time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), "attempts.db")
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = db.Close(ctx) }()
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(source.Now()), sqlite.FormatStorageTime(source.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issues, _ := sqlite.NewIssueRepository(db)
	issueService, err := application.NewIssueService(issues, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	issue, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{Type: domain.TypeTask, Title: "claim me", Status: domain.StatusReady})
	if err != nil {
		t.Fatal(err)
	}
	repository, _ := sqlite.NewAttemptRepository(db)
	service, err := application.NewAttemptService(repository, source, generator)
	if err != nil {
		t.Fatal(err)
	}

	claim, err := service.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if claim.Attempt.Kind != domain.AttemptKindWork || claim.Attempt.ContextEventIDAtStart != 1 || claim.LeaseToken == "" {
		t.Fatalf("claim metadata = kind %q context event %d token present %t", claim.Attempt.Kind, claim.Attempt.ContextEventIDAtStart, claim.LeaseToken != "")
	}
	var storedHash []byte
	var starts, renewEvents int
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT lease_token_hash FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&storedHash); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE event_type = 'attempt_started'`).Scan(&starts); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE event_type = 'attempt_renewed'`).Scan(&renewEvents)
	}); err != nil {
		t.Fatal(err)
	}
	if len(storedHash) != 32 || string(storedHash) == claim.LeaseToken || starts != 1 || renewEvents != 0 {
		t.Fatalf("stored lease/event state = hash %x starts %d renew %d", storedHash, starts, renewEvents)
	}
	if err := db.Close(ctx); err != nil {
		t.Fatal(err)
	}
	db, err = sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	repository, err = sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	service, err = application.NewAttemptService(repository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.RenewAttempt(ctx, domain.RenewAttemptInput{AttemptID: claim.Attempt.ID, LeaseToken: "wrong"}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidLeaseToken}) {
		t.Fatalf("invalid token error = %v", err)
	}
	source.Advance(time.Second)
	renewed, err := service.RenewAttempt(ctx, domain.RenewAttemptInput{AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken})
	if err != nil || !renewed.LeaseExpiresAt.After(claim.Attempt.LeaseExpiresAt) {
		t.Fatalf("renew = %#v, %v", renewed, err)
	}
	source.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
	if _, err := service.RenewAttempt(ctx, domain.RenewAttemptInput{AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken}); !errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("boundary renewal error = %v", err)
	}
	takeover, err := service.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil || takeover.Attempt.ID == claim.Attempt.ID {
		t.Fatalf("takeover metadata = id changed %t, error %v", takeover.Attempt.ID != claim.Attempt.ID, err)
	}
	var expiredEvents int
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE event_type = 'attempt_expired'`).Scan(&expiredEvents)
	}); err != nil {
		t.Fatal(err)
	}
	if expiredEvents != 1 {
		t.Fatalf("expired events = %d, want 1", expiredEvents)
	}
}

func TestExpireAttemptsIsolatesCorruptReviewFromHealthyLease(t *testing.T) {
	fixture := newAttemptTestFixture(t, "expiry-isolates-corrupt-review")
	defer fixture.close()
	_, review, _, requestID := claimedReviewFixture(t, fixture, "corrupt review")
	issue := createAttemptIssue(t, fixture, "healthy work", domain.StatusReady)
	work, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{
		IssueID: issue.ID, Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "healthy.go"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_targets SET artifact_ids_json = '[null]' WHERE id = (SELECT target_id FROM review_requests WHERE id = ?)`, requestID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
	result, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) || result.ExpiredAttemptCount != 1 {
		t.Errorf("ExpireAttempts() = %+v, %v; want one expiry and STORAGE_CORRUPT", result, err)
	}
	var reviewStatus, workStatus, reservationStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT (SELECT status FROM work_attempts WHERE id = ?),
			(SELECT status FROM work_attempts WHERE id = ?), (SELECT status FROM resource_reservations WHERE attempt_id = ?)`,
			review.Attempt.ID, work.Attempt.ID, work.Attempt.ID).Scan(&reviewStatus, &workStatus, &reservationStatus)
	}); err != nil || reviewStatus != "active" || workStatus != "expired" || reservationStatus != "released" {
		t.Fatalf("review=%q work=%q reservation=%q error=%v", reviewStatus, workStatus, reservationStatus, err)
	}
	repeated, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) || repeated.ExpiredAttemptCount != 0 {
		t.Errorf("repeated ExpireAttempts() = %+v, %v; want zero expiries and STORAGE_CORRUPT", repeated, err)
	}
}

func setFutureReviewCursorWithoutCreationEvent(t *testing.T, fixture *attemptTestFixture, requestID string) {
	t.Helper()
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER issue_events_append_only_delete`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM issue_events WHERE event_type = 'review_requested' AND json_extract(payload, '$.request_id') = ?`, requestID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE TRIGGER issue_events_append_only_delete BEFORE DELETE ON issue_events
			BEGIN SELECT RAISE(ABORT, 'issue events are append-only'); END`); err != nil {
			return err
		}
		var future int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM issue_events`).Scan(&future); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE review_targets SET latest_event_id = ? WHERE id = (SELECT target_id FROM review_requests WHERE id = ?)`, future, requestID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE review_requests SET target_event_id = ? WHERE id = ?`, future, requestID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestClaimDoesNotBindFutureCursorAsItAppendsEvent(t *testing.T) {
	fixture := newAttemptTestFixture(t, "claim-future-review-cursor")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "future review", domain.StatusReview)
	reviews, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviews.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
		TargetIssueVersion: issue.Issue.Version, TargetEventID: captureClientVisibleEventPosition(t, fixture),
		Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	setFutureReviewCursorWithoutCreationEvent(t, fixture, created.Request.ID)
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID}); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&status)
	}); err != nil || status != "open" {
		t.Fatalf("request status = %q, error = %v; want unbound open request", status, err)
	}
	detail, err := reviews.GetReviewRequest(fixture.ctx, created.Request.ID)
	if err != nil || !detail.TargetStale {
		t.Fatalf("request stale=%t error=%v; want stale after unbound claim", detail.TargetStale, err)
	}
}

func TestExpirySweepUsesEntryHeadForFutureReviewCursor(t *testing.T) {
	fixture := newAttemptTestFixture(t, "sweep-future-review-cursor")
	defer fixture.close()
	issue := createAttemptIssue(t, fixture, "earlier work", domain.StatusReady)
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID}); err != nil {
		t.Fatal(err)
	}
	_, _, _, requestID := claimedReviewFixture(t, fixture, "later review")
	setFutureReviewCursorWithoutCreationEvent(t, fixture, requestID)
	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
	result, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if err != nil || result.ExpiredAttemptCount != 2 {
		t.Fatalf("ExpireAttempts() = %+v, %v; want two expiries", result, err)
	}
	var status string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, requestID).Scan(&status)
	}); err != nil || status != "superseded" {
		t.Fatalf("request status = %q, error = %v; want superseded", status, err)
	}
}

func TestUnboundReviewExpiryPreservesFutureTargetStaleness(t *testing.T) {
	for _, mode := range []string{"sweep", "replay"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newAttemptTestFixture(t, "unbound-expiry-"+mode)
			defer fixture.close()
			issue := createAttemptIssue(t, fixture, "unbound review", domain.StatusReview)
			key := "unbound-review-claim"
			input := domain.ClaimIssueInput{IssueID: issue.ID, IdempotencyKey: &key}
			if _, err := fixture.attempts.ClaimIssue(fixture.ctx, input); err != nil {
				t.Fatal(err)
			}
			reviews, err := sqlite.NewReviewRepository(fixture.db)
			if err != nil {
				t.Fatal(err)
			}
			created, err := reviews.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
				RequestID: fixture.newID(t), TargetID: fixture.newID(t), IssueID: issue.ID,
				TargetIssueVersion: issue.Issue.Version, TargetEventID: captureClientVisibleEventPosition(t, fixture),
				Purposes: []string{"implementation"}, OccurredAt: fixture.clock.Now(),
			})
			if err != nil {
				t.Fatal(err)
			}
			setFutureReviewCursorWithoutCreationEvent(t, fixture, created.Request.ID)
			fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
			if mode == "sweep" {
				if result, err := fixture.attempts.ExpireAttempts(fixture.ctx); err != nil || result.ExpiredAttemptCount != 1 {
					t.Fatalf("ExpireAttempts() = %+v, %v", result, err)
				}
			} else if _, err := fixture.attempts.ClaimIssue(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
				t.Fatalf("expired replay error = %v, want ATTEMPT_NOT_ACTIVE", err)
			}
			detail, err := reviews.GetReviewRequest(fixture.ctx, created.Request.ID)
			if err != nil || !detail.TargetStale {
				t.Fatalf("request stale=%t error=%v; want stale after %s", detail.TargetStale, err, mode)
			}
			claimable := true
			page, err := reviews.ListReviewRequests(fixture.ctx, ports.ListReviewRequestsQuery{Limit: 10, Claimable: &claimable})
			if err != nil || len(page.Items) != 0 {
				t.Fatalf("claimable reviews = %+v, error = %v", page.Items, err)
			}
		})
	}
}

func TestExpireAttemptsRollsBackSweepOnOtherStorageErrors(t *testing.T) {
	fixture := newAttemptTestFixture(t, "expiry-rolls-back-storage-error")
	defer fixture.close()
	for _, title := range []string{"first work", "second work"} {
		issue := createAttemptIssue(t, fixture, title, domain.StatusReady)
		if _, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER fail_second_expiry BEFORE UPDATE OF status ON work_attempts
			WHEN NEW.status = 'expired' AND (SELECT sequence_no FROM issues WHERE id = NEW.issue_id) = 2
			BEGIN SELECT RAISE(ABORT, 'injected expiry failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
	result, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if err == nil || result.ExpiredAttemptCount != 0 {
		t.Fatalf("ExpireAttempts() = %+v, %v; want zero expiries and a storage error", result, err)
	}
	var active int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM work_attempts WHERE status = 'active'`).Scan(&active)
	}); err != nil || active != 2 {
		t.Fatalf("active attempts = %d, error = %v; want 2", active, err)
	}
}

func TestExpireAttemptsCleansAllIssuesAtBoundaryAndPreservesState(t *testing.T) {
	fixture := newAttemptTestFixture(t, "cleanup")
	defer fixture.close()

	firstIssue := createAttemptIssue(t, fixture, "first cleanup issue", domain.StatusReady)
	secondIssue := createAttemptIssue(t, fixture, "second cleanup issue", domain.StatusReady)
	laterIssue := createAttemptIssue(t, fixture, "later cleanup issue", domain.StatusReady)
	resultIssue := createAttemptIssue(t, fixture, "result preservation issue", domain.StatusReady)

	first, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: firstIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	note, err := fixture.attempts.SaveAttemptNote(fixture.ctx, domain.SaveAttemptNoteInput{
		AttemptID: first.Attempt.ID, LeaseToken: first.LeaseToken,
		Kind: domain.AttemptNoteKindCheckpoint, Content: "durable checkpoint",
		Artifacts: []domain.ArtifactInput{{Type: domain.ArtifactTypeFile, URI: "checkpoint.txt"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: secondIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	resultClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: resultIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	finish := finishInput(resultClaim, domain.AttemptOutcomeFailed)
	finish.FailureReasonCode = failurePointer(domain.FailureReasonOther)
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, finish)
	if err != nil {
		t.Fatal(err)
	}
	fixture.clock.Advance(time.Second)
	later, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: laterIssue.ID})
	if err != nil {
		t.Fatal(err)
	}

	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds)*time.Second - time.Second)
	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ExpireAttempts(fixture.ctx, ports.ExpireAttemptsCommand{}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("zero cleanup timestamp error = %v", err)
	}
	cleaned, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cleaned.ExpiredAttemptCount != 2 {
		t.Fatalf("expired attempt count = %d, want 2", cleaned.ExpiredAttemptCount)
	}
	repeated, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if repeated.ExpiredAttemptCount != 0 {
		t.Fatalf("repeated cleanup count = %d, want 0", repeated.ExpiredAttemptCount)
	}

	var firstStatus, secondStatus, laterStatus, resultStatus string
	var laterExpiry, resultSummary string
	var issueStatus string
	var noteCount, artifactCount, resultEvents int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, first.Attempt.ID).Scan(&firstStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, second.Attempt.ID).Scan(&secondStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status, lease_expires_at FROM work_attempts WHERE id = ?`, later.Attempt.ID).Scan(&laterStatus, &laterExpiry); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status, result_summary FROM work_attempts WHERE id = ?`, resultClaim.Attempt.ID).Scan(&resultStatus, &resultSummary); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, firstIssue.ID).Scan(&issueStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM attempt_notes WHERE id = ?`, note.Note.ID).Scan(&noteCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, first.Attempt.ID).Scan(&artifactCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_failed'`, resultClaim.Attempt.ID).Scan(&resultEvents)
	}); err != nil {
		t.Fatal(err)
	}
	if finished.Attempt.Status != domain.AttemptStatusFailed ||
		firstStatus != string(domain.AttemptStatusExpired) || secondStatus != string(domain.AttemptStatusExpired) ||
		laterStatus != string(domain.AttemptStatusActive) || resultStatus != string(domain.AttemptStatusFailed) ||
		resultSummary != "summary" || issueStatus != string(domain.StatusReady) ||
		noteCount != 1 || artifactCount != 1 || resultEvents != 1 {
		t.Fatalf("cleanup state = first %q second %q later %q later expiry %q result %q/%q issue %q notes %d artifacts %d result events %d",
			firstStatus, secondStatus, laterStatus, laterExpiry, resultStatus, resultSummary, issueStatus,
			noteCount, artifactCount, resultEvents)
	}
	if countAttemptEvents(t, fixture, first.Attempt.ID, "attempt_expired") != 1 ||
		countAttemptEvents(t, fixture, second.Attempt.ID, "attempt_expired") != 1 {
		t.Fatal("cleanup did not write exactly one expiry event per attempt")
	}

	takeover, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: firstIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if takeover.Attempt.ID == first.Attempt.ID {
		t.Fatal("cleanup did not release the active-attempt claim")
	}
}

// TestAttemptRepositoryListActiveAttemptsReturnsOnlyUnexpiredOrderedByLease
// covers the board's active-attempts projection (application.AttemptService
// -> AttemptRepository.ListActiveAttempts), never directly exercised by a
// repository-level test before (board_service_test.go only exercises it
// through a stub repository).
func TestAttemptRepositoryListActiveAttemptsReturnsOnlyUnexpiredOrderedByLease(t *testing.T) {
	fixture := newAttemptTestFixture(t, "list-active-attempts")
	defer fixture.close()

	soonToExpireIssue := createAttemptIssue(t, fixture, "expires soonest", domain.StatusReady)
	soonToExpire, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: soonToExpireIssue.ID, LeaseSeconds: intPointer(60)})
	if err != nil {
		t.Fatal(err)
	}
	laterExpiryIssue := createAttemptIssue(t, fixture, "expires later", domain.StatusReady)
	laterExpiry, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: laterExpiryIssue.ID, LeaseSeconds: intPointer(300)})
	if err != nil {
		t.Fatal(err)
	}
	completedIssue := createAttemptIssue(t, fixture, "already completed", domain.StatusReady)
	completedClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: completedIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	completedFinish := finishInput(completedClaim, domain.AttemptOutcomeCompleted)
	completedFinish.TargetIssueStatus = statusPointer(domain.StatusDone)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, completedFinish); err != nil {
		t.Fatal(err)
	}
	expiredIssue := createAttemptIssue(t, fixture, "lease expired but not yet swept", domain.StatusReady)
	expiredClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: expiredIssue.ID, LeaseSeconds: intPointer(60)})
	if err != nil {
		t.Fatal(err)
	}
	fixture.clock.Advance(90 * time.Second)

	results, err := fixture.attempts.ListActiveAttempts(fixture.ctx, 0)
	if err != nil {
		t.Fatalf("ListActiveAttempts() error = %v", err)
	}
	if len(results.Items) != 1 {
		t.Fatalf("results = %#v, want exactly the one attempt still within its lease (laterExpiry)", results)
	}
	if results.Items[0].AttemptID != laterExpiry.Attempt.ID {
		t.Fatalf("result attempt id = %q, want %q", results.Items[0].AttemptID, laterExpiry.Attempt.ID)
	}
	if results.Items[0].IssueID != laterExpiryIssue.ID || results.Items[0].IssueDisplayID != laterExpiryIssue.DisplayID {
		t.Fatalf("result issue linkage = %#v, want issue %s (%s)", results.Items[0], laterExpiryIssue.ID, laterExpiryIssue.DisplayID)
	}
	if results.Items[0].Kind != domain.AttemptKindWork {
		t.Fatalf("result kind = %q, want work", results.Items[0].Kind)
	}
	_ = soonToExpire
	_ = expiredClaim

	// Claim a second still-active attempt with a longer lease than
	// laterExpiry's remaining time, to prove ordering is by lease_expires_at
	// ascending (soonest-to-expire first), not claim or issue order.
	soonestIssue := createAttemptIssue(t, fixture, "claimed after, expires soonest of the two", domain.StatusReady)
	soonest, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: soonestIssue.ID, LeaseSeconds: intPointer(90)})
	if err != nil {
		t.Fatal(err)
	}
	results, err = fixture.attempts.ListActiveAttempts(fixture.ctx, 0)
	if err != nil {
		t.Fatalf("ListActiveAttempts() error = %v", err)
	}
	if len(results.Items) != 2 || results.Items[0].AttemptID != soonest.Attempt.ID || results.Items[1].AttemptID != laterExpiry.Attempt.ID {
		t.Fatalf("results = %#v, want [soonest, laterExpiry] ordered by lease_expires_at ascending", results)
	}

	limited, err := fixture.attempts.ListActiveAttempts(fixture.ctx, 1)
	if err != nil {
		t.Fatalf("ListActiveAttempts(limit=1) error = %v", err)
	}
	if len(limited.Items) != 1 || limited.Items[0].AttemptID != soonest.Attempt.ID {
		t.Fatalf("limited results = %#v, want just the soonest-to-expire attempt", limited)
	}
}

// TestAttemptRepositoryListActiveAttemptsReportsHasMoreAtTheLimit verifies
// that HasMore is set correctly at the repository level when the query
// encounters more results than the limit.
func TestAttemptRepositoryListActiveAttemptsReportsHasMoreAtTheLimit(t *testing.T) {
	tests := []struct {
		name          string
		claimCount    int
		limit         int
		wantItemCount int
		wantHasMore   bool
	}{
		{
			name:          "exactly at limit, no more",
			claimCount:    3,
			limit:         3,
			wantItemCount: 3,
			wantHasMore:   false,
		},
		{
			name:          "one more than limit",
			claimCount:    4,
			limit:         3,
			wantItemCount: 3,
			wantHasMore:   true,
		},
		{
			name:          "limit zero uses default",
			claimCount:    2,
			limit:         0,
			wantItemCount: 2,
			wantHasMore:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a new fixture for each test case to avoid contamination
			fixture := newAttemptTestFixture(t, "list-active-attempts-hasmore-"+tt.name)
			defer fixture.close()

			// Create and claim the requested number of issues
			for i := 0; i < tt.claimCount; i++ {
				issue := createAttemptIssue(t, fixture, fmt.Sprintf("issue %d", i), domain.StatusReady)
				_, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
				if err != nil {
					t.Fatalf("claim issue %d: %v", i, err)
				}
			}

			// Query with the specified limit
			results, err := fixture.attempts.ListActiveAttempts(fixture.ctx, tt.limit)
			if err != nil {
				t.Fatalf("ListActiveAttempts() error = %v", err)
			}

			if len(results.Items) != tt.wantItemCount {
				t.Fatalf("len(Items) = %d, want %d", len(results.Items), tt.wantItemCount)
			}
			if results.HasMore != tt.wantHasMore {
				t.Fatalf("HasMore = %v, want %v", results.HasMore, tt.wantHasMore)
			}
		})
	}
}

// TestExpireAttemptsSweepsFractionalBoundariesAgainstWholeSecondLeases is a
// regression test for ISSUE-192: SQLite compares the lease_expires_at TEXT
// column with memcmp, so ExpireAttempts' `lease_expires_at <= ?` predicate
// must agree with chronological order even when one side of the comparison
// is a whole-second value (no fractional digits pre-fix) and the other
// carries a fraction. It claims one attempt whose lease lands on a whole
// second, then sweeps 500ms past that boundary (whole-second stored value vs
// a fractional "now"), and a second attempt whose lease itself carries a
// .500s fraction, sweeping 550ms past that (two different fractional
// widths). Both must be swept in one pass; before the fixed-width storage
// format this predicate silently failed to match past-due whole-second
// leases against a fractional "now".
func TestExpireAttemptsSweepsFractionalBoundariesAgainstWholeSecondLeases(t *testing.T) {
	fixture := newAttemptTestFixture(t, "expire-fractional-boundary")
	defer fixture.close()

	wholeSecondIssue := createAttemptIssue(t, fixture, "whole-second lease", domain.StatusReady)
	wholeSecondClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: wholeSecondIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if wholeSecondClaim.Attempt.LeaseExpiresAt.Nanosecond() != 0 {
		t.Fatalf("precondition: first lease expiry has a fraction: %s", wholeSecondClaim.Attempt.LeaseExpiresAt)
	}

	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds)*time.Second + 500*time.Millisecond)

	fractionalIssue := createAttemptIssue(t, fixture, "fractional lease", domain.StatusReady)
	fractionalClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: fractionalIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if fractionalClaim.Attempt.LeaseExpiresAt.Nanosecond() != 500_000_000 {
		t.Fatalf("precondition: second lease expiry lacks a .500s fraction: %s", fractionalClaim.Attempt.LeaseExpiresAt)
	}

	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds)*time.Second + 50*time.Millisecond)

	result, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExpiredAttemptCount != 2 {
		t.Fatalf("expired attempt count = %d, want 2 (fractional-boundary lease expiry must not be silently skipped)", result.ExpiredAttemptCount)
	}

	var wholeSecondStatus, fractionalStatus string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, wholeSecondClaim.Attempt.ID).Scan(&wholeSecondStatus); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, fractionalClaim.Attempt.ID).Scan(&fractionalStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if wholeSecondStatus != string(domain.AttemptStatusExpired) || fractionalStatus != string(domain.AttemptStatusExpired) {
		t.Fatalf("attempt statuses = whole-second %q, fractional %q, want both expired", wholeSecondStatus, fractionalStatus)
	}
}

// TestRenewAndFinishAttemptDetectExpiryAtFractionalBoundary is a regression
// test for ISSUE-192 AC4's "Renew/Finish lease-expired paths" case.
// authenticateActiveAttempt's own expiry check is a Go-native time.Time
// comparison (immune to the SQL memcmp bug), but it hands off to
// expireAttempt to persist the expired status via a SQL UPDATE guarded by
// `lease_expires_at <= ?` -- before the fixed-width format, that guard could
// disagree with the Go-side check for a whole-second lease compared against
// a fractional "now", and callers assert (CodeStorageCorrupt) rather than
// silently misreport. This claims an attempt with a whole-second lease,
// advances 500ms past expiry, and confirms Renew and Finish both cleanly
// report CodeLeaseExpired -- not CodeStorageCorrupt, and not success.
func TestRenewAndFinishAttemptDetectExpiryAtFractionalBoundary(t *testing.T) {
	fixture := newAttemptTestFixture(t, "renew-finish-fractional-boundary")
	defer fixture.close()

	renewIssue := createAttemptIssue(t, fixture, "renew past fractional boundary", domain.StatusReady)
	renewClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: renewIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds)*time.Second + 500*time.Millisecond)
	if _, err := fixture.attempts.RenewAttempt(fixture.ctx, domain.RenewAttemptInput{
		AttemptID: renewClaim.Attempt.ID, LeaseToken: renewClaim.LeaseToken,
	}); !errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("renew at fractional boundary error = %v, want %s", err, domain.CodeLeaseExpired)
	}

	finishIssue := createAttemptIssue(t, fixture, "finish past fractional boundary", domain.StatusReady)
	finishClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: finishIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds)*time.Second + 500*time.Millisecond)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, finishInput(finishClaim, domain.AttemptOutcomeCompleted)); !errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("finish at fractional boundary error = %v, want %s", err, domain.CodeLeaseExpired)
	}
}

func TestAttemptSessionAttributionAndExpiryFallback(t *testing.T) {
	fixture := newAttemptTestFixture(t, "session-attribution")
	defer fixture.close()
	sessionA := "01BX5ZZKBKACTAV9WEVGEMMVRZ"
	sessionB := "01BX5ZZKBKACTAV9WEVGEMMVS0"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		timestamp := sqlite.FormatStorageTime(fixture.clock.Now())
		for _, id := range []string{sessionA, sessionB} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_sessions(id, client_name, started_at, last_seen_at) VALUES (?, 'test', ?, ?)`, id, timestamp, timestamp); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	issue := createAttemptIssue(t, fixture, "session attribution", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID, SessionID: stringPointer(sessionA)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = fixture.attempts.SaveAttemptNote(fixture.ctx, domain.SaveAttemptNoteInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, SessionID: stringPointer(sessionB),
		Kind: domain.AttemptNoteKindCheckpoint, Content: "handoff",
	})
	if err != nil {
		t.Fatal(err)
	}
	finish := finishInput(claim, domain.AttemptOutcomeCompleted)
	finish.SessionID = stringPointer(sessionB)
	finish.TargetIssueStatus = statusPointer(domain.StatusDone)
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, finish)
	if err != nil || finished.Attempt.SessionID == nil || *finished.Attempt.SessionID != sessionA {
		t.Fatalf("continuation result = %#v, %v", finished.Attempt, err)
	}
	var events []struct {
		Type    string
		Session sql.NullString
	}
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		rows, err := query.QueryContext(ctx, `SELECT event_type, session_id FROM issue_events WHERE attempt_id = ? ORDER BY id`, claim.Attempt.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var event struct {
				Type    string
				Session sql.NullString
			}
			if err := rows.Scan(&event.Type, &event.Session); err != nil {
				return err
			}
			events = append(events, event)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Type != "attempt_started" || !events[0].Session.Valid || events[0].Session.String != sessionA ||
		events[1].Type != "checkpoint_saved" || !events[1].Session.Valid || events[1].Session.String != sessionB ||
		events[2].Type != "attempt_completed" || !events[2].Session.Valid || events[2].Session.String != sessionB {
		t.Fatalf("attempt events = %#v", events)
	}
	unknownIssue := createAttemptIssue(t, fixture, "unknown session", domain.StatusReady)
	unknown := "01BX5ZZKBKACTAV9WEVGEMMVS1"
	if _, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: unknownIssue.ID, SessionID: &unknown}); err == nil {
		t.Fatal("unknown session claim succeeded")
	}
	var attempts, starts int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM work_attempts WHERE issue_id = ?`, unknownIssue.ID).Scan(&attempts); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ? AND event_type = 'attempt_started'`, unknownIssue.ID).Scan(&starts)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 || starts != 0 {
		t.Fatalf("unknown session rollback = attempts %d starts %d", attempts, starts)
	}
	expiryIssue := createAttemptIssue(t, fixture, "expiry attribution", domain.StatusReady)
	expiryClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: expiryIssue.ID, SessionID: stringPointer(sessionA)})
	if err != nil {
		t.Fatal(err)
	}
	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
	_, err = fixture.attempts.SaveAttemptNote(fixture.ctx, domain.SaveAttemptNoteInput{
		AttemptID: expiryClaim.Attempt.ID, LeaseToken: expiryClaim.LeaseToken, SessionID: stringPointer(sessionB),
		Kind: domain.AttemptNoteKindCheckpoint, Content: "too late",
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("expired note error = %v", err)
	}
	var expirySession sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT session_id FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_expired'`, expiryClaim.Attempt.ID).Scan(&expirySession)
	}); err != nil {
		t.Fatal(err)
	}
	if expirySession.Valid {
		t.Fatalf("expiry session = %#v, want NULL", expirySession)
	}
}

func TestSaveAttemptNoteAuthorizesPersistsEventsAndExpiresAtBoundary(t *testing.T) {
	ctx := context.Background()
	source := clock.NewFakeClock(time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), "notes.db")
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(source.Now()), sqlite.FormatStorageTime(source.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issues, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	issueService, err := application.NewIssueService(issues, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	issue, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{Type: domain.TypeTask, Title: "note me", Status: domain.StatusReady})
	if err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewAttemptService(repository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := service.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
		AttemptID: "01ARZ3NDEKTSV4RRFFQ69G5FAY", LeaseToken: claim.LeaseToken, Kind: domain.AttemptNoteKindProgress, Content: "missing",
	}); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotFound}) {
		t.Fatalf("missing attempt error = %v", err)
	}

	kinds := []domain.AttemptNoteKind{
		domain.AttemptNoteKindProgress,
		domain.AttemptNoteKindFinding,
		domain.AttemptNoteKindWarning,
		domain.AttemptNoteKindCheckpoint,
	}
	var checkpoint domain.AttemptNote
	for _, kind := range kinds {
		content := "note " + string(kind)
		if kind == domain.AttemptNoteKindCheckpoint {
			content = "durable state"
		}
		result, err := service.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
			AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Kind: kind, Content: content,
			NextSteps: []string{"next " + string(kind)}, Important: kind == domain.AttemptNoteKindCheckpoint,
		})
		if err != nil || result.Note.ID == "" || result.Note.CreatedAt != source.Now() || result.Note.Kind != kind {
			t.Fatalf("save %q = %#v, %v", kind, result, err)
		}
		if kind == domain.AttemptNoteKindCheckpoint {
			checkpoint = result.Note
		}
	}
	if _, err := service.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
		AttemptID: claim.Attempt.ID, LeaseToken: "wrong", Kind: domain.AttemptNoteKindProgress, Content: "not saved",
	}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidLeaseToken}) {
		t.Fatalf("invalid token error = %v", err)
	}

	if err := db.Close(ctx); err != nil {
		t.Fatal(err)
	}
	db, err = sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	repository, err = sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	service, err = application.NewAttemptService(repository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	var noteCount, ordinaryEvents, checkpointEvents int
	var content, nextSteps, payload string
	var important int
	var createdAtText string
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM attempt_notes`).Scan(&noteCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT content, next_steps_json, important, created_at
				FROM attempt_notes WHERE id = ?`, checkpoint.ID).Scan(&content, &nextSteps, &important, &createdAtText); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE event_type = 'attempt_note_saved'`).Scan(&ordinaryEvents); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE event_type = 'checkpoint_saved'`).Scan(&checkpointEvents); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT payload FROM issue_events WHERE event_type = 'checkpoint_saved'`).Scan(&payload)
	}); err != nil {
		t.Fatal(err)
	}
	createdAt, err := time.Parse(time.RFC3339Nano, createdAtText)
	if err != nil {
		t.Fatal(err)
	}
	if noteCount != 4 || content != "durable state" || nextSteps != `["next checkpoint"]` || important != 1 ||
		!createdAt.Equal(source.Now()) || ordinaryEvents != 3 || checkpointEvents != 1 ||
		strings.Contains(payload, "durable state") || strings.Contains(payload, "next checkpoint") ||
		strings.Contains(payload, claim.LeaseToken) {
		t.Fatalf("persisted notes/events = notes %d content %q next %q important %d time %s ordinary %d checkpoint %d payload %q",
			noteCount, content, nextSteps, important, createdAt, ordinaryEvents, checkpointEvents, payload)
	}

	source.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
	if _, err := service.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Kind: domain.AttemptNoteKindCheckpoint, Content: "expired",
	}); !errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("boundary save error = %v", err)
	}
	if _, err := service.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Kind: domain.AttemptNoteKindProgress, Content: "inactive",
	}); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("post-expiry save error = %v", err)
	}
	var expiredEvents int
	var status string
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM attempt_notes`).Scan(&noteCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE event_type = 'attempt_expired'`).Scan(&expiredEvents); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&status)
	}); err != nil {
		t.Fatal(err)
	}
	if noteCount != 4 || expiredEvents != 1 || status != string(domain.AttemptStatusExpired) {
		t.Fatalf("boundary state = notes %d expiry events %d status %q", noteCount, expiredEvents, status)
	}
}

func TestSaveAttemptNoteIdempotencyReplayAndConflict(t *testing.T) {
	ctx := context.Background()
	source := clock.NewFakeClock(time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC))
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "note-idempotency.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(source.Now()), sqlite.FormatStorageTime(source.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issues, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	issueService, err := application.NewIssueService(issues, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	issue, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{Type: domain.TypeTask, Title: "note retry", Status: domain.StatusReady})
	if err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewAttemptService(repository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := service.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	key := "note-retry"
	input := domain.SaveAttemptNoteInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Kind: domain.AttemptNoteKindProgress,
		Content: "retried note", IdempotencyKey: &key,
	}
	first, err := service.SaveAttemptNote(ctx, input)
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	if first.Note.ID == "" || first.Note.Content != "retried note" {
		t.Fatalf("first save result = %#v", first)
	}
	second, err := service.SaveAttemptNote(ctx, input)
	if err != nil {
		t.Fatalf("replay save: %v", err)
	}
	if second.Note.ID != first.Note.ID {
		t.Fatalf("replay mismatch: %#v != %#v", first, second)
	}
	changed := input
	changed.Content = "different content"
	if _, err := service.SaveAttemptNote(ctx, changed); !errors.Is(err, &domain.Error{Code: domain.CodeIdempotencyConflict}) {
		t.Fatalf("conflict = %v", err)
	}
	var noteCount, records int64
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, "SELECT count(*) FROM attempt_notes").Scan(&noteCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, "SELECT count(*) FROM idempotency_records WHERE operation = 'save_attempt_note' AND idempotency_key = ?", key).Scan(&records)
	}); err != nil {
		t.Fatal(err)
	}
	if noteCount != 1 || records != 1 {
		t.Fatalf("durable state = notes %d records %d", noteCount, records)
	}
}

func TestSaveAttemptNotePersistsArtifactsAtomicallyAndSafely(t *testing.T) {
	ctx := context.Background()
	source := clock.NewFakeClock(time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC))
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "artifacts.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAS", sqlite.FormatStorageTime(source.Now()), sqlite.FormatStorageTime(source.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issues, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	issueService, err := application.NewIssueService(issues, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	issue, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{Type: domain.TypeTask, Title: "artifact note", Status: domain.StatusReady})
	if err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	service, err := application.NewAttemptService(repository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := service.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.SaveAttemptNote(ctx, domain.SaveAttemptNoteInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken, Kind: domain.AttemptNoteKindCheckpoint,
		Content: "private note body", Artifacts: []domain.ArtifactInput{
			{Type: domain.ArtifactTypeFile, URI: "internal/application/attempt_service.go", Title: stringPointer("service"), Metadata: json.RawMessage(`{"language":"go"}`)},
			{Type: domain.ArtifactTypeURL, URI: "https://example.invalid/build/42"},
		},
	})
	if err != nil || len(result.Artifacts) != 2 {
		t.Fatalf("save result = %#v, %v", result, err)
	}
	for index, artifact := range result.Artifacts {
		if artifact.ID == "" || artifact.IssueID != issue.ID || artifact.AttemptID == nil ||
			*artifact.AttemptID != claim.Attempt.ID || !artifact.CreatedAt.Equal(source.Now()) {
			t.Fatalf("artifact %d = %#v", index, artifact)
		}
	}
	var noteCount, artifactCount int
	var payload string
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM attempt_notes`).Scan(&noteCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT payload FROM issue_events WHERE event_type = 'checkpoint_saved' ORDER BY id DESC LIMIT 1`).Scan(&payload)
	}); err != nil {
		t.Fatal(err)
	}
	if noteCount != 1 || artifactCount != 2 || strings.Contains(payload, "internal/application/attempt_service.go") ||
		strings.Contains(payload, "service") || strings.Contains(payload, "language") ||
		strings.Contains(payload, "private note body") || strings.Contains(payload, claim.LeaseToken) {
		t.Fatalf("atomic or unsafe state = notes %d artifacts %d payload %q", noteCount, artifactCount, payload)
	}

	hash := sha256.Sum256([]byte(claim.LeaseToken))
	duplicate := ports.SaveAttemptNoteCommand{
		NoteID: "01ARZ3NDEKTSV4RRFFQ69G5FAW", AttemptID: claim.Attempt.ID, TokenHash: hash[:],
		Kind: domain.AttemptNoteKindProgress, Content: "rollback", OccurredAt: source.Now(),
		Artifacts: []domain.Artifact{{
			ID: result.Artifacts[0].ID, Type: domain.ArtifactTypeOther, URI: "duplicate", CreatedAt: source.Now(),
		}},
	}
	if _, err := repository.SaveAttemptNote(ctx, duplicate); !errors.Is(err, &domain.Error{Code: domain.CodeStorageConstraint}) {
		t.Fatalf("duplicate artifact error = %v", err)
	}
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM attempt_notes`).Scan(&noteCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount)
	}); err != nil {
		t.Fatal(err)
	}
	if noteCount != 1 || artifactCount != 2 {
		t.Fatalf("rollback state = notes %d artifacts %d", noteCount, artifactCount)
	}
}

func TestAttemptSimultaneousClaimsHaveOneWinner(t *testing.T) {
	ctx := context.Background()
	source := clock.NewFakeClock(time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC))
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "concurrent.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", sqlite.FormatStorageTime(source.Now()), sqlite.FormatStorageTime(source.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	generator, _ := ids.NewGenerator(source, rand.Reader)
	issues, _ := sqlite.NewIssueRepository(db)
	issueService, _ := application.NewIssueService(issues, source, generator)
	issue, err := issueService.CreateIssue(ctx, domain.CreateIssueInput{Type: domain.TypeBug, Title: "race", Status: domain.StatusReview})
	if err != nil {
		t.Fatal(err)
	}
	repository, _ := sqlite.NewAttemptRepository(db)
	service, _ := application.NewAttemptService(repository, source, generator)
	results := make(chan error, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			claim, err := service.ClaimIssue(ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			if err == nil && claim.Attempt.Kind != domain.AttemptKindReview {
				err = errors.New("wrong attempt kind")
			}
			results <- err
		}()
	}
	group.Wait()
	close(results)
	var succeeded, activeExists int
	for err := range results {
		if err == nil {
			succeeded++
		} else if errors.Is(err, &domain.Error{Code: domain.CodeActiveAttemptExists}) {
			activeExists++
		} else {
			t.Fatalf("claim error = %v", err)
		}
	}
	if succeeded != 1 || activeExists != 1 {
		t.Fatalf("successes %d active errors %d", succeeded, activeExists)
	}
}

type attemptTestFixture struct {
	ctx       context.Context
	clock     *clock.FakeClock
	path      string
	db        *sqlite.DB
	issues    *application.IssueService
	attempts  *application.AttemptService
	relations *application.RelationService
	generator *ids.Generator
}

func newAttemptTestFixture(t *testing.T, name string) *attemptTestFixture {
	return newAttemptTestFixtureWithOptions(t, name, sqlite.Options{})
}

func newAttemptTestFixtureWithOptions(t *testing.T, name string, options sqlite.Options) *attemptTestFixture {
	t.Helper()
	ctx := context.Background()
	source := clock.NewFakeClock(time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), name+".db")
	db, err := sqlite.Open(ctx, path, options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Migrate(ctx, db, source); err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)`,
			sqliteTestProjectID, sqlite.FormatStorageTime(source.Now()), sqlite.FormatStorageTime(source.Now()))
		return err
	}); err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	issueRepository, err := sqlite.NewIssueRepository(db)
	if err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	attemptRepository, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	relationRepository, err := sqlite.NewRelationRepository(db)
	if err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	issues, err := application.NewIssueService(issueRepository, source, generator)
	if err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	attempts, err := application.NewAttemptService(attemptRepository, source, generator)
	if err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	relations, err := application.NewRelationService(relationRepository, source, generator)
	if err != nil {
		_ = db.Close(ctx)
		t.Fatal(err)
	}
	return &attemptTestFixture{ctx: ctx, clock: source, path: path, db: db, issues: issues, attempts: attempts, relations: relations, generator: generator}
}

func (fixture *attemptTestFixture) close() {
	_ = fixture.db.Close(fixture.ctx)
}

func (fixture *attemptTestFixture) newID(t *testing.T) string {
	t.Helper()
	id, err := fixture.generator.New()
	if err != nil {
		t.Fatalf("generator.New(): %v", err)
	}
	return id
}

func reopenAttemptTestFixture(t *testing.T, fixture *attemptTestFixture) {
	t.Helper()
	if err := fixture.db.Close(fixture.ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(fixture.ctx, fixture.path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Migrate(fixture.ctx, db, fixture.clock); err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(fixture.clock, rand.Reader)
	if err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	issueRepository, err := sqlite.NewIssueRepository(db)
	if err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	attemptRepository, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	relationRepository, err := sqlite.NewRelationRepository(db)
	if err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	issues, err := application.NewIssueService(issueRepository, fixture.clock, generator)
	if err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	attempts, err := application.NewAttemptService(attemptRepository, fixture.clock, generator)
	if err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	relations, err := application.NewRelationService(relationRepository, fixture.clock, generator)
	if err != nil {
		_ = db.Close(fixture.ctx)
		t.Fatal(err)
	}
	fixture.db = db
	fixture.issues = issues
	fixture.attempts = attempts
	fixture.relations = relations
}

func createAttemptIssue(t *testing.T, fixture *attemptTestFixture, title string, status domain.Status) application.CreateIssueResult {
	t.Helper()
	issue, err := fixture.issues.CreateIssue(fixture.ctx, domain.CreateIssueInput{
		Type: domain.TypeTask, Title: title, Status: status,
	})
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

func finishInput(claim application.ClaimIssueResult, outcome domain.AttemptOutcome) domain.FinishAttemptInput {
	return domain.FinishAttemptInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
		Outcome: outcome, ResultSummary: "summary",
	}
}

func statusPointer(value domain.Status) *domain.Status { return &value }

func intPointer(value int) *int { return &value }

func reviewPointer(value domain.ReviewOutcome) *domain.ReviewOutcome { return &value }

func failurePointer(value domain.FailureReasonCode) *domain.FailureReasonCode { return &value }

func interruptionPointer(value domain.InterruptionReasonCode) *domain.InterruptionReasonCode {
	return &value
}

func countAttemptEvents(t *testing.T, fixture *attemptTestFixture, attemptID, eventType string) int {
	t.Helper()
	var count int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events
			WHERE attempt_id = ? AND event_type = ?`, attemptID, eventType).Scan(&count)
	}); err != nil {
		t.Fatal(err)
	}
	return count
}

func requireAttemptActive(t *testing.T, fixture *attemptTestFixture, claim application.ClaimIssueResult) {
	t.Helper()
	if _, err := fixture.attempts.RenewAttempt(fixture.ctx, domain.RenewAttemptInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
	}); err != nil {
		t.Fatalf("attempt is not active: %v", err)
	}
}

func requireAttemptInactive(t *testing.T, fixture *attemptTestFixture, claim application.ClaimIssueResult) {
	t.Helper()
	if _, err := fixture.attempts.RenewAttempt(fixture.ctx, domain.RenewAttemptInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
	}); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("attempt renewal after finish = %v", err)
	}
}

func TestFinishAttemptCompletedWorkPersistsAtomicOutcomeAndSafeEvent(t *testing.T) {
	fixture := newAttemptTestFixture(t, "complete")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "complete work", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, domain.FinishAttemptInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
		Outcome: domain.AttemptOutcomeCompleted, TargetIssueStatus: statusPointer(domain.StatusDone),
		ResultSummary: "implemented", NextSteps: []string{"follow up"},
		Verification: []string{"go test ./..."},
		Artifacts: []domain.ArtifactInput{
			{Type: domain.ArtifactTypeFile, URI: "build/result.txt", Title: stringPointer("result"), Metadata: json.RawMessage(`{"kind":"result"}`)},
			{Type: domain.ArtifactTypeURL, URI: "https://example.invalid/build/42"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if finished.Attempt.Status != domain.AttemptStatusCompleted ||
		finished.Attempt.FinishedAt == nil || !finished.Attempt.FinishedAt.Equal(fixture.clock.Now()) ||
		finished.Attempt.ResultSummary == nil || *finished.Attempt.ResultSummary != "implemented" ||
		!equalStrings(finished.Attempt.NextSteps, []string{"follow up"}) ||
		!equalStrings(finished.Attempt.Verification, []string{"go test ./..."}) || len(finished.Artifacts) != 2 ||
		finished.Artifacts[0].IssueID != issue.ID || finished.Artifacts[0].AttemptID == nil ||
		*finished.Artifacts[0].AttemptID != claim.Attempt.ID ||
		finished.Artifacts[0].Title == nil || *finished.Artifacts[0].Title != "result" ||
		string(finished.Artifacts[0].Metadata) != `{"kind":"result"}` ||
		!finished.Artifacts[0].CreatedAt.Equal(fixture.clock.Now()) {
		t.Fatalf("finished attempt = %#v", finished.Attempt)
	}
	if finished.Issue.Status != domain.StatusDone || finished.Issue.Version != claim.Issue.Version+1 ||
		finished.Issue.ClosedAt == nil || !finished.Issue.ClosedAt.Equal(fixture.clock.Now()) {
		t.Fatalf("finished issue = %#v", finished.Issue)
	}
	var status, resultSummary, nextJSON, verificationJSON string
	var finishedAt, failureCode, interruptionCode sql.NullString
	var eventPayload string
	var artifactCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status, finished_at, result_summary, next_steps_json,
			verification_json, failure_reason_code, interruption_reason_code
			FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&status, &finishedAt, &resultSummary,
			&nextJSON, &verificationJSON, &failureCode, &interruptionCode); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT payload FROM issue_events
			WHERE attempt_id = ? AND event_type = 'attempt_completed' ORDER BY id`, claim.Attempt.ID).Scan(&eventPayload); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount)
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.AttemptStatusCompleted) || artifactCount != 2 || !finishedAt.Valid || !finishedAtTimeIs(finishedAt.String, fixture.clock.Now()) ||
		resultSummary != "implemented" || nextJSON != `["follow up"]` ||
		verificationJSON != `["go test ./..."]` || failureCode.Valid || interruptionCode.Valid {
		t.Fatalf("stored completion = status %q finished %q summary %q next %q verification %q failure %#v interruption %#v",
			status, finishedAt.String, resultSummary, nextJSON, verificationJSON, failureCode, interruptionCode)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(eventPayload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["attempt_id"] != claim.Attempt.ID || payload["outcome"] != string(domain.AttemptOutcomeCompleted) ||
		payload["target_status"] != string(domain.StatusDone) ||
		strings.Contains(eventPayload, claim.LeaseToken) || strings.Contains(eventPayload, "implemented") ||
		strings.Contains(eventPayload, "follow up") || strings.Contains(eventPayload, "go test ./...") ||
		strings.Contains(eventPayload, "build/result.txt") || strings.Contains(eventPayload, `"title":"result"`) ||
		strings.Contains(eventPayload, `"kind":"result"`) ||
		strings.Contains(eventPayload, "https://example.invalid/build/42") {
		t.Fatalf("unsafe completion event = %q", eventPayload)
	}
	if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 1 {
		t.Fatal("completion event count is not exactly one")
	}
	requireAttemptInactive(t, fixture, claim)
}

func TestFinishAttemptCompletedWorkWithReadyTargetIsNoOp(t *testing.T) {
	fixture := newAttemptTestFixture(t, "ready-noop")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "ready noop", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	finished, err := fixture.attempts.FinishAttempt(fixture.ctx, domain.FinishAttemptInput{
		AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
		Outcome: domain.AttemptOutcomeCompleted, TargetIssueStatus: statusPointer(domain.StatusReady),
		ResultSummary: "checkpoint complete, hand back to the pool",
	})
	if err != nil {
		t.Fatal(err)
	}
	if finished.Issue.Status != domain.StatusReady || finished.Issue.Version != claim.Issue.Version+1 || finished.Issue.ClosedAt != nil {
		t.Fatalf("finished issue = %#v, want status=ready version=%d closed_at=nil", finished.Issue, claim.Issue.Version+1)
	}
	if finished.Attempt.Status != domain.AttemptStatusCompleted {
		t.Fatalf("finished attempt status = %q, want completed", finished.Attempt.Status)
	}
	var status, issueStatus string
	var blockedReason sql.NullString
	var issueVersion int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&status); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT status, blocked_reason, version FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus, &blockedReason, &issueVersion)
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.AttemptStatusCompleted) || issueStatus != string(domain.StatusReady) || blockedReason.Valid || issueVersion != claim.Issue.Version+1 {
		t.Fatalf("stored state = attempt %q issue %q blocked_reason %#v version %d", status, issueStatus, blockedReason, issueVersion)
	}
	if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 1 {
		t.Fatal("completion event count is not exactly one")
	}
	requireAttemptInactive(t, fixture, claim)
}

func finishedAtTimeIs(value string, want time.Time) bool {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	return err == nil && parsed.Equal(want)
}

func TestFinishAttemptDuplicateArtifactRollsBackCompletion(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-rollback")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "rollback completion", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	existingID := "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO artifacts(
			id, issue_id, attempt_id, type, uri, title, metadata, created_at
		) VALUES (?, ?, ?, ?, ?, NULL, NULL, ?)`, existingID, issue.ID, claim.Attempt.ID,
			domain.ArtifactTypeOther, "existing", sqlite.FormatStorageTime(fixture.clock.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(claim.LeaseToken))
	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	_, err = repository.FinishAttempt(fixture.ctx, ports.FinishAttemptCommand{
		AttemptID: claim.Attempt.ID, TokenHash: hash[:], Input: input,
		Artifacts: []domain.Artifact{{
			ID: existingID, Type: domain.ArtifactTypeOther, URI: "duplicate", CreatedAt: fixture.clock.Now(),
		}},
		OccurredAt: fixture.clock.Now(),
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeStorageConstraint}) {
		t.Fatalf("duplicate final artifact error = %v", err)
	}
	var attemptStatus, issueStatus string
	var issueVersion int64
	var artifactCount, completionEvents int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT status, version FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus, &issueVersion); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_completed'`, claim.Attempt.ID).Scan(&completionEvents)
	}); err != nil {
		t.Fatal(err)
	}
	if attemptStatus != string(domain.AttemptStatusActive) || issueStatus != string(domain.StatusReady) ||
		issueVersion != issue.Issue.Version || artifactCount != 1 || completionEvents != 0 {
		t.Fatalf("completion rollback state = attempt %q issue %q version %d artifacts %d events %d",
			attemptStatus, issueStatus, issueVersion, artifactCount, completionEvents)
	}
}

func TestFinishAttemptFailedAndInterruptedPreserveIssueState(t *testing.T) {
	fixture := newAttemptTestFixture(t, "outcomes")
	defer fixture.close()

	tests := []struct {
		name         string
		outcome      domain.AttemptOutcome
		eventType    string
		failure      *domain.FailureReasonCode
		interruption *domain.InterruptionReasonCode
	}{
		{name: "failed", outcome: domain.AttemptOutcomeFailed, eventType: "attempt_failed", failure: failurePointer(domain.FailureReasonTestsFailed)},
		{name: "interrupted", outcome: domain.AttemptOutcomeInterrupted, eventType: "attempt_interrupted", interruption: interruptionPointer(domain.InterruptionReasonHandoff)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			issue := createAttemptIssue(t, fixture, test.name, domain.StatusReady)
			claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			if err != nil {
				t.Fatal(err)
			}
			before := claim.Issue
			input := finishInput(claim, test.outcome)
			input.FailureReasonCode = test.failure
			input.InterruptionReasonCode = test.interruption
			input.ReasonDetails = pointer("private diagnostic")
			input.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeOther, URI: "result/" + test.name}}
			finished, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if finished.Attempt.Status != domain.AttemptStatus(test.outcome) ||
				finished.Issue.Status != before.Status || finished.Issue.Version != before.Version ||
				!finished.Issue.UpdatedAt.Equal(before.UpdatedAt) ||
				(finished.Issue.ClosedAt != nil && before.ClosedAt == nil) ||
				(finished.Issue.ClosedAt == nil && before.ClosedAt != nil) {
				t.Fatalf("finish state changed issue: before=%#v after=%#v", before, finished.Issue)
			}
			var status, payload string
			var artifactCount int
			var storedFailure, storedInterruption, storedDetails sql.NullString
			if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
				if err := query.QueryRowContext(ctx, `SELECT status, failure_reason_code,
					interruption_reason_code, reason_details FROM work_attempts WHERE id = ?`,
					claim.Attempt.ID).Scan(&status, &storedFailure, &storedInterruption, &storedDetails); err != nil {
					return err
				}
				if err := query.QueryRowContext(ctx, `SELECT payload FROM issue_events
					WHERE attempt_id = ? AND event_type = ? ORDER BY id`, claim.Attempt.ID, test.eventType).Scan(&payload); err != nil {
					return err
				}
				return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount)
			}); err != nil {
				t.Fatal(err)
			}
			if status != string(test.outcome) || artifactCount != 1 || !storedDetails.Valid || storedDetails.String != "private diagnostic" ||
				(test.failure == nil && storedFailure.Valid) || (test.failure != nil && (!storedFailure.Valid || storedFailure.String != string(*test.failure))) ||
				(test.interruption == nil && storedInterruption.Valid) || (test.interruption != nil && (!storedInterruption.Valid || storedInterruption.String != string(*test.interruption))) ||
				strings.Contains(payload, "summary") || strings.Contains(payload, "private diagnostic") ||
				strings.Contains(payload, claim.LeaseToken) {
				t.Fatalf("stored outcome = status %q failure %#v interruption %#v details %#v payload %q",
					status, storedFailure, storedInterruption, storedDetails, payload)
			}
			if !strings.Contains(payload, string(testReasonCode(test.failure, test.interruption))) {
				t.Fatalf("event does not contain reason code: %q", payload)
			}
			if countAttemptEvents(t, fixture, claim.Attempt.ID, test.eventType) != 1 {
				t.Fatalf("event count = %d", countAttemptEvents(t, fixture, claim.Attempt.ID, test.eventType))
			}
		})
	}
}

func TestForceReleaseAttemptInterruptsAttemptAndPreservesRecoveryData(t *testing.T) {
	fixture := newAttemptTestFixture(t, "force-release")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "force release", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO attempt_notes(id, attempt_id, kind, content, important, created_at)
			VALUES (?, ?, 'progress', 'keep me', 0, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FAY", claim.Attempt.ID, sqlite.FormatStorageTime(fixture.clock.Now())); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(id, issue_id, attempt_id, type, uri, title, metadata, created_at)
			VALUES (?, ?, ?, ?, 'artifact.txt', NULL, NULL, ?)`, "01ARZ3NDEKTSV4RRFFQ69G5FAZ", issue.ID, claim.Attempt.ID, domain.ArtifactTypeOther, sqlite.FormatStorageTime(fixture.clock.Now())); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE work_attempts
			SET result_summary = ?, next_steps_json = ?, verification_json = ?, reason_details = ?
			WHERE id = ?`, "keep result", `["next step"]`, `["checked"]`, "preserve details", claim.Attempt.ID)
		return err
	}); err != nil {
		t.Fatalf("setup release fixture: %v", err)
	}

	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	release, err := repository.ForceReleaseAttempt(fixture.ctx, ports.ForceReleaseAttemptCommand{AttemptID: claim.Attempt.ID, OccurredAt: fixture.clock.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if release.Attempt.Status != domain.AttemptStatusInterrupted || release.Attempt.InterruptionReasonCode == nil || *release.Attempt.InterruptionReasonCode != domain.InterruptionReasonUserRequest || release.Attempt.FinishedAt == nil {
		t.Fatalf("release attempt = %#v", release.Attempt)
	}
	if release.LatestEventID == 0 {
		t.Fatal("expected latest event id")
	}
	if release.Attempt.ResultSummary == nil || *release.Attempt.ResultSummary != "keep result" ||
		release.Attempt.ReasonDetails == nil || *release.Attempt.ReasonDetails != "preserve details" ||
		!reflect.DeepEqual(release.Attempt.NextSteps, []string{"next step"}) ||
		!reflect.DeepEqual(release.Attempt.Verification, []string{"checked"}) {
		t.Fatalf("release recovery projection = %#v", release.Attempt)
	}

	var issueStatus string
	var issueVersion int64
	var noteCount, artifactCount int
	var leaseExpiresAt string
	var resultSummary, failureReason, reasonDetails sql.NullString
	var eventCount int
	var eventSession sql.NullString
	var eventPayload string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status, version FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus, &issueVersion); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM attempt_notes WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&noteCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT lease_expires_at, result_summary, failure_reason_code, reason_details FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&leaseExpiresAt, &resultSummary, &failureReason, &reasonDetails); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT count(*), session_id, payload FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_interrupted'`, claim.Attempt.ID).Scan(&eventCount, &eventSession, &eventPayload); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if issueStatus != string(domain.StatusReady) || issueVersion != issue.Issue.Version {
		t.Fatalf("issue state changed: status %q version %d", issueStatus, issueVersion)
	}
	if noteCount != 1 || artifactCount != 1 || !resultSummary.Valid || resultSummary.String != "keep result" || failureReason.Valid || !reasonDetails.Valid || reasonDetails.String != "preserve details" {
		t.Fatalf("recovery data changed: notes %d artifacts %d result %#v failure %#v reason %#v", noteCount, artifactCount, resultSummary, failureReason, reasonDetails)
	}
	if eventCount != 1 || eventSession.Valid || !strings.Contains(eventPayload, `"outcome":"interrupted"`) || !strings.Contains(eventPayload, `"interruption_reason_code":"user_request"`) {
		t.Fatalf("event count %d session %#v payload %q", eventCount, eventSession, eventPayload)
	}
	if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_interrupted") != 1 {
		t.Fatalf("unexpected interruption event count")
	}
	if leaseExpiresAt == "" {
		t.Fatal("expected lease expiry to be preserved")
	}
}

func TestForceReleaseAttemptMissingAndInactiveReturnStableErrors(t *testing.T) {
	fixture := newAttemptTestFixture(t, "force-release-errors")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "force release errors", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ForceReleaseAttempt(fixture.ctx, ports.ForceReleaseAttemptCommand{AttemptID: "01ARZ3NDEKTSV4RRFFQ69G5FAY", OccurredAt: fixture.clock.Now()}); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotFound}) {
		t.Fatalf("missing attempt error = %v", err)
	}
	if _, err := repository.ForceReleaseAttempt(fixture.ctx, ports.ForceReleaseAttemptCommand{AttemptID: claim.Attempt.ID}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("zero release timestamp error = %v", err)
	}
	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ForceReleaseAttempt(fixture.ctx, ports.ForceReleaseAttemptCommand{AttemptID: claim.Attempt.ID, OccurredAt: fixture.clock.Now()}); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("inactive attempt error = %v", err)
	}
}

func TestForceReleaseAttemptConcurrentCallsCreateSingleEvent(t *testing.T) {
	fixture := newAttemptTestFixture(t, "force-release-concurrent")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "force release concurrent", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	repository, err := sqlite.NewAttemptRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan struct {
		result ports.ForceReleaseAttemptResult
		err    error
	}, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			result, err := repository.ForceReleaseAttempt(fixture.ctx, ports.ForceReleaseAttemptCommand{AttemptID: claim.Attempt.ID, OccurredAt: fixture.clock.Now()})
			results <- struct {
				result ports.ForceReleaseAttemptResult
				err    error
			}{result: result, err: err}
		}()
	}
	close(start)
	group.Wait()
	close(results)

	var successCount, inactiveCount int
	for outcome := range results {
		if outcome.err == nil {
			successCount++
		} else if errors.Is(outcome.err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
			inactiveCount++
		} else {
			t.Fatalf("unexpected concurrent release error = %v", outcome.err)
		}
	}
	if successCount != 1 || inactiveCount != 1 {
		t.Fatalf("concurrent outcomes = success %d inactive %d", successCount, inactiveCount)
	}
	if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_interrupted") != 1 {
		t.Fatalf("concurrent interruption event count = %d", countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_interrupted"))
	}
}

func testReasonCode(failure *domain.FailureReasonCode, interruption *domain.InterruptionReasonCode) string {
	if failure != nil {
		return string(*failure)
	}
	return string(*interruption)
}

func TestFinishAttemptReviewMappingAndShapeRejection(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review")
	defer fixture.close()

	tests := []struct {
		name          string
		review        domain.ReviewOutcome
		wantStatus    domain.Status
		blockedReason *string
	}{
		{name: "approved", review: domain.ReviewOutcomeApproved, wantStatus: domain.StatusDone},
		{name: "changes requested", review: domain.ReviewOutcomeChangesRequested, wantStatus: domain.StatusReady},
		{name: "blocked", review: domain.ReviewOutcomeBlocked, wantStatus: domain.StatusBlocked, blockedReason: pointer("needs revision")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			issue := createAttemptIssue(t, fixture, test.name, domain.StatusReview)
			claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
			if err != nil {
				t.Fatal(err)
			}
			input := finishInput(claim, domain.AttemptOutcomeCompleted)
			input.ReviewOutcome = reviewPointer(test.review)
			input.BlockedReason = test.blockedReason
			finished, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if finished.Issue.Status != test.wantStatus {
				t.Fatalf("review %q status = %q, want %q", test.review, finished.Issue.Status, test.wantStatus)
			}
			if test.blockedReason == nil && finished.Issue.BlockedReason != nil {
				t.Fatalf("review %q blocked reason = %v", test.review, finished.Issue.BlockedReason)
			}
			if test.blockedReason != nil && (finished.Issue.BlockedReason == nil || *finished.Issue.BlockedReason != *test.blockedReason) {
				t.Fatalf("blocked review reason = %v", finished.Issue.BlockedReason)
			}
		})
	}

	work := createAttemptIssue(t, fixture, "work shape", domain.StatusReady)
	workClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: work.ID})
	if err != nil {
		t.Fatal(err)
	}
	workInput := finishInput(workClaim, domain.AttemptOutcomeCompleted)
	workInput.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeOther, URI: "invalid-shape"}}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, workInput); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("missing work target error = %v", err)
	}
	requireAttemptActive(t, fixture, workClaim)
	if countAttemptEvents(t, fixture, workClaim.Attempt.ID, "attempt_completed") != 0 {
		t.Fatal("invalid work shape appended completion event")
	}
	var artifactCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, workClaim.Attempt.ID).Scan(&artifactCount)
	}); err != nil {
		t.Fatal(err)
	}
	if artifactCount != 0 {
		t.Fatalf("invalid completion attached %d artifacts", artifactCount)
	}

	review := createAttemptIssue(t, fixture, "review shape", domain.StatusReview)
	reviewClaim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: review.ID})
	if err != nil {
		t.Fatal(err)
	}
	reviewInput := finishInput(reviewClaim, domain.AttemptOutcomeCompleted)
	reviewInput.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
	reviewInput.TargetIssueStatus = statusPointer(domain.StatusDone)
	reviewInput.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeOther, URI: "invalid-review-shape"}}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, reviewInput); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("invalid review shape error = %v", err)
	}
	requireAttemptActive(t, fixture, reviewClaim)
	if countAttemptEvents(t, fixture, reviewClaim.Attempt.ID, "attempt_completed") != 0 {
		t.Fatal("invalid review shape appended completion event")
	}
}

func TestFinishAttemptAuthorizationAndExpiryPreserveCompletionData(t *testing.T) {
	fixture := newAttemptTestFixture(t, "authorization")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "authorize finish", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
	if err != nil {
		t.Fatal(err)
	}
	wrongToken := finishInput(claim, domain.AttemptOutcomeCompleted)
	wrongToken.LeaseToken = "wrong-token"
	wrongToken.TargetIssueStatus = statusPointer(domain.StatusDone)
	wrongToken.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeOther, URI: "wrong-token"}}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, wrongToken); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidLeaseToken}) {
		t.Fatalf("wrong token error = %v", err)
	}
	requireAttemptActive(t, fixture, claim)
	if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 0 {
		t.Fatal("wrong token appended completion event")
	}
	var artifactCount int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount)
	}); err != nil {
		t.Fatal(err)
	}
	if artifactCount != 0 {
		t.Fatalf("wrong token attached %d artifacts", artifactCount)
	}
	missing := finishInput(claim, domain.AttemptOutcomeCompleted)
	missing.AttemptID = "01ARZ3NDEKTSV4RRFFQ69G5FAY"
	missing.TargetIssueStatus = statusPointer(domain.StatusDone)
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, missing); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotFound}) {
		t.Fatalf("missing attempt error = %v", err)
	}
	fixture.clock.Advance(time.Duration(domain.DefaultLeaseSeconds) * time.Second)
	valid := finishInput(claim, domain.AttemptOutcomeCompleted)
	valid.TargetIssueStatus = statusPointer(domain.StatusDone)
	valid.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeOther, URI: "expired"}}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, valid); !errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("boundary finish error = %v", err)
	}
	if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_expired") != 1 ||
		countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 0 {
		t.Fatalf("expiry events = expired %d completed %d",
			countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_expired"),
			countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed"))
	}
	var status string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&status)
	}); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.AttemptStatusExpired) {
		t.Fatalf("expired attempt status = %q", status)
	}
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount)
	}); err != nil {
		t.Fatal(err)
	}
	if artifactCount != 0 {
		t.Fatalf("expired attempt attached %d artifacts", artifactCount)
	}
	if _, err := fixture.attempts.FinishAttempt(fixture.ctx, valid); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("second finish after expiry = %v", err)
	}
	if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_expired") != 1 {
		t.Fatal("second finish duplicated expiry event")
	}
}

func TestFinishAttemptChangeAcknowledgementsAndWarnings(t *testing.T) {
	fixture := newAttemptTestFixture(t, "changes")
	defer fixture.close()

	t.Run("description requires exact acknowledgement", func(t *testing.T) {
		issue := createAttemptIssue(t, fixture, "description", domain.StatusReady)
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		updated, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
			IssueID: issue.ID, ExpectedVersion: claim.Issue.Version,
			Changes: domain.IssuePatch{Description: domain.OptionalString{Set: true, Value: pointer("new description")}},
		})
		if err != nil {
			t.Fatal(err)
		}
		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.TargetIssueStatus = statusPointer(domain.StatusDone)
		input.Artifacts = []domain.ArtifactInput{{
			Type: domain.ArtifactTypeFile, URI: "rejected-description-artifact",
		}}
		finished, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
		requireAcknowledgementError(t, err, "description")
		if finished.Attempt.ID != "" {
			t.Fatal("rejected completion returned an attempt")
		}
		var artifactCount int
		if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount)
		}); err != nil {
			t.Fatal(err)
		}
		if artifactCount != 0 {
			t.Fatalf("rejected completion persisted %d artifacts", artifactCount)
		}
		requireAttemptActive(t, fixture, claim)
		if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 0 {
			t.Fatal("description rejection appended completion event")
		}
		version, latestEventID := currentIssueVersionAndLatestEvent(t, fixture, issue.ID)
		if version != updated.Issue.Version {
			t.Fatalf("current version = %d, update version = %d", version, updated.Issue.Version)
		}
		input.AcknowledgedChanges = &domain.AttemptAcknowledgement{IssueVersion: version, LatestEventID: latestEventID}
		if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("acceptance criteria rejects missing mismatched and stale acknowledgements", func(t *testing.T) {
		issue := createAttemptIssue(t, fixture, "criteria", domain.StatusReady)
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
			IssueID: issue.ID, ExpectedVersion: claim.Issue.Version,
			Changes: domain.IssuePatch{AcceptanceCriteria: domain.OptionalString{Set: true, Value: pointer("new criteria")}},
		}); err != nil {
			t.Fatal(err)
		}
		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.TargetIssueStatus = statusPointer(domain.StatusDone)
		if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err == nil {
			t.Fatal("missing acceptance acknowledgement succeeded")
		} else {
			requireAcknowledgementError(t, err, "acceptance_criteria")
		}
		version, latestEventID := currentIssueVersionAndLatestEvent(t, fixture, issue.ID)
		for _, ack := range []*domain.AttemptAcknowledgement{
			{IssueVersion: version - 1, LatestEventID: latestEventID},
			{IssueVersion: version, LatestEventID: latestEventID - 1},
		} {
			input.AcknowledgedChanges = ack
			if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err == nil {
				t.Fatalf("mismatched acknowledgement %+v succeeded", ack)
			} else {
				requireAcknowledgementError(t, err, "acceptance_criteria")
			}
			requireAttemptActive(t, fixture, claim)
			if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 0 {
				t.Fatal("invalid acknowledgement appended completion event")
			}
		}
		input.AcknowledgedChanges = &domain.AttemptAcknowledgement{IssueVersion: version, LatestEventID: latestEventID}
		if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("title priority and labels are warnings", func(t *testing.T) {
		issue := createAttemptIssue(t, fixture, "warnings", domain.StatusReady)
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		_, err = fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
			IssueID: issue.ID, ExpectedVersion: claim.Issue.Version, CreateMissingLabels: true,
			Changes: domain.IssuePatch{
				Title:    domain.OptionalValue[string]{Set: true, Value: "renamed"},
				Priority: domain.OptionalValue[domain.Priority]{Set: true, Value: domain.PriorityHigh},
				Labels:   domain.OptionalValue[[]string]{Set: true, Value: []string{"changed-label"}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.TargetIssueStatus = statusPointer(domain.StatusDone)
		finished, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		wantWarnings := []string{"ISSUE_CHANGED:labels", "ISSUE_CHANGED:priority", "ISSUE_CHANGED:title"}
		if !equalStrings(finished.Warnings, wantWarnings) {
			t.Fatalf("warnings = %v, want %v", finished.Warnings, wantWarnings)
		}
	})

	t.Run("attempt note does not require acknowledgement", func(t *testing.T) {
		issue := createAttemptIssue(t, fixture, "note", domain.StatusReady)
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fixture.attempts.SaveAttemptNote(fixture.ctx, domain.SaveAttemptNoteInput{
			AttemptID: claim.Attempt.ID, LeaseToken: claim.LeaseToken,
			Kind: domain.AttemptNoteKindProgress, Content: "progress",
		}); err != nil {
			t.Fatal(err)
		}
		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.TargetIssueStatus = statusPointer(domain.StatusDone)
		finished, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		if len(finished.Warnings) != 0 {
			t.Fatalf("note completion warnings = %v", finished.Warnings)
		}
	})
}

func currentIssueVersionAndLatestEvent(t *testing.T, fixture *attemptTestFixture, issueID string) (int64, int64) {
	t.Helper()
	var version, latestEventID int64
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT version FROM issues WHERE id = ?`, issueID).Scan(&version); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatal(err)
	}
	return version, latestEventID
}

func requireAcknowledgementError(t *testing.T, err error, field string) {
	t.Helper()
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeIssueChangedDuringAttempt ||
		!domainErr.Retryable || len(domainErr.Details) != 1 || domainErr.Details[0].Field != field {
		t.Fatalf("acknowledgement error = %#v", err)
	}
}

func TestFinishAttemptBlockerAndCompletionUpdateRace(t *testing.T) {
	fixture := newAttemptTestFixture(t, "race")
	defer fixture.close()

	t.Run("blocker added after claim", func(t *testing.T) {
		target := createAttemptIssue(t, fixture, "blocked target", domain.StatusReady)
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: target.ID})
		if err != nil {
			t.Fatal(err)
		}
		blocker := createAttemptIssue(t, fixture, "unresolved blocker", domain.StatusReady)
		if _, err := fixture.relations.ManageIssueRelation(fixture.ctx, domain.ManageIssueRelationInput{
			Action: domain.RelationActionAdd, SourceIssueID: blocker.ID, TargetIssueID: target.ID,
			RelationType: domain.RelationTypeBlocks,
		}); err != nil {
			t.Fatal(err)
		}
		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.TargetIssueStatus = statusPointer(domain.StatusDone)
		if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeUnresolvedBlockersAdded}) {
			t.Fatalf("blocker completion error = %v", err)
		} else {
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || !domainErr.Retryable {
				t.Fatalf("blocker error is not retryable: %v", err)
			}
		}
		requireAttemptActive(t, fixture, claim)
		if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 0 {
			t.Fatal("blocker rejection appended completion event")
		}
	})

	t.Run("completion and optimistic update have one winner", func(t *testing.T) {
		issue := createAttemptIssue(t, fixture, "race target", domain.StatusReady)
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		type raceResult struct {
			finish bool
			err    error
		}
		results := make(chan raceResult, 2)
		var group sync.WaitGroup
		group.Add(2)
		go func() {
			defer group.Done()
			<-start
			input := finishInput(claim, domain.AttemptOutcomeCompleted)
			input.TargetIssueStatus = statusPointer(domain.StatusDone)
			_, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
			results <- raceResult{finish: true, err: err}
		}()
		go func() {
			defer group.Done()
			<-start
			_, err := fixture.issues.UpdateIssue(fixture.ctx, domain.UpdateIssueInput{
				IssueID: issue.ID, ExpectedVersion: claim.Issue.Version,
				Changes: domain.IssuePatch{
					Title:       domain.OptionalValue[string]{Set: true, Value: "race updated"},
					Description: domain.OptionalString{Set: true, Value: pointer("race description")},
				},
			})
			results <- raceResult{err: err}
		}()
		close(start)
		group.Wait()
		close(results)
		var finishErr, updateErr error
		for result := range results {
			if result.finish {
				finishErr = result.err
			} else {
				updateErr = result.err
			}
		}
		finishSucceeded := finishErr == nil
		updateSucceeded := updateErr == nil
		if finishSucceeded == updateSucceeded {
			t.Fatalf("race outcomes: finish=%v update=%v", finishErr, updateErr)
		}
		if finishSucceeded {
			if !errors.Is(updateErr, &domain.Error{Code: domain.CodeVersionConflict}) {
				t.Fatalf("update loser error = %v", updateErr)
			}
			var status, title string
			if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
				if err := query.QueryRowContext(ctx, `SELECT status, title FROM issues WHERE id = ?`, issue.ID).Scan(&status, &title); err != nil {
					return err
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if status != string(domain.StatusDone) || title != "race target" {
				t.Fatalf("completion winner state = status %q title %q", status, title)
			}
			if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 1 {
				t.Fatal("completion winner did not persist one completion event")
			}
			requireAttemptInactive(t, fixture, claim)
		} else {
			if !errors.Is(finishErr, &domain.Error{Code: domain.CodeIssueChangedDuringAttempt}) {
				t.Fatalf("finish loser error = %v", finishErr)
			}
			var domainErr *domain.Error
			if !errors.As(finishErr, &domainErr) || !domainErr.Retryable {
				t.Fatalf("finish loser error is not retryable: %v", finishErr)
			}
			var status, title string
			var description sql.NullString
			if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
				if err := query.QueryRowContext(ctx, `SELECT status, title, description FROM issues WHERE id = ?`, issue.ID).Scan(&status, &title, &description); err != nil {
					return err
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if status != string(domain.StatusReady) || title != "race updated" ||
				!description.Valid || description.String != "race description" {
				t.Fatalf("update winner state = status %q title %q description %#v", status, title, description)
			}
			if countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_completed") != 0 {
				t.Fatal("update winner persisted completion event")
			}
			requireAttemptActive(t, fixture, claim)
		}
	})
}

// ISSUE-228: cancelling a *claimed* review request must terminate the review
// attempt it bound, not merely detach it. A detached-but-active review lease
// keeps full authority -- FinishAttempt reads an unbound review attempt whose
// issue has no unresolved request as an optional review -- so a cancelled
// reviewer could otherwise still approve the reviewed issue to done.
func TestCancelledReviewRequestTerminatesBoundAttemptAndRevokesAuthority(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-cancelled")
	defer fixture.close()

	issue, claim, reviewRepository, requestID := claimedReviewFixture(t, fixture, "review cancelled")
	current, err := reviewRepository.GetReviewRequest(fixture.ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := reviewRepository.CancelReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: requestID, ExpectedVersion: current.Request.Version, OccurredAt: fixture.clock.Now(),
	})
	if err != nil {
		t.Fatalf("cancel claimed review request: %v", err)
	}
	if cancelled.Request.Status != domain.ReviewRequestStatusCancelled || cancelled.Request.ActiveAttemptID != nil {
		t.Fatalf("cancelled request = %+v, want cancelled with no active attempt", cancelled.Request)
	}

	// AC1/AC3: the bound attempt is terminal, and the reviewed issue keeps
	// the status it had -- cancellation still changes no issue status.
	var attemptStatus, issueStatus string
	var finishedAt sql.NullString
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status, finished_at FROM work_attempts WHERE id = ?`, claim.Attempt.ID).
			Scan(&attemptStatus, &finishedAt); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if attemptStatus != string(domain.AttemptStatusCancelled) || !finishedAt.Valid {
		t.Fatalf("bound attempt after cancellation = status %q finished_at %#v, want cancelled and finished", attemptStatus, finishedAt)
	}
	if issueStatus != string(domain.StatusReview) {
		t.Fatalf("reviewed issue status after cancellation = %q, want review", issueStatus)
	}
	if count := countAttemptEvents(t, fixture, claim.Attempt.ID, "attempt_cancelled"); count != 1 {
		t.Fatalf("attempt_cancelled events = %d, want 1", count)
	}

	// AC2: the revoked lease cannot resolve the review any longer. All three
	// review outcomes fail on the same active-attempt gate.
	for _, outcome := range []domain.ReviewOutcome{domain.ReviewOutcomeApproved, domain.ReviewOutcomeChangesRequested, domain.ReviewOutcomeBlocked} {
		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.ReviewOutcome = reviewPointer(outcome)
		if outcome == domain.ReviewOutcomeBlocked {
			input.BlockedReason = reviewStringPtr("blocked by the cancelled reviewer")
		}
		if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
			t.Fatalf("finish with review outcome %q after cancellation = %v, want ATTEMPT_NOT_ACTIVE", outcome, err)
		}
	}
	// ... nor renew itself back into authority.
	requireAttemptInactive(t, fixture, claim)

	// AC2: nothing the revoked lease attempted moved the reviewed issue.
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if issueStatus != string(domain.StatusReview) {
		t.Fatalf("reviewed issue status after revoked finishes = %q, want review", issueStatus)
	}
}

// ISSUE-228: cancelling an *open* (never claimed) request keeps its existing
// behavior -- there is no attempt to terminate and none is invented.
func TestCancelledOpenReviewRequestLeavesUnboundAttemptsAlone(t *testing.T) {
	fixture := newAttemptTestFixture(t, "review-cancelled-open")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "review cancelled open", domain.StatusReview)
	reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
		Purposes:  []string{"implementation"},
		RequestID: fixture.newID(t), TargetID: fixture.newID(t),
		IssueID: issue.ID, TargetIssueVersion: issue.Issue.Version,
		TargetEventID: captureClientVisibleEventPosition(t, fixture),
		OccurredAt:    fixture.clock.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewRepository.CancelReviewRequest(fixture.ctx, ports.ReviewMutationCommand{
		RequestID: created.Request.ID, ExpectedVersion: created.Request.Version, OccurredAt: fixture.clock.Now(),
	}); err != nil {
		t.Fatalf("cancel open review request: %v", err)
	}
	var cancelledAttempts int
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT count(*) FROM work_attempts WHERE status = 'cancelled'`).Scan(&cancelledAttempts)
	}); err != nil {
		t.Fatal(err)
	}
	if cancelledAttempts != 0 {
		t.Fatalf("cancelled attempts after cancelling an open request = %d, want 0", cancelledAttempts)
	}
}

func TestFinishAttemptStageAndEventOrdering(t *testing.T) {
	t.Run("completed work attempt with reservation and artifact", func(t *testing.T) {
		fixture := newAttemptTestFixture(t, "finish-order-work")
		defer fixture.close()

		issue := createAttemptIssue(t, fixture, "ordered work finish", domain.StatusReady)
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{
			IssueID:   issue.ID,
			Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "work.go"}},
		})
		if err != nil {
			t.Fatalf("ClaimIssue() error = %v", err)
		}

		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.TargetIssueStatus = statusPointer(domain.StatusDone)
		input.Artifacts = []domain.ArtifactInput{{Type: domain.ArtifactTypeFile, URI: "file:///work.go"}}
		finished, err := fixture.attempts.FinishAttempt(fixture.ctx, input)
		if err != nil {
			t.Fatalf("FinishAttempt() error = %v", err)
		}

		var eventTypes []string
		var releaseReason string
		var attemptStatus, issueStatus string
		var artifactCount int
		if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			rows, err := query.QueryContext(ctx, `SELECT event_type FROM issue_events WHERE issue_id = ? ORDER BY id ASC`, issue.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var et string
				if err := rows.Scan(&et); err != nil {
					return err
				}
				eventTypes = append(eventTypes, et)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT release_reason FROM resource_reservations WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&releaseReason); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus); err != nil {
				return err
			}
			return query.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&artifactCount)
		}); err != nil {
			t.Fatal(err)
		}
		wantEvents := []string{"issue_created", "attempt_started", "reservation_reserved", "reservation_released", "attempt_completed"}
		if !reflect.DeepEqual(eventTypes, wantEvents) {
			t.Fatalf("event order = %v, want %v", eventTypes, wantEvents)
		}
		if releaseReason != string(domain.ReservationReleaseReasonCompleted) {
			t.Fatalf("reservation release_reason = %q, want completed", releaseReason)
		}
		if attemptStatus != string(domain.AttemptStatusCompleted) || issueStatus != string(domain.StatusDone) {
			t.Fatalf("status = attempt %q issue %q, want completed/done", attemptStatus, issueStatus)
		}
		if artifactCount != 1 || len(finished.Artifacts) != 1 {
			t.Fatalf("artifacts = db:%d result:%d, want 1/1", artifactCount, len(finished.Artifacts))
		}
	})

	t.Run("completed bound review attempt approved", func(t *testing.T) {
		fixture := newAttemptTestFixture(t, "finish-order-review")
		defer fixture.close()

		issue := createAttemptIssue(t, fixture, "ordered review finish", domain.StatusReview)
		reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
		if err != nil {
			t.Fatal(err)
		}
		created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issue.ID,
			TargetIssueVersion: issue.Issue.Version,
			TargetEventID:      captureClientVisibleEventPosition(t, fixture),
			OccurredAt:         fixture.clock.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatalf("ClaimIssue() review error = %v", err)
		}

		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
		if _, err := fixture.attempts.FinishAttempt(fixture.ctx, input); err != nil {
			t.Fatalf("FinishAttempt() review error = %v", err)
		}

		var eventTypes []string
		var requestStatus, issueStatus string
		var outcomeCount, approvalCount int
		if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			rows, err := query.QueryContext(ctx, `SELECT event_type FROM issue_events WHERE issue_id = ? ORDER BY id ASC`, issue.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var et string
				if err := rows.Scan(&et); err != nil {
					return err
				}
				eventTypes = append(eventTypes, et)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_outcomes WHERE request_id = ?`, created.Request.ID).Scan(&outcomeCount); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_approvals WHERE request_id = ?`, created.Request.ID).Scan(&approvalCount); err != nil {
				return err
			}
			return query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus)
		}); err != nil {
			t.Fatal(err)
		}
		wantEvents := []string{"issue_created", "review_requested", "attempt_started", "review_claimed", "review_approved", "attempt_completed"}
		if !reflect.DeepEqual(eventTypes, wantEvents) {
			t.Fatalf("event order = %v, want %v", eventTypes, wantEvents)
		}
		if requestStatus != string(domain.ReviewRequestStatusApproved) || outcomeCount != 1 || approvalCount != 1 || issueStatus != string(domain.StatusDone) {
			t.Fatalf("review state = req:%q outcomes:%d approvals:%d issue:%q", requestStatus, outcomeCount, approvalCount, issueStatus)
		}
	})

	t.Run("rejected finish rolls back review and reservation writes", func(t *testing.T) {
		fixture := newAttemptTestFixture(t, "finish-order-rollback")
		defer fixture.close()

		issue := createAttemptIssue(t, fixture, "rollback review finish", domain.StatusReview)
		reviewRepository, err := sqlite.NewReviewRepository(fixture.db)
		if err != nil {
			t.Fatal(err)
		}
		created, err := reviewRepository.CreateReviewRequest(fixture.ctx, ports.CreateReviewRequestCommand{
			Purposes:           []string{"implementation"},
			RequestID:          fixture.newID(t),
			TargetID:           fixture.newID(t),
			IssueID:            issue.ID,
			TargetIssueVersion: issue.Issue.Version,
			TargetEventID:      captureClientVisibleEventPosition(t, fixture),
			OccurredAt:         fixture.clock.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{IssueID: issue.ID})
		if err != nil {
			t.Fatalf("ClaimIssue() review error = %v", err)
		}
		var eventCountBefore int
		if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ?`, issue.ID).Scan(&eventCountBefore)
		}); err != nil {
			t.Fatal(err)
		}

		// Duplicate artifact ID triggers a failure after resolveReviewRequestForAttempt and terminateAttempt.
		existingID := fixture.newID(t)
		if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO artifacts(id, issue_id, attempt_id, type, uri, title, metadata, created_at)
				VALUES (?, ?, ?, ?, 'existing', NULL, NULL, ?)`, existingID, issue.ID, claim.Attempt.ID, domain.ArtifactTypeOther, sqlite.FormatStorageTime(fixture.clock.Now()))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256([]byte(claim.LeaseToken))
		repository, err := sqlite.NewAttemptRepository(fixture.db)
		if err != nil {
			t.Fatal(err)
		}
		input := finishInput(claim, domain.AttemptOutcomeCompleted)
		input.ReviewOutcome = reviewPointer(domain.ReviewOutcomeApproved)
		_, err = repository.FinishAttempt(fixture.ctx, ports.FinishAttemptCommand{
			AttemptID:  claim.Attempt.ID,
			TokenHash:  hash[:],
			Input:      input,
			Artifacts:  []domain.Artifact{{ID: existingID, Type: domain.ArtifactTypeOther, URI: "dup", CreatedAt: fixture.clock.Now()}},
			OccurredAt: fixture.clock.Now(),
		})
		if !errors.Is(err, &domain.Error{Code: domain.CodeStorageConstraint}) {
			t.Fatalf("FinishAttempt() duplicate artifact error = %v, want STORAGE_CONSTRAINT", err)
		}

		var attemptStatus, requestStatus, issueStatus string
		var outcomeCount, approvalCount, eventCountAfter int
		if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, created.Request.ID).Scan(&requestStatus); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ?`, issue.ID).Scan(&issueStatus); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_outcomes WHERE request_id = ?`, created.Request.ID).Scan(&outcomeCount); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_approvals WHERE request_id = ?`, created.Request.ID).Scan(&approvalCount); err != nil {
				return err
			}
			return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ?`, issue.ID).Scan(&eventCountAfter)
		}); err != nil {
			t.Fatal(err)
		}
		if attemptStatus != string(domain.AttemptStatusActive) || requestStatus != string(domain.ReviewRequestStatusClaimed) ||
			issueStatus != string(domain.StatusReview) || outcomeCount != 0 || approvalCount != 0 || eventCountAfter != eventCountBefore {
			t.Fatalf("rollback state = attempt:%q req:%q issue:%q outcomes:%d approvals:%d events:%d (want %d)",
				attemptStatus, requestStatus, issueStatus, outcomeCount, approvalCount, eventCountAfter, eventCountBefore)
		}
	})
}

func TestAttemptExpiredLeaseCommitsCleanupOnceAndSeparatesRollbackFailure(t *testing.T) {
	fixture := newAttemptTestFixture(t, "expiry-commit-vs-rollback")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "expiry separation", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{
		IssueID:   issue.ID,
		Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "exp.go"}},
	})
	if err != nil {
		t.Fatalf("ClaimIssue() error = %v", err)
	}
	fixture.clock.Advance(time.Hour)

	// Phase A: failure while recording attempt_expired must roll back and NOT masquerade as LEASE_EXPIRED.
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER fail_attempt_expired BEFORE INSERT ON issue_events
			WHEN NEW.event_type = 'attempt_expired'
			BEGIN SELECT RAISE(ABORT, 'injected expiry event failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	input := finishInput(claim, domain.AttemptOutcomeCompleted)
	input.TargetIssueStatus = statusPointer(domain.StatusDone)
	_, err = fixture.attempts.FinishAttempt(fixture.ctx, input)
	if err == nil || errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("FinishAttempt() with failing expiry trigger = %v, want non-LEASE_EXPIRED rollback error", err)
	}

	var attemptStatus, reservationStatus string
	var expiredEvents, releasedEvents int
	readState := func() {
		t.Helper()
		if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
			if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT status FROM resource_reservations WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&reservationStatus); err != nil {
				return err
			}
			if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_expired'`, claim.Attempt.ID).Scan(&expiredEvents); err != nil {
				return err
			}
			return query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE attempt_id = ? AND event_type = 'reservation_released'`, claim.Attempt.ID).Scan(&releasedEvents)
		}); err != nil {
			t.Fatal(err)
		}
	}
	readState()
	if attemptStatus != string(domain.AttemptStatusActive) || reservationStatus != string(domain.ReservationStatusActive) || expiredEvents != 0 || releasedEvents != 0 {
		t.Fatalf("phase A rollback state = attempt:%q res:%q expiredEvents:%d releasedEvents:%d", attemptStatus, reservationStatus, expiredEvents, releasedEvents)
	}

	// Phase B: once the trigger is removed, FinishAttempt deliberately commits expiry and returns LEASE_EXPIRED.
	if err := fixture.db.Write(fixture.ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `DROP TRIGGER fail_attempt_expired`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err = fixture.attempts.FinishAttempt(fixture.ctx, input)
	if !errors.Is(err, &domain.Error{Code: domain.CodeLeaseExpired}) {
		t.Fatalf("FinishAttempt() on expired lease = %v, want LEASE_EXPIRED", err)
	}
	readState()
	if attemptStatus != string(domain.AttemptStatusExpired) || reservationStatus != string(domain.ReservationStatusReleased) || expiredEvents != 1 || releasedEvents != 1 {
		t.Fatalf("phase B expired state = attempt:%q res:%q expiredEvents:%d releasedEvents:%d", attemptStatus, reservationStatus, expiredEvents, releasedEvents)
	}

	// Phase C: repeated cleanup is a no-op with no duplicate events.
	sweep, err := fixture.attempts.ExpireAttempts(fixture.ctx)
	if err != nil {
		t.Fatalf("ExpireAttempts() error = %v", err)
	}
	if sweep.ExpiredAttemptCount != 0 {
		t.Fatalf("ExpireAttempts() count = %d, want 0", sweep.ExpiredAttemptCount)
	}
	_, err = fixture.attempts.FinishAttempt(fixture.ctx, input)
	if !errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
		t.Fatalf("second FinishAttempt() after expiry = %v, want ATTEMPT_NOT_ACTIVE", err)
	}
	readState()
	if expiredEvents != 1 || releasedEvents != 1 {
		t.Fatalf("phase C event counts = expired:%d released:%d, want 1/1", expiredEvents, releasedEvents)
	}
}

func TestFinishAttemptConcurrentCompletionProducesSingleTerminalOutcome(t *testing.T) {
	fixture := newAttemptTestFixture(t, "finish-concurrent-terminal")
	defer fixture.close()

	issue := createAttemptIssue(t, fixture, "concurrent finish", domain.StatusReady)
	claim, err := fixture.attempts.ClaimIssue(fixture.ctx, domain.ClaimIssueInput{
		IssueID:   issue.ID,
		Resources: []domain.Resource{{Kind: domain.ResourceKindFile, Path: "race.go"}},
	})
	if err != nil {
		t.Fatalf("ClaimIssue() error = %v", err)
	}

	completeInput := finishInput(claim, domain.AttemptOutcomeCompleted)
	completeInput.TargetIssueStatus = statusPointer(domain.StatusDone)
	failInput := finishInput(claim, domain.AttemptOutcomeFailed)
	failInput.FailureReasonCode = failurePointer(domain.FailureReasonImplementationError)

	inputs := []domain.FinishAttemptInput{completeInput, failInput}
	errs := make([]error, len(inputs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, in := range inputs {
		wg.Add(1)
		go func(idx int, req domain.FinishAttemptInput) {
			defer wg.Done()
			<-start
			_, errs[idx] = fixture.attempts.FinishAttempt(fixture.ctx, req)
		}(i, in)
	}
	close(start)
	wg.Wait()

	var successes, notActive int
	winnerIdx := -1
	for i, err := range errs {
		if err == nil {
			successes++
			winnerIdx = i
		} else if errors.Is(err, &domain.Error{Code: domain.CodeAttemptNotActive}) {
			notActive++
		} else {
			t.Fatalf("caller %d unexpected error = %v", i, err)
		}
	}
	if successes != 1 || notActive != 1 {
		t.Fatalf("concurrent finish outcomes = successes:%d notActive:%d errs:%v", successes, notActive, errs)
	}

	var attemptStatus, releaseReason string
	var terminalEvents []string
	if err := fixture.db.Read(fixture.ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT status FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptStatus); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, `SELECT release_reason FROM resource_reservations WHERE attempt_id = ?`, claim.Attempt.ID).Scan(&releaseReason); err != nil {
			return err
		}
		rows, err := query.QueryContext(ctx, `SELECT event_type FROM issue_events WHERE attempt_id = ? AND event_type IN ('attempt_completed', 'attempt_failed', 'attempt_interrupted')`, claim.Attempt.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var et string
			if err := rows.Scan(&et); err != nil {
				return err
			}
			terminalEvents = append(terminalEvents, et)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus, wantRelease, wantEvent := "completed", "completed", "attempt_completed"
	if winnerIdx == 1 {
		wantStatus, wantRelease, wantEvent = "failed", "failed", "attempt_failed"
	}
	if attemptStatus != wantStatus || releaseReason != wantRelease || !reflect.DeepEqual(terminalEvents, []string{wantEvent}) {
		t.Fatalf("winner=%d got status:%q release:%q events:%v, want %q/%q/[%q]",
			winnerIdx, attemptStatus, releaseReason, terminalEvents, wantStatus, wantRelease, wantEvent)
	}
}
