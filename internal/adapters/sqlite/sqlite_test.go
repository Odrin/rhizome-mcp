package sqlite

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
	"modernc.org/sqlite/vfs"
)

func TestDataSourceNameUsesValidFileURI(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "POSIX",
			path: "/tmp/rhizome data/tasks.db",
			want: "file:///tmp/rhizome%20data/tasks.db",
		},
		{
			name: "Windows drive",
			path: "D:/work/rhizome data/tasks.db",
			want: "file:///D:/work/rhizome%20data/tasks.db",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := dataSourceName(test.path)
			parsed, err := url.Parse(got)
			if err != nil {
				t.Fatalf("url.Parse(%q): %v", got, err)
			}
			if parsed.Scheme != "file" {
				t.Errorf("scheme = %q, want file", parsed.Scheme)
			}
			if parsed.Host != "" {
				t.Errorf("host = %q, want empty", parsed.Host)
			}
			if !strings.HasPrefix(got, test.want+"?") {
				t.Errorf("dataSourceName() = %q, want prefix %q", got, test.want+"?")
			}
		})
	}
}

func TestOpenConfiguresAndVerifiesSQLite(t *testing.T) {
	db := openTestDB(t, Options{})

	stats := db.pool.Stats()
	if stats.MaxOpenConnections != defaultMaxOpenConns {
		t.Fatalf("MaxOpenConnections = %d, want %d", stats.MaxOpenConnections, defaultMaxOpenConns)
	}
	if !reflect.DeepEqual(db.retry.delays, defaultRetryDelays) {
		t.Fatalf("default retry delays = %v, want %v", db.retry.delays, defaultRetryDelays)
	}

	ctx := context.Background()
	connections := make([]*sql.Conn, 0, defaultMaxOpenConns)
	for range defaultMaxOpenConns {
		conn, err := db.pool.Conn(ctx)
		if err != nil {
			t.Fatalf("Conn() error = %v", err)
		}
		connections = append(connections, conn)
	}
	defer func() {
		for _, conn := range connections {
			_ = conn.Close()
		}
	}()

	for i, conn := range connections {
		assertPragmaInt(t, conn, "foreign_keys", 1, i)
		assertPragmaInt(t, conn, "synchronous", 1, i)
		assertPragmaInt(t, conn, "busy_timeout", 5000, i)
		assertPragmaInt(t, conn, "temp_store", 2, i)
		assertPragmaInt(t, conn, "trusted_schema", 0, i)
		assertPragmaInt(t, conn, "wal_autocheckpoint", defaultAutoCheckpoint, i)
	}

	var mode string
	if err := connections[0].QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}

	for _, schema := range []string{"main", "temp"} {
		var count int
		query := "SELECT count(*) FROM " + schema + ".sqlite_schema WHERE name LIKE '__rhizome_fts5_capability_check%'"
		if err := connections[0].QueryRowContext(ctx, query).Scan(&count); err != nil {
			t.Fatalf("query %s schema artifacts: %v", schema, err)
		}
		if count != 0 {
			t.Fatalf("%s FTS capability-check artifacts = %d, want 0", schema, count)
		}
	}

	if _, err := connections[0].ExecContext(ctx, "CREATE VIRTUAL TABLE temp.test_fts USING fts5(content)"); err != nil {
		t.Fatalf("create FTS5 table: %v", err)
	}
	for _, conn := range connections {
		if err := conn.Close(); err != nil {
			t.Fatalf("close pooled connection: %v", err)
		}
	}
	connections = nil
	stats = db.pool.Stats()
	if stats.Idle != defaultMaxIdleConns {
		t.Fatalf("idle connections = %d, want %d", stats.Idle, defaultMaxIdleConns)
	}
	if stats.MaxIdleClosed != 0 || stats.MaxIdleTimeClosed != 0 || stats.MaxLifetimeClosed != 0 {
		t.Fatalf("unexpected pool closures: %+v", stats)
	}
}

func TestOpenRequiresExistingParentAndDoesNotCreateIt(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "missing")
	_, err := Open(context.Background(), filepath.Join(parent, "tasks.db"), Options{})
	assertDomainCode(t, err, domain.CodeStorageConfiguration)
	if _, statErr := os.Stat(parent); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("parent stat error = %v, want not-exist", statErr)
	}
}

func TestWriteCommitsAndRollsBack(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	ctx := context.Background()
	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE values_test (value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}

	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO values_test(value) VALUES (?)", "committed")
		return err
	}); err != nil {
		t.Fatalf("committing Write() error = %v", err)
	}

	callbackErr := errors.New("reject write")
	err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO values_test(value) VALUES (?)", "rolled back"); err != nil {
			return err
		}
		return callbackErr
	})
	if !errors.Is(err, callbackErr) {
		t.Fatalf("rollback Write() error = %v, want callback error", err)
	}

	var count int
	if err := db.pool.QueryRowContext(ctx, "SELECT count(*) FROM values_test").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("row count = %d, want 1", count)
	}
}

func TestWriteQueuedWritersLeaveReadConnectionsAvailable(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	started := make(chan struct{})
	release := make(chan struct{})
	releaseActive := sync.OnceFunc(func() { close(release) })
	defer releaseActive()
	active := make(chan error, 1)
	go func() {
		active <- db.Write(context.Background(), func(context.Context, Executor) error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started

	const queued = 16
	var wg sync.WaitGroup
	errs := make(chan error, queued)
	for range queued {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- db.Write(context.Background(), func(context.Context, Executor) error { return nil })
		}()
	}
	time.Sleep(20 * time.Millisecond)
	before := db.pool.Stats().WaitCount
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := db.Read(ctx, func(ctx context.Context, q Queryer) error {
		var value int
		return q.QueryRowContext(ctx, "SELECT 1").Scan(&value)
	}); err != nil {
		t.Fatalf("Read() behind queued writers: %v", err)
	}
	if got := db.pool.Stats().WaitCount; got != before || got != 0 {
		t.Fatalf("pool WaitCount = %d (was %d), queued writers borrowed connections", got, before)
	}
	releaseActive()
	if err := <-active; err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestWriteCancellationWaitingForAdmission(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	started := make(chan struct{})
	release := make(chan struct{})
	releaseActive := sync.OnceFunc(func() { close(release) })
	defer releaseActive()
	active := make(chan error, 1)
	go func() {
		active <- db.Write(context.Background(), func(context.Context, Executor) error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	waitingStarted := make(chan struct{})
	go func() {
		close(waitingStarted)
		waiting <- db.Write(ctx, func(context.Context, Executor) error {
			return errors.New("canceled callback ran")
		})
	}()
	<-waitingStarted
	select {
	case err := <-waiting:
		t.Fatalf("writer unexpectedly left admission queue: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-waiting:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting Write() = %v, want cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled writer did not leave admission queue")
	}
	releaseActive()
	if err := <-active; err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(context.Context, Executor) error { return nil }); err != nil {
		t.Fatalf("Write() after cancellation: %v", err)
	}
}

func TestWriteQueuedWriterDoesNotDeadlockClose(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	started := make(chan struct{})
	release := make(chan struct{})
	releaseActive := sync.OnceFunc(func() { close(release) })
	defer releaseActive()
	active := make(chan error, 1)
	go func() {
		active <- db.Write(context.Background(), func(context.Context, Executor) error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	waitCtx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		waiting <- db.Write(waitCtx, func(context.Context, Executor) error { return nil })
	}()
	closed := make(chan error, 1)
	go func() { closed <- db.Close(context.Background()) }()
	cancel()
	releaseActive()
	for name, result := range map[string]<-chan error{"active": active, "waiting": waiting, "Close": closed} {
		select {
		case err := <-result:
			if name != "waiting" && err != nil {
				t.Errorf("%s error: %v", name, err)
			}
			if name == "waiting" && err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrConnDone) && !strings.Contains(err.Error(), "database is closed") {
				t.Errorf("waiting writer error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Close or writer remained blocked")
		}
	}
}

func TestWriteRollbackAndRetryReleaseAdmission(t *testing.T) {
	var db *DB
	db = openTestDB(t, Options{RetryPolicy: &RetryPolicy{
		Delays: []time.Duration{0},
		Sleeper: SleepFunc(func(ctx context.Context, _ time.Duration) error {
			return db.Write(ctx, func(context.Context, Executor) error { return nil })
		}),
	}})
	busyErr := obtainBusyError(t, filepath.Join(t.TempDir(), "retry-admission.db"))
	attempts := 0
	if err := db.Write(context.Background(), func(context.Context, Executor) error {
		attempts++
		if attempts == 1 {
			return busyErr
		}
		return nil
	}); err != nil {
		t.Fatalf("retry Write(): %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if err := db.Write(context.Background(), func(context.Context, Executor) error {
		return errors.New("rollback")
	}); err == nil {
		t.Fatal("rollback unexpectedly succeeded")
	}
	if err := db.Write(context.Background(), func(context.Context, Executor) error { return nil }); err != nil {
		t.Fatalf("Write() after rollback: %v", err)
	}
}

func TestWriteNestedSameDatabaseFailsWithoutDeadlock(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := db.Write(ctx, func(ctx context.Context, _ Executor) error {
		nestedErr := db.Write(ctx, func(context.Context, Executor) error { return nil })
		if nestedErr == nil || !strings.Contains(nestedErr.Error(), "nested SQLite write") {
			return fmt.Errorf("nested Write() error = %v", nestedErr)
		}
		return db.Close(ctx)
	})
	if err == nil || !strings.Contains(err.Error(), "cannot close SQLite database inside") {
		t.Fatalf("Close() during Write() error = %v", err)
	}
	if err := db.Write(context.Background(), func(context.Context, Executor) error { return nil }); err != nil {
		t.Fatalf("Write() after nested rollback: %v", err)
	}
}

func TestWriteCrossProcessLockAuthority(t *testing.T) {
	if path := os.Getenv("RHIZOME_SQLITE_LOCK_TEST_PATH"); path != "" {
		pool, err := sql.Open(driverName, dataSourceName(path))
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		conn, err := pool.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
			t.Fatal(err)
		}
		fmt.Println("LOCKED")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
		return
	}

	db := openTestDB(t, noRetryOptions())
	ctx := context.Background()
	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE cross_process_lock (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	processCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(processCtx, os.Args[0], "-test.run=^TestWriteCrossProcessLockAuthority$")
	cmd.Env = append(os.Environ(), "RHIZOME_SQLITE_LOCK_TEST_PATH="+db.path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("external writer: %v", err)
		}
	}()
	if line := bufio.NewScanner(stdout); !line.Scan() || line.Text() != "LOCKED" {
		t.Fatalf("external writer did not acquire lock: %q, %v", line.Text(), line.Err())
	}

	entered := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- db.Write(ctx, func(ctx context.Context, tx Executor) error {
			close(entered)
			_, err := tx.ExecContext(ctx, "INSERT INTO cross_process_lock DEFAULT VALUES")
			return err
		})
	}()
	readCtx, stopRead := context.WithTimeout(ctx, time.Second)
	defer stopRead()
	if err := db.Read(readCtx, func(ctx context.Context, q Queryer) error {
		var count int
		return q.QueryRowContext(ctx, "SELECT count(*) FROM cross_process_lock").Scan(&count)
	}); err != nil {
		t.Fatalf("read while external writer holds lock: %v", err)
	}
	select {
	case <-entered:
		t.Fatal("local writer entered before external lock was released")
	case <-time.After(30 * time.Millisecond):
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("local Write() after external release: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("local writer did not acquire external lock after release")
	}
}

func TestReadUsesConfiguredConnectionAndPropagatesErrors(t *testing.T) {
	db := openTestDB(t, Options{})
	ctx := context.Background()

	if err := db.Read(ctx, func(ctx context.Context, query Queryer) error {
		var foreignKeys int
		if err := query.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			return err
		}
		if foreignKeys != 1 {
			t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
		}
		return nil
	}); err != nil {
		t.Fatalf("Read() error = %v", err)
	}

	want := errors.New("check failed")
	if err := db.Read(ctx, func(context.Context, Queryer) error { return want }); !errors.Is(err, want) {
		t.Fatalf("Read() error = %v, want callback error", err)
	}
	if err := db.Read(ctx, nil); err == nil {
		t.Fatal("Read(nil) error = nil")
	}
}

func TestWriteRollsBackCommitFailure(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	ctx := context.Background()
	statements := []string{
		"CREATE TABLE parents (id INTEGER PRIMARY KEY)",
		"CREATE TABLE children (parent_id INTEGER REFERENCES parents(id) DEFERRABLE INITIALLY DEFERRED)",
	}
	for _, statement := range statements {
		if _, err := db.pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO children(parent_id) VALUES (99)")
		return err
	})
	assertDomainCode(t, err, domain.CodeStorageConstraint)
	var count int
	if err := db.pool.QueryRowContext(ctx, "SELECT count(*) FROM children").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rows after failed commit = %d, want 0", count)
	}
}

func TestWriteRetriesBusyWithConfiguredDelaysAndMapsExhaustion(t *testing.T) {
	delays := []time.Duration{time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond}
	sleeper := &recordingSleeper{}
	db := openTestDB(t, Options{RetryPolicy: &RetryPolicy{Delays: delays, Sleeper: sleeper}})
	busyErr := obtainBusyError(t, filepath.Join(t.TempDir(), "busy.db"))

	attempts := 0
	err := db.Write(context.Background(), func(context.Context, Executor) error {
		attempts++
		return busyErr
	})
	assertDomainCode(t, err, domain.CodeStorageBusy)
	if attempts != len(delays)+1 {
		t.Fatalf("attempts = %d, want %d", attempts, len(delays)+1)
	}
	if got := sleeper.Delays(); !reflect.DeepEqual(got, delays) {
		t.Fatalf("retry delays = %v, want %v", got, delays)
	}
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatal("translated busy error does not preserve SQLite cause")
	}
}

func TestWriteCancellationStopsDuringRetryWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sleeper := SleepFunc(func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	})
	db := openTestDB(t, Options{RetryPolicy: &RetryPolicy{Delays: []time.Duration{time.Hour}, Sleeper: sleeper}})
	busyErr := obtainBusyError(t, filepath.Join(t.TempDir(), "busy.db"))

	attempts := 0
	err := db.Write(ctx, func(context.Context, Executor) error {
		attempts++
		return busyErr
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Write() error = %v, want context cancellation", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestWriteDoesNotRetryConstraintOrDomainError(t *testing.T) {
	sleeper := &recordingSleeper{}
	db := openTestDB(t, Options{RetryPolicy: &RetryPolicy{Delays: defaultRetryDelays, Sleeper: sleeper}})
	ctx := context.Background()
	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE unique_test (value TEXT UNIQUE)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.ExecContext(ctx, "INSERT INTO unique_test(value) VALUES ('same')"); err != nil {
		t.Fatal(err)
	}

	attempts := 0
	err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		attempts++
		_, err := tx.ExecContext(ctx, "INSERT INTO unique_test(value) VALUES ('same')")
		return err
	})
	assertDomainCode(t, err, domain.CodeStorageConstraint)
	var constraintErr *domain.Error
	if !errors.As(err, &constraintErr) || len(constraintErr.Details) != 1 ||
		constraintErr.Details[0].Code != "SQLITE_CONSTRAINT" ||
		!strings.Contains(constraintErr.Details[0].Message, "unique_test.value") {
		t.Fatalf("constraint details = %#v", err)
	}
	if attempts != 1 || len(sleeper.Delays()) != 0 {
		t.Fatalf("constraint attempts = %d, delays = %v", attempts, sleeper.Delays())
	}

	busyErr := obtainBusyError(t, filepath.Join(t.TempDir(), "busy.db"))
	wantDomain := domain.WrapError(busyErr, "BUSINESS_RULE", "business rule rejected the write", false)
	attempts = 0
	err = db.Write(ctx, func(context.Context, Executor) error {
		attempts++
		return wantDomain
	})
	assertDomainCode(t, err, "BUSINESS_RULE")
	if err.Error() != "business rule rejected the write" {
		t.Fatalf("domain error message = %q, want safe message", err.Error())
	}
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatal("joined domain error does not preserve SQLite cause")
	}
	if attempts != 1 || len(sleeper.Delays()) != 0 {
		t.Fatalf("domain attempts = %d, delays = %v", attempts, sleeper.Delays())
	}
}

func TestOpenTranslatesCorruptDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-database.db")
	if err := os.WriteFile(path, []byte("this is not SQLite"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(context.Background(), path, Options{})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatal("corrupt translation does not preserve SQLite cause")
	}
}

func TestBackupCreatesIndependentCopyFromWALData(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	ctx := context.Background()
	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE backup_test (id INTEGER PRIMARY KEY, value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.ExecContext(ctx, "INSERT INTO backup_test(value) VALUES (?)", "backup-data"); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(t.TempDir(), "backup.db")
	outputPath, err := db.Backup(ctx, output)
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	if outputPath != filepath.Clean(output) {
		t.Fatalf("Backup() output path = %q, want %q", outputPath, filepath.Clean(output))
	}

	backupDB, err := Open(ctx, outputPath, Options{})
	if err != nil {
		t.Fatalf("reopen backup database: %v", err)
	}
	defer func() {
		if err := backupDB.Close(context.Background()); err != nil {
			t.Fatalf("close backup database: %v", err)
		}
	}()

	var value string
	if err := backupDB.Read(ctx, func(ctx context.Context, query Queryer) error {
		return query.QueryRowContext(ctx, "SELECT value FROM backup_test WHERE id = 1").Scan(&value)
	}); err != nil {
		t.Fatalf("read backup data: %v", err)
	}
	if value != "backup-data" {
		t.Fatalf("backup value = %q, want backup-data", value)
	}

	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO backup_test(value) VALUES (?)", "source-data")
		return err
	}); err != nil {
		t.Fatalf("source write after backup: %v", err)
	}
	var count int
	if err := db.Read(ctx, func(ctx context.Context, query Queryer) error {
		return query.QueryRowContext(ctx, "SELECT count(*) FROM backup_test").Scan(&count)
	}); err != nil {
		t.Fatalf("read source count after backup: %v", err)
	}
	if count != 2 {
		t.Fatalf("source rows = %d, want 2", count)
	}
}

func TestBackupCheckpointRetriesBusyResult(t *testing.T) {
	delays := []time.Duration{time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond}
	sleeper := &recordingSleeper{}
	db := &DB{retry: retryPolicy{delays: delays, sleeper: sleeper}}

	attempts := 0
	err := db.retryBackupCheckpoint(context.Background(), func(context.Context) (bool, error) {
		attempts++
		return attempts < 3, nil
	})
	if err != nil {
		t.Fatalf("retryBackupCheckpoint() error = %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if got := sleeper.Delays(); !reflect.DeepEqual(got, delays[:2]) {
		t.Fatalf("retry delays = %v, want %v", got, delays[:2])
	}
}

func TestBackupCheckpointMapsBusyExhaustion(t *testing.T) {
	delays := []time.Duration{time.Millisecond, 2 * time.Millisecond}
	sleeper := &recordingSleeper{}
	db := &DB{retry: retryPolicy{delays: delays, sleeper: sleeper}}

	attempts := 0
	err := db.retryBackupCheckpoint(context.Background(), func(context.Context) (bool, error) {
		attempts++
		return true, nil
	})
	assertDomainCode(t, err, domain.CodeStorageBusy)
	if attempts != len(delays)+1 {
		t.Fatalf("attempts = %d, want %d", attempts, len(delays)+1)
	}
	if got := sleeper.Delays(); !reflect.DeepEqual(got, delays) {
		t.Fatalf("retry delays = %v, want %v", got, delays)
	}
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || !domainErr.Retryable {
		t.Fatalf("retryBackupCheckpoint() error = %v, want retryable domain error", err)
	}
}

func TestBackupCheckpointRetriesSQLiteBusyError(t *testing.T) {
	delays := []time.Duration{time.Millisecond}
	sleeper := &recordingSleeper{}
	db := &DB{retry: retryPolicy{delays: delays, sleeper: sleeper}}
	busyErr := obtainBusyError(t, filepath.Join(t.TempDir(), "backup-retry.db"))

	attempts := 0
	err := db.retryBackupCheckpoint(context.Background(), func(context.Context) (bool, error) {
		attempts++
		if attempts == 1 {
			return false, busyErr
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("retryBackupCheckpoint() error = %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if got := sleeper.Delays(); !reflect.DeepEqual(got, delays) {
		t.Fatalf("retry delays = %v, want %v", got, delays)
	}
}

func TestBackupCheckpointDoesNotRetryNonLockError(t *testing.T) {
	sleeper := &recordingSleeper{}
	db := &DB{retry: retryPolicy{delays: defaultRetryDelays, sleeper: sleeper}}
	wantErr := errors.New("checkpoint failed")

	attempts := 0
	err := db.retryBackupCheckpoint(context.Background(), func(context.Context) (bool, error) {
		attempts++
		return false, wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("retryBackupCheckpoint() error = %v, want %v", err, wantErr)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
	if got := sleeper.Delays(); len(got) != 0 {
		t.Fatalf("retry delays = %v, want none", got)
	}
}

func TestBackupCheckpointCancellationStopsRetryWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sleeper := SleepFunc(func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	})
	db := &DB{retry: retryPolicy{delays: []time.Duration{time.Hour}, sleeper: sleeper}}

	attempts := 0
	err := db.retryBackupCheckpoint(ctx, func(context.Context) (bool, error) {
		attempts++
		return true, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("retryBackupCheckpoint() error = %v, want context cancellation", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestBackupRejectsInvalidDestinationsWithoutOverwritingData(t *testing.T) {
	db := openTestDB(t, noRetryOptions())
	ctx := context.Background()
	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE backup_test (id INTEGER PRIMARY KEY, value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.ExecContext(ctx, "INSERT INTO backup_test(value) VALUES (?)", "backup-data"); err != nil {
		t.Fatal(err)
	}

	var beforeCount int
	if err := db.Read(ctx, func(ctx context.Context, query Queryer) error {
		return query.QueryRowContext(ctx, "SELECT count(*) FROM backup_test").Scan(&beforeCount)
	}); err != nil {
		t.Fatal(err)
	}

	_, err := db.Backup(ctx, db.path)
	if err == nil {
		t.Fatal("Backup() with same path unexpectedly succeeded")
	}
	assertDomainCode(t, err, domain.CodeStorageConfiguration)
	if err := db.Read(ctx, func(ctx context.Context, query Queryer) error {
		var count int
		if err := query.QueryRowContext(ctx, "SELECT count(*) FROM backup_test").Scan(&count); err != nil {
			return err
		}
		if count != beforeCount {
			t.Fatalf("source row count changed to %d, want %d", count, beforeCount)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	existingPath := filepath.Join(t.TempDir(), "existing.db")
	if err := os.WriteFile(existingPath, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = db.Backup(ctx, existingPath)
	if err == nil {
		t.Fatal("Backup() with existing path unexpectedly succeeded")
	}
	assertDomainCode(t, err, domain.CodeStorageConfiguration)
	contents, err := os.ReadFile(existingPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "existing" {
		t.Fatalf("existing output contents = %q, want %q", string(contents), "existing")
	}

	missingParent := filepath.Join(t.TempDir(), "missing", "backup.db")
	_, err = db.Backup(ctx, missingParent)
	if err == nil {
		t.Fatal("Backup() with missing parent unexpectedly succeeded")
	}
	assertDomainCode(t, err, domain.CodeStorageConfiguration)
	if _, statErr := os.Stat(filepath.Dir(missingParent)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("missing parent stat error = %v, want not-exist", statErr)
	}
}

func TestOpenTranslatesUnavailableDatabase(t *testing.T) {
	_, err := Open(context.Background(), t.TempDir(), Options{})
	assertDomainCode(t, err, domain.CodeStorageUnavailable)
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatal("unavailable translation does not preserve SQLite cause")
	}
}

func TestCloseAlwaysClosesPoolWhenCheckpointContextCanceled(t *testing.T) {
	db := openTestDBWithoutCleanup(t, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := db.Close(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Close() error = %v, want context cancellation", err)
	}
	if err := db.pool.PingContext(context.Background()); !errors.Is(err, sql.ErrConnDone) && err == nil {
		t.Fatal("pool remains usable after Close")
	}
}

func TestCloseCheckpointsAndCloses(t *testing.T) {
	db := openTestDBWithoutCleanup(t, Options{})
	if err := db.Close(context.Background()); err != nil {
		var sqliteErr *moderncsqlite.Error
		if errors.As(err, &sqliteErr) {
			t.Fatalf("Close() error = %v (SQLite code %d: %v)", err, sqliteErr.Code(), sqliteErr)
		}
		t.Fatalf("Close() error = %v", err)
	}
	if err := db.pool.Ping(); err == nil {
		t.Fatal("pool remains usable after Close")
	}
}

func TestCloseWaitsForActiveReadAndRejectsNewRead(t *testing.T) {
	db := openTestDBWithoutCleanup(t, Options{})
	entered := make(chan struct{})
	release := make(chan struct{})
	readDone := make(chan error, 1)
	go func() {
		readDone <- db.Read(context.Background(), func(context.Context, Queryer) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered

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

	callbackRan := false
	err := db.Read(context.Background(), func(context.Context, Queryer) error {
		callbackRan = true
		return nil
	})
	if err == nil {
		t.Fatal("Read() after Close started unexpectedly succeeded")
	}
	if callbackRan {
		t.Fatal("Read callback ran after Close started")
	}

	close(release)
	if err := <-readDone; err != nil {
		t.Fatalf("active Read() error = %v", err)
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not finish after active Read returned")
	}
}

func TestCloseRejectsSelfCloseFromReadCallback(t *testing.T) {
	db := openTestDB(t, Options{})
	err := db.Read(context.Background(), func(ctx context.Context, _ Queryer) error {
		return db.Close(ctx)
	})
	if err == nil || !strings.Contains(err.Error(), "cannot close SQLite database inside") {
		t.Fatalf("Close() inside Read() error = %v", err)
	}
	if err := db.Read(context.Background(), func(ctx context.Context, query Queryer) error {
		var one int
		return query.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	}); err != nil {
		t.Fatalf("Read() after callback self-close: %v", err)
	}
}

func TestCloseWaitsForActiveWrite(t *testing.T) {
	db := openTestDBWithoutCleanup(t, Options{})
	entered, release := make(chan struct{}), make(chan struct{})
	writeDone, closeDone := make(chan error, 1), make(chan error, 1)
	go func() {
		writeDone <- db.Write(context.Background(), func(context.Context, Executor) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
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
		t.Fatalf("Close returned while Write was active: %v", err)
	default:
	}
	close(release)
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	if err := <-closeDone; err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentCloseWaitsForFirstPoolClose(t *testing.T) {
	db := openTestDBWithoutCleanup(t, Options{})
	entered := make(chan struct{})
	release := make(chan struct{})
	readDone := make(chan error, 1)
	go func() {
		readDone <- db.Read(context.Background(), func(context.Context, Queryer) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered

	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { first <- db.Close(context.Background()) }()
	go func() { second <- db.Close(context.Background()) }()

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
	case err := <-first:
		t.Fatalf("first Close returned while Read was active: %v", err)
	case err := <-second:
		t.Fatalf("second Close returned while Read was active: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	for name, result := range map[string]<-chan error{"first": first, "second": second} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("%s Close() error = %v", name, err)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s Close did not finish", name)
		}
	}
	if err := db.Close(context.Background()); err != nil {
		t.Fatalf("idempotent Close() error = %v", err)
	}
}

func TestBackupUsesPrivateStagingAndCleansIt(t *testing.T) {
	db := openTestDB(t, Options{})
	parent := t.TempDir()
	output := filepath.Join(parent, "backup.db")

	tempOutput, err := prepareBackupTemp(output)
	if err != nil {
		t.Fatalf("prepareBackupTemp() error = %v", err)
	}
	stagingDir := filepath.Dir(tempOutput)
	if filepath.Base(tempOutput) != "backup.db" {
		t.Fatalf("staging basename = %q, want backup.db", filepath.Base(tempOutput))
	}
	info, err := os.Stat(stagingDir)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("staging directory permissions = %o, want 700", info.Mode().Perm())
	}
	if _, err := os.Lstat(tempOutput); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixed staging file should not exist before VACUUM INTO: %v", err)
	}
	if err := os.RemoveAll(stagingDir); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Backup(context.Background(), output); err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(parent, ".rhizome-backup-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("private backup staging remains after success: %v", matches)
	}
}

func TestBackupCancellationCleansPrivateStaging(t *testing.T) {
	db := openTestDB(t, Options{})
	db.pool.SetMaxOpenConns(1)
	held, err := db.pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	parent := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := db.Backup(ctx, filepath.Join(parent, "cancelled.db"))
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		matches, err := filepath.Glob(filepath.Join(parent, ".rhizome-backup-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("backup staging was not created")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	err = <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Backup() cancellation error = %v, want context.Canceled", err)
	}
	matches, globErr := filepath.Glob(filepath.Join(parent, ".rhizome-backup-*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(matches) != 0 {
		t.Fatalf("private backup staging remains after cancellation: %v", matches)
	}
}

func TestCloseWaitsForActiveBackup(t *testing.T) {
	db := openTestDBWithoutCleanup(t, Options{})
	db.pool.SetMaxOpenConns(1)
	held, err := db.pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	parent := t.TempDir()
	backupDone, closeDone := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := db.Backup(context.Background(), filepath.Join(parent, "backup.db"))
		backupDone <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		matches, err := filepath.Glob(filepath.Join(parent, ".rhizome-backup-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("backup staging was not created")
		}
		time.Sleep(time.Millisecond)
	}
	go func() { closeDone <- db.Close(context.Background()) }()
	deadline = time.Now().Add(time.Second)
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
		t.Fatalf("Close returned while Backup was active: %v", err)
	default:
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-backupDone; err != nil {
		t.Fatal(err)
	}
	if err := <-closeDone; err != nil {
		t.Fatal(err)
	}
}

func TestProjectionErrorsPreserveStorageFailures(t *testing.T) {
	busy := obtainBusyError(t, filepath.Join(t.TempDir(), "projection-busy.db"))
	ioErr := obtainReadIOError(t)
	_, openErr := Open(context.Background(), t.TempDir(), Options{})
	var unavailable *moderncsqlite.Error
	if !errors.As(openErr, &unavailable) {
		t.Fatalf("Open() error = %v, want underlying SQLite error", openErr)
	}
	wrappers := map[string]func(error) error{
		"work context":   workContextCorrupt,
		"activity":       activityCorrupt,
		"activity field": func(err error) error { return activityCorruptField(err, "field", "INVALID") },
		"search":         searchCorrupt,
		"search field":   func(err error) error { return searchCorruptField(err, "field", "INVALID") },
		"session":        corruptSessionProjection,
		"comment":        corruptComment,
		"decision":       corruptDecision,
		"issue":          corruptIssueProjection,
		"logical field":  func(err error) error { return corruptLogicalProjectField(err, "field", "INVALID") },
		"logical value":  func(err error) error { return corruptLogicalProjectValue(err, "field") },
		"project":        corruptProjectProjection,
	}
	for name, wrap := range wrappers {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name  string
				cause error
				code  string
			}{
				{name: "busy", cause: busy, code: domain.CodeStorageBusy},
				{name: "io error", cause: ioErr, code: domain.CodeStorageUnavailable},
				{name: "unavailable", cause: unavailable, code: domain.CodeStorageUnavailable},
				{name: "invalid stored value", cause: errors.New("bad stored value"), code: domain.CodeStorageCorrupt},
			} {
				t.Run(tc.name, func(t *testing.T) {
					err := TranslateError(wrap(tc.cause))
					assertDomainCode(t, err, tc.code)
					if !errors.Is(err, tc.cause) {
						t.Fatalf("error %v lost cause %v", err, tc.cause)
					}
				})
			}
			if !isLockContention(wrap(busy)) {
				t.Fatal("SQLite busy error cannot trigger a transaction retry")
			}
			cancelled := fmt.Errorf("query failed: %w", context.Canceled)
			err := wrap(cancelled)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("error %v lost cancellation", err)
			}
			var domainErr *domain.Error
			if errors.As(err, &domainErr) && domainErr.Code == domain.CodeStorageCorrupt {
				t.Fatalf("cancellation mislabeled as corruption: %v", err)
			}
		})
	}
}

type failingSeekFS struct{ fs.FS }

func (filesystem failingSeekFS) Open(name string) (fs.File, error) {
	file, err := filesystem.FS.Open(name)
	if err != nil {
		return nil, err
	}
	return failingSeekFile{File: file}, nil
}

type failingSeekFile struct{ fs.File }

func (failingSeekFile) Seek(int64, int) (int64, error) {
	return 0, errors.New("injected read failure")
}

func obtainReadIOError(t *testing.T) error {
	t.Helper()
	dir := t.TempDir()
	seed, err := sql.Open("sqlite", filepath.Join(dir, "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec("CREATE TABLE example (value TEXT)"); err != nil {
		seed.Close()
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	name, filesystem, err := vfs.New(failingSeekFS{FS: os.DirFS(dir)})
	if err != nil {
		t.Fatal(err)
	}
	defer filesystem.Close()
	db, err := sql.Open("sqlite", "file:source.db?vfs="+name)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	err = db.QueryRow("SELECT count(*) FROM example").Scan(&count)
	if code, ok := sqliteCode(err); !ok || code&0xff != sqlite3.SQLITE_IOERR {
		t.Fatalf("read error = %v, want SQLITE_IOERR", err)
	}
	return err
}

func TestProjectionScanPreservesCancellation(t *testing.T) {
	db := openTestDB(t, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	row := db.pool.QueryRowContext(ctx, "SELECT 1")
	if _, err := scanComment(row); !errors.Is(err, context.Canceled) || errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("scanComment cancellation = %v", err)
	}
	row = db.pool.QueryRowContext(ctx, "SELECT 1")
	if _, err := scanDecisionFromScanner(row); !errors.Is(err, context.Canceled) || errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("scanDecision cancellation = %v", err)
	}
}

func TestProjectionStorageErrorsAtQueryScanAndIteration(t *testing.T) {
	busy := obtainBusyError(t, filepath.Join(t.TempDir(), "projection-boundaries.db"))
	for _, testCase := range []struct {
		name  string
		cause error
		code  string
	}{
		{name: "busy", cause: busy, code: domain.CodeStorageBusy},
		{name: "io", cause: obtainReadIOError(t), code: domain.CodeStorageUnavailable},
		{name: "canceled", cause: context.Canceled},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			check := func(boundary string, err error) {
				t.Helper()
				if !errors.Is(err, testCase.cause) || errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
					t.Fatalf("%s error = %v; lost cause or mislabeled as corruption", boundary, err)
				}
				if testCase.code != "" {
					assertDomainCode(t, TranslateError(err), testCase.code)
				}
				if testCase.name == "busy" && !isLockContention(err) {
					t.Fatalf("%s error cannot trigger a retry: %v", boundary, err)
				}
			}
			_, err := scanDecisionFromScanner(projectionFaultScanner{cause: testCase.cause})
			check("scan", err)
			for _, iteration := range []bool{false, true} {
				db := sql.OpenDB(projectionFaultConnector{cause: testCase.cause, iteration: iteration})
				_, err := loadWorkContextRelations(context.Background(), db, "issue")
				if closeErr := db.Close(); closeErr != nil {
					t.Fatal(closeErr)
				}
				boundary := "query"
				if iteration {
					boundary = "iteration"
				}
				check(boundary, err)
			}
		})
	}
}

type projectionFaultScanner struct{ cause error }

func (scanner projectionFaultScanner) Scan(...any) error { return scanner.cause }

type projectionFaultConnector struct {
	cause     error
	iteration bool
}

func (connector projectionFaultConnector) Connect(context.Context) (driver.Conn, error) {
	return projectionFaultConn{projectionFaultConnector: connector}, nil
}

func (connector projectionFaultConnector) Driver() driver.Driver { return connector }
func (connector projectionFaultConnector) Open(string) (driver.Conn, error) {
	return connector.Connect(context.Background())
}

type projectionFaultConn struct{ projectionFaultConnector }

func (projectionFaultConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (projectionFaultConn) Close() error                        { return nil }
func (projectionFaultConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (conn projectionFaultConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	if !conn.iteration {
		return nil, conn.cause
	}
	return projectionFaultRows{cause: conn.cause}, nil
}

type projectionFaultRows struct{ cause error }

func (projectionFaultRows) Columns() []string              { return []string{"value"} }
func (projectionFaultRows) Close() error                   { return nil }
func (rows projectionFaultRows) Next([]driver.Value) error { return rows.cause }

func assertPragmaInt(t *testing.T, conn *sql.Conn, pragma string, want, connection int) {
	t.Helper()
	var got int
	if err := conn.QueryRowContext(context.Background(), "PRAGMA "+pragma).Scan(&got); err != nil {
		t.Fatalf("connection %d PRAGMA %s: %v", connection, pragma, err)
	}
	if got != want {
		t.Fatalf("connection %d PRAGMA %s = %d, want %d", connection, pragma, got, want)
	}
}

func openTestDB(t *testing.T, options Options) *DB {
	t.Helper()
	db := openTestDBWithoutCleanup(t, options)
	t.Cleanup(func() {
		if err := db.Close(context.Background()); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return db
}

func openTestDBWithoutCleanup(t *testing.T, options Options) *DB {
	t.Helper()
	db, err := Open(context.Background(), filepath.Join(t.TempDir(), "tasks.db"), options)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return db
}

func noRetryOptions() Options {
	return Options{RetryPolicy: &RetryPolicy{Delays: []time.Duration{}, Sleeper: SleepFunc(func(context.Context, time.Duration) error {
		return nil
	})}}
}

func assertDomainCode(t *testing.T, err error, code string) {
	t.Helper()
	if !errors.Is(err, &domain.Error{Code: code}) {
		t.Fatalf("error = %v, want domain code %s", err, code)
	}
}

type recordingSleeper struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (s *recordingSleeper) Sleep(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays = append(s.delays, delay)
	return nil
}

func (s *recordingSleeper) Delays() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.delays...)
}

func obtainBusyError(t *testing.T, path string) error {
	t.Helper()
	owner, err := sql.Open(driverName, dataSourceName(path))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	contenderDSN := dataSourceName(path) + "&_pragma=busy_timeout(0)"
	contender, err := sql.Open(driverName, contenderDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer contender.Close()

	ctx := context.Background()
	ownerConn, err := owner.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ownerConn.Close()
	if _, err := ownerConn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer ownerConn.ExecContext(context.Background(), "ROLLBACK")

	contenderConn, err := contender.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer contenderConn.Close()
	if _, err := contenderConn.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatal(err)
	}
	_, busyErr := contenderConn.ExecContext(ctx, "BEGIN IMMEDIATE")
	if busyErr == nil {
		_, _ = contenderConn.ExecContext(ctx, "ROLLBACK")
		t.Fatal("contending BEGIN IMMEDIATE unexpectedly succeeded")
	}
	if !isLockContention(busyErr) {
		t.Fatalf("contending error = %v, want BUSY or LOCKED", busyErr)
	}
	return busyErr
}

func TestTransactorRetryContractCountDoesNotDouble(t *testing.T) {
	// Verify the retry contract: when DB.Write retries the callback on BUSY,
	// an accumulator declared inside the callback starts fresh and doesn't
	// double-count. This test simulates a callback that counts items,
	// forces one BUSY error on the first attempt, and verifies the final
	// count matches a single successful run.
	delays := []time.Duration{time.Millisecond}
	sleeper := &recordingSleeper{}
	db := openTestDB(t, Options{RetryPolicy: &RetryPolicy{Delays: delays, Sleeper: sleeper}})
	ctx := context.Background()

	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE retry_test (id INTEGER PRIMARY KEY, value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.ExecContext(ctx, "INSERT INTO retry_test(value) VALUES ('item1'), ('item2')"); err != nil {
		t.Fatal(err)
	}

	busyErr := obtainBusyError(t, filepath.Join(t.TempDir(), "retry.db"))
	transactor, err := NewTransactor(db)
	if err != nil {
		t.Fatal(err)
	}

	// Track invocation count and force BUSY only on first attempt
	invoked := 0
	var countResult int
	err = transactor.RunWrite(ctx, func(ctx context.Context, uow ports.UnitOfWork) error {
		invoked++
		if invoked == 1 {
			// First invocation: return BUSY error to trigger retry
			return busyErr
		}
		// Subsequent invocations: count the rows inside the callback
		// (accumulator declared inside, so it resets on retry)
		var count int
		if err := db.pool.QueryRowContext(ctx, "SELECT COUNT(*) FROM retry_test").Scan(&count); err != nil {
			return err
		}
		countResult = count
		return nil
	})
	if err != nil {
		t.Fatalf("RunWrite() error = %v", err)
	}
	if invoked != 2 {
		t.Fatalf("invoked = %d, want 2 (initial attempt + 1 retry)", invoked)
	}
	if countResult != 2 {
		t.Fatalf("count result = %d, want 2 (not doubled to 4)", countResult)
	}
	if len(sleeper.Delays()) != 1 {
		t.Fatalf("sleep delays = %v, want 1 delay", sleeper.Delays())
	}
}

func TestTransactorRejectsNestedWritesAndNilInputs(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, noRetryOptions())
	if _, err := db.pool.ExecContext(ctx, "CREATE TABLE transactor_nested (value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	transactor, err := NewTransactor(db)
	if err != nil {
		t.Fatalf("NewTransactor() error = %v", err)
	}

	var nilTransactor *Transactor
	if err := nilTransactor.RunWrite(ctx, func(context.Context, ports.UnitOfWork) error { return nil }); err == nil {
		t.Fatal("nil *Transactor RunWrite() succeeded, want error")
	}
	if err := (&Transactor{}).RunWrite(ctx, func(context.Context, ports.UnitOfWork) error { return nil }); err == nil {
		t.Fatal("zero-value Transactor RunWrite() succeeded, want error")
	}
	if err := transactor.RunWrite(ctx, nil); err == nil {
		t.Fatal("RunWrite(nil) succeeded, want error")
	}

	const wantNestedErr = "nested SQLite write on the same database is not supported"

	t.Run("RunWrite inside RunWrite", func(t *testing.T) {
		err := transactor.RunWrite(ctx, func(ctx context.Context, _ ports.UnitOfWork) error {
			if _, err := db.pool.ExecContext(ctx, "SELECT 1"); err != nil {
				return err
			}
			return transactor.RunWrite(ctx, func(context.Context, ports.UnitOfWork) error {
				return nil
			})
		})
		if err == nil || !strings.Contains(err.Error(), wantNestedErr) {
			t.Fatalf("nested RunWrite() error = %v, want %q", err, wantNestedErr)
		}
	})

	t.Run("RunWrite inside db.Write rolls back outer write", func(t *testing.T) {
		err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO transactor_nested(value) VALUES ('outer')"); err != nil {
				return err
			}
			return transactor.RunWrite(ctx, func(context.Context, ports.UnitOfWork) error {
				return nil
			})
		})
		if err == nil || !strings.Contains(err.Error(), wantNestedErr) {
			t.Fatalf("RunWrite inside db.Write error = %v, want %q", err, wantNestedErr)
		}
		var count int
		if err := db.pool.QueryRowContext(ctx, "SELECT count(*) FROM transactor_nested").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("rows after nested RunWrite rollback = %d, want 0", count)
		}
	})

	t.Run("db.Write inside RunWrite", func(t *testing.T) {
		err := transactor.RunWrite(ctx, func(ctx context.Context, _ ports.UnitOfWork) error {
			return db.Write(ctx, func(context.Context, Executor) error {
				return nil
			})
		})
		if err == nil || !strings.Contains(err.Error(), wantNestedErr) {
			t.Fatalf("db.Write inside RunWrite error = %v, want %q", err, wantNestedErr)
		}
	})
}

func TestTransactorUnitOfWorkPrimitivesAndRollbackIsolation(t *testing.T) {
	db, nowStr := openMigratedInternalTestDB(t)
	ctx := context.Background()
	const issueID = "01ARZ3NDEKTSV4RRFFQ69G5FT0"
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at)
			VALUES (?, 1, 'task', 'Transactor primitives', 'open', 'medium', 1, ?, ?)`, issueID, nowStr, nowStr)
		return err
	}); err != nil {
		t.Fatalf("seed issue: %v", err)
	}

	transactor, err := NewTransactor(db)
	if err != nil {
		t.Fatalf("NewTransactor() error = %v", err)
	}
	identifier, err := domain.ParseIssueIdentifier(issueID)
	if err != nil {
		t.Fatalf("ParseIssueIdentifier() error = %v", err)
	}

	// Commit path: all four UnitOfWork primitives run atomically.
	requestHash := []byte{1, 2, 3, 4}
	const responseJSON = `{"ok":true}`
	var committedEventID int64
	if err := transactor.RunWrite(ctx, func(ctx context.Context, uow ports.UnitOfWork) error {
		loaded, err := uow.LoadIssueForMutation(ctx, identifier)
		if err != nil {
			return err
		}
		if loaded.ID != issueID {
			return fmt.Errorf("loaded issue id = %q, want %q", loaded.ID, issueID)
		}
		if _, _, found, err := uow.LookupIdempotency(ctx, "uow_test", "k1"); err != nil || found {
			return fmt.Errorf("initial lookup found=%t err=%v, want false, nil", found, err)
		}
		eventID, err := uow.AppendIssueEvent(ctx, &loaded.ID, "comment_added", nil, nil, []byte(`{"comment_id":"c1"}`), now)
		if err != nil {
			return err
		}
		if err := uow.StoreIdempotency(ctx, "uow_test", "k1", requestHash, []byte(responseJSON), now); err != nil {
			return err
		}
		committedEventID = eventID
		return nil
	}); err != nil {
		t.Fatalf("RunWrite(commit) error = %v", err)
	}
	if committedEventID <= 0 {
		t.Fatalf("committedEventID = %d, want > 0", committedEventID)
	}

	// Verify committed records are visible to a subsequent transaction.
	if err := transactor.RunWrite(ctx, func(ctx context.Context, uow ports.UnitOfWork) error {
		gotHash, gotJSON, found, err := uow.LookupIdempotency(ctx, "uow_test", "k1")
		if err != nil || !found {
			return fmt.Errorf("post-commit lookup found=%t err=%v, want true, nil", found, err)
		}
		if !reflect.DeepEqual(gotHash, requestHash) || gotJSON != responseJSON {
			return fmt.Errorf("post-commit record = (%v, %q), want (%v, %q)", gotHash, gotJSON, requestHash, responseJSON)
		}
		return nil
	}); err != nil {
		t.Fatalf("RunWrite(verify commit) error = %v", err)
	}

	// Rollback path: returning an error after event + idempotency writes leaves neither visible.
	sentinel := errors.New("abort transaction")
	err = transactor.RunWrite(ctx, func(ctx context.Context, uow ports.UnitOfWork) error {
		id := issueID
		if _, err := uow.AppendIssueEvent(ctx, &id, "comment_added", nil, nil, []byte(`{"comment_id":"c2"}`), now); err != nil {
			return err
		}
		if err := uow.StoreIdempotency(ctx, "uow_test", "k2", requestHash, []byte(responseJSON), now); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("RunWrite(rollback) error = %v, want %v", err, sentinel)
	}

	var eventCount, idempotencyCount int
	if err := db.Read(ctx, func(ctx context.Context, query Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM issue_events WHERE issue_id = ?`, issueID).Scan(&eventCount); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_records WHERE operation = 'uow_test' AND idempotency_key = 'k2'`).Scan(&idempotencyCount)
	}); err != nil {
		t.Fatalf("verify rollback state: %v", err)
	}
	if eventCount != 1 {
		t.Fatalf("issue_events count after rollback = %d, want 1 (only committed event)", eventCount)
	}
	if idempotencyCount != 0 {
		t.Fatalf("rolled-back idempotency_records count = %d, want 0", idempotencyCount)
	}
}
