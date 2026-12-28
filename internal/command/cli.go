package command

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	cliadapter "rhizome-mcp/internal/adapters/cli"
	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/compose"
	"rhizome-mcp/internal/config"
	"rhizome-mcp/internal/connect"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/inventory"
	"rhizome-mcp/internal/projectconfig"
	"rhizome-mcp/internal/projectrouting"
	projectruntime "rhizome-mcp/internal/runtime"
)

func cliFlagValuePositions(args []string) map[int]bool {
	values := make(map[int]bool)
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") || strings.Contains(arg, "=") {
			continue
		}
		switch strings.TrimLeft(arg, "-") {
		case "version", "v", "help", "h", "full", "print", "command", "global",
			"overwrite", "dry-run", "apply", "include-archived", "serve",
			"include-hierarchy", "include-terminal":
			continue
		}
		if index+1 < len(args) {
			index++
			values[index] = true
		}
	}
	return values
}

func (app process) runCLI(ctx context.Context, cfg *config.Config, stdout, stderr io.Writer, args []string, startingPath string, pathInputs projectconfig.PathInputs) (resultErr error) {
	// Handle version subcommand and --version/--help flags early (before project initialization)
	if len(args) > 0 && args[0] == "version" {
		versionStr := formatVersionOutput(cfg.Version, cfg.VersionCommit, cfg.VersionDate)
		fmt.Fprintln(stdout, versionStr)
		return nil
	}
	valuePositions := cliFlagValuePositions(args)
	for index, arg := range args {
		if valuePositions[index] {
			continue
		}
		if arg == "--" {
			break
		}
		if arg == "--version" || arg == "-v" {
			versionStr := formatVersionOutput(cfg.Version, cfg.VersionCommit, cfg.VersionDate)
			fmt.Fprintln(stdout, versionStr)
			return nil
		}
	}

	var err error
	args, dataRootOverride, err := extractDataRootOption(args)
	if err != nil {
		return err
	}

	var bundle *compose.Services
	var project *projectruntime.Project
	var router projectrouting.ProjectRouter
	var serveProjectRoot string
	var serveShared bool

	initHandler := func(ctx context.Context, dataRoot string) error {
		if dataRootOverride != "" && dataRoot != "" {
			return cliadapter.NewUsageError("data root may only be specified once")
		}
		if dataRoot == "" {
			dataRoot = dataRootOverride
		}
		return initRunner(ctx, startingPath, pathInputs, dataRoot, stdout)
	}
	args, serveProjectRootOverride, err := extractServeProjectRootOption(args)
	if err != nil {
		return err
	}
	serveHandler := func(ctx context.Context, opts cliadapter.ServeOptions) (err error) {
		serveProjectRoot, serveShared, err = resolveServeProjectRoot(serveProjectRootOverride, cfg.ProjectRoot, startingPath)
		if err != nil {
			return err
		}
		if opts.HTTPAddress != "" {
			cfg.HTTPAddress = opts.HTTPAddress
		} else if cfg.HTTPAddressFromEnv {
			fmt.Fprintf(stderr, "warning: HTTP transport selected via environment variable (address %q); pass --http-address explicitly to make this intentional\n", cfg.HTTPAddress)
		}
		if opts.ToolProfile != "" {
			cfg.ToolProfile = opts.ToolProfile
		} else if cfg.ToolProfileFromEnv {
			fmt.Fprintf(stderr, "warning: tool profile %q selected via environment variable; pass --profile explicitly to make this intentional\n", cfg.ToolProfile)
		}
		if opts.Toolsets != "" {
			cfg.Toolsets = opts.Toolsets
		} else if cfg.ToolsetsFromEnv {
			fmt.Fprintf(stderr, "warning: toolsets %q selected via environment variable; pass --toolsets explicitly to make this intentional\n", cfg.Toolsets)
		}
		if opts.ContentMode != "" {
			cfg.ContentMode = opts.ContentMode
		} else if cfg.ContentModeFromEnv {
			fmt.Fprintf(stderr, "warning: content mode %q selected via environment variable; pass --content-mode explicitly to make this intentional\n", cfg.ContentMode)
		}
		if router == nil {
			dataRoot, dataRootErr := resolveDataRoot(pathInputs, dataRootOverride)
			if dataRootErr != nil {
				return dataRootErr
			}
			if serveShared {
				router = compose.NewRouter(dataRoot, clock.RealClock{}, sqlite.Options{}, nil)
			} else {
				composeRoot := startingPath
				if serveProjectRoot != "" {
					composeRoot = serveProjectRoot
				}
				bundle, project, err = compose.Open(ctx, composeRoot, pathInputs, dataRootOverride)
				if err != nil {
					return err
				}
				router = compose.NewRouter(dataRoot, clock.RealClock{}, sqlite.Options{}, bundle)
			}
		}
		defer func() {
			if closer, ok := router.(interface{ Close(context.Context) error }); ok {
				closeCtx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), 5*time.Second)
				defer cancel()
				err = errors.Join(err, closer.Close(closeCtx))
			}
		}()
		return serveRunner(app, ctx, cfg, stderr, router)
	}
	boardServeHandler := func(ctx context.Context, httpAddress string, stdoutWriter io.Writer) error {
		if httpAddress == "" {
			httpAddress = "127.0.0.1:0"
		}
		cfg.HTTPAddress = httpAddress
		if bundle == nil {
			bundle, project, err = compose.Open(ctx, startingPath, pathInputs, dataRootOverride)
			if err != nil {
				return err
			}
		}
		b := bundle.Bundle()
		if bundle == nil || b.BoardService == nil || b.IssueService == nil || b.IssueDetailService == nil {
			return errors.New("board service is not configured")
		}
		return runBoardServe(ctx, cfg, stdoutWriter, boardServeService{
			boardService:       b.BoardService,
			issueService:       b.IssueService,
			issueDetailService: b.IssueDetailService,
			graphService:       b.GraphService,
			searchService:      b.SearchService,
			activityService:    b.ActivityService,
			reservationService: b.ReservationService,
		})
	}
	backupHandler := func(ctx context.Context, output string) (cliadapter.BackupReport, error) {
		if project == nil {
			return cliadapter.BackupReport{}, errors.New("project is not open")
		}
		report, err := project.Backup(ctx, output)
		if err != nil {
			return cliadapter.BackupReport{}, err
		}
		return cliadapter.BackupReport{OutputPath: report.OutputPath, SchemaVersion: report.SchemaVersion}, nil
	}
	doctorHandler := func(ctx context.Context, full bool) (cliadapter.DoctorReport, error) {
		if project == nil {
			return cliadapter.DoctorReport{}, errors.New("project is not open")
		}
		report, err := project.Doctor(ctx, projectruntime.DoctorOptions{Full: full, HTTPAddress: cfg.HTTPAddress})
		return doctorReportFromRuntime(report, cfg.Version), err
	}
	connectHandler := func(ctx context.Context, opts cliadapter.ConnectOptions) error {
		exePath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("determine binary path: %w", err)
		}
		realPath, err := filepath.EvalSymlinks(exePath)
		if err != nil {
			return fmt.Errorf("resolve binary path: %w", err)
		}
		npxLaunched := os.Getenv("RHIZOME_MCP_NPX") == "1"
		homeDirFn := os.UserHomeDir
		if pathInputs.HomeDir != "" {
			fixedHome := pathInputs.HomeDir
			homeDirFn = func() (string, error) { return fixedHome, nil }
		}
		return connect.Run(ctx, startingPath, realPath, dataRootOverride, npxLaunched, opts, homeDirFn, stdout, stderr)
	}

	adapter := cliadapter.New(cliadapter.Services{}, stdout, stderr, initHandler, serveHandler)
	if cliadapter.NeedsProject(args) {
		defer func() {
			if project != nil {
				closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := project.Close(closeCtx); err != nil {
					resultErr = errors.Join(resultErr, fmt.Errorf("project close failed: %w", err))
				}
			}
		}()
		adapter.SetProjectLoader(func(ctx context.Context) (cliadapter.Services, error) {
			bundle, project, err = compose.Open(ctx, startingPath, pathInputs, dataRootOverride)
			if err != nil {
				return cliadapter.Services{}, err
			}
			b := bundle.Bundle()
			return cliadapter.Services{
				ProjectService:     b.ProjectService,
				IssueService:       b.IssueService,
				SearchService:      b.SearchService,
				GraphService:       b.GraphService,
				MaintenanceService: b.MaintenanceService,
				BoardService:       b.BoardService,
			}, nil
		})
	}

	adapter.SetBoardServeHandler(boardServeHandler)
	adapter.SetBackupHandler(backupHandler)
	adapter.SetIssueTimestampNormalizationHandler(func(ctx context.Context, backupPath string) (cliadapter.IssueTimestampNormalizationReport, error) {
		if project == nil {
			return cliadapter.IssueTimestampNormalizationReport{}, errors.New("project is not open")
		}
		report, err := project.NormalizeIssueTimestamps(ctx, backupPath)
		return cliadapter.IssueTimestampNormalizationReport{BackupPath: report.BackupPath, NormalizedCount: report.NormalizedCount}, err
	})
	adapter.SetDoctorHandler(doctorHandler)
	adapter.SetConnectHandler(connectHandler)
	adapter.SetProjectsListHandler(func(ctx context.Context, _ string) (inventory.Result, error) {
		dataRoot := dataRootOverride
		if dataRoot == "" {
			resolved, err := projectconfig.ResolveDataRoot(pathInputs)
			if err != nil {
				return inventory.Result{}, err
			}
			dataRoot = resolved
		}
		return inventory.List(dataRoot, pathInputs)
	})
	adapter.SetProjectsMigrateHandler(func(ctx context.Context, projectID string) error {
		dataRoot := dataRootOverride
		if dataRoot == "" {
			resolved, err := projectconfig.ResolveDataRoot(pathInputs)
			if err != nil {
				return err
			}
			dataRoot = resolved
		}
		project, err := projectruntime.MigrateExistingProject(ctx, projectID, dataRoot, clock.RealClock{}, sqlite.Options{})
		if err != nil {
			return err
		}
		return project.Close(ctx)
	})
	adapter.SetAppVersion(cfg.Version)
	return adapter.Run(ctx, args)
}

func extractDataRootOption(args []string) ([]string, string, error) {
	remaining := make([]string, 0, len(args))
	var dataRoot string
	valuePositions := cliFlagValuePositions(args)
	for index := 0; index < len(args); index++ {
		value := args[index]
		if valuePositions[index] {
			remaining = append(remaining, value)
			continue
		}
		if value == "--" {
			remaining = append(remaining, args[index:]...)
			break
		}
		if value == "--data-root" {
			if index+1 >= len(args) {
				return nil, "", cliadapter.NewUsageError("data root requires a path")
			}
			if dataRoot != "" {
				return nil, "", cliadapter.NewUsageError("data root may only be specified once")
			}
			dataRoot = args[index+1]
			if dataRoot == "" {
				return nil, "", cliadapter.NewUsageError("data root requires a path")
			}
			index++
			continue
		}
		if strings.HasPrefix(value, "--data-root=") {
			if dataRoot != "" {
				return nil, "", cliadapter.NewUsageError("data root may only be specified once")
			}
			dataRoot = strings.TrimPrefix(value, "--data-root=")
			if dataRoot == "" {
				return nil, "", cliadapter.NewUsageError("data root requires a path")
			}
			continue
		}
		remaining = append(remaining, value)
	}
	return remaining, dataRoot, nil
}

func extractServeProjectRootOption(args []string) ([]string, string, error) {
	if len(args) == 0 || args[0] != "serve" {
		return args, "", nil
	}
	remaining := make([]string, 0, len(args))
	var projectRoot string
	valuePositions := cliFlagValuePositions(args)
	for index := 1; index < len(args); index++ {
		value := args[index]
		if valuePositions[index] {
			remaining = append(remaining, value)
			continue
		}
		if value == "--" {
			remaining = append(remaining, args[index:]...)
			break
		}
		if value == "--project-root" {
			if index+1 >= len(args) {
				return nil, "", cliadapter.NewUsageError("project root requires a path")
			}
			if projectRoot != "" {
				return nil, "", cliadapter.NewUsageError("project root may only be specified once")
			}
			projectRoot = args[index+1]
			if projectRoot == "" {
				return nil, "", cliadapter.NewUsageError("project root requires a path")
			}
			index++
			continue
		}
		if strings.HasPrefix(value, "--project-root=") {
			if projectRoot != "" {
				return nil, "", cliadapter.NewUsageError("project root may only be specified once")
			}
			projectRoot = strings.TrimPrefix(value, "--project-root=")
			if projectRoot == "" {
				return nil, "", cliadapter.NewUsageError("project root requires a path")
			}
			continue
		}
		remaining = append(remaining, value)
	}
	remaining = append([]string{"serve"}, remaining...)
	return remaining, projectRoot, nil
}

// resolveServeProjectRoot is a pure function of its three inputs (no direct
// environment access) so precedence -- flag override, then RHIZOME_PROJECT_ROOT,
// then discovery from startingPath -- is directly testable without
// t.Setenv. Callers pass cfg.ProjectRoot (from config.Load) as envRoot.
func resolveServeProjectRoot(flagOverride, envRoot, startingPath string) (string, bool, error) {
	if flagOverride != "" {
		resolved, err := projectconfig.LoadProjectRoot(flagOverride)
		if err != nil {
			return "", false, err
		}
		return resolved.Root, false, nil
	}
	if envRoot != "" {
		resolved, err := projectconfig.LoadProjectRoot(envRoot)
		if err != nil {
			return "", false, err
		}
		return resolved.Root, false, nil
	}
	discovered, err := projectconfig.Discover(startingPath)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) && domainErr.Code == projectconfig.CodeProjectNotFound {
			return "", true, nil
		}
		return "", false, err
	}
	return discovered.Root, false, nil
}

func runInit(ctx context.Context, startingPath string, pathInputs projectconfig.PathInputs, dataRootOverride string, stdout io.Writer) error {
	dataRoot, err := resolveDataRoot(pathInputs, dataRootOverride)
	if err != nil {
		return err
	}
	generator, err := ids.NewGenerator(clock.RealClock{}, rand.Reader)
	if err != nil {
		return err
	}
	proj, err := projectconfig.Initialize(startingPath, generator, dataRoot)
	if err != nil {
		return err
	}
	project, err := projectruntime.OpenProject(ctx, projectruntime.Options{
		StartingPath: startingPath,
		DataRoot:     dataRoot,
		PathInputs:   pathInputs,
		Clock:        clock.RealClock{},
		SQLite:       sqlite.Options{},
	})
	if err != nil {
		// Initialize already succeeded: without this, a later failure (for
		// example opening or migrating the database) would leave a
		// half-initialized identity file and data directory behind.
		if rollbackErr := projectconfig.RollbackInitialize(proj); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = project.Close(closeCtx)
	}()

	response := cliadapter.InitResponse{
		Root:         proj.Root,
		ProjectID:    proj.Identity.ProjectID,
		DatabasePath: proj.DatabasePath,
		NextActions: []string{
			"Run 'rhizome-mcp connect claude' (or codex/vscode/cursor/windsurf/zed/gemini/json) to register this server with your MCP client.",
		},
	}
	return writeJSON(stdout, response)
}

func resolveDataRoot(pathInputs projectconfig.PathInputs, dataRootOverride string) (string, error) {
	if dataRootOverride != "" {
		return dataRootOverride, nil
	}
	dataRoot, err := projectconfig.ResolveDataRoot(pathInputs)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		return "", err
	}
	return dataRoot, nil
}

func doctorReportFromRuntime(report projectruntime.DoctorReport, appVersion string) cliadapter.DoctorReport {
	checks := make([]cliadapter.DoctorCheck, len(report.Checks))
	for index, check := range report.Checks {
		checks[index] = cliadapter.DoctorCheck{Check: check.Name, Healthy: check.Healthy, Message: check.Message}
	}
	return cliadapter.DoctorReport{Full: report.Full, AppVersion: appVersion, Checks: checks}
}

func writeJSON(w io.Writer, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}
