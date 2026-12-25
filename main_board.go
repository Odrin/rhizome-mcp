package main

import (
	"context"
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
	searchService      *application.SearchService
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
