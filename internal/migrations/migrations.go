// Package migrations owns the embedded SQLite schema migration catalog and runner.
package migrations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/domain"
)

//go:embed sql/001_initial_schema.sql
var initialSchemaSQL string

//go:embed sql/002_search_index_triggers.sql
var searchIndexTriggersSQL string

//go:embed sql/003_review_workflow.sql
var reviewWorkflowSQL string

//go:embed sql/004_review_context.sql
var reviewContextSQL string

//go:embed sql/005_agent_session_handles.sql
var agentSessionHandlesSQL string

//go:embed sql/006_search_index_review_title_sync.sql
var searchIndexReviewTitleSyncSQL string

//go:embed sql/007_fixed_width_timestamps.sql
var fixedWidthTimestampsSQL string

//go:embed sql/008_unify_event_log.sql
var unifyEventLogSQL string

//go:embed sql/009_workflow_gates.sql
var workflowGatesSQL string

//go:embed sql/010_gate_evidence.sql
var gateEvidenceSQL string

//go:embed sql/011_reservations.sql
var reservationsSQL string

//go:embed sql/012_review_purpose_approvals.sql
var reviewPurposeApprovalsSQL string

//go:embed sql/013_search_index_reservations.sql
var searchIndexReservationsSQL string

//go:embed sql/014_search_index_gates.sql
var searchIndexGatesSQL string

//go:embed sql/015_project_origin.sql
var projectOriginSQL string

//go:embed sql/016_review_target_snapshot.sql
var reviewTargetSnapshotSQL string

//go:embed sql/017_fts_identity.sql
var ftsIdentitySQL string

//go:embed sql/018_review_list_index.sql
var reviewListIndexSQL string

//go:embed sql/019_activity_order.sql
var activityOrderSQL string

//go:embed sql/020_review_staleness.sql
var reviewStalenessSQL string

//go:embed sql/021_approval_staleness.sql
var approvalStalenessSQL string

//go:embed sql/022_performance_indexes.sql
var performanceIndexesSQL string

// Tests verify this checksum against the exact embedded SQL bytes. After an
// intentional edit, regenerate it with: shasum -a 256 internal/migrations/sql/001_initial_schema.sql
const initialSchemaChecksum = "2a072c9af462f54b08026d68108b5c0f2c17e7a0eec1ff9366b9824a63ef80ef"
const searchIndexTriggersChecksum = "817957b68b07b7d393fe21718743dc64dd90aa5a0d7e8da8153ff2b35bf1a695"
const reviewWorkflowChecksum = "2377585c091c8a6603b1b5e7dfd7726e2121de08858cfbca26dd70dcad7e94e1"
const reviewContextChecksum = "0790d44675b550e7dddcb54f2a66a80aaa4da02e6462d6d54bb3620763cc76b8"
const agentSessionHandlesChecksum = "27cc3ecb71160c5d92f1e307f8e5833937b8b89614c01a41c45f56d4030da9c7"
const searchIndexReviewTitleSyncChecksum = "24d49e7fb1dd774d4303855d846004b0246a4b4f4dcea56de97733333bdf4890"
const fixedWidthTimestampsChecksum = "bf6a3613831df20df14b4a1f649980b80fd1bc6ac03cb4b23d877578b7140d4c"
const unifyEventLogChecksum = "0ef17a2f161d5d72f35993f8e80637ce8bb3306f89437df83378d302f914c957"
const workflowGatesChecksum = "8880161636fe7b99c367e706d8dde2235fd3647837b5c70076c4b2394111c2b2"
const gateEvidenceChecksum = "ca820e1992d2384f798a7e268119b36962b7dc830a02d70b10e212a4a4ba10b7"
const reservationsChecksum = "a2bc262cdf41e6f643d7daba0f5cafa19636b28cdb8c194299a17e0951437207"
const reviewPurposeApprovalsChecksum = "7babb65d28af851c17b4c791c301b2acf0ed5300ce8154eccd433a892997b126"
const searchIndexReservationsChecksum = "32816b3bbc35b56831fc70330ed0c4c53f0084bade2214cd4348bf7fc4dbf24f"
const searchIndexGatesChecksum = "cd1437f0d9013f554074aa68f3e1a11a20f7556ea5082fc35104042b5f87ea45"
const projectOriginChecksum = "27b1a4282449ad54071bd5ace3735430a5e54c0f04aac43b9870ea1d103497bb"
const reviewTargetSnapshotChecksum = "8f25f49de2ac6faac481702c13501b87c77c75eb59b7674ba48a5ad5bd074c18"
const ftsIdentityChecksum = "be12e3016458dc12785707556491bdf8f82dcbb7e84acd4cd56310e5218b720c"
const reviewListIndexChecksum = "5312406d1de72fcda7286d7fd7090470a37f177f4e0602c04dab3fadd8fb3ec5"
const activityOrderChecksum = "9deaaa37296ab7dcb060e66ab8517725853bf879eff171c3ed208d0e8018e987"
const reviewStalenessChecksum = "c9cff07d27daa02b4d6a6dc68dbcaf6405bec3770470ce5c7d39bd61d66ee736"
const approvalStalenessChecksum = "b10f54b37b537e16df4b2085a8f1590cc488ede371b65a1c1197c778ad26aadf"
const performanceIndexesChecksum = "59da06a824866c48c66092b5791a65e1a65bcf5f0663b62be66a93e2d1584151"

var (
	embeddedCatalogOnce  sync.Once
	embeddedCatalogErr   error
	migrationNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)+$`)
	embeddedCatalog      = []migration{
		{
			version:  1,
			name:     "initial_schema",
			checksum: initialSchemaChecksum,
			sql:      initialSchemaSQL,
		},
		{
			version:  2,
			name:     "search_index_triggers",
			checksum: searchIndexTriggersChecksum,
			sql:      searchIndexTriggersSQL,
		},
		{
			version:  3,
			name:     "review_workflow",
			checksum: reviewWorkflowChecksum,
			sql:      reviewWorkflowSQL,
		},
		{
			version:  4,
			name:     "review_context",
			checksum: reviewContextChecksum,
			sql:      reviewContextSQL,
		},
		{
			version:  5,
			name:     "agent_session_handles",
			checksum: agentSessionHandlesChecksum,
			sql:      agentSessionHandlesSQL,
		},
		{
			version:  6,
			name:     "search_index_review_title_sync",
			checksum: searchIndexReviewTitleSyncChecksum,
			sql:      searchIndexReviewTitleSyncSQL,
		},
		{
			version:  7,
			name:     "fixed_width_timestamps",
			checksum: fixedWidthTimestampsChecksum,
			sql:      fixedWidthTimestampsSQL,
		},
		{
			version:  8,
			name:     "unify_event_log",
			checksum: unifyEventLogChecksum,
			sql:      unifyEventLogSQL,
		},
		{
			version:  9,
			name:     "workflow_gates",
			checksum: workflowGatesChecksum,
			sql:      workflowGatesSQL,
		},
		{
			version:  10,
			name:     "gate_evidence",
			checksum: gateEvidenceChecksum,
			sql:      gateEvidenceSQL,
		},
		{
			version:  11,
			name:     "resource_reservations",
			checksum: reservationsChecksum,
			sql:      reservationsSQL,
		},
		{
			version:  12,
			name:     "review_purpose_approvals",
			checksum: reviewPurposeApprovalsChecksum,
			sql:      reviewPurposeApprovalsSQL,
		},
		{
			version:  13,
			name:     "search_index_reservations",
			checksum: searchIndexReservationsChecksum,
			sql:      searchIndexReservationsSQL,
		},
		{
			version:  14,
			name:     "search_index_gates",
			checksum: searchIndexGatesChecksum,
			sql:      searchIndexGatesSQL,
		},
		{
			version:  15,
			name:     "project_origin",
			checksum: projectOriginChecksum,
			sql:      projectOriginSQL,
		},
		{
			version:  16,
			name:     "review_target_snapshot",
			checksum: reviewTargetSnapshotChecksum,
			sql:      reviewTargetSnapshotSQL,
		},
		{
			version:  17,
			name:     "fts_identity",
			checksum: ftsIdentityChecksum,
			sql:      ftsIdentitySQL,
		},
		{
			version:  18,
			name:     "review_list_index",
			checksum: reviewListIndexChecksum,
			sql:      reviewListIndexSQL,
		},
		{
			version:  19,
			name:     "activity_order",
			checksum: activityOrderChecksum,
			sql:      activityOrderSQL,
		},
		{
			version:  20,
			name:     "review_staleness",
			checksum: reviewStalenessChecksum,
			sql:      reviewStalenessSQL,
		},
		{
			version:  21,
			name:     "approval_staleness",
			checksum: approvalStalenessChecksum,
			sql:      approvalStalenessSQL,
		},
		{
			version:  22,
			name:     "performance_indexes",
			checksum: performanceIndexesChecksum,
			sql:      performanceIndexesSQL,
		},
	}
)

// Clock supplies migration timestamps. Implementations should return UTC time;
// Migrate normalizes the value to UTC before persistence.
type Clock interface {
	Now() time.Time
}

// Result summarizes the database schema after a successful migration run.
type Result struct {
	Version int
	Applied int
}

type migration struct {
	version  int
	name     string
	checksum string
	sql      string
}

type historyRow struct {
	version   int
	name      string
	checksum  string
	appliedAt string
}

type foreignKeyViolation struct {
	table  string
	rowID  sql.NullInt64
	parent string
	fkID   int
}

// CurrentVersion returns the highest migration version embedded in this binary.
func CurrentVersion() int {
	return embeddedCatalog[len(embeddedCatalog)-1].version
}

func validateEmbeddedCatalog() error {
	embeddedCatalogOnce.Do(func() {
		embeddedCatalogErr = validateCatalog(embeddedCatalog)
	})
	return embeddedCatalogErr
}

// VerifyHistory validates the persisted migration history against the embedded
// catalog without applying migrations or otherwise modifying the database. It
// returns the current persisted version after successful verification.
func VerifyHistory(ctx context.Context, query sqlite.Queryer) (int, error) {
	if query == nil {
		return 0, migrationError(errors.New("nil migration queryer"), "migration database is required")
	}
	if err := validateEmbeddedCatalog(); err != nil {
		return 0, err
	}
	history, err := readHistory(ctx, query)
	if err != nil {
		return 0, normalizeRunError(err)
	}
	if err := validateHistory(history, embeddedCatalog); err != nil {
		return 0, normalizeRunError(err)
	}
	if len(history) == 0 {
		return 0, nil
	}
	return history[len(history)-1].version, nil
}

// Migrate verifies an unchanged schema from a consistent read snapshot.
// Pending migrations acquire the writer lock and revalidate before applying
// scripts atomically. It never downgrades a database.
func Migrate(ctx context.Context, db *sqlite.DB, clock Clock) (Result, error) {
	if err := validateEmbeddedCatalog(); err != nil {
		return Result{}, err
	}
	return runValidated(ctx, db, clock, embeddedCatalog)
}

func run(ctx context.Context, db *sqlite.DB, clock Clock, catalog []migration) (Result, error) {
	if err := validateCatalog(catalog); err != nil {
		return Result{}, err
	}
	return runValidated(ctx, db, clock, catalog)
}

func runValidated(ctx context.Context, db *sqlite.DB, clock Clock, catalog []migration) (Result, error) {
	if db == nil {
		return Result{}, migrationError(errors.New("nil SQLite database"), "migration database is required")
	}
	if clock == nil {
		return Result{}, migrationError(errors.New("nil migration clock"), "migration clock is required")
	}

	var pending bool
	var readResult Result
	err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		var exists int
		if err := query.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema
			WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&exists); err != nil {
			return migrationError(err, "cannot inspect migration history")
		}
		if exists == 0 {
			pending = true
			return nil
		}
		// One SELECT keeps history and the complete FK scan in the same
		// SQLite snapshot without acquiring BEGIN IMMEDIATE or a second Read.
		rows, err := query.QueryContext(ctx, `SELECT 0, version, name, checksum, applied_at,
			NULL, NULL, NULL, NULL FROM schema_migrations
			UNION ALL
			SELECT 1, NULL, NULL, NULL, NULL, "table", rowid, parent, fkid
			FROM pragma_foreign_key_check`)
		if err != nil {
			return migrationError(err, "cannot verify migration history and foreign keys")
		}
		defer rows.Close()

		var history []historyRow
		var violations []foreignKeyViolation
		for rows.Next() {
			var kind int
			var version sql.NullInt64
			var name, checksum, appliedAt, table, parent sql.NullString
			var rowID, fkID sql.NullInt64
			if err := rows.Scan(&kind, &version, &name, &checksum, &appliedAt,
				&table, &rowID, &parent, &fkID); err != nil {
				return migrationError(err, "cannot verify migration history and foreign keys")
			}
			switch kind {
			case 0:
				if !version.Valid || !name.Valid || !checksum.Valid || !appliedAt.Valid {
					return migrationError(errors.New("null migration history field"), "migration history is malformed")
				}
				history = append(history, historyRow{int(version.Int64), name.String, checksum.String, appliedAt.String})
			case 1:
				if !table.Valid || !parent.Valid || !fkID.Valid {
					return migrationError(errors.New("null foreign key violation field"), "cannot validate database foreign keys")
				}
				violations = append(violations, foreignKeyViolation{table.String, rowID, parent.String, int(fkID.Int64)})
			default:
				return migrationError(fmt.Errorf("unknown verification row %d", kind), "cannot verify migration history and foreign keys")
			}
		}
		if err := rows.Err(); err != nil {
			return migrationError(err, "cannot verify migration history and foreign keys")
		}
		sort.Slice(history, func(i, j int) bool { return history[i].version < history[j].version })
		if err := validateHistory(history, catalog); err != nil {
			return err
		}
		if len(history) < len(catalog) {
			pending = true
			return nil
		}
		if err := foreignKeyError(violations); err != nil {
			return err
		}
		readResult.Version = catalog[len(catalog)-1].version
		return nil
	})
	if err != nil {
		return Result{}, normalizeRunError(err)
	}
	if !pending {
		return readResult, nil
	}

	result := Result{}
	err = db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		result = Result{}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			checksum TEXT NOT NULL,
			applied_at TEXT NOT NULL
		) STRICT`); err != nil {
			return migrationError(err, "cannot bootstrap migration history")
		}

		history, err := readHistory(ctx, tx)
		if err != nil {
			return err
		}
		if err := validateHistory(history, catalog); err != nil {
			return err
		}

		for _, item := range catalog[len(history):] {
			if _, err := tx.ExecContext(ctx, item.sql); err != nil {
				return migrationError(err, fmt.Sprintf("migration %d (%s) failed", item.version, item.name))
			}
			appliedAt := clock.Now().UTC().Format(time.RFC3339Nano)
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO schema_migrations(version, name, checksum, applied_at) VALUES (?, ?, ?, ?)",
				item.version, item.name, item.checksum, appliedAt,
			); err != nil {
				return migrationError(err, fmt.Sprintf("cannot record migration %d (%s)", item.version, item.name))
			}
			result.Applied++
		}
		result.Version = catalog[len(catalog)-1].version

		return checkForeignKeys(ctx, tx)
	})
	if err != nil {
		return Result{}, normalizeRunError(err)
	}
	return result, nil
}

func validateCatalog(catalog []migration) error {
	if len(catalog) == 0 {
		return migrationError(errors.New("empty migration catalog"), "embedded migration catalog is invalid")
	}
	seenVersions := make(map[int]struct{}, len(catalog))
	seenNames := make(map[string]struct{}, len(catalog))
	for index, item := range catalog {
		expectedVersion := index + 1
		if item.version <= 0 || item.version != expectedVersion {
			return migrationError(
				fmt.Errorf("migration at index %d has version %d, expected %d", index, item.version, expectedVersion),
				"embedded migration catalog has invalid version ordering",
			)
		}
		if _, exists := seenVersions[item.version]; exists {
			return migrationError(fmt.Errorf("duplicate migration version %d", item.version), "embedded migration catalog has duplicate versions")
		}
		seenVersions[item.version] = struct{}{}
		if !migrationNamePattern.MatchString(item.name) {
			return migrationError(fmt.Errorf("invalid migration name %q", item.name), "embedded migration catalog has invalid metadata")
		}
		if _, exists := seenNames[item.name]; exists {
			return migrationError(fmt.Errorf("duplicate migration name %q", item.name), "embedded migration catalog has duplicate names")
		}
		seenNames[item.name] = struct{}{}
		if len(item.sql) == 0 {
			return migrationError(fmt.Errorf("migration %d has empty SQL", item.version), "embedded migration catalog has invalid metadata")
		}
		if !validChecksum(item.checksum) {
			return migrationError(fmt.Errorf("migration %d has malformed checksum", item.version), "embedded migration catalog has invalid metadata")
		}
		actual := sha256.Sum256([]byte(item.sql))
		if item.checksum != hex.EncodeToString(actual[:]) {
			return migrationError(fmt.Errorf("migration %d checksum does not match SQL", item.version), "embedded migration catalog checksum is invalid")
		}
	}
	return nil
}

func readHistory(ctx context.Context, tx sqlite.Queryer) ([]historyRow, error) {
	rows, err := tx.QueryContext(ctx, "SELECT version, name, checksum, applied_at FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, migrationError(err, "cannot read migration history")
	}
	defer rows.Close()

	var history []historyRow
	for rows.Next() {
		var row historyRow
		if err := rows.Scan(&row.version, &row.name, &row.checksum, &row.appliedAt); err != nil {
			return nil, migrationError(err, "migration history is malformed")
		}
		history = append(history, row)
	}
	if err := rows.Err(); err != nil {
		return nil, migrationError(err, "cannot read migration history")
	}
	return history, nil
}

func validateHistory(history []historyRow, catalog []migration) error {
	if len(history) > len(catalog) {
		return migrationError(errors.New("database migration version is newer than this binary"), "database schema is newer than this application")
	}
	for index, row := range history {
		expectedVersion := index + 1
		appliedAt, timestampErr := time.Parse(time.RFC3339Nano, row.appliedAt)
		_, offset := appliedAt.Zone()
		if row.version != expectedVersion || !validChecksum(row.checksum) || strings.TrimSpace(row.name) == "" || timestampErr != nil || offset != 0 {
			return migrationError(fmt.Errorf("malformed migration history row at index %d", index), "migration history is malformed")
		}
		item := catalog[index]
		if row.name != item.name {
			return migrationError(fmt.Errorf("migration %d name mismatch", row.version), "migration history name does not match the embedded catalog")
		}
		if row.checksum != item.checksum {
			return migrationError(fmt.Errorf("migration %d checksum mismatch", row.version), "migration history checksum does not match the embedded catalog")
		}
	}
	return nil
}

func checkForeignKeys(ctx context.Context, tx sqlite.Executor) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return migrationError(err, "cannot validate database foreign keys")
	}
	defer rows.Close()

	var violations []foreignKeyViolation
	for rows.Next() {
		var violation foreignKeyViolation
		if err := rows.Scan(&violation.table, &violation.rowID, &violation.parent, &violation.fkID); err != nil {
			return migrationError(err, "cannot validate database foreign keys")
		}
		violations = append(violations, violation)
	}
	if err := rows.Err(); err != nil {
		return migrationError(err, "cannot validate database foreign keys")
	}
	return foreignKeyError(violations)
}

func foreignKeyError(violations []foreignKeyViolation) error {
	if len(violations) == 0 {
		return nil
	}

	sort.Slice(violations, func(i, j int) bool {
		left, right := violations[i], violations[j]
		if left.table != right.table {
			return left.table < right.table
		}
		if left.rowID.Valid != right.rowID.Valid {
			return !left.rowID.Valid
		}
		if left.rowID.Int64 != right.rowID.Int64 {
			return left.rowID.Int64 < right.rowID.Int64
		}
		if left.parent != right.parent {
			return left.parent < right.parent
		}
		return left.fkID < right.fkID
	})

	details := make([]domain.Detail, 0, len(violations))
	for _, violation := range violations {
		rowID := "without-rowid"
		fieldRowID := int64(-1)
		if violation.rowID.Valid {
			rowID = fmt.Sprintf("%d", violation.rowID.Int64)
			fieldRowID = violation.rowID.Int64
		}
		details = append(details, domain.Detail{
			Field:   fmt.Sprintf("foreign_keys.%s.%020d.%s.%020d", violation.table, fieldRowID, violation.parent, violation.fkID),
			Code:    "FOREIGN_KEY_VIOLATION",
			Message: fmt.Sprintf("table=%s rowid=%s parent=%s fk_index=%d", violation.table, rowID, violation.parent, violation.fkID),
		})
	}
	return domain.NewError(domain.CodeStorageMigration, "database contains foreign key violations", false, details...)
}

func validChecksum(checksum string) bool {
	if len(checksum) != sha256.Size*2 || strings.ToLower(checksum) != checksum {
		return false
	}
	_, err := hex.DecodeString(checksum)
	return err == nil
}

func migrationError(cause error, message string) error {
	return domain.WrapError(cause, domain.CodeStorageMigration, message, false)
}

func normalizeRunError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var domainErr *domain.Error
	if errors.As(err, &domainErr) {
		switch domainErr.Code {
		case domain.CodeStorageMigration, domain.CodeStorageBusy:
			return err
		}
	}
	return migrationError(err, "database migration failed")
}
