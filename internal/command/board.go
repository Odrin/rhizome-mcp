package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"

	cliadapter "rhizome-mcp/internal/adapters/cli"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/config"
	"rhizome-mcp/internal/domain"
	projectruntime "rhizome-mcp/internal/runtime"
)

func runBoardServe(ctx context.Context, cfg *config.Config, stdout io.Writer, boardService interface {
	GetBoard(context.Context) (domain.BoardResult, error)
	GetIssueDetail(context.Context, string) (domain.IssueDetail, error)
	Search(context.Context, domain.SearchInput) (domain.SearchPage, error)
}) error {
	if cfg == nil {
		cfg = &config.Config{}
	}
	if stdout == nil {
		stdout = io.Discard
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := cliadapter.NewBoardHTTPHandler(boardService)
	return projectruntime.ServeHTTPServer(ctx, projectruntime.HTTPServerOptions{
		Address: cfg.HTTPAddress,
		Logger:  logger,
		Handler: handler,
		OnListener: func(listener net.Listener) {
			_, _ = fmt.Fprintf(stdout, "%s\n", boardServeURL(listener))
		},
	})
}

type boardServeService struct {
	boardService       *application.BoardService
	issueService       *application.IssueService
	issueDetailService *application.IssueDetailService
	graphService       *application.GraphService
	searchService      *application.SearchService
	activityService    *application.ActivityService
	reservationService *application.ReservationService
}

func boardServeURL(listener net.Listener) string {
	if listener == nil {
		return ""
	}
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		return fmt.Sprintf("http://%s/", listener.Addr().String())
	}
	return "http://" + net.JoinHostPort(host, port) + "/"
}

func (service boardServeService) GetBoard(ctx context.Context) (domain.BoardResult, error) {
	if service.boardService == nil {
		return domain.BoardResult{}, errors.New("board service is not configured")
	}
	return service.boardService.GetBoard(ctx)
}

func (service boardServeService) GetBoardWatermark(ctx context.Context) (string, error) {
	if service.boardService == nil {
		return "", errors.New("board service is not configured")
	}
	return service.boardService.GetBoardWatermark(ctx)
}

func (service boardServeService) GetIssueDetail(ctx context.Context, identifier string) (domain.IssueDetail, error) {
	if service.issueDetailService == nil {
		return domain.IssueDetail{}, errors.New("issue detail service is not configured")
	}
	return service.issueDetailService.GetIssueDetail(ctx, identifier)
}

func (service boardServeService) Search(ctx context.Context, input domain.SearchInput) (domain.SearchPage, error) {
	if service.searchService == nil {
		return domain.SearchPage{}, errors.New("search service is not configured")
	}
	return service.searchService.Search(ctx, input)
}

func (service boardServeService) ListIssues(ctx context.Context, input domain.ListIssuesInput) (domain.IssueList, error) {
	if service.issueService == nil {
		return domain.IssueList{}, errors.New("issue service is not configured")
	}
	return service.issueService.ListIssues(ctx, input)
}

func (service boardServeService) GetIssue(ctx context.Context, identifier string) (domain.Issue, error) {
	if service.issueService == nil {
		return domain.Issue{}, errors.New("issue service is not configured")
	}
	return service.issueService.GetIssue(ctx, identifier)
}

func (service boardServeService) GetIssueProjection(ctx context.Context, identifier string) (domain.IssueProjection, error) {
	if service.issueService == nil {
		return domain.IssueProjection{}, errors.New("issue service is not configured")
	}
	return service.issueService.GetIssueProjection(ctx, identifier)
}

func (service boardServeService) GetIssueGraph(ctx context.Context, input domain.GetIssueGraphInput) (domain.GraphResult, error) {
	if service.graphService == nil {
		return domain.GraphResult{}, errors.New("graph service is not configured")
	}
	return service.graphService.GetIssueGraph(ctx, input)
}

func (service boardServeService) GetPlanningGraph(ctx context.Context, input domain.GetPlanningGraphInput) (domain.GraphResult, error) {
	if service.graphService == nil {
		return domain.GraphResult{}, errors.New("graph service is not configured")
	}
	return service.graphService.GetPlanningGraph(ctx, input)
}

func (service boardServeService) GetChanges(ctx context.Context, input domain.GetChangesInput) (domain.ChangesPage, error) {
	if service.searchService == nil {
		return domain.ChangesPage{}, errors.New("search service is not configured")
	}
	return service.searchService.GetChanges(ctx, input)
}

func (service boardServeService) GetIssueActivity(ctx context.Context, input domain.GetIssueActivityInput) (domain.IssueActivity, error) {
	if service.activityService == nil {
		return domain.IssueActivity{}, errors.New("activity service is not configured")
	}
	return service.activityService.GetIssueActivity(ctx, input)
}

func (service boardServeService) ListReservations(ctx context.Context, input domain.ListResourceReservationsInput) (domain.ReservationList, error) {
	if service.reservationService == nil {
		return domain.ReservationList{}, errors.New("reservation service is not configured")
	}
	return service.reservationService.ListReservations(ctx, input)
}
