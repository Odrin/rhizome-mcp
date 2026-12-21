package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/ports"
)

// PlanningRepository implements deterministic snapshot validation and atomic
// application for issue plans.
type PlanningRepository struct{ db *DB }

func NewPlanningRepository(database *DB) (*PlanningRepository, error) {
	if database == nil {
		return nil, domain.NewError(domain.CodeStorageConfiguration, "planning database is required", false)
	}
	return &PlanningRepository{db: database}, nil
}

func (repository *PlanningRepository) ValidateIssuePlan(ctx context.Context, plan domain.IssuePlan) ([]domain.Detail, error) {
	var details []domain.Detail
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		var err error
		details, _, err = validatePlanAgainstStore(ctx, query, plan)
		return err
	})
	return details, err
}

const applyIssuePlanOperation = "apply_issue_plan"

// LookupAppliedIssuePlan serves a replay before IDs are allocated. Apply still
// repeats this check in its writer transaction to close the lookup/write race.
func (repository *PlanningRepository) LookupAppliedIssuePlan(ctx context.Context, key string, hash []byte) (ports.ApplyIssuePlanResult, bool, error) {
	return readIdempotencyJSON[ports.ApplyIssuePlanResult](ctx, repository.db, applyIssuePlanOperation, key, hash)
}

func (repository *PlanningRepository) ApplyIssuePlan(ctx context.Context, command ports.ApplyIssuePlanCommand) (ports.ApplyIssuePlanResult, error) {
	if err := validatePlanCommand(command); err != nil {
		return ports.ApplyIssuePlanResult{}, err
	}
	var result ports.ApplyIssuePlanResult
	err := repository.db.Write(ctx, func(ctx context.Context, tx Executor) error {
		result = ports.ApplyIssuePlanResult{}
		saved, found, err := lookupIdempotencyJSON[ports.ApplyIssuePlanResult](ctx, tx, applyIssuePlanOperation, command.IdempotencyKey, command.RequestHash)
		if err != nil {
			return err
		}
		if found {
			result = saved
			return nil
		}
		details, externalIDs, err := validatePlanAgainstStore(ctx, tx, command.Plan)
		if err != nil {
			return err
		}
		if len(details) != 0 {
			return domain.NewError(domain.CodeValidationError, "issue plan is invalid", false, details...)
		}
		result, err = applyPlan(ctx, tx, command, externalIDs)
		if err != nil {
			return err
		}
		return storeIdempotencyJSON(ctx, tx, applyIssuePlanOperation, command.IdempotencyKey, command.RequestHash, result, command.OccurredAt, "cannot encode plan response")
	})
	if err != nil {
		return ports.ApplyIssuePlanResult{}, err
	}
	return result, nil
}

func validatePlanCommand(command ports.ApplyIssuePlanCommand) error {
	if len(command.RequestHash) == 0 || len(command.IssueIDs) != len(command.Plan.Issues) ||
		len(command.RelationIDs) != len(command.Plan.Relations) || len(command.DecisionIDs) != len(command.Plan.Decisions) ||
		len(command.LabelIDs) != len(command.Plan.Issues) {
		return domain.NewError(domain.CodeInvalidArgument, "plan command is invalid", false)
	}
	for _, values := range [][]string{command.IssueIDs, command.RelationIDs, command.DecisionIDs} {
		for _, value := range values {
			if _, err := ids.ParseStrict(value); err != nil {
				return domain.WrapError(err, domain.CodeIDGeneration, "cannot generate plan identifier", false)
			}
		}
	}
	for i, labels := range command.LabelIDs {
		issue := command.Plan.Issues[i]
		if err := validateLabelIDs(issue.Labels, issue.CreateMissingLabels, labels); err != nil {
			return err
		}
	}
	return nil
}

type resolvedPlanIssue struct {
	id        string
	issueType domain.Type
	archived  bool
}

func validatePlanAgainstStore(ctx context.Context, query Queryer, plan domain.IssuePlan) ([]domain.Detail, map[string]string, error) {
	localTypes := make(map[string]domain.Type, len(plan.Issues))
	for _, issue := range plan.Issues {
		if issue.Ref != "" {
			localTypes[issue.Ref] = issue.Type
		}
	}

	// Collect unique external identifiers across the whole plan for batched lookup.
	var ulids []string
	var seqs []int64
	seenULID := make(map[string]struct{})
	seenSeq := make(map[int64]struct{})
	parsedExternal := make(map[string]domain.IssueIdentifier)
	collectExternal := func(value string) {
		if _, isLocal := localTypes[value]; isLocal {
			return
		}
		if _, seen := parsedExternal[value]; seen {
			return
		}
		identifier, err := domain.ParseIssueIdentifier(value)
		if err != nil {
			return
		}
		parsedExternal[value] = identifier
		if identifier.Kind == domain.IssueIdentifierInternalID {
			if _, ok := seenULID[identifier.Value]; !ok {
				seenULID[identifier.Value] = struct{}{}
				ulids = append(ulids, identifier.Value)
			}
		} else {
			if _, ok := seenSeq[identifier.SequenceNo]; !ok {
				seenSeq[identifier.SequenceNo] = struct{}{}
				seqs = append(seqs, identifier.SequenceNo)
			}
		}
	}
	for _, issue := range plan.Issues {
		if issue.ParentRef != nil {
			collectExternal(*issue.ParentRef)
		}
	}
	for _, relation := range plan.Relations {
		collectExternal(relation.SourceRef)
		collectExternal(relation.TargetRef)
	}
	for _, decision := range plan.Decisions {
		if decision.IssueRef != nil {
			collectExternal(*decision.IssueRef)
		}
	}

	byID := make(map[string]resolvedPlanIssue, len(ulids))
	bySeq := make(map[int64]resolvedPlanIssue, len(seqs))
	loadBatch := func(whereCol string, args []any) error {
		return forEachSQLiteChunk(args, func(chunk []any) error {
			rows, err := query.QueryContext(ctx,
				`SELECT id, sequence_no, type, archived_at FROM issues WHERE `+whereCol+` IN (`+graphPlaceholders(len(chunk))+`)`,
				chunk...,
			)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id, rawType string
				var sequenceNo int64
				var archivedAt sql.NullString
				if err := rows.Scan(&id, &sequenceNo, &rawType, &archivedAt); err != nil {
					_ = rows.Close()
					return err
				}
				parsedType, err := domain.ParseType(rawType)
				if err != nil {
					_ = rows.Close()
					return wrapProjectionCorrupt(err, "stored issue projection is invalid")
				}
				entry := resolvedPlanIssue{id: id, issueType: parsedType, archived: archivedAt.Valid}
				byID[id] = entry
				bySeq[sequenceNo] = entry
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			return rows.Close()
		})
	}
	if len(ulids) > 0 {
		args := make([]any, len(ulids))
		for i, id := range ulids {
			args[i] = id
		}
		if err := loadBatch("id", args); err != nil {
			return nil, nil, err
		}
	}
	if len(seqs) > 0 {
		args := make([]any, len(seqs))
		for i, seq := range seqs {
			args[i] = seq
		}
		if err := loadBatch("sequence_no", args); err != nil {
			return nil, nil, err
		}
	}

	externalIDs := make(map[string]string, len(parsedExternal))
	extInfo := make(map[string]resolvedPlanIssue, len(parsedExternal))
	var details []domain.Detail
	resolve := func(value string, index int, field string) (string, bool) {
		if _, isLocal := localTypes[value]; isLocal {
			return "local:" + value, true
		}
		identifier, parsed := parsedExternal[value]
		if !parsed {
			details = append(details, planStoreDetail(index, field, "INVALID_IDENTIFIER", "must be a local ref, canonical ULID, or ISSUE-N"))
			return "", false
		}
		var (
			info  resolvedPlanIssue
			found bool
		)
		if identifier.Kind == domain.IssueIdentifierInternalID {
			info, found = byID[identifier.Value]
		} else {
			info, found = bySeq[identifier.SequenceNo]
		}
		if !found {
			details = append(details, planStoreDetail(index, field, domain.CodeIssueNotFound, "issue not found"))
			return "", false
		}
		if info.archived {
			details = append(details, planStoreDetail(index, field, domain.CodeIssueArchived, "issue is archived"))
			return "", false
		}
		externalIDs[value] = info.id
		extInfo[info.id] = info
		return info.id, false
	}

	for i, issue := range plan.Issues {
		if issue.ParentRef == nil {
			continue
		}
		parentID, local := resolve(*issue.ParentRef, i, fmt.Sprintf("issues[%d].parent_ref", i))
		if parentID == "" {
			continue
		}
		if issue.Type == domain.TypeEpic {
			details = append(details, planStoreDetail(i, fmt.Sprintf("issues[%d].parent_ref", i), domain.CodeInvalidEpicParent, "epic issues cannot have a parent"))
			continue
		}
		if local {
			if parentType, ok := localTypes[*issue.ParentRef]; ok && parentType != domain.TypeEpic {
				details = append(details, planStoreDetail(i, fmt.Sprintf("issues[%d].parent_ref", i), domain.CodeInvalidEpicParent, "parent must be an epic"))
			}
			continue
		}
		if extInfo[parentID].issueType != domain.TypeEpic {
			details = append(details, planStoreDetail(i, fmt.Sprintf("issues[%d].parent_ref", i), domain.CodeInvalidEpicParent, "parent must be an epic"))
		}
	}

	type resolvedRelation struct {
		index          int
		source, target string
		relType        domain.RelationType
		bothDB         bool
	}
	resolvedRels := make([]resolvedRelation, 0, len(plan.Relations))
	dbSourceSet := make(map[string]struct{})
	var dbSources []string
	for i, relation := range plan.Relations {
		source, srcLocal := resolve(relation.SourceRef, i, fmt.Sprintf("relations[%d].source_ref", i))
		target, tgtLocal := resolve(relation.TargetRef, i, fmt.Sprintf("relations[%d].target_ref", i))
		if source == "" || target == "" {
			continue
		}
		if source == target {
			details = append(details, planStoreDetail(i, fmt.Sprintf("relations[%d].target_ref", i), "SELF_RELATION", "endpoints must differ"))
			continue
		}
		if relation.Type == domain.RelationTypeRelatedTo && source > target {
			source, target = target, source
		}
		bothDB := !srcLocal && !tgtLocal
		if bothDB {
			if _, seen := dbSourceSet[source]; !seen {
				dbSourceSet[source] = struct{}{}
				dbSources = append(dbSources, source)
			}
		}
		resolvedRels = append(resolvedRels, resolvedRelation{
			index: i, source: source, target: target, relType: relation.Type, bothDB: bothDB,
		})
	}

	existingRelations := make(map[string]bool)
	if len(dbSources) > 0 {
		if err := forEachSQLiteChunk(dbSources, func(chunk []string) error {
			args := make([]any, len(chunk))
			for i, id := range chunk {
				args[i] = id
			}
			rows, err := query.QueryContext(ctx,
				`SELECT source_issue_id, target_issue_id, type FROM issue_relations WHERE source_issue_id IN (`+graphPlaceholders(len(chunk))+`)`,
				args...,
			)
			if err != nil {
				return err
			}
			for rows.Next() {
				var source, target, relType string
				if err := rows.Scan(&source, &target, &relType); err != nil {
					_ = rows.Close()
					return err
				}
				existingRelations[relType+"\x00"+source+"\x00"+target] = true
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			return rows.Close()
		}); err != nil {
			return nil, nil, err
		}
	}

	proposed := make(map[string]bool, len(resolvedRels))
	proposedAdj := make(map[string][]string)
	for _, rel := range resolvedRels {
		key := string(rel.relType) + "\x00" + rel.source + "\x00" + rel.target
		if proposed[key] {
			details = append(details, planStoreDetail(rel.index, fmt.Sprintf("relations[%d]", rel.index), "DUPLICATE_RELATION", "duplicate relation"))
			continue
		}
		proposed[key] = true
		if rel.bothDB && existingRelations[key] {
			details = append(details, planStoreDetail(rel.index, fmt.Sprintf("relations[%d]", rel.index), "DUPLICATE_RELATION", "relation already exists"))
			continue
		}
		if rel.relType == domain.RelationTypeBlocks {
			cycle, err := planBlocksPathExists(ctx, query, rel.target, rel.source, proposedAdj)
			if err != nil {
				return nil, nil, err
			}
			if cycle {
				details = append(details, planStoreDetail(rel.index, fmt.Sprintf("relations[%d].type", rel.index), domain.CodeBlocksCycle, "blocks relation would create a cycle"))
				continue
			}
			proposedAdj[rel.source] = append(proposedAdj[rel.source], rel.target)
		}
	}
	for i, decision := range plan.Decisions {
		if decision.IssueRef == nil {
			continue
		}
		resolve(*decision.IssueRef, i, fmt.Sprintf("decisions[%d].issue_ref", i))
	}
	domain.SortDetails(details)
	return details, externalIDs, nil
}

// planBlocksPathExists checks whether a directed blocks path leads from start
// to sought across the union of existing DB edges and proposed plan edges.
// Proposed edges are walked in memory; DB edges are expanded via indexed
// WITH RECURSIVE CTE queries only when non-local nodes are reached.
func planBlocksPathExists(ctx context.Context, query Queryer, start, sought string, proposedAdj map[string][]string) (bool, error) {
	if start == sought {
		return true, nil
	}
	visited := map[string]bool{start: true}
	dbExpanded := make(map[string]bool)
	frontier := []string{start}

	for len(frontier) > 0 {
		var dbSeeds []string
		nextFrontier := make([]string, 0)
		for _, node := range frontier {
			for _, neighbor := range proposedAdj[node] {
				if neighbor == sought {
					return true, nil
				}
				if !visited[neighbor] {
					visited[neighbor] = true
					nextFrontier = append(nextFrontier, neighbor)
				}
			}
			if !strings.HasPrefix(node, "local:") && !dbExpanded[node] {
				dbExpanded[node] = true
				dbSeeds = append(dbSeeds, node)
			}
		}
		if len(dbSeeds) > 0 {
			for start := 0; start < len(dbSeeds); start += sqliteInClauseBatchSize {
				end := start + sqliteInClauseBatchSize
				if end > len(dbSeeds) {
					end = len(dbSeeds)
				}
				chunk := dbSeeds[start:end]
				args := make([]any, len(chunk))
				for i, id := range chunk {
					args[i] = id
				}
				rows, err := query.QueryContext(ctx, `WITH RECURSIVE reachable(issue_id) AS (
					SELECT target_issue_id
					FROM issue_relations
					WHERE type = 'blocks' AND source_issue_id IN (`+graphPlaceholders(len(chunk))+`)
					UNION
					SELECT relation.target_issue_id
					FROM issue_relations AS relation
					JOIN reachable ON relation.source_issue_id = reachable.issue_id
					WHERE relation.type = 'blocks'
				)
				SELECT issue_id FROM reachable`, args...)
				if err != nil {
					return false, err
				}
				for rows.Next() {
					var reachableID string
					if err := rows.Scan(&reachableID); err != nil {
						_ = rows.Close()
						return false, err
					}
					if reachableID == sought {
						_ = rows.Close()
						return true, nil
					}
					dbExpanded[reachableID] = true
					if !visited[reachableID] {
						visited[reachableID] = true
						if len(proposedAdj[reachableID]) > 0 {
							nextFrontier = append(nextFrontier, reachableID)
						}
					}
				}
				if err := rows.Err(); err != nil {
					_ = rows.Close()
					return false, err
				}
				if err := rows.Close(); err != nil {
					return false, err
				}
			}
		}
		frontier = nextFrontier
	}
	return false, nil
}

func planStoreDetail(index int, field, code, message string) domain.Detail {
	return domain.Detail{EntityIndex: &index, Field: field, Code: code, Message: message}
}

func applyPlan(ctx context.Context, tx Executor, command ports.ApplyIssuePlanCommand, externalIDs map[string]string) (ports.ApplyIssuePlanResult, error) {
	now := command.OccurredAt.UTC()
	timestamp := formatStorageTime(now)
	localIDs := make(map[string]string, len(command.Plan.Issues))
	for i, issue := range command.Plan.Issues {
		if issue.Ref != "" {
			localIDs[issue.Ref] = command.IssueIDs[i]
		}
	}
	resolveID := func(value string) (string, error) {
		if id, ok := localIDs[value]; ok {
			return id, nil
		}
		if id, ok := externalIDs[value]; ok {
			return id, nil
		}
		return "", domain.NewError(domain.CodeStorageCorrupt, "plan reference was not resolved during validation", false)
	}
	result := ports.ApplyIssuePlanResult{
		CreatedIssues: []ports.CreatedPlanIssue{}, CreatedRelations: []domain.IssueRelation{}, CreatedDecisions: []ports.Decision{},
	}
	for i, planned := range command.Plan.Issues {
		if point, gated := enforcementPointForCreateStatus(planned.Status); gated {
			evidence := domain.GateEvidence{AcceptanceCriteriaBlank: acceptanceCriteriaBlank(planned.AcceptanceCriteria)}
			if _, _, err := evaluateGateAgainstLivePolicies(ctx, tx, point, planned.Type, planned.Labels, evidence); err != nil {
				return result, err
			}
		}
		var parentID *string
		if planned.ParentRef != nil {
			id, err := resolveID(*planned.ParentRef)
			if err != nil {
				return result, err
			}
			parentID = &id
		}
		var sequence int64
		if err := tx.QueryRowContext(ctx, `UPDATE projects SET next_issue_number = next_issue_number + 1, updated_at = ?
			RETURNING next_issue_number - 1`, timestamp).Scan(&sequence); err != nil {
			if err == sql.ErrNoRows {
				return result, domain.NewError(domain.CodeProjectNotInitialized, "project database is not initialized", false)
			}
			return result, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issues(id, sequence_no, type, title, description, acceptance_criteria,
			status, priority, parent_id, blocked_reason, version, created_by_session_id, created_at, updated_at, closed_at, archived_at, archived_by_session_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, NULL, NULL, NULL)`,
			command.IssueIDs[i], sequence, planned.Type, planned.Title, nullableString(planned.Description), nullableString(planned.AcceptanceCriteria),
			planned.Status, planned.Priority, nullableString(parentID), nullableString(planned.BlockedReason), nullableString(command.SessionID), timestamp, timestamp); err != nil {
			return result, err
		}
		labels, err := resolveIssueLabels(ctx, tx, planned.Labels, planned.CreateMissingLabels, command.LabelIDs[i], now)
		if err != nil {
			return result, err
		}
		if err := replaceIssueLabels(ctx, tx, command.IssueIDs[i], labels); err != nil {
			return result, err
		}
		payload, err := json.Marshal(issueCreatedPayload{SequenceNo: sequence, Type: planned.Type, Status: planned.Status, Priority: planned.Priority, ParentID: parentID, Labels: labelNames(labels)})
		if err != nil {
			return result, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, 'issue_created', ?, NULL, ?, ?)`, command.IssueIDs[i], nullableString(command.SessionID), string(payload), timestamp); err != nil {
			return result, err
		}
		result.CreatedIssues = append(result.CreatedIssues, ports.CreatedPlanIssue{Ref: planned.Ref, Issue: domain.Issue{
			ID: command.IssueIDs[i], DisplayID: fmt.Sprintf("ISSUE-%d", sequence), SequenceNo: sequence, Type: planned.Type, Title: planned.Title,
			Description: planned.Description, AcceptanceCriteria: planned.AcceptanceCriteria, Status: planned.Status, Priority: planned.Priority,
			ParentID: parentID, BlockedReason: planned.BlockedReason, Version: 1, CreatedBySessionID: copyOptionalString(command.SessionID), CreatedAt: now, UpdatedAt: now, Labels: labels,
		}})
	}
	for i, planned := range command.Plan.Relations {
		source, err := resolveID(planned.SourceRef)
		if err != nil {
			return result, err
		}
		target, err := resolveID(planned.TargetRef)
		if err != nil {
			return result, err
		}
		source, target = domain.CanonicalRelationEndpoints(planned.Type, source, target)
		relation := domain.IssueRelation{ID: command.RelationIDs[i], SourceIssueID: source, TargetIssueID: target, Type: planned.Type, CreatedAt: now}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_relations(id, source_issue_id, target_issue_id, type, created_by_session_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, relation.ID, source, target, relation.Type, nullableString(command.SessionID), timestamp); err != nil {
			return result, err
		}
		if err := appendRelationEvents(ctx, tx, "relation_added", relation, command.SessionID, now); err != nil {
			return result, err
		}
		result.CreatedRelations = append(result.CreatedRelations, relation)
	}
	for i, planned := range command.Plan.Decisions {
		var issueID *string
		if planned.IssueRef != nil {
			id, err := resolveID(*planned.IssueRef)
			if err != nil {
				return result, err
			}
			issueID = &id
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO decisions(id, issue_id, title, summary, content, status, supersedes_id, created_by_session_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, NULL, ?, ?)`, command.DecisionIDs[i], nullableString(issueID), planned.Title, planned.Summary, planned.Content, planned.Status, nullableString(command.SessionID), timestamp); err != nil {
			return result, err
		}
		payload, err := json.Marshal(map[string]string{"decision_id": command.DecisionIDs[i], "status": planned.Status})
		if err != nil {
			return result, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, 'decision_recorded', ?, NULL, ?, ?)`, nullableString(issueID), nullableString(command.SessionID), string(payload), timestamp); err != nil {
			return result, err
		}
		result.CreatedDecisions = append(result.CreatedDecisions, ports.Decision{ID: command.DecisionIDs[i], IssueID: issueID, Title: planned.Title, Summary: planned.Summary, Content: planned.Content, Status: planned.Status, CreatedBySessionID: copyOptionalString(command.SessionID), CreatedAt: now})
	}
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(id), 0) FROM issue_events").Scan(&result.LatestEventID); err != nil {
		return result, err
	}
	return result, nil
}

var _ ports.PlanningRepository = (*PlanningRepository)(nil)
