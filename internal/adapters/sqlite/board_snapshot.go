package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

// BoardSnapshotRepository loads full BoardService and IssueDetailService
// aggregates inside single SQLite read snapshots so sections never tear across
// concurrent writers and active-attempt gates never pay O(N) read transactions.
type BoardSnapshotRepository struct {
	db                    *DB
	afterFirstReadForTest func()
}

// NewBoardSnapshotRepository returns a single-snapshot board and issue-detail
// loader backed by database.
func NewBoardSnapshotRepository(database *DB) (*BoardSnapshotRepository, error) {
	if database == nil {
		return nil, domain.NewError(domain.CodeStorageConfiguration, "board snapshot database is required", false)
	}
	return &BoardSnapshotRepository{db: database}, nil
}

const loadBoardWatermarkQuery = `
SELECT
	COUNT(*),
	COALESCE(MAX(id), ''),
	COALESCE(MIN(lease_expires_at), '')
FROM work_attempts
WHERE status = 'active' AND lease_expires_at > ?
`

// LoadBoardWatermark computes a board state watermark within a single SQLite
// read snapshot anchored at now, combining the DB write generation counter,
// the dedicated watermark connection's PRAGMA data_version, and an indexed
// active-lease summary so external-process writes across pooled connections
// and clock-only lease expirations are detected without scanning board-visible
// tables.
func (repository *BoardSnapshotRepository) LoadBoardWatermark(ctx context.Context, now time.Time) (string, error) {
	if repository == nil || repository.db == nil {
		return "", domain.NewError(domain.CodeStorageConfiguration, "board snapshot database is required", false)
	}
	nowText := formatStorageTime(now.UTC())
	var (
		attemptsLiveLeaseCount        int64
		attemptsLiveLeaseMaxID        string
		attemptsLiveLeaseMinExpiresAt string
		dataVersion                   int64
		writeGen                      uint64
		connEpoch                     uint64
	)
	if err := repository.db.readWatermarkSnapshot(ctx, func(ctx context.Context, query Queryer, epoch uint64) error {
		// Query active leases first so SQLite opens the WAL read snapshot before
		// inspecting PRAGMA data_version within the same snapshot.
		if err := query.QueryRowContext(ctx, loadBoardWatermarkQuery, nowText).Scan(
			&attemptsLiveLeaseCount,
			&attemptsLiveLeaseMaxID,
			&attemptsLiveLeaseMinExpiresAt,
		); err != nil {
			return err
		}
		if err := query.QueryRowContext(ctx, "PRAGMA data_version").Scan(&dataVersion); err != nil {
			return err
		}
		writeGen = repository.db.WriteGeneration()
		connEpoch = epoch
		return nil
	}); err != nil {
		return "", err
	}

	combined := fmt.Sprintf(
		"gen=%d|epoch=%d|dv=%d|alive=%d/%s/%s",
		writeGen,
		connEpoch,
		dataVersion,
		attemptsLiveLeaseCount,
		attemptsLiveLeaseMaxID,
		attemptsLiveLeaseMinExpiresAt,
	)
	sum := sha256.Sum256([]byte(combined))
	return hex.EncodeToString(sum[:]), nil
}

// LoadBoardSnapshot loads every bounded section of domain.BoardResult inside a
// single SQLite read snapshot anchored at now.
func (repository *BoardSnapshotRepository) LoadBoardSnapshot(ctx context.Context, now time.Time) (domain.BoardResult, error) {
	if repository == nil || repository.db == nil {
		return domain.BoardResult{}, domain.NewError(domain.CodeStorageConfiguration, "board snapshot database is required", false)
	}
	now = now.UTC()

	var result domain.BoardResult
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		statusCounts, err := countIssuesByEffectiveStatus(ctx, query, now)
		if err != nil {
			return err
		}
		if repository.afterFirstReadForTest != nil {
			repository.afterFirstReadForTest()
		}

		projectID, projectName, err := readBoardProjectMetadata(ctx, query)
		if err != nil {
			return err
		}

		blockedIssues, hasMoreBlocked, err := loadBoardBlockedIssues(ctx, query, now)
		if err != nil {
			return err
		}

		activeAttempts, err := listActiveAttemptsSnapshot(ctx, query, now, domain.MaxBoardCollectionLimit)
		if err != nil {
			return err
		}
		if err := enrichActiveAttemptCheckpointProgress(ctx, query, activeAttempts.Items); err != nil {
			return err
		}

		activeReservations, hasMoreReservations, err := loadReservationsSnapshot(ctx, query, liveReservationPredicate, []any{formatStorageTime(now)}, domain.MaxBoardCollectionLimit)
		if err != nil {
			return err
		}

		attemptGates, err := loadAttemptGatesSnapshot(ctx, query, activeAttempts.Items, now)
		if err != nil {
			return err
		}

		reviewRequests, reviewStates, hasMoreReviews, err := loadOpenReviewRequestsWithStatesSnapshot(ctx, query, domain.MaxBoardCollectionLimit, now)
		if err != nil {
			return err
		}
		issueDisplayIDs, issueTitles, err := loadBoardIssueDisplayIDs(ctx, query, reviewRequests, activeReservations)
		if err != nil {
			return err
		}

		planningGraph, err := loadBoardPlanningGraphSnapshot(ctx, query, now)
		if err != nil {
			return err
		}

		entryPointPrompts, err := loadBoardEntryPointPromptsSnapshot(ctx, query, planningGraph.EntryPoints, now)
		if err != nil {
			return err
		}

		result = domain.BoardResult{
			ProjectID:          projectID,
			ProjectName:        projectName,
			GeneratedAt:        now,
			StatusCounts:       statusCounts,
			ActiveAttempts:     activeAttempts.Items,
			AttemptGates:       attemptGates,
			ActiveReservations: activeReservations,
			BlockedIssues:      blockedIssues,
			ReviewRequests:     reviewRequests,
			ReviewStates:       reviewStates,
			EntryPointPrompts:  entryPointPrompts,
			PlanningGraph:      planningGraph,
			IssueDisplayIDs:    issueDisplayIDs,
			IssueTitles:        issueTitles,
			Truncation: domain.BoardTruncation{
				BlockedIssues:      hasMoreBlocked,
				ActiveAttempts:     activeAttempts.HasMore,
				ActiveReservations: hasMoreReservations,
				ReviewRequests:     hasMoreReviews,
			},
		}
		return nil
	})
	if err != nil {
		return domain.BoardResult{}, err
	}
	return result, nil
}

// LoadIssueDetailSnapshot loads every bounded section of domain.IssueDetail
// inside a single SQLite read snapshot anchored at command.Now.
func (repository *BoardSnapshotRepository) LoadIssueDetailSnapshot(ctx context.Context, command ports.LoadIssueDetailSnapshotCommand) (domain.IssueDetail, error) {
	if repository == nil || repository.db == nil {
		return domain.IssueDetail{}, domain.NewError(domain.CodeStorageConfiguration, "board snapshot database is required", false)
	}
	if command.Identifier.Kind != domain.IssueIdentifierInternalID && command.Identifier.Kind != domain.IssueIdentifierDisplayID {
		return domain.IssueDetail{}, domain.NewError(
			domain.CodeInvalidArgument,
			"issue identifier is invalid",
			false,
			domain.Detail{Field: "issue_id", Code: "INVALID_IDENTIFIER"},
		)
	}
	now := command.Now.UTC()

	var detail domain.IssueDetail
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		issue, err := loadIssueByIdentifier(ctx, query, command.Identifier, repository.afterFirstReadForTest)
		if err != nil {
			return err
		}

		projectID, projectName, err := readBoardProjectMetadata(ctx, query)
		if err != nil {
			return err
		}

		graph, err := loadIssueDetailGraphSnapshot(ctx, query, issue, now)
		if err != nil {
			return err
		}

		activityInput, err := validateActivityInput(domain.GetIssueActivityInput{
			IssueID: issue.ID,
			Limit:   20,
			Order:   domain.ActivityOrderNewestFirst,
		})
		if err != nil {
			return err
		}
		activity, err := loadIssueActivityFromQuery(ctx, query, issue.ID, activityInput, nil)
		if err != nil {
			return err
		}

		reservationRows, hasMoreReservations, err := loadReservationsSnapshot(ctx, query, "issue_id = ?", []any{issue.ID}, domain.DefaultReservationHistoryLimit)
		if err != nil {
			return err
		}

		gates, err := buildWorkContextGateSummary(ctx, query, issue.ID, issue, now)
		if err != nil {
			return err
		}

		promptContext, err := loadIssuePromptContextSnapshot(ctx, query, issue, now)
		if err != nil {
			return err
		}

		summaries, err := loadIssueDetailSummariesSnapshot(ctx, query, issue.ID, promptContext)
		if err != nil {
			return err
		}

		assembled, err := domain.AssembleIssueDetail(issue, graph, activity, reservationRows, hasMoreReservations, gates)
		if err != nil {
			return err
		}
		domain.ApplyIssueDetailSummaries(&assembled, summaries)
		assembled.ProjectID = projectID
		assembled.ProjectName = projectName
		assembled.PromptContext = promptContext
		detail = assembled
		return nil
	})
	if err != nil {
		return domain.IssueDetail{}, err
	}
	return detail, nil
}

func enrichActiveAttemptCheckpointProgress(ctx context.Context, query Queryer, activeAttempts []domain.ActiveAttemptSummary) error {
	if len(activeAttempts) == 0 {
		return nil
	}
	uniqueAttemptIDs := make([]string, 0, len(activeAttempts))
	seen := make(map[string]struct{}, len(activeAttempts))
	for _, attempt := range activeAttempts {
		if _, exists := seen[attempt.AttemptID]; exists {
			continue
		}
		seen[attempt.AttemptID] = struct{}{}
		uniqueAttemptIDs = append(uniqueAttemptIDs, attempt.AttemptID)
	}
	type progress struct {
		count int
		last  *time.Time
	}
	byAttempt := make(map[string]progress, len(uniqueAttemptIDs))
	if err := forEachSQLiteChunk(uniqueAttemptIDs, func(chunk []string) error {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := query.QueryContext(ctx, `SELECT attempt_id, COUNT(*), MAX(created_at)
			FROM attempt_notes
			WHERE attempt_id IN (`+graphPlaceholders(len(chunk))+`)
			GROUP BY attempt_id`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				attemptID string
				count     int
				lastText  sql.NullString
			)
			if err := rows.Scan(&attemptID, &count, &lastText); err != nil {
				return err
			}
			var last *time.Time
			if lastText.Valid && strings.TrimSpace(lastText.String) != "" {
				parsed, err := parseStorageTime(lastText.String)
				if err != nil {
					return wrapProjectionCorrupt(err, "stored attempt note timestamp is invalid")
				}
				utc := parsed.UTC()
				last = &utc
			}
			byAttempt[attemptID] = progress{count: count, last: last}
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	for i := range activeAttempts {
		entry, ok := byAttempt[activeAttempts[i].AttemptID]
		if !ok {
			continue
		}
		activeAttempts[i].CheckpointCount = entry.count
		if entry.last != nil {
			utc := entry.last.UTC()
			activeAttempts[i].LastCheckpointAt = &utc
		}
	}
	return nil
}

func loadIssueDetailSummariesSnapshot(ctx context.Context, query Queryer, issueID string, promptContext *domain.IssuePromptContext) (domain.IssueDetailSummaries, error) {
	var summaries domain.IssueDetailSummaries
	attempt, err := scanActivityAttempt(query.QueryRowContext(ctx, `SELECT id, issue_id, session_id, agent_label, kind, status,
			issue_version_at_start, context_event_id_at_start, lease_expires_at,
			started_at, last_heartbeat_at, finished_at, result_summary, next_steps_json,
			verification_json, failure_reason_code, interruption_reason_code, reason_details
		FROM work_attempts
		WHERE issue_id = ?
		ORDER BY started_at DESC, id DESC
		LIMIT 1`, issueID))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.IssueDetailSummaries{}, err
		}
	} else {
		summaries.LatestAttempt = &attempt
	}

	if promptContext != nil && promptContext.Review != nil {
		rev := promptContext.Review.Request
		rev.ArtifactIDs = slices.Clone(rev.ArtifactIDs)
		rev.Purposes = slices.Clone(rev.Purposes)
		rev.SupersedesID = copyOptionalString(rev.SupersedesID)
		rev.ActiveAttemptID = copyOptionalString(rev.ActiveAttemptID)
		if rev.ResolvedAt != nil {
			t := rev.ResolvedAt.UTC()
			rev.ResolvedAt = &t
		}
		summaries.OpenReview = &rev
		summaries.OpenReviewState = &domain.BoardReviewState{
			TargetFreshness: promptContext.Review.TargetFreshness,
			ReviewClaimable: promptContext.Review.ReviewClaimable,
		}
	}

	rows, err := query.QueryContext(ctx, `SELECT id, issue_id, title, summary, content, status, supersedes_id, created_by_session_id, created_at
		FROM decisions
		WHERE issue_id = ? AND status = 'active'
		ORDER BY created_at DESC, id DESC
		LIMIT 20`, issueID)
	if err != nil {
		return domain.IssueDetailSummaries{}, err
	}
	decisions := make([]domain.Decision, 0)
	for rows.Next() {
		decision, err := scanActivityDecision(rows)
		if err != nil {
			rows.Close()
			return domain.IssueDetailSummaries{}, err
		}
		decisions = append(decisions, decision)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return domain.IssueDetailSummaries{}, err
	}
	if err := rows.Close(); err != nil {
		return domain.IssueDetailSummaries{}, err
	}
	summaries.Decisions = decisions

	if len(decisions) > 0 {
		latest := domain.CloneDecision(decisions[0])
		summaries.LatestDecision = &latest
	} else {
		latest, err := scanActivityDecision(query.QueryRowContext(ctx, `SELECT id, issue_id, title, summary, content, status, supersedes_id, created_by_session_id, created_at
			FROM decisions
			WHERE issue_id = ?
			ORDER BY created_at DESC, id DESC
			LIMIT 1`, issueID))
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return domain.IssueDetailSummaries{}, err
			}
		} else {
			summaries.LatestDecision = &latest
		}
	}

	return summaries, nil
}

func loadBoardBlockedIssues(ctx context.Context, query Queryer, now time.Time) ([]domain.IssueProjection, bool, error) {
	statement := `WITH blocked_ids AS (
		SELECT id FROM issues
		WHERE archived_at IS NULL AND status = 'blocked'
		UNION
		SELECT blocker_relation.target_issue_id AS id
		FROM issue_relations AS blocker_relation
		JOIN issues AS blocker_source ON blocker_source.id = blocker_relation.source_issue_id
		JOIN issues AS target_issue ON target_issue.id = blocker_relation.target_issue_id
		WHERE blocker_relation.type = 'blocks'
			AND blocker_source.archived_at IS NULL
			AND blocker_source.status NOT IN ('done', 'cancelled')
			AND target_issue.archived_at IS NULL
	),
	selected AS MATERIALIZED (
		SELECT
			issues.id AS id,
			issues.sequence_no AS sequence_no,
			active_attempt.id AS active_attempt_id,
			` + issuePriorityRankSQL + ` AS priority_rank
		FROM blocked_ids
		JOIN issues ON issues.id = blocked_ids.id
		LEFT JOIN work_attempts AS active_attempt
			ON active_attempt.issue_id = issues.id
			AND active_attempt.status = 'active'
			AND active_attempt.lease_expires_at > ?
		ORDER BY priority_rank DESC, issues.sequence_no ASC
		LIMIT ?
	),
	hydrated AS MATERIALIZED (
		SELECT
			` + issueProjectionBaseColumns + `,
			` + issueUnresolvedBlockerCountSQL + ` AS unresolved_blocker_count,
			selected.active_attempt_id AS active_attempt_id,
			selected.priority_rank AS priority_rank
		FROM selected
		JOIN issues ON issues.id = selected.id
	)
	SELECT
		id, sequence_no, type, title, description, acceptance_criteria,
		status, priority, parent_id, blocked_reason, version,
		created_by_session_id, created_at, updated_at, closed_at,
		archived_at, archived_by_session_id,
		unresolved_blocker_count,
		` + projectedBlockedExpr + ` AS is_blocked,
		` + projectedClaimableExpr + ` AS is_claimable,
		` + projectedEffectiveStatusExpr + ` AS effective_status,
		active_attempt_id,
		priority_rank
	FROM hydrated
	ORDER BY priority_rank DESC, is_claimable DESC, sequence_no ASC`
	rows, err := query.QueryContext(ctx, statement, formatStorageTime(now.UTC()), domain.MaxBoardCollectionLimit+1)
	if err != nil {
		return nil, false, err
	}
	items := make([]domain.IssueProjection, 0, domain.MaxBoardCollectionLimit)
	for rows.Next() {
		item, err := scanIssueListProjection(rows)
		if err != nil {
			rows.Close()
			return nil, false, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, false, err
	}
	// Release the cursor before loadIssueListLabels reuses this single snapshot conn.
	if err := rows.Close(); err != nil {
		return nil, false, err
	}

	hasMore := len(items) > domain.MaxBoardCollectionLimit
	if hasMore {
		items = items[:domain.MaxBoardCollectionLimit]
	}
	if err := loadIssueListLabels(ctx, query, items); err != nil {
		return nil, false, err
	}
	return items, hasMore, nil
}

func loadReservationsSnapshot(ctx context.Context, query Queryer, where string, args []any, limit int) ([]domain.Reservation, bool, error) {
	statement := `SELECT ` + reservationColumns + ` FROM resource_reservations WHERE ` + where +
		` ORDER BY created_at DESC, id DESC LIMIT ?`
	queryArgs := append(slices.Clone(args), limit+1)
	rows, err := query.QueryContext(ctx, statement, queryArgs...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	items := make([]domain.Reservation, 0, limit)
	for rows.Next() {
		row, err := scanReservationRow(rows)
		if err != nil {
			return nil, false, err
		}
		items = append(items, row.toDomain())
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	return items, hasMore, nil
}

func loadAttemptGatesSnapshot(ctx context.Context, query Queryer, activeAttempts []domain.ActiveAttemptSummary, now time.Time) ([]domain.AttemptGateProgress, error) {
	if len(activeAttempts) == 0 {
		return []domain.AttemptGateProgress{}, nil
	}

	uniqueIssueIDs := make([]string, 0, len(activeAttempts))
	seen := make(map[string]struct{}, len(activeAttempts))
	for _, attempt := range activeAttempts {
		if _, exists := seen[attempt.IssueID]; !exists {
			seen[attempt.IssueID] = struct{}{}
			uniqueIssueIDs = append(uniqueIssueIDs, attempt.IssueID)
		}
	}

	args := make([]any, len(uniqueIssueIDs))
	for index, issueID := range uniqueIssueIDs {
		args[index] = issueID
	}
	rows, err := query.QueryContext(
		ctx,
		`SELECT id, type, acceptance_criteria FROM issues WHERE id IN (`+graphPlaceholders(len(uniqueIssueIDs))+`)`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	issuesByID := make(map[string]domain.Issue, len(uniqueIssueIDs))
	for rows.Next() {
		var (
			id, issueType      string
			acceptanceCriteria sql.NullString
		)
		if err := rows.Scan(&id, &issueType, &acceptanceCriteria); err != nil {
			rows.Close()
			return nil, corruptIssueProjection(err)
		}
		parsedType, err := domain.ParseType(issueType)
		if err != nil {
			rows.Close()
			return nil, corruptIssueProjection(err)
		}
		issuesByID[id] = domain.Issue{
			ID:                 id,
			Type:               parsedType,
			AcceptanceCriteria: nullableStringScan(acceptanceCriteria),
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	// Close rows before buildWorkContextGateSummary executes gate queries on query.
	if err := rows.Close(); err != nil {
		return nil, err
	}

	summariesByIssueID := make(map[string]domain.WorkContextGateSummary, len(uniqueIssueIDs))
	attemptIDs := make([]string, 0, len(activeAttempts))
	seenAttempts := make(map[string]struct{}, len(activeAttempts))
	for _, attempt := range activeAttempts {
		if _, ok := issuesByID[attempt.IssueID]; !ok {
			return nil, domain.NewError(domain.CodeIssueNotFound, "issue not found", false)
		}
		if _, exists := seenAttempts[attempt.AttemptID]; !exists {
			seenAttempts[attempt.AttemptID] = struct{}{}
			attemptIDs = append(attemptIDs, attempt.AttemptID)
		}
	}

	evidenceKeysByAttempt, err := loadAttemptEvidenceKeysBatch(ctx, query, attemptIDs)
	if err != nil {
		return nil, err
	}
	approvalPurposesByIssue, err := loadIssueReviewApprovalPurposesBatch(ctx, query, uniqueIssueIDs)
	if err != nil {
		return nil, err
	}
	snapshotsByAttempt, err := loadAttemptGateSnapshotsBatch(ctx, query, attemptIDs)
	if err != nil {
		return nil, err
	}

	var missingSnapshotIssueIDs []string
	seenMissingIssues := make(map[string]struct{})
	for _, attempt := range activeAttempts {
		if _, hasSnapshot := snapshotsByAttempt[attempt.AttemptID]; !hasSnapshot {
			if _, exists := seenMissingIssues[attempt.IssueID]; !exists {
				seenMissingIssues[attempt.IssueID] = struct{}{}
				missingSnapshotIssueIDs = append(missingSnapshotIssueIDs, attempt.IssueID)
			}
		}
	}

	var livePolicies []domain.WorkflowPolicy
	labelsByIssueID := make(map[string][]string, len(missingSnapshotIssueIDs))
	if len(missingSnapshotIssueIDs) > 0 {
		labelArgs := make([]any, len(missingSnapshotIssueIDs))
		for index, issueID := range missingSnapshotIssueIDs {
			labelArgs[index] = issueID
		}
		labelRows, err := query.QueryContext(ctx, `SELECT issue_labels.issue_id, labels.name
			FROM issue_labels JOIN labels ON labels.id = issue_labels.label_id
			WHERE issue_labels.issue_id IN (`+graphPlaceholders(len(missingSnapshotIssueIDs))+`)
			ORDER BY issue_labels.issue_id ASC, labels.name COLLATE NOCASE ASC, labels.id ASC`, labelArgs...)
		if err != nil {
			return nil, err
		}
		for labelRows.Next() {
			var issueID, labelName string
			if err := labelRows.Scan(&issueID, &labelName); err != nil {
				labelRows.Close()
				return nil, err
			}
			labelsByIssueID[issueID] = append(labelsByIssueID[issueID], labelName)
		}
		if err := labelRows.Err(); err != nil {
			labelRows.Close()
			return nil, err
		}
		if err := labelRows.Close(); err != nil {
			return nil, err
		}
		livePolicies, err = loadActiveWorkflowPolicies(ctx, query)
		if err != nil {
			return nil, err
		}
	}

	attemptGates := make([]domain.AttemptGateProgress, 0, len(activeAttempts))
	for _, attempt := range activeAttempts {
		issue := issuesByID[attempt.IssueID]
		attemptKeys := evidenceKeysByAttempt[attempt.AttemptID]
		if attemptKeys == nil {
			attemptKeys = map[string]bool{}
		}
		approvalPurposes := approvalPurposesByIssue[attempt.IssueID]
		if approvalPurposes == nil {
			approvalPurposes = map[string]bool{}
		}
		evidence := domain.GateEvidence{
			AcceptanceCriteriaBlank: acceptanceCriteriaBlank(issue.AcceptanceCriteria),
			AttemptEvidenceKeys:     attemptKeys,
			ReviewApprovalPurposes:  approvalPurposes,
		}
		var (
			requirements []domain.PolicyRequirement
			fingerprint  *string
		)
		if snapshot, hasSnapshot := snapshotsByAttempt[attempt.AttemptID]; hasSnapshot {
			fp := snapshot.Fingerprint
			fingerprint = &fp
			requirements = snapshot.Requirements
		} else {
			requirements = domain.MatchWorkflowPolicies(livePolicies, issue.Type, labelsByIssueID[attempt.IssueID])
		}
		summary, err := assembleWorkContextGateSummary(domain.EnforcementPointCompleteWorkToDone, requirements, fingerprint, evidence)
		if err != nil {
			return nil, err
		}
		summariesByIssueID[attempt.IssueID] = summary
		attemptGates = append(attemptGates, domain.AttemptGateProgress{
			AttemptID:      attempt.AttemptID,
			IssueID:        attempt.IssueID,
			IssueDisplayID: attempt.IssueDisplayID,
			Gates:          cloneWorkContextGateSummary(summary),
		})
	}
	return attemptGates, nil
}

func cloneWorkContextGateSummary(summary domain.WorkContextGateSummary) domain.WorkContextGateSummary {
	cloned := summary
	if summary.SnapshotFingerprint != nil {
		fingerprint := *summary.SnapshotFingerprint
		cloned.SnapshotFingerprint = &fingerprint
	}
	if summary.Unmet != nil {
		cloned.Unmet = slices.Clone(summary.Unmet)
	}
	if summary.NextActions != nil {
		cloned.NextActions = slices.Clone(summary.NextActions)
	}
	return cloned
}

func queryOpenReviewRequestsSnapshot(ctx context.Context, query Queryer, limit int) ([]domain.ReviewRequest, bool, error) {
	rows, err := query.QueryContext(ctx, `SELECT `+reviewRequestColumnsQualified+`
		FROM review_requests
		WHERE review_requests.status = 'open'
			AND EXISTS (SELECT 1 FROM issues WHERE issues.id = review_requests.issue_id AND issues.archived_at IS NULL)
		ORDER BY review_requests.created_at DESC, review_requests.id DESC
		LIMIT ?`, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	items := make([]domain.ReviewRequest, 0, limit)
	for rows.Next() {
		request, err := scanReviewRequestRow(rows)
		if err != nil {
			return nil, false, err
		}
		items = append(items, request)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	return items, hasMore, nil
}

func loadOpenReviewRequestsSnapshot(ctx context.Context, query Queryer, limit int) ([]domain.ReviewRequest, bool, error) {
	items, hasMore, err := queryOpenReviewRequestsSnapshot(ctx, query, limit)
	if err != nil {
		return nil, false, err
	}
	if err := validateBatchReviewTargets(ctx, query, items); err != nil {
		return nil, false, err
	}
	return items, hasMore, nil
}

func loadOpenReviewRequestsWithStatesSnapshot(ctx context.Context, query Queryer, limit int, now time.Time) ([]domain.ReviewRequest, map[string]domain.BoardReviewState, bool, error) {
	items, hasMore, err := queryOpenReviewRequestsSnapshot(ctx, query, limit)
	if err != nil {
		return nil, nil, false, err
	}
	reviewStates, err := evaluateBoardReviewRequests(ctx, query, items, now)
	if err != nil {
		return nil, nil, false, err
	}
	return items, reviewStates, hasMore, nil
}

func loadBoardIssueDisplayIDs(ctx context.Context, query Queryer, reviewRequests []domain.ReviewRequest, reservations []domain.Reservation) (map[string]string, map[string]string, error) {
	mapping := make(map[string]string)
	titles := make(map[string]string)
	issueIDs := make([]string, 0, len(reviewRequests)+len(reservations))
	seen := make(map[string]struct{}, cap(issueIDs))
	addIssue := func(id string) {
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			issueIDs = append(issueIDs, id)
		}
	}
	for _, request := range reviewRequests {
		addIssue(request.IssueID)
	}
	for _, reservation := range reservations {
		addIssue(reservation.IssueID)
	}
	if len(issueIDs) == 0 {
		return mapping, titles, nil
	}

	args := make([]any, len(issueIDs))
	for index, issueID := range issueIDs {
		args[index] = issueID
	}
	rows, err := query.QueryContext(
		ctx,
		`SELECT id, sequence_no, title FROM issues WHERE id IN (`+graphPlaceholders(len(issueIDs))+`)`,
		args...,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var issueID, title string
		var sequenceNo int64
		if err := rows.Scan(&issueID, &sequenceNo, &title); err != nil {
			return nil, nil, err
		}
		identifier, err := domain.ParseIssueIdentifier(fmt.Sprintf("ISSUE-%d", sequenceNo))
		if err != nil {
			return nil, nil, err
		}
		mapping[issueID] = identifier.Value
		titles[issueID] = title
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return mapping, titles, nil
}

func loadBoardPlanningGraphSnapshot(ctx context.Context, query Queryer, now time.Time) (domain.GraphResult, error) {
	includeTerminal := false
	normalized, err := (domain.GetPlanningGraphInput{IncludeTerminal: &includeTerminal}).Validate()
	if err != nil {
		return domain.GraphResult{}, err
	}
	traversal := domain.GraphTraversal{
		Depth:             *normalized.Depth,
		MaxNodes:          *normalized.MaxNodes,
		Direction:         domain.GraphDirectionBoth,
		RelationTypes:     []domain.RelationType{domain.RelationTypeBlocks},
		IncludeHierarchy:  true,
		IncludeTerminal:   *normalized.IncludeTerminal,
		ExcludeReview:     !*normalized.IncludeReview,
		PreferNonTerminal: true,
	}
	snapshot := domain.GraphSnapshot{
		Nodes:            []domain.IssueProjection{},
		Edges:            []domain.GraphEdge{},
		TopLevelIssueIDs: []string{},
	}
	if err := loadSelectedGraph(ctx, query, ports.LoadGraphCommand{
		Now:       now,
		Traversal: &traversal,
	}, &snapshot); err != nil {
		return domain.GraphResult{}, err
	}
	if snapshot.SelectedResult != nil {
		return *snapshot.SelectedResult, nil
	}
	traversal.RootIssueIDs = snapshot.TopLevelIssueIDs
	return domain.BuildGraph(snapshot, traversal), nil
}

func loadIssueDetailGraphSnapshot(ctx context.Context, query Queryer, issue domain.Issue, now time.Time) (domain.GraphResult, error) {
	if issue.ArchivedAt != nil {
		// Archived issues cannot root a graph traversal (GetIssueGraph returns
		// CodeIssueArchived), so skip graph queries and preserve ISSUE-341.
		return domain.GraphResult{
			RootIssueID: &issue.ID,
			Nodes:       []domain.IssueProjection{},
			Edges:       []domain.GraphEdge{},
		}, nil
	}

	normalized, err := (domain.GetIssueGraphInput{
		RootIssueID: issue.ID,
		Direction:   domain.GraphDirectionBoth,
		View:        "compact",
	}).Validate()
	if err != nil {
		return domain.GraphResult{}, err
	}
	traversal := domain.GraphTraversal{
		Depth:            *normalized.Depth,
		MaxNodes:         *normalized.MaxNodes,
		Direction:        normalized.Direction,
		RelationTypes:    normalized.RelationTypes,
		IncludeHierarchy: *normalized.IncludeHierarchy,
		IncludeTerminal:  *normalized.IncludeTerminal,
	}
	rootID := issue.ID
	snapshot := domain.GraphSnapshot{
		RootIssueID:      &rootID,
		Nodes:            []domain.IssueProjection{},
		Edges:            []domain.GraphEdge{},
		TopLevelIssueIDs: []string{},
	}
	if err := loadSelectedGraph(ctx, query, ports.LoadGraphCommand{
		Now:       now,
		Traversal: &traversal,
	}, &snapshot); err != nil {
		return domain.GraphResult{}, err
	}
	if snapshot.SelectedResult != nil {
		return *snapshot.SelectedResult, nil
	}
	traversal.RootIssueIDs = []string{strings.TrimSpace(issue.ID)}
	traversal.ExplicitRootID = issue.ID
	return domain.BuildGraph(snapshot, traversal), nil
}
