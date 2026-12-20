package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

func lookupIdempotencyRecord(ctx context.Context, query Queryer, operation, key string) ([]byte, string, bool, error) {
	var hash []byte
	var response string
	err := query.QueryRowContext(ctx, `SELECT request_hash, response_json FROM idempotency_records
		WHERE operation = ? AND idempotency_key = ?`, operation, key).Scan(&hash, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	return hash, response, true, nil
}

func storeIdempotencyRecord(ctx context.Context, tx Executor, operation, key string, requestHash, responseJSON []byte, occurredAt time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO idempotency_records(
		idempotency_key, operation, request_hash, response_json, created_at
	) VALUES (?, ?, ?, ?, ?)`, key, operation, requestHash, string(responseJSON), formatStorageTime(occurredAt))
	return err
}

func idempotencyConflictError() error {
	return domain.NewError(domain.CodeIdempotencyConflict, "idempotency key was used with a different request", false,
		domain.Detail{Field: "idempotency_key", Code: domain.CodeIdempotencyConflict})
}

func corruptIdempotencyResponseError(err error) error {
	return domain.WrapError(err, domain.CodeStorageCorrupt, "stored idempotency response is invalid", false)
}

func verifyIdempotencyHash(savedHash, requestHash []byte) error {
	if !bytes.Equal(savedHash, requestHash) {
		return idempotencyConflictError()
	}
	return nil
}

func decodeIdempotencyResponse[T any](responseJSON string) (T, error) {
	var value T
	if err := json.Unmarshal([]byte(responseJSON), &value); err != nil {
		return value, corruptIdempotencyResponseError(err)
	}
	return value, nil
}

func lookupIdempotencyJSON[T any](ctx context.Context, query Queryer, operation, key string, requestHash []byte) (T, bool, error) {
	var zero T
	savedHash, savedResponse, found, err := lookupIdempotencyRecord(ctx, query, operation, key)
	if err != nil || !found {
		return zero, false, err
	}
	if err := verifyIdempotencyHash(savedHash, requestHash); err != nil {
		return zero, false, err
	}
	value, err := decodeIdempotencyResponse[T](savedResponse)
	if err != nil {
		return zero, false, err
	}
	return value, true, nil
}

func readIdempotencyJSON[T any](ctx context.Context, db *DB, operation, key string, requestHash []byte) (T, bool, error) {
	var result T
	var found bool
	err := db.Read(ctx, func(ctx context.Context, query Queryer) error {
		var lookupErr error
		result, found, lookupErr = lookupIdempotencyJSON[T](ctx, query, operation, key, requestHash)
		return lookupErr
	})
	return result, found, err
}

func storeIdempotencyJSON[T any](ctx context.Context, tx Executor, operation, key string, requestHash []byte, response T, occurredAt time.Time, encodeErrMsg string) error {
	encoded, err := json.Marshal(response)
	if err != nil {
		return domain.WrapError(err, domain.CodeStorageFailure, encodeErrMsg, false)
	}
	return storeIdempotencyRecord(ctx, tx, operation, key, requestHash, encoded, occurredAt)
}

func lookupUOWIdempotencyJSON[T any](ctx context.Context, uow ports.UnitOfWork, operation, key string, requestHash []byte) (T, bool, error) {
	var zero T
	savedHash, savedResponse, found, err := uow.LookupIdempotency(ctx, operation, key)
	if err != nil || !found {
		return zero, false, err
	}
	if err := verifyIdempotencyHash(savedHash, requestHash); err != nil {
		return zero, false, err
	}
	value, err := decodeIdempotencyResponse[T](savedResponse)
	if err != nil {
		return zero, false, err
	}
	return value, true, nil
}

func storeUOWIdempotencyJSON[T any](ctx context.Context, uow ports.UnitOfWork, operation, key string, requestHash []byte, response T, occurredAt time.Time, encodeErrMsg string) error {
	encoded, err := json.Marshal(response)
	if err != nil {
		return domain.WrapError(err, domain.CodeStorageFailure, encodeErrMsg, false)
	}
	return uow.StoreIdempotency(ctx, operation, key, requestHash, encoded, occurredAt)
}
