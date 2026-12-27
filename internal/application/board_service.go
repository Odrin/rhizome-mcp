package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

// issueGateSummaryGetter reads one issue's compact workflow-gate summary --
// the same projection get_work_context carries (satisfied by
// *WorkflowPolicyService).
type issueGateSummaryGetter interface {
	IssueGateSummary(context.Context, string) (domain.WorkContextGateSummary, error)
}

// BoardService serves the bounded, read-only project status board from an
// injected single-snapshot loader, optional watermark loader, and clock.
type BoardService struct {
	snapshotLoader  ports.BoardSnapshotLoader
	watermarkLoader ports.BoardWatermarkLoader
	clock           clock.Clock
}

// NewBoardService constructs a BoardService with explicit snapshot loader,
// optional watermark loader (nil falls back to a deterministic digest of
// GetBoard ignoring GeneratedAt), and clock.
func NewBoardService(snapshotLoader ports.BoardSnapshotLoader, watermarkLoader ports.BoardWatermarkLoader, source clock.Clock) (*BoardService, error) {
	if snapshotLoader == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "board snapshot loader is required", false)
	}
	if source == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "board clock is required", false)
	}
	return &BoardService{
		snapshotLoader:  snapshotLoader,
		watermarkLoader: watermarkLoader,
		clock:           source,
	}, nil
}

// GetBoardWatermark returns an opaque board state watermark suitable for live
// change detection. When no lightweight watermark loader is configured, it
// computes a deterministic digest from GetBoard ignoring GeneratedAt.
func (service *BoardService) GetBoardWatermark(ctx context.Context) (string, error) {
	if service == nil {
		return "", domain.NewError(domain.CodeStorageConfiguration, "board service is required", false)
	}
	if service.watermarkLoader != nil {
		return service.watermarkLoader.LoadBoardWatermark(ctx, service.clock.Now().UTC())
	}
	result, err := service.GetBoard(ctx)
	if err != nil {
		return "", err
	}
	result.GeneratedAt = time.Time{}
	payload, err := json.Marshal(struct {
		domain.BoardResult
		IssueDisplayIDs map[string]string `json:"issue_display_ids,omitempty"`
		IssueTitles     map[string]string `json:"issue_titles,omitempty"`
	}{
		BoardResult:     result,
		IssueDisplayIDs: result.IssueDisplayIDs,
		IssueTitles:     result.IssueTitles,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

// GetBoard returns the current bounded status board anchored at the service
// clock's current UTC instant.
func (service *BoardService) GetBoard(ctx context.Context) (domain.BoardResult, error) {
	if service == nil {
		return domain.BoardResult{}, domain.NewError(domain.CodeStorageConfiguration, "board service is required", false)
	}
	return service.snapshotLoader.LoadBoardSnapshot(ctx, service.clock.Now().UTC())
}

// composedBoardSnapshotLoader is the independent multi-service reference
// implementation of ports.BoardSnapshotLoader retained for parity and unit
// tests.
type composedBoardSnapshotLoader struct {
	issueService       *IssueService
	attemptService     *AttemptService
	reservationService *ReservationService
	reviewService      *ReviewService
	graphService       *GraphService
	gateService        issueGateSummaryGetter
}

// NewComposedBoardSnapshotLoader returns a ports.BoardSnapshotLoader that
// composes the board aggregate from individual domain services.
func NewComposedBoardSnapshotLoader(issueService *IssueService, attemptService *AttemptService, reservationService *ReservationService, reviewService *ReviewService, graphService *GraphService, gateService issueGateSummaryGetter) (ports.BoardSnapshotLoader, error) {
	if issueService == nil || attemptService == nil || reservationService == nil || reviewService == nil || graphService == nil || gateService == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "board dependencies are required", false)
	}
	return &composedBoardSnapshotLoader{
		issueService:       issueService,
		attemptService:     attemptService,
		reservationService: reservationService,
		reviewService:      reviewService,
		graphService:       graphService,
		gateService:        gateService,
	}, nil
}

// NewComposedBoardService constructs a BoardService backed by the independent
// multi-service composed loader and no lightweight watermark loader.
func NewComposedBoardService(issueService *IssueService, attemptService *AttemptService, reservationService *ReservationService, reviewService *ReviewService, graphService *GraphService, gateService issueGateSummaryGetter, source clock.Clock) (*BoardService, error) {
	loader, err := NewComposedBoardSnapshotLoader(issueService, attemptService, reservationService, reviewService, graphService, gateService)
	if err != nil {
		return nil, err
	}
	return NewBoardService(loader, nil, source)
}

func (loader *composedBoardSnapshotLoader) LoadBoardSnapshot(ctx context.Context, now time.Time) (domain.BoardResult, error) {
	now = now.UTC()
	statusCounts, err := loader.issueService.CountIssuesByEffectiveStatus(ctx)
	if err != nil {
		return domain.BoardResult{}, err
	}

	blocked := true
	blockedPage, err := loader.issueService.ListIssues(ctx, domain.ListIssuesInput{
		IsBlocked: &blocked,
		Limit:     domain.MaxBoardCollectionLimit,
	})
	if err != nil {
		return domain.BoardResult{}, err
	}

	activeAttemptList, err := loader.attemptService.ListActiveAttempts(ctx, domain.MaxBoardCollectionLimit)
	if err != nil {
		return domain.BoardResult{}, err
	}
	activeAttempts := activeAttemptList.Items

	reservationPage, err := loader.reservationService.listBoardReservations(ctx, now)
	if err != nil {
		return domain.BoardResult{}, err
	}
	activeReservations := reservationPage.Items

	// One gate-progress row per active attempt (ISSUE-175 AC2): the gate the
	// attempt holder will actually hit, evaluated against the attempt's
	// frozen claim-time snapshot. Bounded by ActiveAttempts' own limit. Every
	// other issue's summary is one click away on its detail page.
	attemptGates := make([]domain.AttemptGateProgress, 0, len(activeAttempts))
	for _, attempt := range activeAttempts {
		summary, err := loader.gateService.IssueGateSummary(ctx, attempt.IssueID)
		if err != nil {
			return domain.BoardResult{}, err
		}
		attemptGates = append(attemptGates, domain.AttemptGateProgress{
			AttemptID:      attempt.AttemptID,
			IssueID:        attempt.IssueID,
			IssueDisplayID: attempt.IssueDisplayID,
			Gates:          summary,
		})
	}

	openStatus := string(domain.ReviewRequestStatusOpen)
	reviewPage, err := loader.reviewService.ListReviewRequests(ctx, ListReviewRequestsInput{
		Status: &openStatus,
		Limit:  domain.MaxBoardCollectionLimit,
	})
	if err != nil {
		return domain.BoardResult{}, err
	}
	reviewRequests := make([]domain.ReviewRequest, len(reviewPage.Items))
	for index, item := range reviewPage.Items {
		reviewRequests[index] = item.Request
	}
	issueDisplayIDs := make(map[string]string)
	issueTitles := make(map[string]string)
	issueIDs := make([]string, 0, len(reviewRequests)+len(activeReservations))
	seenIssueIDs := make(map[string]struct{}, cap(issueIDs))
	addIssueID := func(issueID string) {
		if _, exists := seenIssueIDs[issueID]; !exists {
			seenIssueIDs[issueID] = struct{}{}
			issueIDs = append(issueIDs, issueID)
		}
	}
	for _, request := range reviewRequests {
		addIssueID(request.IssueID)
	}
	for _, reservation := range activeReservations {
		addIssueID(reservation.IssueID)
	}
	for _, issueID := range issueIDs {
		issue, err := loader.issueService.GetIssue(ctx, issueID)
		if err != nil {
			return domain.BoardResult{}, err
		}
		issueTitles[issueID] = issue.Title
		displayID := strings.TrimSpace(issue.DisplayID)
		if displayID == "" && issue.SequenceNo > 0 {
			identifier, err := domain.ParseIssueIdentifier(fmt.Sprintf("ISSUE-%d", issue.SequenceNo))
			if err != nil {
				return domain.BoardResult{}, err
			}
			displayID = identifier.Value
		}
		if displayID != "" {
			issueDisplayIDs[issueID] = displayID
		}
	}

	// The board answers "what can I work on", so finished work (done/cancelled)
	// must not consume the node budget. Request the graph without terminal nodes.
	includeTerminal := false
	planningGraph, err := loader.graphService.GetPlanningGraph(ctx, domain.GetPlanningGraphInput{
		IncludeTerminal: &includeTerminal,
	})
	if err != nil {
		return domain.BoardResult{}, err
	}

	return domain.BoardResult{
		GeneratedAt:        now,
		StatusCounts:       statusCounts,
		ActiveAttempts:     activeAttempts,
		AttemptGates:       attemptGates,
		ActiveReservations: activeReservations,
		BlockedIssues:      blockedPage.Items,
		ReviewRequests:     reviewRequests,
		PlanningGraph:      planningGraph,
		IssueDisplayIDs:    issueDisplayIDs,
		IssueTitles:        issueTitles,
		Truncation: domain.BoardTruncation{
			BlockedIssues:      blockedPage.HasMore,
			ActiveAttempts:     activeAttemptList.HasMore,
			ActiveReservations: reservationPage.HasMore,
			ReviewRequests:     reviewPage.HasMore,
		},
	}, nil
}
