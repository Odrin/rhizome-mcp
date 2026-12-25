package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	mcpadapter "rhizome-mcp/internal/adapters/mcp"
	"rhizome-mcp/internal/config"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/projectconfig"
	"rhizome-mcp/internal/projectrouting"
	projectruntime "rhizome-mcp/internal/runtime"
)

func (app process) runServe(ctx context.Context, cfg *config.Config, stderr io.Writer, router projectrouting.ProjectRouter) (err error) {
	if cfg == nil {
		cfg = &config.Config{}
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	cleanupCtx, stopCleanup := context.WithCancel(ctx)
	var expirer attemptExpirer
	if routerExpirer, ok := router.(attemptExpirer); ok {
		expirer = routerExpirer
	}
	cleanupDone := runAttemptSweeper(cleanupCtx, attemptCleanupInterval, expirer)
	defer func() {
		stopCleanup()
		<-cleanupDone
	}()

	if cfg.HTTPAddress != "" {
		return serveHTTP(app, ctx, cfg, stderr, router)
	}
	return serveStdio(app, ctx, cfg, stderr, router)
}

func (app process) newMCPServer(cfg *config.Config, router projectrouting.ProjectRouter) (*mcpadapter.Server, error) {
	if router == nil {
		return nil, errors.New("project router is required")
	}
	var skillsFS fs.FS
	if app.skillsFS != nil {
		var err error
		skillsFS, err = app.skillsFS()
		if err != nil {
			return nil, fmt.Errorf("embedded skills catalog could not be loaded: %w", err)
		}
	}
	exportDirectory := ""
	if rootedRouter, ok := router.(interface{ DataRoot() string }); ok {
		exportDirectory = filepath.Join(rootedRouter.DataRoot(), "exports")
	}
	return mcpadapter.NewServer(mcpadapter.Options{
		ProjectRouter:   router,
		ServerName:      cfg.ServerName,
		ServerVersion:   cfg.Version,
		ConfigVersion:   projectconfig.CurrentIdentityVersion,
		ToolProfile:     cfg.ToolProfile,
		Toolsets:        cfg.Toolsets,
		ContentMode:     cfg.ContentMode,
		ExportDirectory: exportDirectory,
		SkillsFS:        skillsFS,
	})
}

func (app process) runServeStdio(ctx context.Context, cfg *config.Config, stderr io.Writer, router projectrouting.ProjectRouter) error {
	server, err := app.newMCPServer(cfg, router)
	if err != nil {
		return err
	}
	return server.Run(ctx, &sdkmcp.StdioTransport{})
}

// A document byte can expand to a six-byte JSON escape in a tools/call
// envelope. The HTTP wrapper and the MCP SDK must enforce the same limit.
const mcpHTTPMaxRequestBodyBytes = 6*domain.MaxLogicalProjectImportBytes + 64*1024

func (app process) runServeHTTP(ctx context.Context, cfg *config.Config, stderr io.Writer, router projectrouting.ProjectRouter) error {
	handler, err := app.newHTTPHandler(cfg, router)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	return projectruntime.ServeHTTPServer(ctx, projectruntime.HTTPServerOptions{
		Address:             cfg.HTTPAddress,
		Logger:              logger,
		Handler:             handler,
		MaxRequestBodyBytes: mcpHTTPMaxRequestBodyBytes,
	})
}

func (app process) newHTTPHandler(cfg *config.Config, router projectrouting.ProjectRouter) (http.Handler, error) {
	if cfg == nil {
		cfg = &config.Config{}
	}
	if router == nil {
		return nil, errors.New("project router is required")
	}
	// One server serves every session: the adapter keys all of its state per
	// session, and the SDK allows the factory to return the same server.
	server, err := app.newMCPServer(cfg, router)
	if err != nil {
		return nil, err
	}
	serverFactory := func(*http.Request) *sdkmcp.Server {
		return server.SDKServer()
	}
	streamableHandler := sdkmcp.NewStreamableHTTPHandler(serverFactory, &sdkmcp.StreamableHTTPOptions{
		JSONResponse: true, Stateless: true, MaxRequestBodyBytes: mcpHTTPMaxRequestBodyBytes,
	})
	handler := http.HandlerFunc(streamableHandler.ServeHTTP)
	mux := http.NewServeMux()
	mux.Handle("/mcp", handler)
	mux.Handle("/mcp/", handler)
	return mux, nil
}
