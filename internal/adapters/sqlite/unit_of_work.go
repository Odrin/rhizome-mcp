package sqlite

import (
	"context"
	"errors"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

func appendIssueEvent(ctx context.Context, tx Executor, issueID *string, eventType string, sessionID, attemptID *string, payload []byte, occurredAt time.Time) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO issue_events(
		issue_id, event_type, session_id, attempt_id, payload, created_at
	) VALUES (?, ?, ?, ?, ?, ?) RETURNING id`,
		nullableStringValuePtr(issueID), eventType, nullableStringValuePtr(sessionID), nullableStringValuePtr(attemptID), string(payload), formatStorageTime(occurredAt),
	).Scan(&id)
	return id, err
}

// unitOfWork adapts one write transaction's Executor to ports.UnitOfWork.
type unitOfWork struct{ tx Executor }

func (uow unitOfWork) LookupIdempotency(ctx context.Context, operation, key string) ([]byte, string, bool, error) {
	return lookupIdempotencyRecord(ctx, uow.tx, operation, key)
}

func (uow unitOfWork) StoreIdempotency(ctx context.Context, operation, key string, requestHash []byte, responseJSON []byte, occurredAt time.Time) error {
	return storeIdempotencyRecord(ctx, uow.tx, operation, key, requestHash, responseJSON, occurredAt)
}

func (uow unitOfWork) AppendIssueEvent(ctx context.Context, issueID *string, eventType string, sessionID, attemptID *string, payload []byte, occurredAt time.Time) (int64, error) {
	return appendIssueEvent(ctx, uow.tx, issueID, eventType, sessionID, attemptID, payload, occurredAt)
}

func (uow unitOfWork) LoadIssueForMutation(ctx context.Context, identifier domain.IssueIdentifier) (domain.Issue, error) {
	return loadIssueForMutation(ctx, uow.tx, identifier)
}

// Transactor is the SQLite implementation of ports.Transactor, backed by
// DB.Write -- see ports.Transactor's doc comment for the retry contract
// every fn passed to RunWrite must honor.
type Transactor struct{ db *DB }

// NewTransactor returns a transactor backed by database.
func NewTransactor(database *DB) (*Transactor, error) {
	if database == nil {
		return nil, domain.NewError(domain.CodeStorageConfiguration, "transactor database is required", false)
	}
	return &Transactor{db: database}, nil
}

func (t *Transactor) RunWrite(ctx context.Context, fn func(context.Context, ports.UnitOfWork) error) error {
	if t == nil || t.db == nil {
		return errors.New("SQLite database must not be nil")
	}
	if fn == nil {
		return errors.New("SQLite write callback must not be nil")
	}
	return t.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		return fn(ctx, unitOfWork{tx: tx})
	})
}

var (
	_ ports.UnitOfWork = unitOfWork{}
	_ ports.Transactor = (*Transactor)(nil)
)
