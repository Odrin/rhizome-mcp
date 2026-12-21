package sqlite

import (
	"context"
	"encoding/json"
	"time"

	"rhizome-mcp/internal/domain"
)

// ExportLogicalProject reads one SQLite snapshot and renders the logical project document.
func (repository *ProjectRepository) ExportLogicalProject(ctx context.Context) (domain.LogicalProjectDocument, error) {
	var document domain.LogicalProjectDocument
	err := repository.db.readSnapshot(ctx, func(ctx context.Context, query Queryer) error {
		project, err := readProjectRow(ctx, query)
		if err != nil {
			return err
		}

		document.Format = "rhizome-logical-project"
		document.Version = 2
		document.Project = domain.LogicalProjectProject{
			ID:           project.ID,
			Name:         project.Name,
			Instructions: project.Instructions,
			CreatedAt:    formatLogicalProjectTimestamp(project.CreatedAt),
			UpdatedAt:    formatLogicalProjectTimestamp(project.UpdatedAt),
		}
		exportedAt := project.UpdatedAt
		observe := func(latest time.Time) {
			if latest.After(exportedAt) {
				exportedAt = latest
			}
		}

		issues, latest, err := readLogicalIssues(ctx, query)
		if err != nil {
			return err
		}
		document.Issues = issues
		observe(latest)

		labels, latest, err := readLogicalLabels(ctx, query)
		if err != nil {
			return err
		}
		document.Labels = labels
		observe(latest)

		issueLabels, latest, err := readLogicalIssueLabels(ctx, query)
		if err != nil {
			return err
		}
		document.IssueLabels = issueLabels
		observe(latest)

		relations, latest, err := readLogicalRelations(ctx, query)
		if err != nil {
			return err
		}
		document.Relations = relations
		observe(latest)

		comments, latest, err := readLogicalComments(ctx, query)
		if err != nil {
			return err
		}
		document.Comments = comments
		observe(latest)

		decisions, latest, err := readLogicalDecisions(ctx, query)
		if err != nil {
			return err
		}
		document.Decisions = decisions
		observe(latest)

		attempts, latest, err := readLogicalAttempts(ctx, query)
		if err != nil {
			return err
		}
		document.Attempts = attempts
		observe(latest)

		attemptNotes, latest, err := readLogicalAttemptNotes(ctx, query)
		if err != nil {
			return err
		}
		document.AttemptNotes = attemptNotes
		observe(latest)

		artifacts, latest, err := readLogicalArtifacts(ctx, query)
		if err != nil {
			return err
		}
		document.Artifacts = artifacts
		observe(latest)

		events, latest, err := readLogicalEvents(ctx, query)
		if err != nil {
			return err
		}
		document.Events = events
		observe(latest)

		reviewTargets, latest, err := readLogicalReviewTargets(ctx, query)
		if err != nil {
			return err
		}
		document.ReviewTargets = reviewTargets
		observe(latest)

		reviewRequests, latest, err := readLogicalReviewRequests(ctx, query)
		if err != nil {
			return err
		}
		document.ReviewRequests = reviewRequests
		if err := validateExportedReviewTargets(reviewTargets, reviewRequests); err != nil {
			return err
		}
		observe(latest)

		reviewOutcomes, latest, err := readLogicalReviewOutcomes(ctx, query)
		if err != nil {
			return err
		}
		document.ReviewOutcomes = reviewOutcomes
		observe(latest)

		reviewEvents, latest, err := readLogicalReviewEvents(ctx, query)
		if err != nil {
			return err
		}
		document.ReviewEvents = reviewEvents
		if err := populateExportedReviewStaleness(ctx, query, reviewRequests); err != nil {
			return err
		}
		observe(latest)

		// Reservations ride in the version-2 extensions map rather than a
		// top-level array (ISSUE-215). The namespace is emitted only when
		// there is something to carry, so a project that never reserved a
		// resource exports exactly the document it exported before.
		// Reservation reserved/released events are not carried here: like
		// review events, they are already in document.Events, which
		// exports issue_events wholesale.
		reservations, latest, err := readLogicalReservations(ctx, query)
		if err != nil {
			return err
		}
		if len(reservations) > 0 {
			if err := attachLogicalProjectExtension(&document, domain.LogicalReservationsExtensionKey, domain.LogicalReservationsExtension{
				Version: domain.LogicalReservationsExtensionVersion,
				Records: reservations,
			}); err != nil {
				return err
			}
		}
		observe(latest)

		// Workflow-gate state rides in its own extensions namespace
		// (ISSUE-175 AC3), following the reservations pattern exactly: the
		// namespace is emitted only when there is something to carry, so a
		// project that never configured a gate exports exactly the document
		// it exported before.
		gatesExtension, latest, err := readLogicalGates(ctx, query)
		if err != nil {
			return err
		}
		if !gatesExtension.IsEmpty() {
			if err := attachLogicalProjectExtension(&document, domain.LogicalGatesExtensionKey, gatesExtension); err != nil {
				return err
			}
		}
		observe(latest)

		document.ExportedAt = formatLogicalProjectTimestamp(exportedAt)
		version, err := domain.ResolveLogicalProjectExportVersion(document)
		if err != nil {
			return err
		}
		document.Version = version
		return nil
	})
	if err != nil {
		return domain.LogicalProjectDocument{}, err
	}
	return document, nil
}

func validateExportedReviewTargets(reviewTargets []domain.LogicalReviewTarget, reviewRequests []domain.LogicalReviewRequest) error {
	targets := make(map[string]domain.LogicalReviewTarget, len(reviewTargets))
	for _, target := range reviewTargets {
		targets[target.ID] = target
	}
	for _, request := range reviewRequests {
		target, ok := targets[request.TargetID]
		if !ok {
			return domain.NewError(domain.CodeStorageCorrupt, "review request target is missing", false)
		}
		if err := validateReviewTarget(domain.ReviewRequest{
			TargetID: request.TargetID, IssueID: request.IssueID, TargetIssueVersion: request.TargetIssueVersion,
			TargetEventID: request.TargetEventID, ArtifactIDs: request.ArtifactIDs,
		}, domain.ReviewTarget{
			ID: target.ID, IssueID: target.IssueID, IssueVersion: target.IssueVersion,
			LatestEventID: target.LatestEventID, ArtifactIDs: target.ArtifactIDs,
		}); err != nil {
			return err
		}
	}
	return nil
}

func populateExportedReviewStaleness(ctx context.Context, query Queryer, reviewRequests []domain.LogicalReviewRequest) error {
	staleRequests := make(map[string]bool)
	staleApprovals := make(map[string]bool)
	for start := 0; start < len(reviewRequests); start += domain.MaxBoardCollectionLimit {
		end := min(start+domain.MaxBoardCollectionLimit, len(reviewRequests))
		requests := make([]domain.ReviewRequest, 0, end-start)
		for _, request := range reviewRequests[start:end] {
			requests = append(requests, domain.ReviewRequest{
				ID: request.ID, IssueID: request.IssueID, TargetID: request.TargetID,
				TargetIssueVersion: request.TargetIssueVersion, TargetEventID: request.TargetEventID,
				ArtifactIDs: request.ArtifactIDs,
			})
		}
		if err := batchReviewExportStaleness(ctx, query, requests, staleRequests, staleApprovals); err != nil {
			return err
		}
	}
	for index := range reviewRequests {
		reviewRequests[index].KnownStale = staleRequests[reviewRequests[index].ID]
		reviewRequests[index].ApprovalStale = staleApprovals[reviewRequests[index].ID]
	}
	return nil
}

func attachLogicalProjectExtension(document *domain.LogicalProjectDocument, key string, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if document.Extensions == nil {
		document.Extensions = make(map[string]json.RawMessage, 1)
	}
	document.Extensions[key] = payload
	return nil
}
