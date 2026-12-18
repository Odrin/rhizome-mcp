package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTransactionWritePanicRollsBackAndPoolUsable(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	ctx := context.Background()
	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE transaction_panic_write (value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}

	panicValue := &struct{ name string }{"write panic"}
	recovered := any(nil)
	func() {
		defer func() { recovered = recover() }()
		_ = db.Write(ctx, func(ctx context.Context, tx Executor) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO transaction_panic_write(value) VALUES ('not committed')"); err != nil {
				return err
			}
			panic(panicValue)
		})
	}()
	if recovered != panicValue {
		t.Fatalf("panic = %v, want original panic %v", recovered, panicValue)
	}

	var count int
	if err := db.Read(ctx, func(ctx context.Context, query Queryer) error {
		return query.QueryRowContext(ctx, "SELECT count(*) FROM transaction_panic_write").Scan(&count)
	}); err != nil {
		t.Fatalf("Read() after panic rollback: %v", err)
	}
	if count != 0 {
		t.Fatalf("rows after panic rollback = %d, want 0", count)
	}
}

func TestTransactionReadSnapshotPanicRollsBackAndPoolUsable(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	db.pool.SetMaxOpenConns(1)
	ctx := context.Background()
	panicValue := &struct{ name string }{"read panic"}
	recovered := any(nil)
	func() {
		defer func() { recovered = recover() }()
		_ = db.readSnapshot(ctx, func(context.Context, Queryer) error {
			panic(panicValue)
		})
	}()
	if recovered != panicValue {
		t.Fatalf("panic = %v, want original panic %v", recovered, panicValue)
	}

	if err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		var one int
		return query.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	}); err != nil {
		t.Fatalf("readSnapshot() after read snapshot panic: %v", err)
	}
}

func TestCloseWaitsForReadSnapshotAndRejectsSelfClose(t *testing.T) {
	db := openTestDBWithoutCleanup(t, Options{})
	db.pool.SetMaxOpenConns(1)
	entered := make(chan struct{})
	release := make(chan struct{})
	selfCloseResult := make(chan error, 1)
	snapshotDone := make(chan error, 1)
	go func() {
		snapshotDone <- db.readSnapshot(context.Background(), func(ctx context.Context, _ Queryer) error {
			close(entered)
			selfCloseResult <- db.Close(ctx)
			<-release
			return nil
		})
	}()
	<-entered

	select {
	case err := <-selfCloseResult:
		if err == nil || !strings.Contains(err.Error(), "cannot close SQLite database inside") {
			t.Fatalf("Close() inside snapshot error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("nested snapshot self-close remained blocked")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- db.Close(context.Background()) }()
	deadline := time.Now().Add(time.Second)
	for {
		db.mu.Lock()
		closed := db.closed
		db.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close did not start")
		}
		time.Sleep(time.Millisecond)
	}

	select {
	case err := <-closeDone:
		t.Fatalf("Close returned while snapshot was active: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-snapshotDone; err != nil {
		t.Fatalf("snapshot Read() error = %v", err)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestCloseRejectsNestedCallbacksAcrossDatabases(t *testing.T) {
	for _, outerWrite := range []bool{false, true} {
		for _, innerWrite := range []bool{false, true} {
			name := fmt.Sprintf("outer_write=%t/inner_write=%t", outerWrite, innerWrite)
			t.Run(name, func(t *testing.T) {
				outer := openTestDBWithoutCleanup(t, Options{})
				inner := openTestDBWithoutCleanup(t, Options{})
				done := make(chan error, 1)
				go func() {
					runInner := func(ctx context.Context) error {
						if innerWrite {
							return inner.Write(ctx, func(ctx context.Context, _ Executor) error { return outer.Close(ctx) })
						}
						return inner.Read(ctx, func(ctx context.Context, _ Queryer) error { return outer.Close(ctx) })
					}
					if outerWrite {
						done <- outer.Write(context.Background(), func(ctx context.Context, _ Executor) error { return runInner(ctx) })
					} else {
						done <- outer.Read(context.Background(), func(ctx context.Context, _ Queryer) error { return runInner(ctx) })
					}
				}()
				select {
				case err := <-done:
					if err == nil || !strings.Contains(err.Error(), "cannot close SQLite database inside") {
						t.Fatalf("nested Close() error = %v", err)
					}
				case <-time.After(time.Second):
					t.Fatal("nested Close() deadlocked")
				}
				if err := outer.Close(context.Background()); err != nil {
					t.Fatal(err)
				}
				if err := inner.Close(context.Background()); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestTransactionCancellationRetainsRollbackFailure(t *testing.T) {
	for _, primary := range []error{context.Canceled, context.DeadlineExceeded} {
		for _, read := range []bool{false, true} {
			name := primary.Error()
			if read {
				name += "/read"
			} else {
				name += "/write"
			}
			t.Run(name, func(t *testing.T) {
				rollbackErr := errors.New("injected rollback failure")
				db := openTransactionTestDB(t, &transactionTestDriver{rollbackErr: rollbackErr})
				var err error
				if read {
					err = db.readSnapshot(context.Background(), func(context.Context, Queryer) error { return primary })
				} else {
					err = db.Write(context.Background(), func(context.Context, Executor) error { return primary })
				}
				if !errors.Is(err, primary) || !errors.Is(err, rollbackErr) {
					t.Fatalf("error = %v, want both %v and %v", err, primary, rollbackErr)
				}
			})
		}
	}
}

func TestTransactionRollbackFailureDoesNotRetryBusy(t *testing.T) {
	ctx := context.Background()
	realDB := openTestDB(t, noRetryOptions())
	first, err := realDB.pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := realDB.pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := second.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer first.ExecContext(ctx, "ROLLBACK")
	_, busyErr := second.ExecContext(ctx, "BEGIN IMMEDIATE")
	if !isLockContention(busyErr) {
		t.Fatalf("BEGIN error = %v, want SQLite lock contention", busyErr)
	}

	rollbackErr := errors.New("injected rollback failure")
	driver := &transactionTestDriver{commitErr: busyErr, rollbackErr: rollbackErr}
	db := openTransactionTestDB(t, driver)
	db.retry.delays = []time.Duration{0}
	err = db.Write(ctx, func(context.Context, Executor) error { return nil })
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("Write() error = %v, want rollback error", err)
	}
	if got := driver.snapshot().beginCalls; got != 1 {
		t.Fatalf("BEGIN calls = %d, want no retry after failed rollback", got)
	}
}

func TestTransactionCanceledContextRollsBackIndependently(t *testing.T) {
	t.Run("write", func(t *testing.T) {
		db := openTestDB(t, noRetryOptions())
		ctx, cancel := context.WithCancel(context.Background())
		if _, err := db.pool.ExecContext(context.Background(), "CREATE TABLE transaction_canceled_write (value TEXT NOT NULL)"); err != nil {
			t.Fatal(err)
		}

		err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO transaction_canceled_write(value) VALUES ('not committed')"); err != nil {
				return err
			}
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Write() error = %v, want context.Canceled", err)
		}

		var count int
		if err := db.pool.QueryRowContext(context.Background(), "SELECT count(*) FROM transaction_canceled_write").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("rows after canceled write = %d, want 0", count)
		}
	})

	t.Run("read snapshot", func(t *testing.T) {
		db := openTestDB(t, noRetryOptions())
		ctx, cancel := context.WithCancel(context.Background())
		err := db.readSnapshot(ctx, func(context.Context, Queryer) error {
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("readSnapshot() error = %v, want context.Canceled", err)
		}
		if err := db.Read(context.Background(), func(ctx context.Context, query Queryer) error {
			var one int
			return query.QueryRowContext(ctx, "SELECT 1").Scan(&one)
		}); err != nil {
			t.Fatalf("Read() after canceled snapshot: %v", err)
		}
	})
}

func TestTransactionCallbackErrorsUseDeferredRollback(t *testing.T) {
	t.Run("write", func(t *testing.T) {
		driver := &transactionTestDriver{}
		db := openTransactionTestDB(t, driver)
		primary := errors.New("write callback failed")
		err := db.writeOnce(context.Background(), func(context.Context, Executor) error {
			return primary
		})
		if !errors.Is(err, primary) {
			t.Fatalf("writeOnce() error = %v, want primary callback error", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 1 {
			t.Fatalf("ROLLBACK calls = %d, want 1", got)
		}
	})

	t.Run("read snapshot", func(t *testing.T) {
		driver := &transactionTestDriver{}
		db := openTransactionTestDB(t, driver)
		primary := errors.New("read callback failed")
		err := db.readSnapshot(context.Background(), func(context.Context, Queryer) error {
			return primary
		})
		if !errors.Is(err, primary) {
			t.Fatalf("readSnapshot() error = %v, want primary callback error", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 1 {
			t.Fatalf("ROLLBACK calls = %d, want 1", got)
		}
	})
}

func TestTransactionRollbackFailureEvictsConnection(t *testing.T) {
	t.Run("write", func(t *testing.T) {
		primary := errors.New("primary write error")
		rollbackErr := errors.New("injected rollback failure")
		driver := &transactionTestDriver{rollbackErr: rollbackErr}
		db := openTransactionTestDB(t, driver)

		err := db.writeOnce(context.Background(), func(context.Context, Executor) error {
			return primary
		})
		if !errors.Is(err, primary) {
			t.Fatalf("writeOnce() error = %v, want primary error retained", err)
		}
		if !errors.Is(err, rollbackErr) {
			t.Fatalf("writeOnce() error = %v, want rollback error joined", err)
		}
		state := driver.snapshot()
		if state.closeCalls != 1 {
			t.Fatalf("driver Close calls = %d, want 1", state.closeCalls)
		}
		if got := db.pool.Stats().OpenConnections; got != 0 {
			t.Fatalf("pool open connections = %d, want evicted connection", got)
		}
	})

	t.Run("read snapshot", func(t *testing.T) {
		primary := errors.New("primary read error")
		rollbackErr := errors.New("injected snapshot rollback failure")
		driver := &transactionTestDriver{rollbackErr: rollbackErr}
		db := openTransactionTestDB(t, driver)

		err := db.readSnapshot(context.Background(), func(context.Context, Queryer) error {
			return primary
		})
		if !errors.Is(err, primary) {
			t.Fatalf("readSnapshot() error = %v, want primary error retained", err)
		}
		if !errors.Is(err, rollbackErr) {
			t.Fatalf("readSnapshot() error = %v, want rollback error joined", err)
		}
		state := driver.snapshot()
		if state.closeCalls != 1 {
			t.Fatalf("driver Close calls = %d, want 1", state.closeCalls)
		}
		if got := db.pool.Stats().OpenConnections; got != 0 {
			t.Fatalf("pool open connections = %d, want evicted connection", got)
		}
	})

	t.Run("write panic", func(t *testing.T) {
		panicValue := errors.New("original write panic")
		driver := &transactionTestDriver{rollbackErr: errors.New("panic rollback failure")}
		db := openTransactionTestDB(t, driver)
		recovered := any(nil)
		func() {
			defer func() { recovered = recover() }()
			_ = db.writeOnce(context.Background(), func(context.Context, Executor) error {
				panic(panicValue)
			})
		}()
		if recovered != panicValue {
			t.Fatalf("panic = %v, want original panic %v", recovered, panicValue)
		}
		if got := driver.snapshot().closeCalls; got != 1 {
			t.Fatalf("driver Close calls = %d, want 1", got)
		}
	})

	t.Run("read snapshot panic", func(t *testing.T) {
		panicValue := errors.New("original read panic")
		driver := &transactionTestDriver{rollbackErr: errors.New("snapshot panic rollback failure")}
		db := openTransactionTestDB(t, driver)
		recovered := any(nil)
		func() {
			defer func() { recovered = recover() }()
			_ = db.readSnapshot(context.Background(), func(context.Context, Queryer) error {
				panic(panicValue)
			})
		}()
		if recovered != panicValue {
			t.Fatalf("panic = %v, want original panic %v", recovered, panicValue)
		}
		if got := driver.snapshot().closeCalls; got != 1 {
			t.Fatalf("driver Close calls = %d, want 1", got)
		}
	})
}

func TestTransactionCommitFailureStillRollsBack(t *testing.T) {
	t.Run("write", func(t *testing.T) {
		commitErr := errors.New("injected commit failure")
		driver := &transactionTestDriver{commitErr: commitErr}
		db := openTransactionTestDB(t, driver)
		err := db.writeOnce(context.Background(), func(context.Context, Executor) error {
			return nil
		})
		if !errors.Is(err, commitErr) {
			t.Fatalf("writeOnce() error = %v, want commit error", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 1 {
			t.Fatalf("ROLLBACK calls = %d, want 1", got)
		}
	})

	t.Run("read snapshot", func(t *testing.T) {
		commitErr := errors.New("injected snapshot commit failure")
		driver := &transactionTestDriver{commitErr: commitErr}
		db := openTransactionTestDB(t, driver)
		err := db.readSnapshot(context.Background(), func(context.Context, Queryer) error {
			return nil
		})
		if !errors.Is(err, commitErr) {
			t.Fatalf("readSnapshot() error = %v, want commit error", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 1 {
			t.Fatalf("ROLLBACK calls = %d, want 1", got)
		}
	})
}

func TestTransactionNoRollbackAfterBeginFailureOrCommitSuccess(t *testing.T) {
	t.Run("begin failure", func(t *testing.T) {
		beginErr := errors.New("injected begin failure")
		driver := &transactionTestDriver{beginErr: beginErr}
		db := openTransactionTestDB(t, driver)
		if err := db.writeOnce(context.Background(), func(context.Context, Executor) error { return nil }); !errors.Is(err, beginErr) {
			t.Fatalf("writeOnce() error = %v, want begin error", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 0 {
			t.Fatalf("ROLLBACK calls = %d, want 0", got)
		}
	})

	t.Run("read begin failure", func(t *testing.T) {
		beginErr := errors.New("injected snapshot begin failure")
		driver := &transactionTestDriver{beginErr: beginErr}
		db := openTransactionTestDB(t, driver)
		if err := db.readSnapshot(context.Background(), func(context.Context, Queryer) error { return nil }); !errors.Is(err, beginErr) {
			t.Fatalf("readSnapshot() error = %v, want begin error", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 0 {
			t.Fatalf("ROLLBACK calls = %d, want 0", got)
		}
	})

	t.Run("commit success", func(t *testing.T) {
		driver := &transactionTestDriver{}
		db := openTransactionTestDB(t, driver)
		if err := db.writeOnce(context.Background(), func(context.Context, Executor) error { return nil }); err != nil {
			t.Fatalf("writeOnce() error = %v", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 0 {
			t.Fatalf("ROLLBACK calls = %d, want 0", got)
		}
	})

	t.Run("read commit success", func(t *testing.T) {
		driver := &transactionTestDriver{}
		db := openTransactionTestDB(t, driver)
		if err := db.readSnapshot(context.Background(), func(context.Context, Queryer) error { return nil }); err != nil {
			t.Fatalf("readSnapshot() error = %v", err)
		}
		if got := driver.snapshot().rollbackCalls; got != 0 {
			t.Fatalf("ROLLBACK calls = %d, want 0", got)
		}
	})
}

var transactionTestDriverSequence atomic.Uint64

type transactionTestDriver struct {
	mu            sync.Mutex
	beginErr      error
	commitErr     error
	rollbackErr   error
	beginCalls    int
	commitCalls   int
	rollbackCalls int
	closeCalls    int
}

type transactionTestState struct {
	beginCalls    int
	commitCalls   int
	rollbackCalls int
	closeCalls    int
}

func (d *transactionTestDriver) snapshot() transactionTestState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return transactionTestState{
		beginCalls: d.beginCalls, commitCalls: d.commitCalls,
		rollbackCalls: d.rollbackCalls, closeCalls: d.closeCalls,
	}
}

func (d *transactionTestDriver) Open(string) (driver.Conn, error) {
	return &transactionTestConn{driver: d}, nil
}

type transactionTestConn struct {
	driver *transactionTestDriver
}

func (c *transactionTestConn) Prepare(query string) (driver.Stmt, error) {
	return &transactionTestStmt{query: query}, nil
}

func (c *transactionTestConn) Close() error {
	c.driver.mu.Lock()
	c.driver.closeCalls++
	c.driver.mu.Unlock()
	return nil
}

func (c *transactionTestConn) Begin() (driver.Tx, error) {
	return &transactionTestTx{}, nil
}

func (c *transactionTestConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	normalized := strings.ToUpper(strings.TrimSpace(query))
	c.driver.mu.Lock()
	defer c.driver.mu.Unlock()
	switch {
	case normalized == "BEGIN" || normalized == "BEGIN IMMEDIATE":
		c.driver.beginCalls++
		if c.driver.beginErr != nil {
			return nil, c.driver.beginErr
		}
		return driver.RowsAffected(0), nil
	case normalized == "COMMIT":
		c.driver.commitCalls++
		if c.driver.commitErr != nil {
			return nil, c.driver.commitErr
		}
		return driver.RowsAffected(0), nil
	case normalized == "ROLLBACK":
		c.driver.rollbackCalls++
		if c.driver.rollbackErr != nil {
			return nil, c.driver.rollbackErr
		}
		return driver.RowsAffected(0), nil
	default:
		return driver.RowsAffected(0), nil
	}
}

type transactionTestStmt struct {
	query string
}

func (s *transactionTestStmt) Close() error  { return nil }
func (s *transactionTestStmt) NumInput() int { return -1 }
func (s *transactionTestStmt) Exec([]driver.Value) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}
func (s *transactionTestStmt) Query([]driver.Value) (driver.Rows, error) {
	return &transactionTestRows{}, nil
}

type transactionTestTx struct{}

func (*transactionTestTx) Commit() error   { return nil }
func (*transactionTestTx) Rollback() error { return nil }

type transactionTestRows struct{}

func (*transactionTestRows) Columns() []string         { return []string{"value"} }
func (*transactionTestRows) Close() error              { return nil }
func (*transactionTestRows) Next([]driver.Value) error { return nil }

func openTransactionTestDB(t *testing.T, driver *transactionTestDriver) *DB {
	t.Helper()
	name := fmt.Sprintf("transaction-test-%d", transactionTestDriverSequence.Add(1))
	sql.Register(name, driver)
	pool, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	db := &DB{
		pool: pool,
		retry: retryPolicy{
			delays:  []time.Duration{},
			sleeper: timerSleeper{},
		},
		writerAdmission: make(chan struct{}, 1),
	}
	db.writerAdmission <- struct{}{}
	t.Cleanup(func() { _ = pool.Close() })
	return db
}
