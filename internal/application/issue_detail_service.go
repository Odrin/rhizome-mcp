package application

import (
	"context"

	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
)

type issueGetter interface {
	GetIssue(context.Context, string) (domain.Issue, error)
}

type graphGetter interface {
	GetIssueGraph(context.Context, domain.GetIssueGraphInput) (domain.GraphResult, error)
}

type activityGetter interface {
	GetIssueActivity(context.Context, domain.GetIssueActivityInput) (domain.IssueActivity, error)
}

type issueDetailReservationLister interface {
	ListReservations(context.Context, domain.ListResourceReservationsInput) (domain.ReservationList, error)
}

// IssueDetailService serves the bounded issue-detail aggregate from an
// injected single-snapshot loader and clock.
type IssueDetailService struct {
	snapshotLoader ports.IssueDetailSnapshotLoader
	clock          clock.Clock
}

// NewIssueDetailService constructs an IssueDetailService with an explicit
// snapshot loader and clock.
func NewIssueDetailService(snapshotLoader ports.IssueDetailSnapshotLoader, source clock.Clock) (*IssueDetailService, error) {
	if snapshotLoader == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "issue detail snapshot loader is required", false)
	}
	if source == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "issue detail clock is required", false)
	}
	return &IssueDetailService{
		snapshotLoader: snapshotLoader,
		clock:          source,
	}, nil
}

// GetIssueDetail returns a bounded detail projection for one issue anchored at
// the service clock's current UTC instant.
func (service *IssueDetailService) GetIssueDetail(ctx context.Context, identifier string) (domain.IssueDetail, error) {
	if service == nil {
		return domain.IssueDetail{}, domain.NewError(domain.CodeStorageConfiguration, "issue detail service is required", false)
	}
	parsed, err := domain.ParseIssueIdentifier(identifier)
	if err != nil {
		return domain.IssueDetail{}, err
	}
	return service.snapshotLoader.LoadIssueDetailSnapshot(ctx, ports.LoadIssueDetailSnapshotCommand{
		Identifier: parsed,
		Now:        service.clock.Now().UTC(),
	})
}

// composedIssueDetailSnapshotLoader is the independent multi-service reference
// implementation of ports.IssueDetailSnapshotLoader retained for parity and
// unit tests.
type composedIssueDetailSnapshotLoader struct {
	issueService       issueGetter
	graphService       graphGetter
	activityService    activityGetter
	reservationService issueDetailReservationLister
	gateService        issueGateSummaryGetter
}

// NewComposedIssueDetailSnapshotLoader returns a ports.IssueDetailSnapshotLoader
// that composes issue detail from individual bounded services.
func NewComposedIssueDetailSnapshotLoader(issueService issueGetter, graphService graphGetter, activityService activityGetter, reservationService issueDetailReservationLister, gateService issueGateSummaryGetter) (ports.IssueDetailSnapshotLoader, error) {
	if issueService == nil || graphService == nil || activityService == nil || reservationService == nil || gateService == nil {
		return nil, domain.NewError(domain.CodeInvalidArgument, "issue detail dependencies are required", false)
	}
	return &composedIssueDetailSnapshotLoader{
		issueService:       issueService,
		graphService:       graphService,
		activityService:    activityService,
		reservationService: reservationService,
		gateService:        gateService,
	}, nil
}

// NewComposedIssueDetailService constructs an IssueDetailService backed by the
// independent multi-service composed loader.
func NewComposedIssueDetailService(issueService issueGetter, graphService graphGetter, activityService activityGetter, reservationService issueDetailReservationLister, gateService issueGateSummaryGetter, source clock.Clock) (*IssueDetailService, error) {
	loader, err := NewComposedIssueDetailSnapshotLoader(issueService, graphService, activityService, reservationService, gateService)
	if err != nil {
		return nil, err
	}
	return NewIssueDetailService(loader, source)
}

func (loader *composedIssueDetailSnapshotLoader) LoadIssueDetailSnapshot(ctx context.Context, command ports.LoadIssueDetailSnapshotCommand) (domain.IssueDetail, error) {
	issue, err := loader.issueService.GetIssue(ctx, command.Identifier.Value)
	if err != nil {
		return domain.IssueDetail{}, err
	}

	var graph domain.GraphResult
	if issue.ArchivedAt != nil {
		// Archived issues cannot root a graph traversal (GetIssueGraph returns
		// CodeIssueArchived), so skip the graph query and fall back to a
		// root-only projection from the issue record.
		graph = domain.GraphResult{
			RootIssueID: &issue.ID,
			Nodes:       []domain.IssueProjection{},
			Edges:       []domain.GraphEdge{},
		}
	} else {
		graph, err = loader.graphService.GetIssueGraph(ctx, domain.GetIssueGraphInput{RootIssueID: issue.ID, Depth: nil, Direction: domain.GraphDirectionBoth, RelationTypes: nil, IncludeHierarchy: nil, IncludeTerminal: nil, MaxNodes: nil, View: "compact"})
		if err != nil {
			return domain.IssueDetail{}, err
		}
	}

	activity, err := loader.activityService.GetIssueActivity(ctx, domain.GetIssueActivityInput{IssueID: issue.ID, Limit: 20, Order: domain.ActivityOrderNewestFirst})
	if err != nil {
		return domain.IssueDetail{}, err
	}

	reservationPage, err := loader.reservationService.ListReservations(ctx, domain.ListResourceReservationsInput{
		IssueID: &issue.ID,
		Limit:   domain.DefaultReservationHistoryLimit,
	})
	if err != nil {
		return domain.IssueDetail{}, err
	}

	gates, err := loader.gateService.IssueGateSummary(ctx, issue.ID)
	if err != nil {
		return domain.IssueDetail{}, err
	}

	return domain.AssembleIssueDetail(issue, graph, activity, reservationPage.Items, reservationPage.HasMore, gates)
}
