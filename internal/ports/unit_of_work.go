package ports

import (
	"context"
	"time"

	"rhizome-mcp/internal/domain"
)

// UnitOfWork is a single write transaction's tx-scoped write surface,
// obtained from Transactor.RunWrite and valid only for the duration of that
// call. It exposes the narrow, transaction-scoped primitives -- idempotency
// lookup/store, issue event append, and issue load for mutation -- needed so
// an application service can compose operations that would otherwise live in
// different repositories' own independent DB.Write transactions into one atomic
// SQLite write.
//
// UnitOfWork is deliberately narrow: SQLite-only repository write methods own
// their transaction directly via DB.Write and its Executor rather than routing
// through Transactor.RunWrite. UnitOfWork exists for genuine cross-repository
// composition at the application layer.
type UnitOfWork interface {
	// LookupIdempotency returns a previously stored response for operation
	// and key, and whether one was found. When found, callers must compare
	// requestHash to their own canonical request hash and return
	// CodeIdempotencyConflict on a mismatch before trusting responseJSON.
	LookupIdempotency(ctx context.Context, operation, key string) (requestHash []byte, responseJSON string, found bool, err error)
	// StoreIdempotency persists responseJSON for operation and key.
	// Callers encode responseJSON themselves (json.Marshal) so this stays
	// agnostic to each operation's result shape.
	StoreIdempotency(ctx context.Context, operation, key string, requestHash []byte, responseJSON []byte, occurredAt time.Time) error
	// AppendIssueEvent inserts one issue_events row (source='issue') and
	// returns its id via INSERT ... RETURNING id, replacing the repeated
	// SELECT COALESCE(MAX(id), 0) FROM issue_events pattern. issueID is
	// nullable: some events (e.g. a project-scoped decision) are not
	// attached to any issue.
	AppendIssueEvent(ctx context.Context, issueID *string, eventType string, sessionID, attemptID *string, payload []byte, occurredAt time.Time) (eventID int64, err error)
	// LoadIssueForMutation loads an issue by identifier for mutation in a
	// write transaction, returning the issue or a domain error if not found
	// or archived.
	LoadIssueForMutation(ctx context.Context, identifier domain.IssueIdentifier) (domain.Issue, error)
}

// Transactor runs fn inside one atomic SQLite write transaction, handing it
// a UnitOfWork scoped to that transaction.
//
// Retry contract: the underlying DB.Write retries the *entire* transaction
// -- including a full re-invocation of fn on a fresh connection -- when
// SQLite reports BUSY or LOCKED, up to the configured retry policy's delay
// count; any other error aborts immediately with no retry. fn must
// therefore be safe to run more than once for the same logical call: it
// must not accumulate into, or otherwise mutate, any Go state captured
// from outside its own parameters (a local accumulator declared inside fn
// is fine, since it starts fresh on every invocation; one declared by the
// caller and closed over is not). See internal/adapters/sqlite/attempts.go's
// ExpireAttempts for a fixed real instance of this hazard: its
// ExpiredAttemptCount used to live in a variable declared outside the
// DB.Write callback and would double-count on a retried transaction.
type Transactor interface {
	RunWrite(ctx context.Context, fn func(context.Context, UnitOfWork) error) error
}
