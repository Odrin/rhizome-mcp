package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

// ProjectRepository is the SQLite implementation of ports.ProjectRepository.
type ProjectRepository struct {
	db *DB
}

// NewProjectRepository returns a project metadata repository backed by database.
func NewProjectRepository(database *DB) (*ProjectRepository, error) {
	if database == nil {
		return nil, domain.NewError(domain.CodeStorageConfiguration, "project database is required", false)
	}
	return &ProjectRepository{db: database}, nil
}

// GetProject reads the project row, applied migration version, and latest event
// from one SQLite snapshot. It performs no writes.
func (repository *ProjectRepository) GetProject(ctx context.Context) (domain.Project, error) {
	var project domain.Project
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		row, err := readProjectRow(ctx, query)
		if err != nil {
			return err
		}

		var schemaVersion int64
		if err := query.QueryRowContext(ctx,
			"SELECT COALESCE(MAX(version), 0) FROM schema_migrations",
		).Scan(&schemaVersion); err != nil {
			return corruptProjectProjection(err)
		}
		if schemaVersion < 0 || int64(int(schemaVersion)) != schemaVersion {
			return corruptProjectProjection(fmt.Errorf("invalid schema version %d", schemaVersion))
		}

		var latestEventID int64
		if err := query.QueryRowContext(ctx,
			"SELECT COALESCE(MAX(id), 0) FROM issue_events",
		).Scan(&latestEventID); err != nil {
			return corruptProjectProjection(err)
		}
		if latestEventID < 0 {
			return corruptProjectProjection(fmt.Errorf("invalid latest event ID %d", latestEventID))
		}

		project = row
		project.SchemaVersion = int(schemaVersion)
		project.LatestEventID = latestEventID
		return nil
	})
	if err != nil {
		return domain.Project{}, err
	}
	return project, nil
}

// HasLogicalProjectImportDestinationContent reports whether any durable project data exists.
func (repository *ProjectRepository) HasLogicalProjectImportDestinationContent(ctx context.Context) (bool, error) {
	var hasContent bool
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		return query.QueryRowContext(ctx, logicalProjectImportDestinationContentQuery).Scan(&hasContent)
	})
	if err != nil {
		return false, err
	}
	return hasContent, nil
}

func nullableLogicalString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

func ptrLogicalString(value string) *string {
	return &value
}

func parseLogicalJSONBytes(field, value string) (json.RawMessage, error) {
	if !json.Valid([]byte(value)) {
		return nil, corruptLogicalProjectField(fmt.Errorf("invalid JSON for %s", field), field, "INVALID_JSON")
	}
	return json.RawMessage(value), nil
}

// logicalPurposesJSONForImport renders the purposes column value for an
// imported review target or request: the document's normalized list when it
// carries one, otherwise the [implementation] compatibility default --
// exactly what the column DEFAULT would have written (docs/02 §17.5).
func logicalPurposesJSONForImport(purposes []string) (string, error) {
	if purposes == nil {
		purposes = domain.DefaultReviewPurposes()
	} else {
		normalized, err := domain.ValidateReviewPurposes(purposes)
		if err != nil {
			return "", err
		}
		purposes = normalized
	}
	payload, err := json.Marshal(purposes)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

// logicalPurposesForExport returns nil when purposes equals the
// [implementation] compatibility default, so the field is omitted and a
// project that never named a purpose exports exactly the document it
// exported before ISSUE-175 (see LogicalReviewTarget.Purposes).
func logicalPurposesForExport(purposes []string) []string {
	defaults := domain.DefaultReviewPurposes()
	if len(purposes) == len(defaults) {
		match := true
		for index := range purposes {
			if purposes[index] != defaults[index] {
				match = false
				break
			}
		}
		if match {
			return nil
		}
	}
	return purposes
}

func parseLogicalProjectTimestamp(field, value string) (time.Time, error) {
	parsed, err := parseStorageTime(value)
	if err != nil {
		return time.Time{}, corruptLogicalProjectField(err, field, "INVALID_TIMESTAMP")
	}
	return parsed, nil
}

// formatLogicalProjectTimestamp renders a timestamp for the logical
// interchange document (export JSON), not a SQLite storage column -- it
// deliberately keeps the trimmed time.RFC3339Nano form rather than
// formatStorageTime's fixed width. The document isn't compared via SQL
// memcmp, and widening it would be an interchange format-version change
// (docs/07), not a fix for the SQL comparison bug this file's storage
// writes need.
func formatLogicalProjectTimestamp(value time.Time) string {
	return value.UTC().Format(time.RFC3339Nano)
}

func corruptLogicalProjectField(cause error, field, code string) error {
	detail := domain.Detail{Field: field, Code: code}
	return wrapProjectionCorrupt(cause, "stored logical project export is invalid", detail)
}

func corruptLogicalProjectValue(cause error, field string) error {
	return wrapProjectionCorrupt(cause, "stored logical project export is invalid", domain.Detail{Field: field, Code: "INVALID_VALUE"})
}

func readProjectRow(ctx context.Context, query Queryer) (domain.Project, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT id, name, instructions, next_issue_number, created_at, updated_at
		FROM projects
		ORDER BY id ASC
		LIMIT 2`)
	if err != nil {
		return domain.Project{}, err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return domain.Project{}, err
		}
		return domain.Project{}, domain.NewError(
			domain.CodeProjectNotInitialized,
			"project database is not initialized",
			false,
		)
	}

	var (
		name, instructions       sql.NullString
		nextIssueNumber          int64
		createdAt, updatedAt, id string
	)
	if err := rows.Scan(&id, &name, &instructions, &nextIssueNumber, &createdAt, &updatedAt); err != nil {
		return domain.Project{}, corruptProjectProjection(err)
	}
	if rows.Next() {
		return domain.Project{}, domain.NewError(
			domain.CodeStorageCorrupt,
			"stored project projection is invalid",
			false,
		)
	}
	if err := rows.Err(); err != nil {
		return domain.Project{}, err
	}
	if _, err := ids.ParseStrict(id); err != nil {
		return domain.Project{}, corruptProjectProjection(err)
	}
	if nextIssueNumber < 1 {
		return domain.Project{}, corruptProjectProjection(fmt.Errorf("invalid project values"))
	}

	created, err := parseProjectTimestamp("created_at", createdAt)
	if err != nil {
		return domain.Project{}, err
	}
	updated, err := parseProjectTimestamp("updated_at", updatedAt)
	if err != nil {
		return domain.Project{}, err
	}
	return domain.Project{
		ID:              id,
		Name:            nullableProjectString(name),
		Instructions:    nullableProjectString(instructions),
		NextIssueNumber: nextIssueNumber,
		CreatedAt:       created,
		UpdatedAt:       updated,
	}, nil
}

func nullableProjectString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

func parseProjectTimestamp(field, value string) (time.Time, error) {
	parsed, err := parseStorageTime(value)
	if err != nil {
		return time.Time{}, corruptProjectTimestamp(err, field)
	}
	return parsed, nil
}

func corruptProjectTimestamp(cause error, field string) error {
	detail := domain.Detail{Field: field, Code: "INVALID_TIMESTAMP"}
	if cause != nil {
		return domain.WrapError(cause, domain.CodeStorageCorrupt, "stored project projection is invalid", false, detail)
	}
	return domain.NewError(domain.CodeStorageCorrupt, "stored project projection is invalid", false, detail)
}

func corruptProjectProjection(cause error) error {
	return wrapProjectionCorrupt(cause, "stored project projection is invalid")
}

var _ ports.ProjectRepository = (*ProjectRepository)(nil)
