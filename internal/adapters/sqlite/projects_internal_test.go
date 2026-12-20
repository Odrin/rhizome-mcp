package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/domain"
)

// destinationContentExemptTables are the tables that deliberately do not make
// a destination "non-empty" for logical import. Keeping them listed here
// rather than implied means adding a table to the schema forces an explicit
// decision about which side it belongs on.
var destinationContentExemptTables = map[string]string{
	"projects":              "the destination project row always exists; import updates it rather than inserting one",
	"agent_sessions":        "sessions are excluded from interchange (docs/07 §5); counting them would make any connected project look occupied",
	"idempotency_records":   "runtime replay bookkeeping, explicitly excluded (docs/07 §5)",
	"schema_migrations":     "migration state, explicitly excluded (docs/07 §5)",
	"search_index":          "a derived FTS index rebuilt from the content tables, explicitly excluded (docs/07 §5)",
	"search_index_identity": "derived FTS row identities rebuilt alongside search_index, explicitly excluded (docs/07 §5)",
}

var (
	createTablePattern = regexp.MustCompile(`(?mi)^CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_]+)`)
	dropTablePattern   = regexp.MustCompile(`(?mi)^DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?([a-z_]+)`)
	virtualPattern     = regexp.MustCompile(`(?mi)^CREATE\s+VIRTUAL\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_]+)`)
)

// TestLogicalProjectImportDestinationContentCoversEveryDurableTable is the
// ISSUE-233 drift guard. The empty-destination guard silently stopped at the
// tables that existed when logical interchange was written, so a project
// holding only workflow policies was treated as empty and imported into. A
// list that has to be maintained by hand will drift again; this test reads
// the migration SQL and fails whenever a table exists that is neither counted
// as durable destination content nor explicitly exempted above.
func TestLogicalProjectImportDestinationContentCoversEveryDurableTable(t *testing.T) {
	entries, err := filepath.Glob(filepath.Join("..", "..", "migrations", "sql", "*.sql"))
	if err != nil {
		t.Fatalf("glob migration SQL: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("found no migration SQL files to read")
	}
	sort.Strings(entries)

	live := make(map[string]struct{})
	for _, entry := range entries {
		content, err := os.ReadFile(entry)
		if err != nil {
			t.Fatalf("read %s: %v", entry, err)
		}
		text := string(content)
		for _, match := range createTablePattern.FindAllStringSubmatch(text, -1) {
			live[strings.ToLower(match[1])] = struct{}{}
		}
		for _, match := range virtualPattern.FindAllStringSubmatch(text, -1) {
			live[strings.ToLower(match[1])] = struct{}{}
		}
		for _, match := range dropTablePattern.FindAllStringSubmatch(text, -1) {
			delete(live, strings.ToLower(match[1]))
		}
	}

	counted := make(map[string]struct{}, len(logicalProjectImportDestinationContentTables))
	for _, table := range logicalProjectImportDestinationContentTables {
		if _, duplicate := counted[table]; duplicate {
			t.Fatalf("%q is listed twice as destination content", table)
		}
		counted[table] = struct{}{}
		if _, exists := live[table]; !exists {
			t.Fatalf("destination content names %q, which the migrations do not create (or later drop)", table)
		}
		if _, exempt := destinationContentExemptTables[table]; exempt {
			t.Fatalf("%q is both counted as destination content and exempted", table)
		}
	}

	for table := range live {
		if _, ok := counted[table]; ok {
			continue
		}
		if _, ok := destinationContentExemptTables[table]; ok {
			continue
		}
		t.Fatalf("table %q is neither counted as durable destination content nor exempted; "+
			"an import into a project holding only %s rows would silently merge", table, table)
	}
}

// TestLogicalProjectImportDestinationContentQueryIsOneAuthoritativeDefinition
// covers ISSUE-233 AC2: the preflight check and the in-transaction
// race-closing check must read the same definition, not two hand-maintained
// copies of it.
func TestLogicalProjectImportDestinationContentQueryIsOneAuthoritativeDefinition(t *testing.T) {
	for _, table := range logicalProjectImportDestinationContentTables {
		if !strings.Contains(logicalProjectImportDestinationContentQuery, "SELECT 1 FROM "+table) {
			t.Fatalf("destination content query does not probe %q: %s", table, logicalProjectImportDestinationContentQuery)
		}
	}
	if !strings.HasPrefix(logicalProjectImportDestinationContentQuery, "SELECT EXISTS (") {
		t.Fatalf("destination content query = %s, want an EXISTS probe", logicalProjectImportDestinationContentQuery)
	}
}

type recordingReviewQueryer struct {
	inner   Queryer
	queries []string
}

func (q *recordingReviewQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.queries = append(q.queries, query)
	return q.inner.QueryContext(ctx, query, args...)
}

func (q *recordingReviewQueryer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	q.queries = append(q.queries, query)
	return q.inner.QueryRowContext(ctx, query, args...)
}

func openMigratedInternalTestDB(t *testing.T) (*DB, string) {
	t.Helper()
	db := openTestDB(t, Options{})
	ctx := context.Background()
	entries, err := filepath.Glob(filepath.Join("..", "..", "migrations", "sql", "*.sql"))
	if err != nil || len(entries) == 0 {
		t.Fatalf("glob migrations: len=%d err=%v", len(entries), err)
	}
	sort.Strings(entries)
	for _, entry := range entries {
		content, err := os.ReadFile(entry)
		if err != nil {
			t.Fatalf("read migration %s: %v", entry, err)
		}
		if _, err := db.pool.ExecContext(ctx, string(content)); err != nil {
			t.Fatalf("apply migration %s: %v", entry, err)
		}
	}
	now := FormatStorageTime(time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC))
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, name, instructions, next_issue_number, created_at, updated_at)
			VALUES ('01ARZ3NDEKTSV4RRFFQ69G5FP0', 'internal-r4', NULL, 2, ?, ?)`, now, now)
		return err
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	return db, now
}

func TestLoadOpenReviewRequestsSnapshotSkipsFreshnessQueries(t *testing.T) {
	db, now := openMigratedInternalTestDB(t)
	ctx := context.Background()
	const (
		issueID   = "01ARZ3NDEKTSV4RRFFQ69G5FR0"
		targetID  = "01ARZ3NDEKTSV4RRFFQ69G5FR1"
		requestID = "01ARZ3NDEKTSV4RRFFQ69G5FR2"
	)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		for _, stmt := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 1, 'task', 'Board review', 'review', 'medium', 1, ?, ?)`, []any{issueID, now, now}},
			{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at) VALUES (?, ?, 1, 0, '[]', '["implementation"]', 1, ?)`, []any{targetID, issueID, now}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at) VALUES (?, ?, ?, 1, 0, '[]', '["implementation"]', 'open', 1, ?)`, []any{requestID, targetID, issueID, now}},
		} {
			if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var recorded []string
	if err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		recorder := &recordingReviewQueryer{inner: query}
		items, hasMore, err := loadOpenReviewRequestsSnapshot(ctx, recorder, 10)
		recorded = recorder.queries
		if err != nil {
			return err
		}
		if hasMore || len(items) != 1 || items[0].ID != requestID {
			t.Fatalf("items=%+v hasMore=%t", items, hasMore)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, q := range recorded {
		if strings.Contains(q, "issue_events") {
			t.Fatalf("loadOpenReviewRequestsSnapshot ran freshness query referencing issue_events: %s", q)
		}
	}

	// Mismatched target binding must still return CodeStorageCorrupt.
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE review_targets SET issue_version = 2 WHERE id = ?`, targetID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		_, _, err := loadOpenReviewRequestsSnapshot(ctx, query, 10)
		return err
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("mismatched target error = %v, want CodeStorageCorrupt", err)
	}

	// Missing issue must still return CodeIssueNotFound.
	err = db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		return validateBatchReviewTargets(ctx, query, []domain.ReviewRequest{{
			ID: requestID, IssueID: "01ARZ3NDEKTSV4RRFFQ69G5FZZ", TargetID: targetID,
			TargetIssueVersion: 1, TargetEventID: 0,
		}})
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeIssueNotFound}) {
		t.Fatalf("missing issue error = %v, want CodeIssueNotFound", err)
	}
}

func TestBatchReviewExportStalenessRunsSingleQueryWithoutTargets(t *testing.T) {
	db, now := openMigratedInternalTestDB(t)
	ctx := context.Background()
	const (
		issueID   = "01ARZ3NDEKTSV4RRFFQ69G5FE0"
		targetID  = "01ARZ3NDEKTSV4RRFFQ69G5FE1"
		reqOneID  = "01ARZ3NDEKTSV4RRFFQ69G5FE2"
		reqTwoID  = "01ARZ3NDEKTSV4RRFFQ69G5FE3"
		missingID = "01ARZ3NDEKTSV4RRFFQ69G5FE4"
	)
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		for _, stmt := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 1, 'task', 'Export stale', 'review', 'medium', 1, ?, ?)`, []any{issueID, now, now}},
			{`INSERT INTO review_targets(id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, version, created_at) VALUES (?, ?, 1, 0, '[]', '["implementation"]', 1, ?)`, []any{targetID, issueID, now}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at, known_stale, approval_stale) VALUES (?, ?, ?, 1, 0, '[]', '["implementation"]', 'approved', 1, ?, ?, 1, 0)`, []any{reqOneID, targetID, issueID, now, now}},
			{`INSERT INTO review_requests(id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, version, created_at, resolved_at, known_stale, approval_stale) VALUES (?, ?, ?, 1, 0, '[]', '["implementation"]', 'approved', 1, ?, ?, 1, 1)`, []any{reqTwoID, targetID, issueID, now, now}},
		} {
			if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	items := []domain.ReviewRequest{
		{ID: reqOneID, IssueID: issueID, TargetID: targetID, TargetIssueVersion: 1, TargetEventID: 0},
		{ID: reqTwoID, IssueID: issueID, TargetID: targetID, TargetIssueVersion: 1, TargetEventID: 0},
	}
	staleRequests := make(map[string]bool)
	staleApprovals := make(map[string]bool)
	var recorded []string
	if err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		recorder := &recordingReviewQueryer{inner: query}
		err := batchReviewExportStaleness(ctx, recorder, items, staleRequests, staleApprovals)
		recorded = recorder.queries
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(recorded) != 1 {
		t.Fatalf("batchReviewExportStaleness ran %d queries, want 1", len(recorded))
	}
	if strings.Contains(recorded[0], "review_targets") {
		t.Fatalf("batchReviewExportStaleness unexpectedly joined review_targets: %s", recorded[0])
	}
	if !staleRequests[reqOneID] || staleApprovals[reqOneID] {
		t.Fatalf("reqOne flags = (%t, %t), want (true, false)", staleRequests[reqOneID], staleApprovals[reqOneID])
	}
	if !staleRequests[reqTwoID] || !staleApprovals[reqTwoID] {
		t.Fatalf("reqTwo flags = (%t, %t), want (true, true)", staleRequests[reqTwoID], staleApprovals[reqTwoID])
	}

	// Missing request row -> CodeStorageCorrupt.
	err := db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		return batchReviewExportStaleness(ctx, query, []domain.ReviewRequest{
			{ID: missingID, IssueID: issueID, TargetID: targetID, TargetIssueVersion: 1, TargetEventID: 0},
		}, map[string]bool{}, map[string]bool{})
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeStorageCorrupt}) {
		t.Fatalf("missing request error = %v, want CodeStorageCorrupt", err)
	}

	// Missing issue row -> CodeIssueNotFound.
	err = db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		return batchReviewExportStaleness(ctx, query, []domain.ReviewRequest{
			{ID: reqOneID, IssueID: missingID, TargetID: targetID, TargetIssueVersion: 1, TargetEventID: 0},
		}, map[string]bool{}, map[string]bool{})
	})
	if !errors.Is(err, &domain.Error{Code: domain.CodeIssueNotFound}) {
		t.Fatalf("missing issue error = %v, want CodeIssueNotFound", err)
	}
}

func TestReviewTargetStaleUsesSingleQueryAndRetryLocalHead(t *testing.T) {
	db, now := openMigratedInternalTestDB(t)
	ctx := context.Background()
	const issueID = "01ARZ3NDEKTSV4RRFFQ69G5FH0"
	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, status, priority, version, created_at, updated_at) VALUES (?, 1, 'task', 'Head capture', 'review', 'medium', 1, ?, ?)`, issueID, now, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
		// Initial head is 0.
		headCtx, err := captureReviewFreshnessHead(ctx, tx)
		if err != nil {
			return err
		}
		// Advance event log inside the transaction (review_requested doesn't count as work change).
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(id, issue_id, event_type, payload, created_at, source) VALUES (5, ?, 'review_requested', '{}', ?, 'review')`, issueID, now); err != nil {
			return err
		}
		// withReviewFreshnessHead preserves the retry's captured head (0), so target=5 stays stale.
		preservedCtx, err := withReviewFreshnessHead(headCtx, tx)
		if err != nil {
			return err
		}
		recorder := &recordingReviewQueryer{inner: tx}
		stale, err := reviewTargetStale(preservedCtx, recorder, issueID, 1, 5, "")
		if err != nil {
			return err
		}
		if len(recorder.queries) != 1 {
			t.Fatalf("reviewTargetStale ran %d queries, want 1", len(recorder.queries))
		}
		if !stale {
			t.Fatal("reviewTargetStale ignored preserved pre-write head 0")
		}
		// captureReviewFreshnessHead simulates a new retry capturing the new head (5).
		retryCtx, err := captureReviewFreshnessHead(preservedCtx, tx)
		if err != nil {
			return err
		}
		staleOnRetry, err := reviewTargetStale(retryCtx, tx, issueID, 1, 5, "")
		if err != nil {
			return err
		}
		if staleOnRetry {
			t.Fatal("captureReviewFreshnessHead did not refresh head to 5 on retry")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
