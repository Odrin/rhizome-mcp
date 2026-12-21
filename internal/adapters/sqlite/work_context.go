package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

// WorkContextRepository reads the compact issue work-context projection.
type WorkContextRepository struct {
	db *DB
}

// NewWorkContextRepository returns a work-context repository backed by database.
func NewWorkContextRepository(database *DB) (*WorkContextRepository, error) {
	if database == nil {
		return nil, domain.NewError(domain.CodeStorageConfiguration, "work context database is required", false)
	}
	return &WorkContextRepository{db: database}, nil
}

// GetWorkContext reads a compact work context from a single SQLite snapshot.
func (repository *WorkContextRepository) GetWorkContext(ctx context.Context, command ports.GetWorkContextCommand) (domain.WorkContext, error) {
	input, err := command.Input.Validate()
	if err != nil {
		return domain.WorkContext{}, err
	}
	if command.Now.IsZero() {
		return domain.WorkContext{}, domain.NewError(domain.CodeInvalidArgument, "work context command timestamp is required", false)
	}
	now := command.Now.UTC()

	result := domain.NewEmptyWorkContext()
	err = repository.db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		identifier, err := domain.ParseIssueIdentifier(input.IssueID)
		if err != nil {
			return err
		}
		targetIssue, err := loadIssueForMutation(ctx, query, identifier)
		if err != nil {
			return err
		}
		resolvedIssueID := targetIssue.ID

		previousAttempt, previousAttemptBoundary, previousAttemptExists, err := loadWorkContextPreviousAttempt(ctx, query, resolvedIssueID)
		if err != nil {
			return err
		}
		result.PreviousAttempt = previousAttempt

		targetSummary, targetActiveAttemptID, err := buildWorkContextIssueWithAttempt(ctx, query, targetIssue, now)
		if err != nil {
			return err
		}
		result.Issue = targetSummary

		if includesWorkContextSection(input.Include, domain.WorkContextIncludeParentEpic) && targetIssue.ParentID != nil {
			parsedParentID, err := ids.ParseStrict(*targetIssue.ParentID)
			if err != nil {
				return domain.NewError(domain.CodeStorageCorrupt, "stored issue projection is invalid", false)
			}
			parent, err := loadStoredIssueProjection(ctx, query, parsedParentID.String())
			if err != nil {
				return err
			}
			if parent.Type != domain.TypeEpic {
				return domain.NewError(domain.CodeStorageCorrupt, "stored issue projection is invalid", false)
			}
			parentIssue, _, err := buildWorkContextIssueWithAttempt(ctx, query, parent, now)
			if err != nil {
				return err
			}
			result.ParentEpic = &parentIssue
		}

		if includesWorkContextSection(input.Include, domain.WorkContextIncludeProjectInstructions) {
			project, err := readProjectRow(ctx, query)
			if err != nil {
				return err
			}
			if project.Instructions != nil {
				instructions := *project.Instructions
				result.ProjectInstructions = &instructions
			}
		}

		if includesWorkContextSection(input.Include, domain.WorkContextIncludeRelations) {
			result.Relations, err = loadWorkContextRelations(ctx, query, resolvedIssueID)
			if err != nil {
				return err
			}
		}

		result.ActiveReservationCount, err = countActiveReservationsForIssue(ctx, query, resolvedIssueID, now)
		if err != nil {
			return err
		}

		result.Gates, err = buildWorkContextGateSummaryWithAttempt(ctx, query, resolvedIssueID, targetIssue, targetActiveAttemptID)
		if err != nil {
			return err
		}

		conflicts := []domain.ReservationConflict{}
		if len(input.DesiredResources) > 0 {
			conflicts, err = findReservationConflicts(ctx, query, input.DesiredResources, now)
			if err != nil {
				return err
			}
		}
		result.ConflictCount = int64(len(conflicts))

		for _, include := range input.Include {
			switch include {
			case domain.WorkContextIncludeRelatedIssueSummaries:
				summaries, truncated, err := loadWorkContextRelatedIssueSummaries(ctx, query, resolvedIssueID, input.Limits[include], now)
				if err != nil {
					return err
				}
				result.RelatedIssueSummaries = summaries
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeRecentComments:
				comments, truncated, err := loadWorkContextRecentComments(ctx, query, resolvedIssueID, input.Limits[include])
				if err != nil {
					return err
				}
				result.RecentComments = comments
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeRecentAttemptNotes:
				notes, truncated, err := loadWorkContextRecentAttemptNotes(ctx, query, resolvedIssueID, input.Limits[include])
				if err != nil {
					return err
				}
				result.RecentAttemptNotes = notes
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeDecisionContent:
				decisions, truncated, err := loadWorkContextDecisionContent(ctx, query, resolvedIssueID, input.Limits[include])
				if err != nil {
					return err
				}
				result.DecisionContent = decisions
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeAttemptHistory:
				attempts, truncated, err := loadWorkContextAttemptHistory(ctx, query, resolvedIssueID, input.Limits[include])
				if err != nil {
					return err
				}
				result.AttemptHistory = attempts
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeArtifacts:
				artifacts, truncated, err := loadWorkContextArtifacts(ctx, query, resolvedIssueID, input.Limits[include])
				if err != nil {
					return err
				}
				result.Artifacts = artifacts
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeChangesSincePreviousAttempt:
				changes, truncated, err := loadWorkContextChangesSincePreviousAttempt(ctx, query, resolvedIssueID, previousAttemptBoundary, previousAttemptExists, input.Limits[include])
				if err != nil {
					return err
				}
				result.ChangesSincePreviousAttempt = changes
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeResourceReservations:
				reservations, truncated, err := loadWorkContextResourceReservations(ctx, query, resolvedIssueID, input.Limits[include])
				if err != nil {
					return err
				}
				result.ResourceReservations = reservations
				if truncated {
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				}
			case domain.WorkContextIncludeReservationConflicts:
				limit := input.Limits[include]
				if len(conflicts) > limit {
					result.ReservationConflicts = conflicts[:limit]
					result.Truncated = true
					result.TruncatedSections = appendWorkContextSection(result.TruncatedSections, include)
				} else {
					result.ReservationConflicts = conflicts
				}
			}
		}

		result.Blockers, err = loadWorkContextBlockers(ctx, query, resolvedIssueID, now)
		if err != nil {
			return err
		}

		result.Decisions, err = loadWorkContextDecisions(ctx, query, resolvedIssueID)
		if err != nil {
			return err
		}

		result.Checkpoint, err = loadWorkContextCheckpoint(ctx, query, resolvedIssueID)
		if err != nil {
			return err
		}

		result.Warnings, err = loadWorkContextWarnings(ctx, query, resolvedIssueID)
		if err != nil {
			return err
		}
		if result.ActiveReservationCount > 0 {
			result.Warnings = append(result.Warnings, "ACTIVE_RESERVATIONS_HELD")
		}
		if result.ConflictCount > 0 {
			result.Warnings = append(result.Warnings, "RESERVATION_CONFLICTS_DETECTED")
		}
		return nil
	})
	if err != nil {
		return domain.WorkContext{}, err
	}
	return domain.CloneWorkContext(result), nil
}

func includesWorkContextSection(values []domain.WorkContextInclude, wanted domain.WorkContextInclude) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func appendWorkContextSection(values []domain.WorkContextInclude, wanted domain.WorkContextInclude) []domain.WorkContextInclude {
	if includesWorkContextSection(values, wanted) {
		return values
	}
	if values == nil {
		values = []domain.WorkContextInclude{}
	}
	return append(values, wanted)
}

func loadWorkContextChangesSincePreviousAttempt(ctx context.Context, query Queryer, issueID string, boundary int64, hasPreviousAttempt bool, limit int) ([]domain.IssueEvent, bool, error) {
	if !hasPreviousAttempt {
		return []domain.IssueEvent{}, false, nil
	}
	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, event_type, session_id, attempt_id, payload, created_at
	FROM issue_events
	WHERE issue_id = ? AND id > ?
	ORDER BY id ASC
	LIMIT ?`, issueID, boundary, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.IssueEvent, 0, limit+1)
	for rows.Next() {
		event, err := scanActivityEvent(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, event)
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func loadWorkContextRelations(ctx context.Context, query Queryer, issueID string) ([]domain.IssueRelation, error) {
	rows, err := query.QueryContext(ctx, `SELECT relation.id, relation.source_issue_id, relation.target_issue_id, relation.type, relation.created_at, source.sequence_no AS source_sequence_no, target.sequence_no AS target_sequence_no
	FROM issue_relations AS relation
	LEFT JOIN issues AS source ON source.id = relation.source_issue_id
	LEFT JOIN issues AS target ON target.id = relation.target_issue_id
	WHERE relation.source_issue_id = ? OR relation.target_issue_id = ?
	ORDER BY relation.type ASC, source.sequence_no ASC, relation.source_issue_id ASC, target.sequence_no ASC, relation.target_issue_id ASC, relation.id ASC`, issueID, issueID)
	if err != nil {
		return nil, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.IssueRelation, 0)
	for rows.Next() {
		var relationID, sourceIssueID, targetIssueID, relationType, createdAt string
		var sourceSequenceNo, targetSequenceNo sql.NullInt64
		if err := rows.Scan(&relationID, &sourceIssueID, &targetIssueID, &relationType, &createdAt, &sourceSequenceNo, &targetSequenceNo); err != nil {
			return nil, workContextCorrupt(err)
		}
		if !sourceSequenceNo.Valid || !targetSequenceNo.Valid {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false)
		}
		if _, err := ids.ParseStrict(relationID); err != nil {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "stored relation projection is invalid", false, domain.Detail{Field: "id", Code: "INVALID_ULID"})
		}
		if _, err := ids.ParseStrict(sourceIssueID); err != nil {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false, domain.Detail{Field: "source_issue_id", Code: "INVALID_ULID"})
		}
		if _, err := ids.ParseStrict(targetIssueID); err != nil {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false, domain.Detail{Field: "target_issue_id", Code: "INVALID_ULID"})
		}
		parsedType, err := domain.ParseRelationType(relationType)
		if err != nil {
			return nil, domain.WrapError(err, domain.CodeStorageCorrupt, "stored relation projection is invalid", false)
		}
		createdAtTime, err := parseIssueTimestamp("created_at", createdAt)
		if err != nil {
			return nil, domain.WrapError(err, domain.CodeStorageCorrupt, "stored relation projection is invalid", false)
		}
		result = append(result, domain.IssueRelation{ID: relationID, SourceIssueID: sourceIssueID, TargetIssueID: targetIssueID, Type: parsedType, CreatedAt: createdAtTime})
	}
	if err := rows.Err(); err != nil {
		return nil, workContextCorrupt(err)
	}
	return result, nil
}

func loadWorkContextRelatedIssueSummaries(ctx context.Context, query Queryer, issueID string, limit int, now time.Time) ([]domain.WorkContextIssue, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT endpoint_ids.issue_id, related.id
	FROM (
		SELECT relation.source_issue_id AS issue_id
		FROM issue_relations AS relation
		WHERE relation.source_issue_id = ? OR relation.target_issue_id = ?
		UNION
		SELECT relation.target_issue_id AS issue_id
		FROM issue_relations AS relation
		WHERE relation.source_issue_id = ? OR relation.target_issue_id = ?
	) AS endpoint_ids
	LEFT JOIN issues AS related ON related.id = endpoint_ids.issue_id
	WHERE endpoint_ids.issue_id != ?
	ORDER BY related.sequence_no ASC, related.id ASC
	LIMIT ?`, issueID, issueID, issueID, issueID, issueID, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	relatedIssueIDs := make([]string, 0, limit+1)
	for rows.Next() {
		var endpointIssueID string
		var relatedIssueID sql.NullString
		if err := rows.Scan(&endpointIssueID, &relatedIssueID); err != nil {
			return nil, false, workContextCorrupt(err)
		}
		_ = endpointIssueID
		if !relatedIssueID.Valid {
			return nil, false, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false)
		}
		relatedIssueIDs = append(relatedIssueIDs, relatedIssueID.String)
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}

	truncated := false
	if len(relatedIssueIDs) > limit {
		relatedIssueIDs = relatedIssueIDs[:limit]
		truncated = true
	}

	if len(relatedIssueIDs) == 0 {
		return []domain.WorkContextIssue{}, truncated, nil
	}
	loaded, err := loadWorkContextIssuesBatch(ctx, query, relatedIssueIDs, now)
	if err != nil {
		return nil, false, err
	}
	result := make([]domain.WorkContextIssue, 0, len(relatedIssueIDs))
	for _, relatedIssueID := range relatedIssueIDs {
		item, ok := loaded[relatedIssueID]
		if !ok {
			return nil, false, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false)
		}
		result = append(result, item.summary)
	}
	return result, truncated, nil
}

func loadWorkContextRecentComments(ctx context.Context, query Queryer, issueID string, limit int) ([]domain.Comment, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, content, created_by_session_id, author_label, created_at, edited_at
	FROM comments
	WHERE issue_id = ?
	ORDER BY created_at DESC, id ASC
	LIMIT ?`, issueID, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.Comment, 0, limit+1)
	for rows.Next() {
		comment, err := scanActivityComment(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, comment)
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func loadWorkContextRecentAttemptNotes(ctx context.Context, query Queryer, issueID string, limit int) ([]domain.AttemptNote, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT attempt_notes.id, attempt_notes.attempt_id, attempt_notes.kind, attempt_notes.content, attempt_notes.next_steps_json, attempt_notes.important, attempt_notes.created_at
	FROM attempt_notes
	JOIN work_attempts ON work_attempts.id = attempt_notes.attempt_id
	WHERE work_attempts.issue_id = ?
	ORDER BY attempt_notes.created_at DESC, attempt_notes.id ASC
	LIMIT ?`, issueID, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.AttemptNote, 0, limit+1)
	for rows.Next() {
		note, err := scanActivityAttemptNote(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, note)
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func loadWorkContextDecisionContent(ctx context.Context, query Queryer, issueID string, limit int) ([]domain.Decision, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, title, summary, content, status, supersedes_id, created_by_session_id, created_at
	FROM decisions
	WHERE issue_id = ? AND status = 'active'
	ORDER BY created_at DESC, id ASC
	LIMIT ?`, issueID, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.Decision, 0, limit+1)
	for rows.Next() {
		decision, err := scanActivityDecision(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, decision)
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func loadWorkContextAttemptHistory(ctx context.Context, query Queryer, issueID string, limit int) ([]domain.WorkAttempt, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, session_id, agent_label, kind, status, issue_version_at_start, context_event_id_at_start, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json, verification_json, failure_reason_code, interruption_reason_code, reason_details
	FROM work_attempts
	WHERE issue_id = ?
	ORDER BY started_at DESC, id ASC
	LIMIT ?`, issueID, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.WorkAttempt, 0, limit+1)
	for rows.Next() {
		attempt, err := scanActivityAttempt(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, attempt)
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func loadWorkContextArtifacts(ctx context.Context, query Queryer, issueID string, limit int) ([]domain.Artifact, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, attempt_id, type, uri, title, metadata, created_at
	FROM artifacts
	WHERE issue_id = ?
	ORDER BY created_at DESC, id ASC
	LIMIT ?`, issueID, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.Artifact, 0, limit+1)
	for rows.Next() {
		artifact, err := scanActivityArtifact(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, artifact)
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func loadWorkContextResourceReservations(ctx context.Context, query Queryer, issueID string, limit int) ([]domain.Reservation, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT `+reservationColumns+` FROM resource_reservations
		WHERE issue_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, issueID, limit+1)
	if err != nil {
		return nil, false, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.Reservation, 0, limit+1)
	for rows.Next() {
		row, err := scanReservationRow(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, row.toDomain())
	}
	if err := rows.Err(); err != nil {
		return nil, false, workContextCorrupt(err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

// countActiveReservationsForIssue counts the issue's currently active
// reservations. An issue has at most one active work attempt at a time, so
// this is equivalently "reservations the issue's active attempt owns" --
// ISSUE-181's default-context count, populated unconditionally.
func countActiveReservationsForIssue(ctx context.Context, query Queryer, issueID string, now time.Time) (int64, error) {
	var count int64
	if err := query.QueryRowContext(ctx, `SELECT count(*) FROM resource_reservations
		WHERE issue_id = ? AND `+liveReservationPredicate, issueID, formatStorageTime(now)).Scan(&count); err != nil {
		return 0, workContextCorrupt(err)
	}
	return count, nil
}

// findReservationConflicts diagnoses desiredResources against every
// currently active reservation project-wide, running the exact same
// domain.Overlaps check acquireReservationsForAttempt runs at claim/reserve
// time (internal/adapters/sqlite/reservations.go), without acquiring
// anything. desiredResources is assumed already validated (domain.
// GetWorkContextInput.Validate ran PrepareReservationRequest). Ordered by
// desired index, then by the conflicting reservation's id, for determinism.
func findReservationConflicts(ctx context.Context, query Queryer, desiredResources []domain.Resource, now time.Time) ([]domain.ReservationConflict, error) {
	prepared, err := domain.PrepareReservationRequest(desiredResources)
	if err != nil {
		return nil, err
	}
	active, err := loadReservationsMatching(ctx, query, liveReservationPredicate, formatStorageTime(now))
	if err != nil {
		return nil, workContextCorrupt(err)
	}

	type pendingConflict struct {
		candidate domain.PreparedResource
		existing  reservationRow
	}
	var pending []pendingConflict
	issueIDSet := make(map[string]struct{})
	attemptIDSet := make(map[string]struct{})
	var issueIDs, attemptIDs []string
	for _, candidate := range prepared {
		for _, existing := range active {
			if !domain.Overlaps(candidate.Resource, existing.normalized) {
				continue
			}
			pending = append(pending, pendingConflict{candidate: candidate, existing: existing})
			if _, seen := issueIDSet[existing.issueID]; !seen {
				issueIDSet[existing.issueID] = struct{}{}
				issueIDs = append(issueIDs, existing.issueID)
			}
			if _, seen := attemptIDSet[existing.attemptID]; !seen {
				attemptIDSet[existing.attemptID] = struct{}{}
				attemptIDs = append(attemptIDs, existing.attemptID)
			}
		}
	}
	if len(pending) == 0 {
		return []domain.ReservationConflict{}, nil
	}

	type issueLabel struct {
		displayID string
		title     string
	}
	issueLabels := make(map[string]issueLabel, len(issueIDs))
	if err := forEachSQLiteChunk(issueIDs, func(chunk []string) error {
		issueArgs := make([]any, len(chunk))
		for index, id := range chunk {
			issueArgs[index] = id
		}
		issueRows, err := query.QueryContext(ctx, `SELECT id, sequence_no, title FROM issues WHERE id IN (`+graphPlaceholders(len(chunk))+`)`, issueArgs...)
		if err != nil {
			return workContextCorrupt(err)
		}
		for issueRows.Next() {
			var id, title string
			var sequenceNo int64
			if err := issueRows.Scan(&id, &sequenceNo, &title); err != nil {
				issueRows.Close()
				return workContextCorrupt(err)
			}
			issueLabels[id] = issueLabel{displayID: fmt.Sprintf("ISSUE-%d", sequenceNo), title: title}
		}
		if err := issueRows.Err(); err != nil {
			issueRows.Close()
			return workContextCorrupt(err)
		}
		if err := issueRows.Close(); err != nil {
			return workContextCorrupt(err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	type attemptConflictInfo struct {
		leaseExpiresAt time.Time
		agentLabel     string
	}
	attemptInfos := make(map[string]attemptConflictInfo, len(attemptIDs))
	if err := forEachSQLiteChunk(attemptIDs, func(chunk []string) error {
		attemptArgs := make([]any, len(chunk))
		for index, id := range chunk {
			attemptArgs[index] = id
		}
		attemptRows, err := query.QueryContext(ctx, `SELECT id, lease_expires_at, agent_label FROM work_attempts WHERE id IN (`+graphPlaceholders(len(chunk))+`)`, attemptArgs...)
		if err != nil {
			return workContextCorrupt(err)
		}
		for attemptRows.Next() {
			var id, leaseExpiresAtText string
			var agentLabel sql.NullString
			if err := attemptRows.Scan(&id, &leaseExpiresAtText, &agentLabel); err != nil {
				attemptRows.Close()
				return workContextCorrupt(err)
			}
			leaseExpiresAt, err := parseIssueTimestamp("lease_expires_at", leaseExpiresAtText)
			if err != nil {
				attemptRows.Close()
				return workContextCorrupt(err)
			}
			attemptInfos[id] = attemptConflictInfo{leaseExpiresAt: leaseExpiresAt, agentLabel: agentLabel.String}
		}
		if err := attemptRows.Err(); err != nil {
			attemptRows.Close()
			return workContextCorrupt(err)
		}
		if err := attemptRows.Close(); err != nil {
			return workContextCorrupt(err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	conflicts := make([]domain.ReservationConflict, 0, len(pending))
	for _, item := range pending {
		label, ok := issueLabels[item.existing.issueID]
		if !ok {
			return nil, workContextCorrupt(sql.ErrNoRows)
		}
		info, ok := attemptInfos[item.existing.attemptID]
		if !ok {
			return nil, workContextCorrupt(sql.ErrNoRows)
		}
		conflicts = append(conflicts, domain.ReservationConflict{
			DesiredIndex: item.candidate.Index, DesiredKind: item.candidate.Resource.Kind(), DesiredDisplayValue: item.candidate.Resource.Display(),
			Existing: item.existing.toDomain(), IssueDisplayID: label.displayID, IssueTitle: label.title,
			SessionLabel: nonEmptyStringPointer(info.agentLabel), LeaseExpiresAt: info.leaseExpiresAt,
		})
	}
	return conflicts, nil
}

func nonEmptyStringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

type workContextLoadedIssue struct {
	summary    domain.WorkContextIssue
	sequenceNo int64
	status     domain.Status
	archived   bool
}

func buildWorkContextIssueWithAttempt(ctx context.Context, query Queryer, issue domain.Issue, now time.Time) (domain.WorkContextIssue, string, error) {
	var activeAttemptID sql.NullString
	var unresolvedBlockerCount int64
	err := query.QueryRowContext(ctx, `SELECT active_attempt.id, `+issueUnresolvedBlockerCountSQL+`
		FROM issues
		LEFT JOIN work_attempts AS active_attempt
			ON active_attempt.issue_id = issues.id
			AND active_attempt.status = 'active'
			AND active_attempt.lease_expires_at > ?
		WHERE issues.id = ?`, formatStorageTime(now), issue.ID).Scan(&activeAttemptID, &unresolvedBlockerCount)
	if err != nil {
		if err == sql.ErrNoRows {
			return domain.WorkContextIssue{}, "", domain.NewError(domain.CodeStorageCorrupt, "stored issue projection is invalid", false)
		}
		return domain.WorkContextIssue{}, "", workContextCorrupt(err)
	}
	status, err := domain.EffectiveStatusFor(issue.Status, activeAttemptID.Valid)
	if err != nil {
		return domain.WorkContextIssue{}, "", err
	}
	return domain.WorkContextIssue{
		ID:                     issue.ID,
		DisplayID:              issue.DisplayID,
		Title:                  issue.Title,
		Description:            copyOptionalString(issue.Description),
		AcceptanceCriteria:     copyOptionalString(issue.AcceptanceCriteria),
		EffectiveStatus:        status,
		UnresolvedBlockerCount: unresolvedBlockerCount,
		IsBlocked:              issue.Status == domain.StatusBlocked || unresolvedBlockerCount > 0,
	}, activeAttemptID.String, nil
}

const sqliteInClauseBatchSize = 500

func forEachSQLiteChunk[T any](items []T, fn func(chunk []T) error) error {
	for start := 0; start < len(items); start += sqliteInClauseBatchSize {
		end := start + sqliteInClauseBatchSize
		if end > len(items) {
			end = len(items)
		}
		if err := fn(items[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func loadWorkContextIssuesBatch(ctx context.Context, query Queryer, issueIDs []string, now time.Time) (map[string]workContextLoadedIssue, error) {
	result := make(map[string]workContextLoadedIssue, len(issueIDs))
	if len(issueIDs) == 0 {
		return result, nil
	}
	nowText := formatStorageTime(now)
	err := forEachSQLiteChunk(issueIDs, func(chunk []string) error {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, nowText)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := query.QueryContext(ctx, `SELECT issues.id, issues.sequence_no, issues.type, issues.title, issues.description, issues.acceptance_criteria,
			issues.parent_id, issues.blocked_reason, issues.status, issues.priority, issues.version,
			issues.created_by_session_id, issues.created_at, issues.updated_at, issues.closed_at,
			issues.archived_at, issues.archived_by_session_id,
			active_attempt.id,
			`+issueUnresolvedBlockerCountSQL+`
			FROM issues
			LEFT JOIN work_attempts AS active_attempt
				ON active_attempt.issue_id = issues.id
				AND active_attempt.status = 'active'
				AND active_attempt.lease_expires_at > ?
			WHERE issues.id IN (`+graphPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return workContextCorrupt(err)
		}
		for rows.Next() {
			var (
				id, issueType, title, status, priority, createdAt, updatedAt                   string
				description, acceptanceCriteria, parentID, blockedReason                       sql.NullString
				createdBySessionID, closedAt, archivedAt, archivedBySessionID, activeAttemptID sql.NullString
				sequenceNo, version, unresolvedBlockerCount                                    int64
			)
			if err := rows.Scan(
				&id, &sequenceNo, &issueType, &title, &description, &acceptanceCriteria,
				&parentID, &blockedReason, &status, &priority, &version,
				&createdBySessionID, &createdAt, &updatedAt, &closedAt,
				&archivedAt, &archivedBySessionID,
				&activeAttemptID, &unresolvedBlockerCount,
			); err != nil {
				_ = rows.Close()
				return workContextCorrupt(err)
			}
			issue, err := parseIssueProjectionColumns(
				id, sequenceNo, issueType, title, description, acceptanceCriteria,
				parentID, blockedReason, status, priority, version,
				createdBySessionID, createdAt, updatedAt, closedAt,
				archivedAt, archivedBySessionID,
			)
			if err != nil {
				_ = rows.Close()
				return workContextCorrupt(err)
			}
			effectiveStatus, err := domain.EffectiveStatusFor(issue.Status, activeAttemptID.Valid)
			if err != nil {
				_ = rows.Close()
				return err
			}
			result[issue.ID] = workContextLoadedIssue{
				summary: domain.WorkContextIssue{
					ID:                     issue.ID,
					DisplayID:              issue.DisplayID,
					Title:                  issue.Title,
					Description:            copyOptionalString(issue.Description),
					AcceptanceCriteria:     copyOptionalString(issue.AcceptanceCriteria),
					EffectiveStatus:        effectiveStatus,
					UnresolvedBlockerCount: unresolvedBlockerCount,
					IsBlocked:              issue.Status == domain.StatusBlocked || unresolvedBlockerCount > 0,
				},
				sequenceNo: issue.SequenceNo,
				status:     issue.Status,
				archived:   issue.ArchivedAt != nil,
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return workContextCorrupt(err)
		}
		if err := rows.Close(); err != nil {
			return workContextCorrupt(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func loadWorkContextBlockers(ctx context.Context, query Queryer, issueID string, now time.Time) ([]domain.WorkContextIssue, error) {
	rows, err := query.QueryContext(ctx, `SELECT
		rel.source_issue_id,
		issues.id, issues.sequence_no, issues.type, issues.title, issues.description, issues.acceptance_criteria,
		issues.parent_id, issues.blocked_reason, issues.status, issues.priority, issues.version,
		issues.created_by_session_id, issues.created_at, issues.updated_at, issues.closed_at,
		issues.archived_at, issues.archived_by_session_id,
		active_attempt.id,
		`+issueUnresolvedBlockerCountSQL+`
		FROM issue_relations AS rel
		LEFT JOIN issues ON issues.id = rel.source_issue_id
		LEFT JOIN work_attempts AS active_attempt
			ON active_attempt.issue_id = issues.id
			AND active_attempt.status = 'active'
			AND active_attempt.lease_expires_at > ?
		WHERE rel.target_issue_id = ?
			AND rel.type = 'blocks'
			AND (
				issues.id IS NULL
				OR length(rel.source_issue_id) != 26
				OR rel.source_issue_id GLOB '*[^0-9A-HJKMNP-TV-Z]*'
				OR substr(rel.source_issue_id, 1, 1) > '7'
				OR (issues.archived_at IS NULL AND issues.status NOT IN ('done', 'cancelled'))
			)
		ORDER BY issues.sequence_no ASC, rel.source_issue_id ASC`, formatStorageTime(now), issueID)
	if err != nil {
		return nil, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.WorkContextIssue, 0)
	for rows.Next() {
		var (
			sourceIssueID                                                                  string
			id, issueType, title, status, priority, createdAt, updatedAt                   sql.NullString
			description, acceptanceCriteria, parentID, blockedReason                       sql.NullString
			createdBySessionID, closedAt, archivedAt, archivedBySessionID, activeAttemptID sql.NullString
			sequenceNo, version, unresolvedBlockerCount                                    sql.NullInt64
		)
		if err := rows.Scan(
			&sourceIssueID,
			&id, &sequenceNo, &issueType, &title, &description, &acceptanceCriteria,
			&parentID, &blockedReason, &status, &priority, &version,
			&createdBySessionID, &createdAt, &updatedAt, &closedAt,
			&archivedAt, &archivedBySessionID,
			&activeAttemptID, &unresolvedBlockerCount,
		); err != nil {
			return nil, workContextCorrupt(err)
		}
		if _, err := ids.ParseStrict(sourceIssueID); err != nil {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false,
				domain.Detail{Field: "source_issue_id", Code: "INVALID_ULID"})
		}
		if !id.Valid || !sequenceNo.Valid || !issueType.Valid || !title.Valid || !status.Valid ||
			!priority.Valid || !version.Valid || !createdAt.Valid || !updatedAt.Valid || !unresolvedBlockerCount.Valid {
			return nil, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false)
		}
		issue, err := parseIssueProjectionColumns(
			id.String, sequenceNo.Int64, issueType.String, title.String, description, acceptanceCriteria,
			parentID, blockedReason, status.String, priority.String, version.Int64,
			createdBySessionID, createdAt.String, updatedAt.String, closedAt,
			archivedAt, archivedBySessionID,
		)
		if err != nil {
			return nil, workContextCorrupt(err)
		}
		effectiveStatus, err := domain.EffectiveStatusFor(issue.Status, activeAttemptID.Valid)
		if err != nil {
			return nil, err
		}
		result = append(result, domain.WorkContextIssue{
			ID:                     issue.ID,
			DisplayID:              issue.DisplayID,
			Title:                  issue.Title,
			Description:            copyOptionalString(issue.Description),
			AcceptanceCriteria:     copyOptionalString(issue.AcceptanceCriteria),
			EffectiveStatus:        effectiveStatus,
			UnresolvedBlockerCount: unresolvedBlockerCount.Int64,
			IsBlocked:              issue.Status == domain.StatusBlocked || unresolvedBlockerCount.Int64 > 0,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, workContextCorrupt(err)
	}
	return result, nil
}

func loadStoredIssueProjection(ctx context.Context, query Queryer, issueID string) (domain.Issue, error) {
	row := query.QueryRowContext(ctx, issueProjectionSelect+" WHERE id = ?", issueID)
	issue, err := scanIssueProjection(row)
	if err == sql.ErrNoRows {
		return domain.Issue{}, domain.NewError(domain.CodeStorageCorrupt, "stored relation endpoint is invalid", false)
	}
	if err != nil {
		return domain.Issue{}, workContextCorrupt(err)
	}
	return issue, nil
}

func loadWorkContextDecisions(ctx context.Context, query Queryer, issueID string) ([]domain.WorkContextDecisionSummary, error) {
	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, title, summary, content, status, supersedes_id, created_by_session_id, created_at FROM decisions WHERE issue_id = ? AND status = 'active' ORDER BY created_at DESC, id ASC`, issueID)
	if err != nil {
		return nil, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]domain.WorkContextDecisionSummary, 0)
	for rows.Next() {
		decision, err := scanActivityDecision(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, domain.WorkContextDecisionSummary{
			ID:        decision.ID,
			Title:     decision.Title,
			Summary:   decision.Summary,
			Status:    decision.Status,
			CreatedAt: decision.CreatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, workContextCorrupt(err)
	}
	return result, nil
}

func loadWorkContextPreviousAttempt(ctx context.Context, query Queryer, issueID string) (*domain.WorkContextAttemptSummary, int64, bool, error) {
	row := query.QueryRowContext(ctx, `SELECT id, issue_id, session_id, agent_label, kind, status, issue_version_at_start, context_event_id_at_start, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json, verification_json, failure_reason_code, interruption_reason_code, reason_details FROM work_attempts WHERE issue_id = ? AND status IN ('completed', 'failed', 'interrupted', 'expired') ORDER BY finished_at DESC, id ASC LIMIT 1`, issueID)
	attempt, err := scanActivityAttempt(row)
	if err == sql.ErrNoRows {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	return &domain.WorkContextAttemptSummary{
		ID:            attempt.ID,
		Kind:          attempt.Kind,
		Status:        attempt.Status,
		FinishedAt:    attempt.FinishedAt,
		ResultSummary: attempt.ResultSummary,
		NextSteps:     attempt.NextSteps,
	}, attempt.ContextEventIDAtStart, true, nil
}

func loadWorkContextCheckpoint(ctx context.Context, query Queryer, issueID string) (*domain.AttemptNote, error) {
	row := query.QueryRowContext(ctx, `SELECT attempt_notes.id, attempt_notes.attempt_id, attempt_notes.kind, attempt_notes.content, attempt_notes.next_steps_json, attempt_notes.important, attempt_notes.created_at FROM attempt_notes JOIN work_attempts ON work_attempts.id = attempt_notes.attempt_id WHERE work_attempts.issue_id = ? AND attempt_notes.kind = 'checkpoint' ORDER BY attempt_notes.created_at DESC, attempt_notes.id ASC LIMIT 1`, issueID)
	note, err := scanActivityAttemptNote(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &domain.AttemptNote{ID: note.ID, AttemptID: note.AttemptID, Kind: note.Kind, Content: note.Content, NextSteps: note.NextSteps, Important: note.Important, CreatedAt: note.CreatedAt}, nil
}

func loadWorkContextWarnings(ctx context.Context, query Queryer, issueID string) ([]string, error) {
	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, session_id, agent_label, kind, status, issue_version_at_start, context_event_id_at_start, lease_expires_at, started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json, verification_json, failure_reason_code, interruption_reason_code, reason_details FROM work_attempts WHERE issue_id = ? AND status IN ('completed', 'failed', 'interrupted', 'expired', 'cancelled') ORDER BY finished_at DESC, id ASC LIMIT 3`, issueID)
	if err != nil {
		return nil, workContextCorrupt(err)
	}
	defer func() { _ = rows.Close() }()

	attempts := make([]domain.WorkAttempt, 0, 3)
	for rows.Next() {
		attempt, err := scanActivityAttempt(rows)
		if err != nil {
			return nil, err
		}
		attempts = append(attempts, attempt)
	}
	if err := rows.Err(); err != nil {
		return nil, workContextCorrupt(err)
	}

	if len(attempts) < 3 {
		return []string{}, nil
	}
	for _, attempt := range attempts {
		if attempt.Status != domain.AttemptStatusFailed && attempt.Status != domain.AttemptStatusExpired {
			return []string{}, nil
		}
	}
	return []string{"REPEATED_ATTEMPT_FAILURES"}, nil
}

func workContextCorrupt(cause error) error {
	return wrapProjectionCorrupt(cause, "stored work context projection is invalid")
}

var _ ports.WorkContextRepository = (*WorkContextRepository)(nil)
