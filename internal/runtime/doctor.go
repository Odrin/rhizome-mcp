package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/migrations"
)

const (
	checkDatabaseWritable        = "database_writable"
	checkDataDirectoryWritable   = "data_directory_writable"
	checkFreeDiskSpace           = "free_disk_space"
	checkWALSize                 = "wal_size"
	checkExpiredActiveAttempts   = "expired_active_attempts"
	checkOrphanedReservations    = "active_reservations_without_live_attempt"
	checkReservationReleaseState = "reservation_release_state_consistency"
	checkHTTPAddress             = "http_address"
	checkPolicyPayloadShape      = "workflow_policy_payload_shape"
	checkTargetGateSnapshots     = "review_targets_without_gate_snapshot"
	checkGateEvidenceConsistency = "gate_evidence_attempt_issue_consistency"
	checkIssueTimestamps         = "issue_timestamps"
	checkIntegrity               = "integrity_check"
)

// DoctorCheck is one deterministic, named doctor verification result.
type DoctorCheck struct {
	Name    string
	Healthy bool
	Message string
}

// DoctorReport summarizes the current database and embedded schema versions.
// Checks always appear in the documented fixed order.
type DoctorReport struct {
	Full                  bool
	ExpectedSchemaVersion int
	CurrentSchemaVersion  int
	Checks                []DoctorCheck
}

// Healthy reports whether every named check passed.
func (report DoctorReport) Healthy() bool {
	for _, check := range report.Checks {
		if !check.Healthy {
			return false
		}
	}
	return true
}

// DoctorOptions carries doctor's caller-supplied inputs. HTTPAddress comes
// from the caller's already-resolved config.Config.HTTPAddress -- doctor
// itself never reads the environment or imports the config package, so it
// stays independently testable (docs/04 §15, deterministic domain time and
// external-input conventions).
type DoctorOptions struct {
	Full        bool
	HTTPAddress string
}

// Doctor runs the lightweight Phase 1 checks plus operational read-only checks.
func (project *Project) Doctor(ctx context.Context, options DoctorOptions) (DoctorReport, error) {
	report := DoctorReport{Full: options.Full, ExpectedSchemaVersion: migrations.CurrentVersion()}
	if project == nil {
		return report, domain.NewError(CodeHealthCheck, "project doctor check failed", false,
			domain.Detail{Field: checkPing, Code: "CHECK_FAILED", Message: "project is not open"})
	}

	project.mu.RLock()
	defer project.mu.RUnlock()
	if project.closed || project.Database == nil {
		return report, domain.NewError(CodeHealthCheck, "project doctor check failed", false,
			domain.Detail{Field: checkPing, Code: "CHECK_FAILED", Message: "project is closed"})
	}

	healthChecks, currentVersion, details, err := project.collectHealthChecks(ctx, report.ExpectedSchemaVersion)
	report.Checks = append(report.Checks, makeDoctorChecks(healthChecks)...)
	report.CurrentSchemaVersion = currentVersion
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return report, err
		}
		return report, domain.WrapError(err, CodeHealthCheck, "project doctor check failed", false,
			domain.Detail{Field: checkPing, Code: "CHECK_FAILED", Message: "database query failed"})
	}

	if err := project.collectOperationalChecks(ctx, &report, options.HTTPAddress); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return report, err
		}
		return report, domain.WrapError(err, CodeHealthCheck, "project doctor check failed", false,
			domain.Detail{Field: checkPing, Code: "CHECK_FAILED", Message: "database query failed"})
	}

	if len(details) != 0 {
		return report, domain.NewError(CodeHealthCheck, "project doctor check failed", false, makeDoctorDetails(report.Checks)...)
	}
	if !report.Healthy() {
		return report, domain.NewError(CodeHealthCheck, "project doctor check failed", false, makeDoctorDetails(report.Checks)...)
	}
	return report, nil
}

func makeDoctorChecks(checks []HealthCheck) []DoctorCheck {
	result := make([]DoctorCheck, 0, len(checks))
	for _, check := range checks {
		result = append(result, DoctorCheck{Name: check.Name, Healthy: check.Healthy, Message: check.Message})
	}
	return result
}

func makeDoctorDetails(checks []DoctorCheck) []domain.Detail {
	details := make([]domain.Detail, 0, len(checks))
	for _, check := range checks {
		if check.Healthy {
			continue
		}
		details = append(details, domain.Detail{Field: check.Name, Code: "CHECK_FAILED", Message: check.Message})
	}
	return details
}

func (project *Project) collectOperationalChecks(ctx context.Context, report *DoctorReport, httpAddress string) error {
	checks := []struct {
		name string
		run  func(context.Context, sqlite.Queryer) (string, error)
	}{
		{checkDatabaseWritable, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkDatabaseWritableConnection(ctx, query, project.DatabasePath)
		}},
		{checkDataDirectoryWritable, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			_ = query
			return checkDataDirectoryWritableFile(project.DatabasePath)
		}},
		{checkFreeDiskSpace, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			_ = query
			return checkFreeDiskSpaceOnPath(project.DatabasePath)
		}},
		{checkWALSize, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			_ = query
			return checkWALSizeOnPath(project.DatabasePath)
		}},
		{checkExpiredActiveAttempts, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkExpiredActiveAttemptsQuery(ctx, query, project.clock)
		}},
		{checkOrphanedReservations, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkOrphanedReservationsQuery(ctx, query, project.clock)
		}},
		{checkReservationReleaseState, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkReservationReleaseStateQuery(ctx, query)
		}},
		{checkHTTPAddress, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			_ = ctx
			_ = query
			return checkHTTPAddressConfiguration(httpAddress)
		}},
		{checkPolicyPayloadShape, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkWorkflowPolicyPayloadShapeQuery(ctx, query)
		}},
		{checkTargetGateSnapshots, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkReviewTargetGateSnapshotsQuery(ctx, query)
		}},
		{checkGateEvidenceConsistency, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkGateEvidenceConsistencyQuery(ctx, query)
		}},
		{checkIssueTimestamps, checkIssueTimestampsQuery},
	}
	if report.Full {
		checks = append(checks, struct {
			name string
			run  func(context.Context, sqlite.Queryer) (string, error)
		}{checkIntegrity, func(ctx context.Context, query sqlite.Queryer) (string, error) {
			return checkIntegrityQuery(ctx, query)
		}})
	}

	return project.Database.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		for _, item := range checks {
			message, checkErr := item.run(ctx, query)
			if checkErr == nil {
				report.Checks = append(report.Checks, DoctorCheck{Name: item.name, Healthy: true, Message: message})
				continue
			}
			if message == "" {
				message = "failed"
			}
			report.Checks = append(report.Checks, DoctorCheck{Name: item.name, Healthy: false, Message: message})
			if errors.Is(checkErr, context.Canceled) || errors.Is(checkErr, context.DeadlineExceeded) {
				return checkErr
			}
		}
		return nil
	})
}

func checkDatabaseWritableFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("database path is not a regular file")
	}
	if info.Mode().Perm()&0o222 == 0 {
		return "", errors.New("database file has no write permission bits")
	}
	if err := checkDatabaseWritableAccess(path); err != nil {
		return "", err
	}
	return "ok", nil
}

func checkDatabaseWritableConnection(ctx context.Context, query sqlite.Queryer, path string) (string, error) {
	message, err := checkDatabaseWritableFile(path)
	if err != nil {
		return message, err
	}
	var queryOnly int
	if err := query.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		return "", err
	}
	if queryOnly != 0 {
		return "", errors.New("database connection is query_only")
	}
	return "ok", nil
}

func checkDataDirectoryWritableFile(path string) (string, error) {
	parent := filepath.Dir(path)
	tmp, err := os.CreateTemp(parent, ".rhizome-doctor-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	if err := tmp.Close(); err != nil {
		return "", errors.Join(err, os.Remove(name))
	}
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return "ok", nil
}

func checkFreeDiskSpaceOnPath(path string) (string, error) {
	databaseSize, err := statFileSize(path)
	if err != nil {
		return "", err
	}
	walPath := path + "-wal"
	walSize, err := statFileSize(walPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			walSize = 0
		} else {
			return "", err
		}
	}
	required := uint64(2 * (databaseSize + walSize))
	const minRequired = 64 << 20
	if required < minRequired {
		required = minRequired
	}
	available, err := freeDiskSpace(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	if available < required {
		return "", fmt.Errorf("available=%d required=%d", available, required)
	}
	return fmt.Sprintf("available=%d required=%d", available, required), nil
}

func checkWALSizeOnPath(path string) (string, error) {
	walPath := path + "-wal"
	size, err := statFileSize(walPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			size = 0
		} else {
			return "", err
		}
	}
	if size > 100<<20 {
		return "", fmt.Errorf("wal size is %d bytes", size)
	}
	return fmt.Sprintf("size=%d", size), nil
}

func checkExpiredActiveAttemptsQuery(ctx context.Context, query sqlite.Queryer, clock clock.Clock) (string, error) {
	if clock == nil {
		return "", errors.New("project clock is unavailable")
	}
	now := clock.Now().UTC().Format(time.RFC3339Nano)
	var count int
	if err := query.QueryRowContext(ctx, `SELECT count(*) FROM work_attempts WHERE status = 'active' AND lease_expires_at <= ?`, now).Scan(&count); err != nil {
		return "", err
	}
	if count != 0 {
		return "", fmt.Errorf("expired active attempts=%d", count)
	}
	return fmt.Sprintf("count=%d", count), nil
}

func checkOrphanedReservationsQuery(ctx context.Context, query sqlite.Queryer, clock clock.Clock) (string, error) {
	if clock == nil {
		return "", errors.New("project clock is unavailable")
	}
	now := clock.Now().UTC().Format(time.RFC3339Nano)
	var count int
	if err := query.QueryRowContext(ctx, `SELECT count(*) FROM resource_reservations r
		WHERE r.status = 'active' AND (
			NOT EXISTS (SELECT 1 FROM work_attempts a WHERE a.id = r.attempt_id)
			OR EXISTS (
				SELECT 1 FROM work_attempts a
				WHERE a.id = r.attempt_id
				AND (a.status != 'active' OR a.lease_expires_at <= ?)
			)
		)`, now).Scan(&count); err != nil {
		return "", err
	}
	if count != 0 {
		return "", fmt.Errorf("active reservations without a live attempt=%d", count)
	}
	return fmt.Sprintf("count=%d", count), nil
}

func checkReservationReleaseStateQuery(ctx context.Context, query sqlite.Queryer) (string, error) {
	var count int
	if err := query.QueryRowContext(ctx, `SELECT count(*) FROM resource_reservations
		WHERE (status = 'released' AND (released_at IS NULL OR released_at = '' OR release_reason IS NULL OR release_reason = ''))
		OR (status = 'active' AND (released_at IS NOT NULL OR release_reason IS NOT NULL))`).Scan(&count); err != nil {
		return "", err
	}
	if count != 0 {
		return "", fmt.Errorf("reservations with inconsistent release state=%d", count)
	}
	return fmt.Sprintf("count=%d", count), nil
}

// checkWorkflowPolicyPayloadShapeQuery flags policy rows whose selector or
// requirements blob has the wrong JSON shape. The storage CHECK only
// enforces json_valid, so a row written around the domain (a hand-edited
// database, a partial restore) could hold a shape the gate evaluator cannot
// decode; surfacing it here turns a confusing evaluation failure into a
// located diagnostic (ISSUE-175 AC4).
func checkWorkflowPolicyPayloadShapeQuery(ctx context.Context, query sqlite.Queryer) (string, error) {
	var count int
	if err := query.QueryRowContext(ctx, `SELECT count(*) FROM workflow_policies
		WHERE json_type(selector_json) <> 'object' OR json_type(requirements_json) <> 'array'`).Scan(&count); err != nil {
		return "", err
	}
	if count != 0 {
		return "", fmt.Errorf("policies with malformed payload shape=%d", count)
	}
	return fmt.Sprintf("count=%d", count), nil
}

// checkReviewTargetGateSnapshotsQuery flags review targets without a frozen
// gate snapshot. Migration 012 backfilled one for every pre-existing target,
// ensureTarget freezes one for every new target, and logical import
// backfills one for every imported target, so a missing row means one of
// those writers was bypassed (docs/02 §17.6).
func checkReviewTargetGateSnapshotsQuery(ctx context.Context, query sqlite.Queryer) (string, error) {
	var count int
	if err := query.QueryRowContext(ctx, `SELECT count(*) FROM review_targets
		WHERE NOT EXISTS (SELECT 1 FROM review_target_gate_snapshots WHERE target_id = review_targets.id)`).Scan(&count); err != nil {
		return "", err
	}
	if count != 0 {
		return "", fmt.Errorf("review targets without a gate snapshot=%d", count)
	}
	return fmt.Sprintf("count=%d", count), nil
}

// checkGateEvidenceConsistencyQuery flags evidence rows naming a different
// issue than their owning attempt does. submit_gate_evidence derives the
// issue from the lease-authenticated attempt, so a divergent row cannot come
// from the sanctioned path -- and gate evaluation keys evidence by attempt
// while activity and search key it by issue, so a divergent row would be
// visible in one projection and invisible to enforcement.
func checkGateEvidenceConsistencyQuery(ctx context.Context, query sqlite.Queryer) (string, error) {
	var count int
	if err := query.QueryRowContext(ctx, `SELECT count(*) FROM gate_evidence e
		JOIN work_attempts a ON a.id = e.attempt_id
		WHERE a.issue_id <> e.issue_id`).Scan(&count); err != nil {
		return "", err
	}
	if count != 0 {
		return "", fmt.Errorf("gate evidence rows inconsistent with their attempt=%d", count)
	}
	return fmt.Sprintf("count=%d", count), nil
}

func checkHTTPAddressConfiguration(httpAddress string) (string, error) {
	address := strings.TrimSpace(httpAddress)
	if address == "" {
		return "not configured", nil
	}
	if _, err := ValidateLoopbackAddress(address); err != nil {
		return "", fmt.Errorf("invalid http address %q: %w", address, err)
	}
	return fmt.Sprintf("configured=%s", address), nil
}

func checkIntegrityQuery(ctx context.Context, query sqlite.Queryer) (string, error) {
	rows, err := query.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return "", err
		}
		count++
		if result != "ok" {
			return "", errors.New("integrity check failed")
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if count != 1 {
		return "", errors.New("integrity check returned an unexpected result")
	}
	return "ok", nil
}

func statFileSize(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if info.Size() < 0 {
		return 0, fmt.Errorf("invalid file size")
	}
	return uint64(info.Size()), nil
}
