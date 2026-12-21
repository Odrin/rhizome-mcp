package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
)

func readLogicalIssues(ctx context.Context, query Queryer) ([]domain.LogicalIssue, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT id, type, title, description, acceptance_criteria, status, priority, parent_id, blocked_reason, created_at, updated_at, closed_at, version
		FROM issues
		WHERE archived_at IS NULL
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	issues := make([]domain.LogicalIssue, 0)
	var latest time.Time
	for rows.Next() {
		var (
			description, acceptanceCriteria, parentID, blockedReason, closedAt   sql.NullString
			id, issueType, title, status, priority, createdAtText, updatedAtText string
			version                                                              int64
		)
		if err := rows.Scan(&id, &issueType, &title, &description, &acceptanceCriteria, &status, &priority, &parentID, &blockedReason, &createdAtText, &updatedAtText, &closedAt, &version); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "issues")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		updatedAt, err := parseLogicalProjectTimestamp("updated_at", updatedAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		if updatedAt.After(latest) {
			latest = updatedAt
		}
		var closedAtValue *string
		if closedAt.Valid {
			parsedClosedAt, err := parseLogicalProjectTimestamp("closed_at", closedAt.String)
			if err != nil {
				return nil, time.Time{}, err
			}
			if parsedClosedAt.After(latest) {
				latest = parsedClosedAt
			}
			formattedClosedAt := formatLogicalProjectTimestamp(parsedClosedAt)
			closedAtValue = &formattedClosedAt
		}
		issue := domain.LogicalIssue{
			ID:                 id,
			Type:               issueType,
			Title:              title,
			Description:        nullableLogicalString(description),
			AcceptanceCriteria: nullableLogicalString(acceptanceCriteria),
			Status:             status,
			Priority:           priority,
			ParentID:           nullableLogicalString(parentID),
			BlockedReason:      nullableLogicalString(blockedReason),
			CreatedBySessionID: nil,
			CreatedAt:          formatLogicalProjectTimestamp(createdAt),
			UpdatedAt:          formatLogicalProjectTimestamp(updatedAt),
			ClosedAt:           closedAtValue,
			Version:            domain.LogicalIssueVersionForExport(version),
		}
		if parentID.Valid {
			if _, err := ids.ParseStrict(parentID.String); err != nil {
				return nil, time.Time{}, corruptLogicalProjectField(err, "parent_id", "INVALID_ULID")
			}
		}
		issues = append(issues, issue)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return issues, latest, nil
}

func readLogicalLabels(ctx context.Context, query Queryer) ([]domain.LogicalLabel, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT id, name, description, created_at
		FROM labels
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	labels := make([]domain.LogicalLabel, 0)
	var latest time.Time
	for rows.Next() {
		var (
			description             sql.NullString
			id, name, createdAtText string
		)
		if err := rows.Scan(&id, &name, &description, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "labels")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		labels = append(labels, domain.LogicalLabel{ID: id, Name: name, Description: nullableLogicalString(description), CreatedAt: formatLogicalProjectTimestamp(createdAt)})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return labels, latest, nil
}

func readLogicalIssueLabels(ctx context.Context, query Queryer) ([]domain.LogicalIssueLabel, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT il.issue_id, il.label_id
		FROM issue_labels il
		JOIN issues i ON il.issue_id = i.id
		WHERE i.archived_at IS NULL
		ORDER BY il.issue_id ASC, il.label_id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	issueLabels := make([]domain.LogicalIssueLabel, 0)
	for rows.Next() {
		var issueID, labelID string
		if err := rows.Scan(&issueID, &labelID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "issue_labels")
		}
		if _, err := ids.ParseStrict(issueID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(labelID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "label_id", "INVALID_ULID")
		}
		issueLabels = append(issueLabels, domain.LogicalIssueLabel{IssueID: issueID, LabelID: labelID})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return issueLabels, time.Time{}, nil
}

func readLogicalRelations(ctx context.Context, query Queryer) ([]domain.LogicalRelation, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT r.id, r.source_issue_id, r.target_issue_id, r.type, r.created_at
		FROM issue_relations r
		JOIN issues source ON r.source_issue_id = source.id
		JOIN issues target ON r.target_issue_id = target.id
		WHERE source.archived_at IS NULL AND target.archived_at IS NULL
		ORDER BY r.source_issue_id ASC, r.target_issue_id ASC, r.type ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	relations := make([]domain.LogicalRelation, 0)
	var latest time.Time
	for rows.Next() {
		var id, sourceIssueID, targetIssueID, relationType, createdAtText string
		if err := rows.Scan(&id, &sourceIssueID, &targetIssueID, &relationType, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "relations")
		}
		for _, value := range []struct{ field, value string }{{"id", id}, {"source_issue_id", sourceIssueID}, {"target_issue_id", targetIssueID}} {
			if _, err := ids.ParseStrict(value.value); err != nil {
				return nil, time.Time{}, corruptLogicalProjectField(err, value.field, "INVALID_ULID")
			}
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		relations = append(relations, domain.LogicalRelation{ID: id, SourceIssueID: sourceIssueID, TargetIssueID: targetIssueID, Type: relationType, CreatedBySessionID: nil, CreatedAt: formatLogicalProjectTimestamp(createdAt)})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return relations, latest, nil
}

func readLogicalComments(ctx context.Context, query Queryer) ([]domain.LogicalComment, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT c.id, c.issue_id, c.content, c.author_label, c.created_at, c.edited_at
		FROM comments c
		JOIN issues i ON c.issue_id = i.id
		WHERE i.archived_at IS NULL
		ORDER BY c.created_at ASC, c.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	comments := make([]domain.LogicalComment, 0)
	var latest time.Time
	for rows.Next() {
		var (
			authorLabel, editedAt               sql.NullString
			id, issueID, content, createdAtText string
		)
		if err := rows.Scan(&id, &issueID, &content, &authorLabel, &createdAtText, &editedAt); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "comments")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(issueID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		comment := domain.LogicalComment{ID: id, IssueID: issueID, Content: content, CreatedBySessionID: nil, AuthorLabel: nullableLogicalString(authorLabel), CreatedAt: formatLogicalProjectTimestamp(createdAt), EditedAt: nullableLogicalString(editedAt)}
		if editedAt.Valid {
			editedTime, err := parseLogicalProjectTimestamp("edited_at", editedAt.String)
			if err != nil {
				return nil, time.Time{}, err
			}
			if editedTime.After(latest) {
				latest = editedTime
			}
			comment.EditedAt = ptrLogicalString(formatLogicalProjectTimestamp(editedTime))
		}
		comments = append(comments, comment)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return comments, latest, nil
}

func readLogicalDecisions(ctx context.Context, query Queryer) ([]domain.LogicalDecision, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT d.id, d.issue_id, d.title, d.summary, d.content, d.status, d.supersedes_id, d.created_at
		FROM decisions d
		LEFT JOIN issues i ON d.issue_id = i.id
		WHERE d.issue_id IS NULL OR i.archived_at IS NULL
		ORDER BY d.created_at ASC, d.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	decisions := make([]domain.LogicalDecision, 0)
	var latest time.Time
	for rows.Next() {
		var (
			issueID, supersedesID                              sql.NullString
			id, title, summary, content, status, createdAtText string
		)
		if err := rows.Scan(&id, &issueID, &title, &summary, &content, &status, &supersedesID, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "decisions")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		decision := domain.LogicalDecision{ID: id, IssueID: nullableLogicalString(issueID), Title: title, Summary: summary, Content: content, Status: status, SupersedesID: nullableLogicalString(supersedesID), CreatedBySessionID: nil, CreatedAt: formatLogicalProjectTimestamp(createdAt)}
		if supersedesID.Valid {
			if _, err := ids.ParseStrict(supersedesID.String); err != nil {
				return nil, time.Time{}, corruptLogicalProjectField(err, "supersedes_id", "INVALID_ULID")
			}
		}
		if issueID.Valid {
			if _, err := ids.ParseStrict(issueID.String); err != nil {
				return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
			}
		}
		decisions = append(decisions, decision)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return decisions, latest, nil
}

func readLogicalAttempts(ctx context.Context, query Queryer) ([]domain.LogicalAttempt, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT a.id, a.issue_id, a.agent_label, a.kind, a.status, a.issue_version_at_start, a.context_event_id_at_start, a.lease_expires_at, a.started_at, a.last_heartbeat_at, a.finished_at, a.result_summary, a.next_steps_json, a.verification_json, a.failure_reason_code, a.interruption_reason_code, a.reason_details
		FROM work_attempts a
		JOIN issues i ON a.issue_id = i.id
		WHERE i.archived_at IS NULL AND a.status <> 'active'
		ORDER BY a.started_at ASC, a.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	attempts := make([]domain.LogicalAttempt, 0)
	var latest time.Time
	for rows.Next() {
		var (
			agentLabel, finishedAt, resultSummary, failureReasonCode, interruptionReasonCode, reasonDetails sql.NullString
			nextStepsJSON, verificationJSON                                                                 sql.NullString
			id, issueID, kind, status, leaseExpiresAtText, startedAtText, lastHeartbeatAtText               string
			issueVersionAtStart, contextEventIDAtStart                                                      int64
		)
		if err := rows.Scan(&id, &issueID, &agentLabel, &kind, &status, &issueVersionAtStart, &contextEventIDAtStart, &leaseExpiresAtText, &startedAtText, &lastHeartbeatAtText, &finishedAt, &resultSummary, &nextStepsJSON, &verificationJSON, &failureReasonCode, &interruptionReasonCode, &reasonDetails); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "attempts")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(issueID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
		}
		leaseExpiresAt, err := parseLogicalProjectTimestamp("lease_expires_at", leaseExpiresAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		startedAt, err := parseLogicalProjectTimestamp("started_at", startedAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		lastHeartbeatAt, err := parseLogicalProjectTimestamp("last_heartbeat_at", lastHeartbeatAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if leaseExpiresAt.After(latest) {
			latest = leaseExpiresAt
		}
		if startedAt.After(latest) {
			latest = startedAt
		}
		if lastHeartbeatAt.After(latest) {
			latest = lastHeartbeatAt
		}
		var nextSteps []string
		if nextStepsJSON.Valid {
			nextSteps, err = parseLogicalStringArray("next_steps", nextStepsJSON.String)
			if err != nil {
				return nil, time.Time{}, err
			}
		} else {
			nextSteps = []string{}
		}
		var verification []string
		if verificationJSON.Valid {
			verification, err = parseLogicalStringArray("verification", verificationJSON.String)
			if err != nil {
				return nil, time.Time{}, err
			}
		} else {
			verification = []string{}
		}
		attempt := domain.LogicalAttempt{
			ID:                     id,
			IssueID:                issueID,
			SessionID:              nil,
			AgentLabel:             nullableLogicalString(agentLabel),
			Kind:                   kind,
			Status:                 status,
			IssueVersionAtStart:    issueVersionAtStart,
			ContextEventIDAtStart:  contextEventIDAtStart,
			LeaseExpiresAt:         formatLogicalProjectTimestamp(leaseExpiresAt),
			StartedAt:              formatLogicalProjectTimestamp(startedAt),
			LastHeartbeatAt:        formatLogicalProjectTimestamp(lastHeartbeatAt),
			FinishedAt:             nullableLogicalString(finishedAt),
			ResultSummary:          nullableLogicalString(resultSummary),
			NextSteps:              nextSteps,
			Verification:           verification,
			FailureReasonCode:      nullableLogicalString(failureReasonCode),
			InterruptionReasonCode: nullableLogicalString(interruptionReasonCode),
			ReasonDetails:          nullableLogicalString(reasonDetails),
		}
		if finishedAt.Valid {
			finishedTime, err := parseLogicalProjectTimestamp("finished_at", finishedAt.String)
			if err != nil {
				return nil, time.Time{}, err
			}
			if finishedTime.After(latest) {
				latest = finishedTime
			}
			attempt.FinishedAt = ptrLogicalString(formatLogicalProjectTimestamp(finishedTime))
		}
		attempts = append(attempts, attempt)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return attempts, latest, nil
}

func readLogicalAttemptNotes(ctx context.Context, query Queryer) ([]domain.LogicalAttemptNote, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT an.id, an.attempt_id, an.kind, an.content, an.next_steps_json, an.important, an.created_at
		FROM attempt_notes an
		JOIN work_attempts a ON an.attempt_id = a.id
		JOIN issues i ON a.issue_id = i.id
		WHERE i.archived_at IS NULL AND a.status <> 'active'
		ORDER BY an.created_at ASC, an.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	attemptNotes := make([]domain.LogicalAttemptNote, 0)
	var latest time.Time
	for rows.Next() {
		var (
			nextStepsJSON                               sql.NullString
			id, attemptID, kind, content, createdAtText string
			important                                   int
		)
		if err := rows.Scan(&id, &attemptID, &kind, &content, &nextStepsJSON, &important, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "attempt_notes")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(attemptID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "attempt_id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		var nextSteps []string
		if nextStepsJSON.Valid {
			nextSteps, err = parseLogicalStringArray("next_steps", nextStepsJSON.String)
			if err != nil {
				return nil, time.Time{}, err
			}
		} else {
			nextSteps = []string{}
		}
		attemptNotes = append(attemptNotes, domain.LogicalAttemptNote{ID: id, AttemptID: attemptID, Kind: kind, Content: content, NextSteps: nextSteps, Important: important == 1, CreatedAt: formatLogicalProjectTimestamp(createdAt)})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return attemptNotes, latest, nil
}

func readLogicalArtifacts(ctx context.Context, query Queryer) ([]domain.LogicalArtifact, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT a.id, a.issue_id, a.attempt_id, a.type, a.uri, a.title, a.metadata, a.created_at
		FROM artifacts a
		JOIN issues i ON a.issue_id = i.id
		WHERE i.archived_at IS NULL
			AND (a.attempt_id IS NULL OR a.attempt_id NOT IN (SELECT id FROM work_attempts WHERE status = 'active'))
		ORDER BY a.created_at ASC, a.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	artifacts := make([]domain.LogicalArtifact, 0)
	var latest time.Time
	for rows.Next() {
		var (
			attemptID, title                              sql.NullString
			metadata                                      sql.NullString
			id, issueID, artifactType, uri, createdAtText string
		)
		if err := rows.Scan(&id, &issueID, &attemptID, &artifactType, &uri, &title, &metadata, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "artifacts")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(issueID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		var rawMetadata json.RawMessage
		if metadata.Valid {
			rawMetadata, err = parseLogicalJSONBytes("metadata", metadata.String)
			if err != nil {
				return nil, time.Time{}, err
			}
			if strings.TrimSpace(metadata.String) == "null" {
				rawMetadata = nil
			}
		}
		artifacts = append(artifacts, domain.LogicalArtifact{ID: id, IssueID: issueID, AttemptID: nullableLogicalString(attemptID), Type: artifactType, URI: uri, Title: nullableLogicalString(title), Metadata: rawMetadata, CreatedAt: formatLogicalProjectTimestamp(createdAt)})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return artifacts, latest, nil
}

// readLogicalReservations exports released reservations whose owning
// attempt itself crosses the interchange boundary. Two filters matter:
// active reservations are excluded because nothing in the destination
// database would hold their lease, and a released reservation whose
// attempt is still active is excluded too, because readLogicalAttempts
// drops active attempts and the row would import as a dangling reference.
func readLogicalReservations(ctx context.Context, query Queryer) ([]domain.LogicalReservation, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT r.id, r.issue_id, r.attempt_id, r.kind, r.display_value, r.comparison_value, r.normalized_json, r.status, r.created_at, r.released_at, r.release_reason
		FROM resource_reservations r
		JOIN issues i ON r.issue_id = i.id
		JOIN work_attempts a ON r.attempt_id = a.id
		WHERE i.archived_at IS NULL AND a.status <> 'active' AND r.status = 'released'
		ORDER BY r.created_at ASC, r.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	reservations := make([]domain.LogicalReservation, 0)
	var latest time.Time
	for rows.Next() {
		var (
			id, issueID, attemptID, kind, displayValue string
			comparisonValue, normalizedJSON, status    string
			createdAtText                              string
			releasedAtText, releaseReason              sql.NullString
		)
		if err := rows.Scan(&id, &issueID, &attemptID, &kind, &displayValue, &comparisonValue, &normalizedJSON, &status, &createdAtText, &releasedAtText, &releaseReason); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "reservations")
		}
		// The storage CHECK pairs status = 'released' with both release
		// columns, so a row reaching here without them is corruption, not
		// a shape this exporter should paper over.
		if !releasedAtText.Valid || !releaseReason.Valid {
			return nil, time.Time{}, corruptLogicalProjectField(nil, "reservations", "INVALID_VALUE")
		}
		if !json.Valid([]byte(normalizedJSON)) {
			return nil, time.Time{}, corruptLogicalProjectField(nil, "normalized_json", "INVALID_JSON")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		releasedAt, err := parseLogicalProjectTimestamp("released_at", releasedAtText.String)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		if releasedAt.After(latest) {
			latest = releasedAt
		}
		reservations = append(reservations, domain.LogicalReservation{
			ID:              id,
			IssueID:         issueID,
			AttemptID:       attemptID,
			Kind:            kind,
			DisplayValue:    displayValue,
			ComparisonValue: comparisonValue,
			NormalizedJSON:  json.RawMessage(normalizedJSON),
			Status:          status,
			CreatedAt:       formatLogicalProjectTimestamp(createdAt),
			ReleasedAt:      formatLogicalProjectTimestamp(releasedAt),
			ReleaseReason:   releaseReason.String,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return reservations, latest, nil
}

func readLogicalEvents(ctx context.Context, query Queryer) ([]domain.LogicalEvent, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT id, issue_id, event_type, attempt_id, payload, created_at, source
		FROM issue_events
		WHERE (issue_id IS NULL OR issue_id IN (SELECT id FROM issues WHERE archived_at IS NULL))
			AND (attempt_id IS NULL OR attempt_id NOT IN (SELECT id FROM work_attempts WHERE status = 'active'))
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	events := make([]domain.LogicalEvent, 0)
	var latest time.Time
	for rows.Next() {
		var (
			issueID, attemptID                            sql.NullString
			id                                            int64
			eventType, payloadText, createdAtText, source string
		)
		if err := rows.Scan(&id, &issueID, &eventType, &attemptID, &payloadText, &createdAtText, &source); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "events")
		}
		if source != domain.LogicalEventSourceIssue && source != domain.LogicalEventSourceReview {
			return nil, time.Time{}, corruptLogicalProjectField(nil, "events", "INVALID_VALUE")
		}
		if issueID.Valid {
			if _, err := ids.ParseStrict(issueID.String); err != nil {
				return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
			}
		}
		if attemptID.Valid {
			if _, err := ids.ParseStrict(attemptID.String); err != nil {
				return nil, time.Time{}, corruptLogicalProjectField(err, "attempt_id", "INVALID_ULID")
			}
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		payload, err := parseLogicalJSONBytes("payload", payloadText)
		if err != nil {
			return nil, time.Time{}, err
		}
		events = append(events, domain.LogicalEvent{SourceID: id, IssueID: nullableLogicalString(issueID), EventType: eventType, SessionID: nil, AttemptID: nullableLogicalString(attemptID), Payload: payload, CreatedAt: formatLogicalProjectTimestamp(createdAt), Source: source})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return events, latest, nil
}

func readLogicalReviewTargets(ctx context.Context, query Queryer) ([]domain.LogicalReviewTarget, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT id, issue_id, issue_version, latest_event_id, artifact_ids_json, purposes_json, created_at
		FROM review_targets
		WHERE issue_id IN (SELECT id FROM issues WHERE archived_at IS NULL)
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	targets := make([]domain.LogicalReviewTarget, 0)
	var latest time.Time
	for rows.Next() {
		var (
			id, issueID, artifactIDsJSON, purposesJSON, createdAtText string
			issueVersion, latestEventID                               int64
		)
		if err := rows.Scan(&id, &issueID, &issueVersion, &latestEventID, &artifactIDsJSON, &purposesJSON, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "review_targets")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(issueID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		artifactIDs, err := parseLogicalStringArray("artifact_ids", artifactIDsJSON)
		if err != nil {
			return nil, time.Time{}, err
		}
		purposes, err := parseLogicalStringArray("purposes", purposesJSON)
		if err != nil {
			return nil, time.Time{}, err
		}
		if err := validateStoredReviewPurposes(purposes); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "purposes", "INVALID_VALUE")
		}
		targets = append(targets, domain.LogicalReviewTarget{
			ID:            id,
			IssueID:       issueID,
			IssueVersion:  issueVersion,
			LatestEventID: latestEventID,
			ArtifactIDs:   artifactIDs,
			Purposes:      logicalPurposesForExport(purposes),
			CreatedAt:     formatLogicalProjectTimestamp(createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return targets, latest, nil
}

func readLogicalReviewRequests(ctx context.Context, query Queryer) ([]domain.LogicalReviewRequest, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT id, target_id, issue_id, target_issue_version, target_event_id, artifact_ids_json, purposes_json, status, supersedes_id, created_at, resolved_at
		FROM review_requests
		WHERE issue_id IN (SELECT id FROM issues WHERE archived_at IS NULL)
			AND status <> 'claimed'
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	requests := make([]domain.LogicalReviewRequest, 0)
	var latest time.Time
	for rows.Next() {
		var (
			id, targetID, issueID, status, artifactIDsJSON, purposesJSON, createdAtText string
			targetIssueVersion, targetEventID                                           int64
			supersedesID, resolvedAtText                                                sql.NullString
		)
		if err := rows.Scan(&id, &targetID, &issueID, &targetIssueVersion, &targetEventID, &artifactIDsJSON, &purposesJSON, &status, &supersedesID, &createdAtText, &resolvedAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "review_requests")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(targetID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "target_id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(issueID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "issue_id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		artifactIDs, err := parseLogicalStringArray("artifact_ids", artifactIDsJSON)
		if err != nil {
			return nil, time.Time{}, err
		}
		purposes, err := parseLogicalStringArray("purposes", purposesJSON)
		if err != nil {
			return nil, time.Time{}, err
		}
		if err := validateStoredReviewPurposes(purposes); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "purposes", "INVALID_VALUE")
		}
		request := domain.LogicalReviewRequest{
			ID:                 id,
			TargetID:           targetID,
			IssueID:            issueID,
			TargetIssueVersion: targetIssueVersion,
			TargetEventID:      targetEventID,
			ArtifactIDs:        artifactIDs,
			Purposes:           logicalPurposesForExport(purposes),
			Status:             status,
			SupersedesID:       nullableLogicalString(supersedesID),
			CreatedAt:          formatLogicalProjectTimestamp(createdAt),
		}
		if resolvedAtText.Valid {
			resolvedAt, err := parseLogicalProjectTimestamp("resolved_at", resolvedAtText.String)
			if err != nil {
				return nil, time.Time{}, err
			}
			if resolvedAt.After(latest) {
				latest = resolvedAt
			}
			request.ResolvedAt = ptrLogicalString(formatLogicalProjectTimestamp(resolvedAt))
		}
		requests = append(requests, request)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return requests, latest, nil
}

func readLogicalReviewOutcomes(ctx context.Context, query Queryer) ([]domain.LogicalReviewOutcome, time.Time, error) {
	rows, err := query.QueryContext(ctx, `
		SELECT ro.id, ro.request_id, ro.attempt_id, ro.outcome, ro.reason, ro.created_at
		FROM review_outcomes ro
		JOIN review_requests rr ON ro.request_id = rr.id
		JOIN issues i ON rr.issue_id = i.id
		WHERE i.archived_at IS NULL
		ORDER BY ro.created_at ASC, ro.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	outcomes := make([]domain.LogicalReviewOutcome, 0)
	var latest time.Time
	for rows.Next() {
		var (
			id, requestID, attemptID, outcome, createdAtText string
			reason                                           sql.NullString
		)
		if err := rows.Scan(&id, &requestID, &attemptID, &outcome, &reason, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "review_outcomes")
		}
		if _, err := ids.ParseStrict(id); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(requestID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "request_id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(attemptID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "attempt_id", "INVALID_ULID")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		outcomes = append(outcomes, domain.LogicalReviewOutcome{
			ID:        id,
			RequestID: requestID,
			AttemptID: attemptID,
			Outcome:   outcome,
			Reason:    nullableLogicalString(reason),
			CreatedAt: formatLogicalProjectTimestamp(createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return outcomes, latest, nil
}

func readLogicalReviewEvents(ctx context.Context, query Queryer) ([]domain.LogicalReviewEvent, time.Time, error) {
	// review_events was folded into issue_events (source='review') by
	// migration 008; request_id/target_id are no longer their own columns
	// there, so pull them back out of the payload every review event
	// already carries them in (see payloadForReviewEvent in reviews.go --
	// every review_* event type sets both unconditionally). The unified
	// log retains events naming excluded requests as history. Only project
	// those whose request crosses the boundary, including on re-export
	// when a previously excluded claim has no request row at all.
	rows, err := query.QueryContext(ctx, `
		SELECT e.id, json_extract(e.payload, '$.request_id'), json_extract(e.payload, '$.target_id'),
			e.attempt_id, e.event_type, e.payload, e.created_at
		FROM issue_events e
		JOIN review_requests r ON r.id = json_extract(e.payload, '$.request_id')
		WHERE e.source = 'review'
			AND r.status <> 'claimed'
			AND r.issue_id IN (SELECT id FROM issues WHERE archived_at IS NULL)
			AND (e.issue_id IS NULL OR e.issue_id IN (SELECT id FROM issues WHERE archived_at IS NULL))
			AND (e.attempt_id IS NULL OR e.attempt_id NOT IN (SELECT id FROM work_attempts WHERE status = 'active'))
		ORDER BY e.created_at ASC, e.id ASC`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()

	events := make([]domain.LogicalReviewEvent, 0)
	var latest time.Time
	for rows.Next() {
		var (
			sourceID                       int64
			requestID, targetID, eventType string
			payloadText, createdAtText     string
			attemptIDNull                  sql.NullString
		)
		if err := rows.Scan(&sourceID, &requestID, &targetID, &attemptIDNull, &eventType, &payloadText, &createdAtText); err != nil {
			return nil, time.Time{}, corruptLogicalProjectValue(err, "review_events")
		}
		if _, err := ids.ParseStrict(requestID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "request_id", "INVALID_ULID")
		}
		if _, err := ids.ParseStrict(targetID); err != nil {
			return nil, time.Time{}, corruptLogicalProjectField(err, "target_id", "INVALID_ULID")
		}
		if attemptIDNull.Valid {
			if _, err := ids.ParseStrict(attemptIDNull.String); err != nil {
				return nil, time.Time{}, corruptLogicalProjectField(err, "attempt_id", "INVALID_ULID")
			}
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return nil, time.Time{}, err
		}
		if createdAt.After(latest) {
			latest = createdAt
		}
		payload, err := parseLogicalJSONBytes("payload", payloadText)
		if err != nil {
			return nil, time.Time{}, err
		}
		events = append(events, domain.LogicalReviewEvent{
			SourceID:  sourceID,
			RequestID: requestID,
			TargetID:  targetID,
			AttemptID: nullableLogicalString(attemptIDNull),
			EventType: eventType,
			Payload:   payload,
			CreatedAt: formatLogicalProjectTimestamp(createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return events, latest, nil
}

// readLogicalGates exports the durable workflow-gate state (ISSUE-175 AC3).
// The attempt-owned entities (attempt snapshots, evidence, evidence events)
// follow readLogicalReservations' rule: only rows whose owning attempt
// itself crosses the boundary (non-active, unarchived issue) are exported.
// Review-target snapshots and approvals follow the review entities'
// unarchived-issue filter; approvals additionally require their approving
// attempt to be exported.
func readLogicalGates(ctx context.Context, query Queryer) (domain.LogicalGatesExtension, time.Time, error) {
	extension := domain.LogicalGatesExtension{
		Version:               domain.LogicalGatesExtensionVersion,
		Policies:              []domain.LogicalWorkflowPolicy{},
		PolicyEvents:          []domain.LogicalWorkflowPolicyEvent{},
		AttemptSnapshots:      []domain.LogicalAttemptGateSnapshot{},
		ReviewTargetSnapshots: []domain.LogicalReviewTargetGateSnapshot{},
		Evidence:              []domain.LogicalGateEvidence{},
		EvidenceEvents:        []domain.LogicalGateEvidenceEvent{},
		ReviewApprovals:       []domain.LogicalReviewApproval{},
	}
	var latest time.Time
	observe := func(moments ...time.Time) {
		for _, moment := range moments {
			if moment.After(latest) {
				latest = moment
			}
		}
	}

	rows, err := query.QueryContext(ctx, `
		SELECT id, selector_json, requirements_json, status, version, created_at, updated_at
		FROM workflow_policies
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return extension, time.Time{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, selectorJSON, requirementsJSON, status string
			version                                    int64
			createdAtText, updatedAtText               string
		)
		if err := rows.Scan(&id, &selectorJSON, &requirementsJSON, &status, &version, &createdAtText, &updatedAtText); err != nil {
			return extension, time.Time{}, corruptLogicalProjectValue(err, "workflow_policies")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return extension, time.Time{}, err
		}
		updatedAt, err := parseLogicalProjectTimestamp("updated_at", updatedAtText)
		if err != nil {
			return extension, time.Time{}, err
		}
		observe(createdAt, updatedAt)
		extension.Policies = append(extension.Policies, domain.LogicalWorkflowPolicy{
			ID: id, SelectorJSON: json.RawMessage(selectorJSON), RequirementsJSON: json.RawMessage(requirementsJSON),
			Status: status, Version: version,
			CreatedAt: formatLogicalProjectTimestamp(createdAt), UpdatedAt: formatLogicalProjectTimestamp(updatedAt),
		})
	}
	if err := rows.Err(); err != nil {
		return extension, time.Time{}, err
	}

	eventRows, err := query.QueryContext(ctx, `
		SELECT id, policy_id, event_type, session_id, prior_version, new_version, payload, created_at
		FROM workflow_policy_events
		ORDER BY id ASC`)
	if err != nil {
		return extension, time.Time{}, err
	}
	defer eventRows.Close()
	for eventRows.Next() {
		var (
			sourceID, newVersion int64
			policyID, eventType  string
			sessionID            sql.NullString
			priorVersion         sql.NullInt64
			payload              string
			createdAtText        string
		)
		if err := eventRows.Scan(&sourceID, &policyID, &eventType, &sessionID, &priorVersion, &newVersion, &payload, &createdAtText); err != nil {
			return extension, time.Time{}, corruptLogicalProjectValue(err, "workflow_policy_events")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return extension, time.Time{}, err
		}
		observe(createdAt)
		event := domain.LogicalWorkflowPolicyEvent{
			SourceID: sourceID, PolicyID: policyID, EventType: eventType,
			SessionID: nil, NewVersion: newVersion,
			Payload: json.RawMessage(payload), CreatedAt: formatLogicalProjectTimestamp(createdAt),
		}
		if priorVersion.Valid {
			value := priorVersion.Int64
			event.PriorVersion = &value
		}
		extension.PolicyEvents = append(extension.PolicyEvents, event)
	}
	if err := eventRows.Err(); err != nil {
		return extension, time.Time{}, err
	}

	attemptSnapshotRows, err := query.QueryContext(ctx, `
		SELECT s.attempt_id, s.requirements_json, s.source_policies_json, s.fingerprint, s.issue_version, s.created_at
		FROM attempt_gate_snapshots s
		JOIN work_attempts a ON s.attempt_id = a.id
		JOIN issues i ON a.issue_id = i.id
		WHERE i.archived_at IS NULL AND a.status <> 'active'
		ORDER BY s.created_at ASC, s.attempt_id ASC`)
	if err != nil {
		return extension, time.Time{}, err
	}
	defer attemptSnapshotRows.Close()
	for attemptSnapshotRows.Next() {
		snapshot, createdAt, err := scanLogicalGateSnapshot(attemptSnapshotRows, "attempt_gate_snapshots")
		if err != nil {
			return extension, time.Time{}, err
		}
		observe(createdAt)
		extension.AttemptSnapshots = append(extension.AttemptSnapshots, domain.LogicalAttemptGateSnapshot{
			AttemptID: snapshot.ownerID, RequirementsJSON: snapshot.requirements, SourcePoliciesJSON: snapshot.sourcePolicies,
			Fingerprint: snapshot.fingerprint, IssueVersion: snapshot.issueVersion, CreatedAt: snapshot.createdAt,
		})
	}
	if err := attemptSnapshotRows.Err(); err != nil {
		return extension, time.Time{}, err
	}

	targetSnapshotRows, err := query.QueryContext(ctx, `
		SELECT s.target_id, s.requirements_json, s.source_policies_json, s.fingerprint, s.issue_version, s.created_at
		FROM review_target_gate_snapshots s
		JOIN review_targets t ON s.target_id = t.id
		WHERE t.issue_id IN (SELECT id FROM issues WHERE archived_at IS NULL)
		ORDER BY s.created_at ASC, s.target_id ASC`)
	if err != nil {
		return extension, time.Time{}, err
	}
	defer targetSnapshotRows.Close()
	for targetSnapshotRows.Next() {
		snapshot, createdAt, err := scanLogicalGateSnapshot(targetSnapshotRows, "review_target_gate_snapshots")
		if err != nil {
			return extension, time.Time{}, err
		}
		observe(createdAt)
		extension.ReviewTargetSnapshots = append(extension.ReviewTargetSnapshots, domain.LogicalReviewTargetGateSnapshot{
			TargetID: snapshot.ownerID, RequirementsJSON: snapshot.requirements, SourcePoliciesJSON: snapshot.sourcePolicies,
			Fingerprint: snapshot.fingerprint, IssueVersion: snapshot.issueVersion, CreatedAt: snapshot.createdAt,
		})
	}
	if err := targetSnapshotRows.Err(); err != nil {
		return extension, time.Time{}, err
	}

	evidenceRows, err := query.QueryContext(ctx, `
		SELECT e.id, e.attempt_id, e.issue_id, e.key, e.result, e.summary, e.details, e.artifact_ids_json, e.version, e.created_at, e.updated_at
		FROM gate_evidence e
		JOIN work_attempts a ON e.attempt_id = a.id
		JOIN issues i ON e.issue_id = i.id
		WHERE i.archived_at IS NULL AND a.status <> 'active'
		ORDER BY e.created_at ASC, e.id ASC`)
	if err != nil {
		return extension, time.Time{}, err
	}
	defer evidenceRows.Close()
	for evidenceRows.Next() {
		var (
			id, attemptID, issueID, key, result, summary string
			details                                      sql.NullString
			artifactIDsJSON                              string
			version                                      int64
			createdAtText, updatedAtText                 string
		)
		if err := evidenceRows.Scan(&id, &attemptID, &issueID, &key, &result, &summary, &details, &artifactIDsJSON, &version, &createdAtText, &updatedAtText); err != nil {
			return extension, time.Time{}, corruptLogicalProjectValue(err, "gate_evidence")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return extension, time.Time{}, err
		}
		updatedAt, err := parseLogicalProjectTimestamp("updated_at", updatedAtText)
		if err != nil {
			return extension, time.Time{}, err
		}
		artifactIDs, err := parseLogicalStringArray("artifact_ids", artifactIDsJSON)
		if err != nil {
			return extension, time.Time{}, err
		}
		observe(createdAt, updatedAt)
		extension.Evidence = append(extension.Evidence, domain.LogicalGateEvidence{
			ID: id, AttemptID: attemptID, IssueID: issueID, Key: key, Result: result, Summary: summary,
			Details: nullableLogicalString(details), ArtifactIDs: artifactIDs, Version: version,
			CreatedAt: formatLogicalProjectTimestamp(createdAt), UpdatedAt: formatLogicalProjectTimestamp(updatedAt),
		})
	}
	if err := evidenceRows.Err(); err != nil {
		return extension, time.Time{}, err
	}

	evidenceEventRows, err := query.QueryContext(ctx, `
		SELECT ev.id, ev.evidence_id, ev.attempt_id, ev.issue_id, ev.key, ev.event_type, ev.version, ev.payload, ev.created_at
		FROM gate_evidence_events ev
		JOIN work_attempts a ON ev.attempt_id = a.id
		JOIN issues i ON ev.issue_id = i.id
		WHERE i.archived_at IS NULL AND a.status <> 'active'
		ORDER BY ev.id ASC`)
	if err != nil {
		return extension, time.Time{}, err
	}
	defer evidenceEventRows.Close()
	for evidenceEventRows.Next() {
		var (
			sourceID, version                              int64
			evidenceID, attemptID, issueID, key, eventType string
			payload, createdAtText                         string
		)
		if err := evidenceEventRows.Scan(&sourceID, &evidenceID, &attemptID, &issueID, &key, &eventType, &version, &payload, &createdAtText); err != nil {
			return extension, time.Time{}, corruptLogicalProjectValue(err, "gate_evidence_events")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return extension, time.Time{}, err
		}
		observe(createdAt)
		extension.EvidenceEvents = append(extension.EvidenceEvents, domain.LogicalGateEvidenceEvent{
			SourceID: sourceID, EvidenceID: evidenceID, AttemptID: attemptID, IssueID: issueID, Key: key,
			EventType: eventType, Version: version, Payload: json.RawMessage(payload),
			CreatedAt: formatLogicalProjectTimestamp(createdAt),
		})
	}
	if err := evidenceEventRows.Err(); err != nil {
		return extension, time.Time{}, err
	}

	approvalRows, err := query.QueryContext(ctx, `
		SELECT ap.id, ap.issue_id, ap.target_id, ap.request_id, ap.attempt_id, ap.purpose, ap.target_issue_version, ap.target_event_id, ap.version, ap.created_at,
			EXISTS (SELECT 1 FROM review_approval_staleness WHERE approval_id = ap.id)
			OR EXISTS (SELECT 1 FROM issue_events AS event WHERE event.issue_id = ap.issue_id
				AND event.id > ap.target_event_id AND `+reviewedWorkEventScopeSQL+`
				AND NOT (`+priorityOnlyIssueUpdateSQL+`)),
			MAX(0, ap.target_event_id - (SELECT COALESCE(MAX(id), 0) FROM issue_events))
		FROM review_approvals ap
		JOIN work_attempts a ON ap.attempt_id = a.id
		JOIN issues i ON ap.issue_id = i.id
		WHERE i.archived_at IS NULL AND a.status <> 'active'
		ORDER BY ap.created_at ASC, ap.id ASC`)
	if err != nil {
		return extension, time.Time{}, err
	}
	defer approvalRows.Close()
	for approvalRows.Next() {
		var (
			id, issueID, targetID, requestID, attemptID, purpose     string
			targetIssueVersion, targetEventID, version, futureOffset int64
			createdAtText                                            string
			knownStale                                               bool
		)
		if err := approvalRows.Scan(&id, &issueID, &targetID, &requestID, &attemptID, &purpose, &targetIssueVersion, &targetEventID, &version, &createdAtText, &knownStale, &futureOffset); err != nil {
			return extension, time.Time{}, corruptLogicalProjectValue(err, "review_approvals")
		}
		createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
		if err != nil {
			return extension, time.Time{}, err
		}
		observe(createdAt)
		extension.ReviewApprovals = append(extension.ReviewApprovals, domain.LogicalReviewApproval{
			ID: id, IssueID: issueID, TargetID: targetID, RequestID: requestID, AttemptID: attemptID,
			Purpose: purpose, TargetIssueVersion: targetIssueVersion, TargetEventID: targetEventID,
			Version: version, CreatedAt: formatLogicalProjectTimestamp(createdAt), KnownStale: knownStale, FutureCursorOffset: futureOffset,
		})
	}
	if err := approvalRows.Err(); err != nil {
		return extension, time.Time{}, err
	}

	return extension, latest, nil
}

// scannedGateSnapshot carries one scanned snapshot row shared by the two
// snapshot tables.
type scannedGateSnapshot struct {
	ownerID        string
	requirements   json.RawMessage
	sourcePolicies json.RawMessage
	fingerprint    string
	issueVersion   int64
	createdAt      string
}

func scanLogicalGateSnapshot(rows *sql.Rows, table string) (scannedGateSnapshot, time.Time, error) {
	var (
		ownerID, requirementsJSON, sourcePoliciesJSON, fingerprint string
		issueVersion                                               int64
		createdAtText                                              string
	)
	if err := rows.Scan(&ownerID, &requirementsJSON, &sourcePoliciesJSON, &fingerprint, &issueVersion, &createdAtText); err != nil {
		return scannedGateSnapshot{}, time.Time{}, corruptLogicalProjectValue(err, table)
	}
	createdAt, err := parseLogicalProjectTimestamp("created_at", createdAtText)
	if err != nil {
		return scannedGateSnapshot{}, time.Time{}, err
	}
	return scannedGateSnapshot{
		ownerID:        ownerID,
		requirements:   json.RawMessage(requirementsJSON),
		sourcePolicies: json.RawMessage(sourcePoliciesJSON),
		fingerprint:    fingerprint,
		issueVersion:   issueVersion,
		createdAt:      formatLogicalProjectTimestamp(createdAt),
	}, createdAt, nil
}

func parseLogicalStringArray(field, value string) ([]string, error) {
	if !json.Valid([]byte(value)) {
		return nil, corruptLogicalProjectField(fmt.Errorf("invalid JSON for %s", field), field, "INVALID_JSON")
	}
	result, err := unmarshalArtifactIDs([]byte(value))
	if err != nil {
		return nil, corruptLogicalProjectField(err, field, "INVALID_JSON_TYPE")
	}
	if result == nil {
		return []string{}, nil
	}
	return result, nil
}
