package runtime_test

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/projectconfig"
	projectruntime "rhizome-mcp/internal/runtime"
)

const (
	projectID      = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	otherProjectID = "01BX5ZZKBKACTAV9WEVGEMMVRZ"
)

var testTime = time.Date(2026, 7, 13, 12, 30, 45, 123456789, time.FixedZone("test", 3*60*60))

type fixedGenerator string

func (generator fixedGenerator) New() (string, error) { return string(generator), nil }

// BenchmarkOpenProjectDoctor exercises the CLI's project open and health
// composition against the same history sizes as BenchmarkMigrateOpen.
func BenchmarkOpenProjectDoctor(b *testing.B) {
	for _, size := range []int{10_000, 100_000, 1_000_000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			b.StopTimer()
			root := filepath.Join(b.TempDir(), "repository")
			dataRoot := filepath.Join(b.TempDir(), "data")
			if err := os.Mkdir(root, 0o700); err != nil {
				b.Fatal(err)
			}
			if err := os.Mkdir(dataRoot, 0o700); err != nil {
				b.Fatal(err)
			}
			if _, err := projectconfig.Initialize(root, fixedGenerator(projectID), dataRoot); err != nil {
				b.Fatal(err)
			}
			options := projectruntime.Options{StartingPath: root, DataRoot: dataRoot, Clock: clock.NewFakeClock(testTime)}
			project, err := projectruntime.OpenProject(context.Background(), options)
			if err != nil {
				b.Fatal(err)
			}
			path := project.DatabasePath
			if err := project.Database.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
				for start := 1; start <= size; start += 10_000 {
					if _, err := tx.ExecContext(ctx, `WITH RECURSIVE n(x) AS (
						SELECT ? UNION ALL SELECT x+1 FROM n WHERE x < ?
					) INSERT INTO issue_events(event_type, payload, created_at)
					SELECT 'fixture', '{}', '2026-01-01T00:00:00Z' FROM n`, start, min(start+9_999, size)); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				b.Fatal(err)
			}
			if err := project.Close(context.Background()); err != nil {
				b.Fatal(err)
			}

			cmd := exec.Command(os.Args[0], "-test.run=^TestRuntimeBenchmarkWriter$")
			cmd.Env = append(os.Environ(), "RHIZOME_RUNTIME_BENCH_WRITER="+path)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				b.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				b.Fatal(err)
			}
			var stderr strings.Builder
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				b.Fatal(err)
			}
			reader := bufio.NewReader(stdout)
			if ready, err := reader.ReadString('\n'); err != nil || ready != "READY\n" {
				b.Fatalf("writer readiness = %q, %v; stderr: %s", ready, err, stderr.String())
			}
			b.Cleanup(func() {
				_ = stdin.Close()
				if cmd.ProcessState == nil {
					_ = cmd.Wait()
				}
			})

			b.ReportAllocs()
			var openDuration, doctorDuration time.Duration
			b.StartTimer()
			for i := 0; i < b.N; i++ {
				start := time.Now()
				project, err := projectruntime.OpenProject(context.Background(), options)
				if err != nil {
					b.Fatal(err)
				}
				openDuration += time.Since(start)
				start = time.Now()
				report, err := project.Health(context.Background())
				doctorDuration += time.Since(start)
				if err != nil || !report.Healthy() {
					b.Fatalf("doctor report = %+v, error = %v", report, err)
				}
				if err := project.Close(context.Background()); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if err := stdin.Close(); err != nil {
				b.Fatal(err)
			}
			var samples []int64
			if err := json.NewDecoder(reader).Decode(&samples); err != nil {
				b.Fatalf("decode writer samples: %v; stderr: %s", err, stderr.String())
			}
			if err := cmd.Wait(); err != nil {
				b.Fatalf("writer exited: %v; stderr: %s", err, stderr.String())
			}
			if len(samples) == 0 {
				b.Fatal("writer did not complete any writes")
			}
			sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
			b.ReportMetric(float64(openDuration.Nanoseconds())/float64(b.N), "open_ns")
			b.ReportMetric(float64(doctorDuration.Nanoseconds())/float64(b.N), "doctor_ns")
			b.ReportMetric(float64(samples[(99*len(samples)-1)/100]), "writer_p99_ns")
			b.ReportMetric(float64(len(samples)), "writer_samples")
		})
	}
}

func TestRuntimeBenchmarkWriter(t *testing.T) {
	path := os.Getenv("RHIZOME_RUNTIME_BENCH_WRITER")
	if path == "" {
		t.Skip("benchmark subprocess only")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	fmt.Println("READY")
	stop := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, os.Stdin)
		stop <- err
		close(stop)
	}()
	samples := make([]int64, 0, 1024)
	for {
		select {
		case err := <-stop:
			if err != nil {
				t.Fatal(err)
			}
			if err := json.NewEncoder(os.Stdout).Encode(samples); err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		start := time.Now()
		if _, err := db.Exec(`UPDATE projects SET updated_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339Nano), projectID); err != nil {
			t.Fatal(err)
		}
		samples = append(samples, time.Since(start).Nanoseconds())
		select {
		case <-stop:
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestOpenProjectEndToEndFromNestedPathAndReopen(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	nested := filepath.Join(repository, "src", "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeClock := clock.NewFakeClock(testTime)

	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: nested,
		DataRoot:     dataRoot,
		Clock:        fakeClock,
	})
	if err != nil {
		t.Fatalf("OpenProject() error = %v", err)
	}
	if project.Root != repository || project.ProjectID != projectID {
		t.Fatalf("opened identity = root %q ID %q", project.Root, project.ProjectID)
	}
	if project.SchemaVersion != migrations.CurrentVersion() {
		t.Fatalf("schema version = %d, want %d", project.SchemaVersion, migrations.CurrentVersion())
	}
	if isWithin(project.DatabasePath, repository) {
		t.Fatalf("database path %q is inside repository %q", project.DatabasePath, repository)
	}
	assertProjectRow(t, project, projectID, testTime.UTC().Format(time.RFC3339Nano))
	assertHealthy(t, project)
	if err := project.Close(context.Background()); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := project.Close(context.Background()); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}

	fakeClock.Advance(time.Hour)
	reopened, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        fakeClock,
	})
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close(context.Background()) })
	assertProjectRow(t, reopened, projectID, testTime.UTC().Format(time.RFC3339Nano))

	identityBytes, err := os.ReadFile(filepath.Join(repository, projectconfig.IdentityFileName))
	if err != nil {
		t.Fatal(err)
	}
	var identity map[string]any
	if err := json.Unmarshal(identityBytes, &identity); err != nil {
		t.Fatal(err)
	}
	if len(identity) != 2 || identity["version"] != float64(1) || identity["project_id"] != projectID {
		t.Fatalf("identity contents = %#v, want only version and project_id", identity)
	}
}

func TestOpenProjectResolvesDataRootFromInputs(t *testing.T) {
	repository := filepath.Join(t.TempDir(), "repository")
	if err := os.Mkdir(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	inputs := projectconfig.PathInputs{GOOS: "darwin", HomeDir: home}
	dataRoot, err := projectconfig.ResolveDataRoot(inputs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projectconfig.Initialize(repository, fixedGenerator(projectID), dataRoot); err != nil {
		t.Fatal(err)
	}
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		PathInputs:   inputs,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = project.Close(context.Background()) })
	resolvedDataRoot, err := filepath.EvalSymlinks(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	if project.DatabasePath != filepath.Join(resolvedDataRoot, "projects", projectID, "tasks.db") {
		t.Fatalf("database path = %q", project.DatabasePath)
	}
}

func TestOpenProjectInitializesMissingDatabaseForExistingIdentity(t *testing.T) {
	repository := filepath.Join(t.TempDir(), "repository")
	if err := os.Mkdir(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	identity := "{\n  \"version\": 1,\n  \"project_id\": \"" + projectID + "\"\n}\n"
	if err := os.WriteFile(filepath.Join(repository, projectconfig.IdentityFileName), []byte(identity), 0o600); err != nil {
		t.Fatal(err)
	}
	dataRoot := filepath.Join(t.TempDir(), "application-data", "rhizome-mcp")
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		t.Fatal(err)
	}

	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatalf("OpenProject() error = %v", err)
	}
	t.Cleanup(func() { _ = project.Close(context.Background()) })

	resolvedDataRoot, err := filepath.EvalSymlinks(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	wantDatabasePath := filepath.Join(resolvedDataRoot, "projects", projectID, "tasks.db")
	if project.DatabasePath != wantDatabasePath {
		t.Fatalf("database path = %q, want %q", project.DatabasePath, wantDatabasePath)
	}
	assertProjectRow(t, project, projectID, testTime.UTC().Format(time.RFC3339Nano))
	assertHealthy(t, project)
}

func TestOpenExistingProjectOpensExistingCurrentDatabase(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	existing, err := projectruntime.OpenExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
	if err != nil {
		t.Fatalf("OpenExistingProject() error = %v", err)
	}
	t.Cleanup(func() { _ = existing.Close(context.Background()) })

	if existing.Root != "" {
		t.Fatalf("root = %q, want empty", existing.Root)
	}
	if existing.ProjectID != projectID {
		t.Fatalf("project ID = %q, want %q", existing.ProjectID, projectID)
	}
	if existing.SchemaVersion != migrations.CurrentVersion() {
		t.Fatalf("schema version = %d, want %d", existing.SchemaVersion, migrations.CurrentVersion())
	}
	if existing.DatabasePath != filepath.Join(dataRoot, "projects", projectID, "tasks.db") {
		t.Fatalf("database path = %q", existing.DatabasePath)
	}
	assertProjectRow(t, existing, projectID, testTime.UTC().Format(time.RFC3339Nano))
}

func TestOpenExistingProjectRejectsMissingDatabaseWithoutFilesystemWrites(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "application-data", "rhizome-mcp")
	databasePath, err := projectconfig.ProjectDatabasePath(dataRoot, projectID)
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(databasePath)

	_, err = projectruntime.OpenExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
	assertDomainCode(t, err, domain.CodeProjectNotFound)
	if _, statErr := os.Stat(parent); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("parent dir stat error = %v, want not-exist", statErr)
	}
	if _, statErr := os.Stat(databasePath + ".wal"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("wal stat error = %v, want not-exist", statErr)
	}
}

func TestOpenExistingProjectRejectsNonRegularAndSymlinkDatabasePaths(t *testing.T) {
	for _, tt := range []struct {
		name     string
		prepare  func(path string) error
		wantCode string
	}{
		{
			name: "symlink",
			prepare: func(path string) error {
				target := filepath.Join(t.TempDir(), "target.db")
				if err := os.WriteFile(target, []byte("target"), 0o600); err != nil {
					return err
				}
				return os.Symlink(target, path)
			},
			wantCode: domain.CodeStorageConfiguration,
		},
		{
			name:     "directory",
			prepare:  func(path string) error { return os.MkdirAll(path, 0o700) },
			wantCode: domain.CodeStorageConfiguration,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dataRoot := filepath.Join(t.TempDir(), "application-data", "rhizome-mcp")
			databasePath, err := projectconfig.ProjectDatabasePath(dataRoot, projectID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(databasePath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := tt.prepare(databasePath); err != nil {
				t.Fatal(err)
			}

			_, err = projectruntime.OpenExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
			assertDomainCode(t, err, tt.wantCode)
		})
	}
}

func TestOpenExistingProjectRejectsCorruptDatabase(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "application-data", "rhizome-mcp")
	databasePath, err := projectconfig.ProjectDatabasePath(dataRoot, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(databasePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(databasePath, []byte("not-a-database"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = projectruntime.OpenExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
	assertDomainCode(t, err, domain.CodeStorageCorrupt)
}

func TestOpenExistingProjectRejectsStaleMigrationHistoryWithoutMigrating(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	db, err := sqlite.Open(context.Background(), project.DatabasePath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var beforeRows int
	if err := db.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations").Scan(&beforeRows)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version = ?", migrations.CurrentVersion())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	_, err = projectruntime.OpenExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
	assertDomainCode(t, err, domain.CodeStorageMigration)
	if !strings.Contains(err.Error(), "stored version") || !strings.Contains(err.Error(), "expected current version") || !strings.Contains(err.Error(), "projects migrate --project-id "+projectID) {
		t.Fatalf("stale migration error = %q, want stored+expected version details and recovery command", err)
	}

	db, err = sqlite.Open(context.Background(), project.DatabasePath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.Background()) }()
	var afterRows int
	if err := db.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations").Scan(&afterRows)
	}); err != nil {
		t.Fatal(err)
	}
	if afterRows != beforeRows-1 {
		t.Fatalf("schema_migrations rows = %d, want %d", afterRows, beforeRows-1)
	}
}

func TestMigrateExistingProjectMigratesStaleProject(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	db, err := sqlite.Open(context.Background(), project.DatabasePath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		// Recreate the schema boundary before 017, not just an older history row.
		if _, err := tx.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version >= 17"); err != nil {
			return err
		}
		for _, statement := range []string{
			"DROP TABLE review_approval_staleness",
			"DROP TRIGGER issue_events_preserve_future_review_staleness",
			"DROP TRIGGER review_requests_known_stale_immutable",
			"DROP TRIGGER review_requests_approval_stale_immutable",
			"DROP INDEX idx_review_requests_unmarked_event",
			"ALTER TABLE review_requests DROP COLUMN known_stale",
			"ALTER TABLE review_requests DROP COLUMN approval_stale",
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		for _, index := range []string{
			"idx_events_issue_created_id", "idx_review_requests_issue_created_id", "idx_decisions_issue_created_id", "idx_attempts_issue_finished_id",
			"idx_review_requests_created_id", "idx_review_requests_status_created_id", "idx_review_requests_open_issue_created_id",
			"idx_artifacts_issue_created_id", "idx_attempt_notes_attempt_created_id",
		} {
			if _, err := tx.ExecContext(ctx, "DROP INDEX "+index); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE search_index_identity"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DROP TRIGGER search_index_issues_review_title_update"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	migrated, err := projectruntime.MigrateExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
	if err != nil {
		t.Fatalf("MigrateExistingProject() error = %v", err)
	}
	defer func() { _ = migrated.Close(context.Background()) }()
	if migrated.SchemaVersion != migrations.CurrentVersion() {
		t.Fatalf("schema version = %d, want %d", migrated.SchemaVersion, migrations.CurrentVersion())
	}
	assertProjectRow(t, migrated, projectID, testTime.UTC().Format(time.RFC3339Nano))
}

func TestOpenExistingProjectRejectsInvalidProjectRows(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(t *testing.T, databasePath string)
	}{
		{
			name: "zero rows",
			mutate: func(t *testing.T, databasePath string) {
				db, err := sqlite.Open(context.Background(), databasePath, sqlite.Options{})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close(context.Background()) }()
				if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
					_, err := tx.ExecContext(ctx, "DELETE FROM projects")
					return err
				}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "other project id",
			mutate: func(t *testing.T, databasePath string) {
				db, err := sqlite.Open(context.Background(), databasePath, sqlite.Options{})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close(context.Background()) }()
				if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
					_, err := tx.ExecContext(ctx, "UPDATE projects SET id = ? WHERE id = ?", otherProjectID, projectID)
					return err
				}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "multiple rows",
			mutate: func(t *testing.T, databasePath string) {
				db, err := sqlite.Open(context.Background(), databasePath, sqlite.Options{})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close(context.Background()) }()
				if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
					_, err := tx.ExecContext(ctx, "INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)", otherProjectID, testTime.UTC().Format(time.RFC3339Nano), testTime.UTC().Format(time.RFC3339Nano))
					return err
				}); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repository, dataRoot := initializeProject(t)
			project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
				StartingPath: repository,
				DataRoot:     dataRoot,
				Clock:        clock.NewFakeClock(testTime),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := project.Close(context.Background()); err != nil {
				t.Fatal(err)
			}

			tt.mutate(t, project.DatabasePath)
			_, err = projectruntime.OpenExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
			assertDomainCode(t, err, projectruntime.CodeProjectMismatch)
		})
	}
}

func TestOpenExistingProjectRejectsCancellation(t *testing.T) {
	_, dataRoot := initializeProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := projectruntime.OpenExistingProject(ctx, projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context canceled", err)
	}
}

func TestOpenExistingProjectCleansUpAfterFailure(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	db, err := sqlite.Open(context.Background(), project.DatabasePath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version = ?", migrations.CurrentVersion())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	_, err = projectruntime.OpenExistingProject(context.Background(), projectID, dataRoot, clock.NewFakeClock(testTime), sqlite.Options{})
	assertDomainCode(t, err, domain.CodeStorageMigration)

	renamed := project.DatabasePath + ".renamed"
	if err := os.Rename(project.DatabasePath, renamed); err != nil {
		if goruntime.GOOS == "windows" {
			t.Fatalf("rename after failed startup indicates leaked handle: %v", err)
		}
		t.Skipf("filesystem does not support verification rename: %v", err)
	}
	reopened, err := sqlite.Open(context.Background(), renamed, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen renamed database after startup failure: %v", err)
	}
	if err := reopened.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOpenProjectRejectsMismatchedPreseededProject(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	databasePath, err := projectconfig.ProjectDatabasePath(dataRoot, projectID)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(context.Background(), databasePath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Migrate(context.Background(), db, clock.NewFakeClock(testTime)); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		now := testTime.UTC().Format(time.RFC3339Nano)
		_, err := tx.ExecContext(ctx, "INSERT INTO projects(id, next_issue_number, created_at, updated_at) VALUES (?, 1, ?, ?)", otherProjectID, now, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	_, err = projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	assertDomainCode(t, err, projectruntime.CodeProjectMismatch)
}

func TestOpenProjectDetectsTamperedMigrationAndCleansUp(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	databasePath := project.DatabasePath
	if err := project.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	inspect, err := sql.Open("sqlite", databasePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inspect.Exec("UPDATE schema_migrations SET checksum = ?", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if err := inspect.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	assertDomainCode(t, err, domain.CodeStorageMigration)

	renamed := databasePath + ".renamed"
	if err := os.Rename(databasePath, renamed); err != nil {
		if goruntime.GOOS == "windows" {
			t.Fatalf("rename after failed startup indicates leaked handle: %v", err)
		}
		t.Skipf("filesystem does not support verification rename: %v", err)
	}
	reopened, err := sqlite.Open(context.Background(), renamed, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen renamed database after startup failure: %v", err)
	}
	if err := reopened.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOpenProjectDetectsForeignKeyCorruptionOnCurrentSchema(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	options := projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	}
	project, err := projectruntime.OpenProject(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	path := project.DatabasePath
	if err := project.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	inspect, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inspect.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect.Exec(`INSERT INTO comments(id, issue_id, content, created_at)
		VALUES ('00000000000000000000000001', '99999999999999999999999999', 'orphan', ?)`,
		testTime.UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := inspect.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = projectruntime.OpenProject(context.Background(), options)
	assertDomainCode(t, err, domain.CodeStorageMigration)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || len(domainErr.Details) != 1 ||
		domainErr.Details[0].Code != "FOREIGN_KEY_VIOLATION" {
		t.Fatalf("current-schema corruption error = %v, want FK violation detail", err)
	}
}

func TestProjectBackupCreatesValidatedBackup(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = project.Close(context.Background()) }()

	if err := project.Database.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE backup_test (id INTEGER PRIMARY KEY, value TEXT NOT NULL)"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO backup_test(value) VALUES (?)", "backup-data")
		return err
	}); err != nil {
		t.Fatalf("write backup data: %v", err)
	}

	backupPath := filepath.Join(t.TempDir(), "backup", "backup.db")
	if err := os.MkdirAll(filepath.Dir(backupPath), 0o700); err != nil {
		t.Fatal(err)
	}
	report, err := project.Backup(context.Background(), backupPath)
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	if report.SchemaVersion != migrations.CurrentVersion() {
		t.Fatalf("schema version = %d, want %d", report.SchemaVersion, migrations.CurrentVersion())
	}
	if report.OutputPath != filepath.Clean(backupPath) {
		t.Fatalf("output path = %q, want %q", report.OutputPath, filepath.Clean(backupPath))
	}

	backupDB, err := sqlite.Open(context.Background(), report.OutputPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open validation backup: %v", err)
	}
	defer func() { _ = backupDB.Close(context.Background()) }()

	var value string
	if err := backupDB.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, "SELECT value FROM backup_test WHERE id = 1").Scan(&value)
	}); err != nil {
		t.Fatalf("read backup data: %v", err)
	}
	if value != "backup-data" {
		t.Fatalf("backup value = %q, want backup-data", value)
	}

	var count int
	if err := project.Database.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, "SELECT count(*) FROM backup_test").Scan(&count)
	}); err != nil {
		t.Fatalf("source read after backup: %v", err)
	}
	if count != 1 {
		t.Fatalf("source rows = %d, want 1", count)
	}
}

func TestProjectBackupRemovesOutputOnValidationOpenFailure(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = project.Close(context.Background()) }()

	backupPath := filepath.Join(t.TempDir(), "backup", "backup.db")
	if err := os.MkdirAll(filepath.Dir(backupPath), 0o700); err != nil {
		t.Fatal(err)
	}
	project.SQLite = sqlite.Options{RetryPolicy: &sqlite.RetryPolicy{Sleeper: nil}}
	_, err = project.Backup(context.Background(), backupPath)
	if err == nil {
		t.Fatal("Backup() unexpectedly succeeded")
	}
	assertDomainCode(t, err, projectruntime.CodeProjectBackup)
	if _, statErr := os.Stat(backupPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("backup output stat error = %v, want not-exist", statErr)
	}
}

func TestPhase1ExitGate(t *testing.T) {
	repository, dataRoot := initializeProject(t)
	project, err := projectruntime.OpenProject(context.Background(), projectruntime.Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(testTime),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = project.Close(context.Background()) })

	report := assertHealthy(t, project)
	wantChecks := []string{
		"ping", "journal_mode_wal", "foreign_keys_enabled", "schema_version", "migration_history",
		"fts5", "quick_check", "foreign_key_check", "one_active_attempt_per_issue",
	}
	if len(report.Checks) != len(wantChecks) {
		t.Fatalf("health checks = %+v", report.Checks)
	}
	for index, want := range wantChecks {
		if report.Checks[index].Name != want || !report.Checks[index].Healthy {
			t.Fatalf("health check %d = %+v, want healthy %q", index, report.Checks[index], want)
		}
	}

	if err := project.Database.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		var version, historyRows, ftsRows int
		if err := query.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0), count(*) FROM schema_migrations").Scan(&version, &historyRows); err != nil {
			return err
		}
		if version != migrations.CurrentVersion() || historyRows != migrations.CurrentVersion() {
			t.Fatalf("migration version/history = %d/%d", version, historyRows)
		}
		if err := query.QueryRowContext(ctx, "SELECT count(*) FROM search_index WHERE search_index MATCH 'phaseone'").Scan(&ftsRows); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("exit-gate read checks: %v", err)
	}

	issueID := "01C2H8V5M9Q1J7K3N6P4R0T2WX"
	attemptA := "01D2H8V5M9Q1J7K3N6P4R0T2WX"
	attemptB := "01E2H8V5M9Q1J7K3N6P4R0T2WX"
	now := testTime.UTC().Format(time.RFC3339Nano)
	if err := project.Database.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO issues(
			id, sequence_no, type, title, status, priority, version, created_at, updated_at
		) VALUES (?, 1, 'task', 'exit gate', 'ready', 'medium', 1, ?, ?)`, issueID, now, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(
			id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start,
			lease_token_hash, lease_expires_at, started_at, last_heartbeat_at
		) VALUES (?, ?, 'work', 'active', 1, 0, X'01', ?, ?, ?)`, attemptA, issueID, now, now, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err = project.Database.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO work_attempts(
			id, issue_id, kind, status, issue_version_at_start, context_event_id_at_start,
			lease_token_hash, lease_expires_at, started_at, last_heartbeat_at
		) VALUES (?, ?, 'work', 'active', 1, 0, X'02', ?, ?, ?)`, attemptB, issueID, now, now, now)
		return err
	})
	assertDomainCode(t, err, domain.CodeStorageConstraint)

	// No-CGO compatibility is verified by the required command:
	// CGO_ENABLED=0 go test ./...
}

func initializeProject(t *testing.T) (string, string) {
	t.Helper()
	repository := filepath.Join(t.TempDir(), "repository")
	if err := os.Mkdir(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	dataRoot := filepath.Join(t.TempDir(), "application-data", "rhizome-mcp")
	project, err := projectconfig.Initialize(repository, fixedGenerator(projectID), dataRoot)
	if err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	return project.Root, dataRoot
}

func assertHealthy(t *testing.T, project *projectruntime.Project) projectruntime.HealthReport {
	t.Helper()
	report, err := project.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() error = %v, report = %+v", err, report)
	}
	if !report.Healthy() || report.ExpectedSchemaVersion != migrations.CurrentVersion() || report.CurrentSchemaVersion != migrations.CurrentVersion() {
		t.Fatalf("unhealthy report = %+v", report)
	}
	return report
}

func assertProjectRow(t *testing.T, project *projectruntime.Project, wantID, wantCreatedAt string) {
	t.Helper()
	if err := project.Database.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		var id, createdAt, updatedAt string
		var next int
		if err := query.QueryRowContext(ctx, "SELECT id, next_issue_number, created_at, updated_at FROM projects").Scan(&id, &next, &createdAt, &updatedAt); err != nil {
			return err
		}
		if id != wantID || next != 1 || createdAt != wantCreatedAt || updatedAt != wantCreatedAt {
			t.Fatalf("project row = %q/%d/%q/%q", id, next, createdAt, updatedAt)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertDomainCode(t *testing.T, err error, code string) {
	t.Helper()
	if !errors.Is(err, &domain.Error{Code: code}) {
		t.Fatalf("error = %v, want domain code %s", err, code)
	}
}

func isWithin(path, root string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !filepath.IsAbs(relative) && (relative == "." || len(relative) < 3 || relative[:3] != ".."+string(filepath.Separator))
}
