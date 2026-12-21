package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync/atomic"
	"time"
)

// Executor is the minimal SQL surface available to a write callback. All
// methods execute on the single connection that owns BEGIN IMMEDIATE.
type Executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Queryer is the read-only SQL surface exposed to connection-scoped checks.
// It intentionally omits ExecContext so callers cannot perform ordinary
// mutations through Read.
type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type retryPolicy struct {
	delays  []time.Duration
	sleeper Sleeper
}

type timerSleeper struct{}

type writeContextKey struct{}
type readContextKey struct{}

type writeScope struct {
	db     *DB
	parent *writeScope
	active atomic.Bool
}

type readScope struct {
	db     *DB
	parent *readScope
	active atomic.Bool
}

type rollbackFailure struct {
	err error
}

func (e *rollbackFailure) Error() string { return e.err.Error() }
func (e *rollbackFailure) Unwrap() error { return e.err }

func (timerSleeper) Sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func newRetryPolicy(policy *RetryPolicy) (retryPolicy, error) {
	if policy == nil {
		return retryPolicy{delays: append([]time.Duration(nil), defaultRetryDelays...), sleeper: timerSleeper{}}, nil
	}
	if policy.Sleeper == nil {
		return retryPolicy{}, errors.New("retry sleeper must not be nil")
	}
	delays := append([]time.Duration(nil), policy.Delays...)
	for _, delay := range delays {
		if delay < 0 {
			return retryPolicy{}, errors.New("retry delay must not be negative")
		}
	}
	return retryPolicy{delays: delays, sleeper: policy.Sleeper}, nil
}

// Write executes fn inside a short BEGIN IMMEDIATE transaction. The complete
// transaction is retried only for SQLite BUSY or LOCKED results.
func (db *DB) Write(ctx context.Context, fn func(context.Context, Executor) error) error {
	if db == nil || db.pool == nil {
		return errors.New("SQLite database must not be nil")
	}
	if fn == nil {
		return errors.New("SQLite write callback must not be nil")
	}
	if ctx == nil {
		return errors.New("context must not be nil")
	}
	for scope, _ := ctx.Value(writeContextKey{}).(*writeScope); scope != nil; scope = scope.parent {
		if scope.db == db && scope.active.Load() {
			return errors.New("nested SQLite write on the same database is not supported")
		}
	}
	if err := db.beginOperation(ctx); err != nil {
		return err
	}
	defer db.endOperation()
	for attempt := 0; ; attempt++ {
		err := db.writeOnce(ctx, fn)
		if err == nil {
			return nil
		}
		var rollbackErr *rollbackFailure
		if errors.As(err, &rollbackErr) || !isLockContention(err) || attempt >= len(db.retry.delays) {
			return TranslateError(err)
		}
		if err := db.retry.sleeper.Sleep(ctx, db.retry.delays[attempt]); err != nil {
			return err
		}
	}
}

// Read acquires one configured pooled connection and invokes fn with a
// query-only surface. Connection-local PRAGMAs can therefore be verified on
// the same connection as the other read checks.
func (db *DB) Read(ctx context.Context, fn func(context.Context, Queryer) error) error {
	if db == nil || db.pool == nil {
		return errors.New("SQLite database must not be nil")
	}
	if fn == nil {
		return errors.New("SQLite read callback must not be nil")
	}
	if ctx == nil {
		return errors.New("context must not be nil")
	}
	if err := db.beginOperation(ctx); err != nil {
		return err
	}
	defer db.endOperation()
	conn, err := db.pool.Conn(ctx)
	if err != nil {
		return TranslateError(err)
	}
	defer conn.Close()
	parent, _ := ctx.Value(readContextKey{}).(*readScope)
	scope := &readScope{db: db, parent: parent}
	scope.active.Store(true)
	callbackErr := func() error {
		defer scope.active.Store(false)
		return fn(context.WithValue(ctx, readContextKey{}, scope), conn)
	}()
	return TranslateError(callbackErr)
}

// readSnapshot executes fn in one deferred read transaction so all of its
// queries observe the same committed SQLite snapshot.
func (db *DB) readSnapshot(ctx context.Context, fn func(context.Context, Queryer) error) (retErr error) {
	if db == nil || db.pool == nil {
		return errors.New("SQLite database must not be nil")
	}
	if fn == nil {
		return errors.New("SQLite read callback must not be nil")
	}
	if ctx == nil {
		return errors.New("context must not be nil")
	}
	if err := db.beginOperation(ctx); err != nil {
		return err
	}
	defer db.endOperation()
	conn, err := db.pool.Conn(ctx)
	if err != nil {
		return TranslateError(err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return TranslateError(err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if rollbackErr := rollback(ctx, conn); rollbackErr != nil {
			retErr = errors.Join(retErr, rollbackErr)
		}
		retErr = TranslateError(retErr)
	}()
	parent, _ := ctx.Value(readContextKey{}).(*readScope)
	scope := &readScope{db: db, parent: parent}
	scope.active.Store(true)
	callbackErr := func() error {
		defer scope.active.Store(false)
		return fn(context.WithValue(ctx, readContextKey{}, scope), conn)
	}()
	if err := callbackErr; err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// readWatermarkSnapshot executes fn inside a short deferred read transaction on
// the DB's dedicated read-only watermark connection so PRAGMA data_version
// maintains a continuous external-writer signal across db.pool rotation without
// occupying a pool slot or holding an idle transaction between calls.
func (db *DB) readWatermarkSnapshot(ctx context.Context, fn func(context.Context, Queryer, uint64) error) (retErr error) {
	if db == nil || db.pool == nil {
		return errors.New("SQLite database must not be nil")
	}
	if fn == nil {
		return errors.New("SQLite read callback must not be nil")
	}
	if ctx == nil {
		return errors.New("context must not be nil")
	}
	if err := db.beginOperation(ctx); err != nil {
		return err
	}
	defer db.endOperation()

	db.watermarkMu.Lock()
	defer db.watermarkMu.Unlock()

	if db.watermarkPool == nil {
		pool, err := sql.Open(driverName, watermarkDataSourceName(db.path))
		if err != nil {
			return TranslateError(err)
		}
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)
		pool.SetConnMaxLifetime(0)
		pool.SetConnMaxIdleTime(0)
		db.watermarkPool = pool
	}
	if db.watermarkConn == nil {
		conn, err := db.watermarkPool.Conn(ctx)
		if err != nil {
			return TranslateError(err)
		}
		if db.watermarkConnOpened {
			db.watermarkConnEpoch++
		}
		db.watermarkConnOpened = true
		db.watermarkConn = conn
	}
	conn := db.watermarkConn
	epoch := db.watermarkConnEpoch
	dropConn := func() {
		if db.watermarkConn != nil {
			_ = db.watermarkConn.Close()
			db.watermarkConn = nil
		}
	}

	if _, err := conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		dropConn()
		return TranslateError(err)
	}
	parent, _ := ctx.Value(readContextKey{}).(*readScope)
	scope := &readScope{db: db, parent: parent}
	scope.active.Store(true)
	callbackErr := func() error {
		defer scope.active.Store(false)
		return fn(context.WithValue(ctx, readContextKey{}, scope), conn, epoch)
	}()
	rollbackErr := rollback(ctx, conn)
	if callbackErr != nil || rollbackErr != nil {
		dropConn()
		return TranslateError(errors.Join(callbackErr, rollbackErr))
	}
	return nil
}

func (db *DB) writeOnce(ctx context.Context, fn func(context.Context, Executor) error) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-db.writerAdmission:
	}
	defer func() { db.writerAdmission <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return err
	}
	conn, err := db.pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if rollbackErr := rollback(ctx, conn); rollbackErr != nil {
			retErr = errors.Join(retErr, &rollbackFailure{err: rollbackErr})
		}
	}()
	parent, _ := ctx.Value(writeContextKey{}).(*writeScope)
	scope := &writeScope{db: db, parent: parent}
	scope.active.Store(true)
	callbackErr := func() error {
		defer scope.active.Store(false)
		return fn(context.WithValue(ctx, writeContextKey{}, scope), conn)
	}()
	if callbackErr != nil {
		return callbackErr
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	db.writeGen.Add(1)
	return nil
}

func rollback(parent context.Context, conn *sql.Conn) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	_, err := conn.ExecContext(ctx, "ROLLBACK")
	if err != nil {
		_ = conn.Raw(func(driverConn any) error {
			return driver.ErrBadConn
		})
	}
	return err
}
