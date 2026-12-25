package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	cliadapter "rhizome-mcp/internal/adapters/cli"
	"rhizome-mcp/internal/config"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ports"
	"rhizome-mcp/internal/projectconfig"
)

const attemptCleanupInterval = time.Minute

type attemptExpirer interface {
	ExpireAttempts(ctx context.Context) (ports.ExpireAttemptsResult, error)
}

func runAttemptSweeper(ctx context.Context, interval time.Duration, expirer attemptExpirer) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if expirer != nil {
				if _, err := expirer.ExpireAttempts(ctx); err != nil && ctx.Err() == nil {
					slog.Error("attempt expiry cleanup failed", "error", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return done
}

// Version information is injected at build time via ldflags.
// If not injected (e.g., in local builds), fallback values are used.
var (
	version = "dev"     // injected via -X main.version=...
	commit  = "none"    // injected via -X main.commit=...
	date    = "unknown" // injected via -X main.date=...
)

var (
	initRunner  = runInit
	serveRunner = runServe
	serveStdio  = runServeStdio
	serveHTTP   = runServeHTTP
)

// computeVersionInfo computes version, commit, and date with the following precedence:
// 1. VERSION environment variable (if set) - allows runtime override
// 2. ldflags-injected version (if not "dev")
// 3. git VCS info from build info
// 4. "dev" fallback if nothing else is available
//
// This is a pure function that does not mutate globals. It is used by resolveVersion()
// and can be called directly from tests with injected build info.
func computeVersionInfo(injectedVersion, injectedCommit, injectedDate, envVersion string, buildInfo *debug.BuildInfo, buildInfoOK bool) (string, string, string) {
	// Precedence 1: VERSION env var (highest)
	if envVersion != "" {
		return envVersion, injectedCommit, injectedDate
	}

	// Precedence 2: ldflags-injected version
	if injectedVersion != "dev" {
		return injectedVersion, injectedCommit, injectedDate
	}

	// Precedence 3: fallback to runtime/debug.ReadBuildInfo() for git VCS info
	if buildInfoOK && buildInfo != nil {
		var vcsRev, vcsTime, vcsModified string
		for _, setting := range buildInfo.Settings {
			switch setting.Key {
			case "vcs.revision":
				vcsRev = setting.Value
			case "vcs.time":
				vcsTime = setting.Value
			case "vcs.modified":
				vcsModified = setting.Value
			}
		}
		// Use module version as base if available
		moduleVersion := buildInfo.Main.Version
		if moduleVersion == "" {
			moduleVersion = "dev"
		}
		// Compute commit from git info
		resultCommit := injectedCommit
		if vcsRev != "" {
			shortRev := vcsRev
			if len(shortRev) > 7 {
				shortRev = shortRev[:7]
			}
			resultCommit = shortRev
			if vcsModified == "true" {
				resultCommit += "-dirty"
			}
		}
		// Compute date from git info
		resultDate := injectedDate
		if vcsTime != "" {
			resultDate = vcsTime
		}
		return moduleVersion, resultCommit, resultDate
	}

	// Precedence 4: fallback to "dev"
	return "dev", injectedCommit, injectedDate
}

// resolveVersion determines the effective version string by reading package-level
// version variables, environment, and build info, and returns the resolved values.
// It does not mutate any globals.
func resolveVersion() (string, string, string) {
	info, ok := debug.ReadBuildInfo()
	return computeVersionInfo(version, commit, date, os.Getenv("VERSION"), info, ok)
}

// formatVersionOutput returns a formatted version string for display.
func formatVersionOutput(version, commit, date string) string {
	return fmt.Sprintf("rhizome-mcp %s (commit %s, built %s)", version, commit, date)
}

func main() {
	resolvedVersion, resolvedCommit, resolvedDate := resolveVersion()
	cfg, warnings := config.Load(os.Getenv)
	cfg.Version = resolvedVersion
	cfg.VersionCommit = resolvedCommit
	cfg.VersionDate = resolvedDate
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, warning)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	startingPath, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	pathInputs := projectconfig.PathInputs{
		GOOS:         goruntime.GOOS,
		HomeDir:      homeDir,
		XDGDataHome:  cfg.XDGDataHome,
		LocalAppData: cfg.LocalAppData,
	}

	if err := runCLI(ctx, cfg, os.Stdout, os.Stderr, os.Args[1:], startingPath, pathInputs); err != nil {
		if ctx.Err() != nil && cancellationOnly(err) {
			return
		}
		// A usage mistake, a failed doctor check and a runtime failure are
		// different things to a script, so they get different exit codes.
		// cliadapter.ExitCodeFor owns the mapping (docs/05 section 14).
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(cliadapter.ExitCodeFor(err))
	}
}

func cancellationOnly(err error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		children := joined.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !cancellationOnly(child) {
				return false
			}
		}
		return true
	}
	if wrapped := errors.Unwrap(err); wrapped != nil {
		return cancellationOnly(wrapped)
	}
	return err == context.Canceled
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

// connectServeInvocation is the command/args every connect target agrees
// on (ISSUE-206 AC2): they all pin --project-root to the discovered
// project root, and they all resolve to the same command form.
type connectServeInvocation struct {
	Command string
	Args    []string
}

// resolveConnectServeInvocation is the single shared helper every connect
// target uses, so every target agrees on whether --project-root is pinned
// (when projectRoot is non-empty) and what command form to use.
//
// Precedence: launched via the npm launcher (RHIZOME_MCP_NPX=1) always
// wins, since the resolved binary path in that case points into the npx
// cache and goes stale on eviction or a version bump -- "npx rhizome-mcp"
// is the only portable form there. Otherwise, --command opts into a bare
// "rhizome-mcp" command name for a config shareable across machines that
// have it on PATH. The default remains this resolved binary's absolute
// path, unchanged from before this fix.
func resolveConnectServeInvocation(binaryPath, projectRoot string, bareCommand, npxLaunched bool) connectServeInvocation {
	args := []string{"serve"}
	if projectRoot != "" {
		args = append(args, "--project-root", projectRoot)
	}
	switch {
	case npxLaunched:
		return connectServeInvocation{Command: "npx", Args: append([]string{"-y", "rhizome-mcp"}, args...)}
	case bareCommand:
		return connectServeInvocation{Command: "rhizome-mcp", Args: args}
	default:
		return connectServeInvocation{Command: binaryPath, Args: args}
	}
}

func runConnect(ctx context.Context, startingPath string, target string, binaryPath string, printOnly, bareCommand, npxLaunched bool, stdout, stderr io.Writer) error {
	return runConnectWithOptions(ctx, startingPath, binaryPath, "", npxLaunched, cliadapter.ConnectOptions{
		Target:      target,
		PrintOnly:   printOnly,
		BareCommand: bareCommand,
	}, os.UserHomeDir, stdout, stderr)
}

func runConnectWithOptions(
	ctx context.Context,
	startingPath string,
	binaryPath string,
	dataRootOverride string,
	npxLaunched bool,
	opts cliadapter.ConnectOptions,
	userHomeDir func() (string, error),
	stdout, stderr io.Writer,
) error {
	// Validate target and flags before touching the filesystem so direct
	// (non-CLI) callers share the same self-sufficient contract.
	switch opts.Target {
	case "claude", "codex", "vscode", "cursor", "windsurf", "zed", "gemini", "json":
	default:
		return fmt.Errorf("unsupported target %q", opts.Target)
	}
	if opts.Global && opts.ProjectRoot != "" {
		return cliadapter.NewUsageError("--global and --project-root are mutually exclusive; pass at most one")
	}
	if opts.Target == "vscode" && opts.Global && !opts.PrintOnly {
		return cliadapter.NewUsageError("VS Code MCP configuration is workspace-scoped (.vscode/mcp.json); pass --print for a global snippet")
	}
	if opts.ToolProfile != "" && opts.Toolsets != "" {
		return cliadapter.NewUsageError("--profile and --toolsets are mutually exclusive; pass at most one")
	}
	if _, err := domain.ParseToolProfile(opts.ToolProfile); err != nil {
		return err
	}
	if _, err := domain.ParseToolsets(opts.Toolsets); err != nil {
		return err
	}

	var projectRoot string
	if !opts.Global {
		var err error
		projectRoot, err = resolveConnectProjectRoot(startingPath, opts.ProjectRoot)
		if err != nil {
			return err
		}
	}

	invocation := resolveConnectServeInvocation(binaryPath, projectRoot, opts.BareCommand, npxLaunched)
	if dataRootOverride != "" {
		if !filepath.IsAbs(dataRootOverride) && startingPath != "" {
			dataRootOverride = filepath.Join(startingPath, dataRootOverride)
		}
		dataRoot, err := filepath.Abs(dataRootOverride)
		if err != nil {
			return fmt.Errorf("resolve data root: %w", err)
		}
		invocation.Args = append(invocation.Args, "--data-root", dataRoot)
	}
	if opts.ToolProfile != "" {
		invocation.Args = append(invocation.Args, "--profile", opts.ToolProfile)
	}
	if opts.Toolsets != "" {
		invocation.Args = append(invocation.Args, "--toolsets", opts.Toolsets)
	}

	switch opts.Target {
	case "codex":
		return connectCodex(ctx, invocation, opts.PrintOnly, stdout, stderr)
	case "json":
		return connectJSON(invocation, stdout)
	case "vscode":
		return connectVSCode(projectRoot, invocation, opts.PrintOnly, stdout)
	default:
		return connectJSONTarget(opts.Target, projectRoot, opts.Global, opts.PrintOnly, invocation, userHomeDir, stdout)
	}
}

func resolveConnectProjectRoot(startingPath, explicitProjectRoot string) (string, error) {
	if explicitProjectRoot != "" {
		candidate := explicitProjectRoot
		if !filepath.IsAbs(candidate) && startingPath != "" {
			candidate = filepath.Join(startingPath, candidate)
		}
		absCandidate, err := filepath.Abs(candidate)
		if err != nil {
			return "", fmt.Errorf("resolve project root %q: %w", explicitProjectRoot, err)
		}
		loaded, err := projectconfig.LoadProjectRoot(absCandidate)
		if err != nil {
			var domainErr *domain.Error
			if errors.As(err, &domainErr) && domainErr.Code == projectconfig.CodeProjectNotFound {
				return "", fmt.Errorf("no rhizome-mcp project found at %q; run `rhizome-mcp init` first", absCandidate)
			}
			return "", fmt.Errorf("resolve project root %q: %w", explicitProjectRoot, err)
		}
		return loaded.Root, nil
	}

	discovered, err := projectconfig.Discover(startingPath)
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) && domainErr.Code == projectconfig.CodeProjectNotFound {
			return "", fmt.Errorf("no rhizome-mcp project found at or above %q; run `rhizome-mcp init` first", startingPath)
		}
		return "", fmt.Errorf("discover project root: %w", err)
	}
	return discovered.Root, nil
}

type jsonTargetSpec struct {
	configKey   string
	includeType bool
	projectPath func(projectRoot string) string
	globalPath  func(homeDir string) string
}

var jsonTargetSpecs = map[string]jsonTargetSpec{
	"claude": {
		configKey:   "mcpServers",
		includeType: true,
		projectPath: func(projectRoot string) string { return filepath.Join(projectRoot, ".mcp.json") },
		globalPath:  func(homeDir string) string { return filepath.Join(homeDir, ".claude.json") },
	},
	"cursor": {
		configKey:   "mcpServers",
		includeType: false,
		projectPath: func(projectRoot string) string { return filepath.Join(projectRoot, ".cursor", "mcp.json") },
		globalPath:  func(homeDir string) string { return filepath.Join(homeDir, ".cursor", "mcp.json") },
	},
	"windsurf": {
		configKey:   "mcpServers",
		includeType: false,
		// Windsurf only loads its global config file; workspace-scoped runs still
		// pin --project-root in the args written there.
		projectPath: nil,
		globalPath:  func(homeDir string) string { return filepath.Join(homeDir, ".codeium", "windsurf", "mcp_config.json") },
	},
	"zed": {
		configKey:   "context_servers",
		includeType: false,
		projectPath: func(projectRoot string) string { return filepath.Join(projectRoot, ".zed", "settings.json") },
		globalPath:  resolveZedGlobalConfigPath,
	},
	"gemini": {
		configKey:   "mcpServers",
		includeType: false,
		projectPath: func(projectRoot string) string { return filepath.Join(projectRoot, ".gemini", "settings.json") },
		globalPath:  func(homeDir string) string { return filepath.Join(homeDir, ".gemini", "settings.json") },
	},
}

func buildJSONConfig(configKey string, invocation connectServeInvocation, includeType bool) map[string]interface{} {
	entry := map[string]interface{}{
		"command": invocation.Command,
		"args":    invocation.Args,
	}
	if includeType {
		entry["type"] = "stdio"
	}
	return map[string]interface{}{
		configKey: map[string]interface{}{
			"rhizome-mcp": entry,
		},
	}
}

func connectJSONTarget(target, projectRoot string, global, printOnly bool, invocation connectServeInvocation, userHomeDir func() (string, error), stdout io.Writer) error {
	spec, ok := jsonTargetSpecs[target]
	if !ok {
		return fmt.Errorf("unsupported target %q", target)
	}
	config := buildJSONConfig(spec.configKey, invocation, spec.includeType)
	if printOnly {
		return writeJSONToWriter(stdout, config)
	}

	var filePath string
	if global || spec.projectPath == nil {
		if userHomeDir == nil {
			userHomeDir = os.UserHomeDir
		}
		homeDir, err := userHomeDir()
		if err != nil {
			return fmt.Errorf("resolve home directory: %w", err)
		}
		if homeDir == "" {
			return errors.New("resolve home directory: empty home directory")
		}
		filePath = spec.globalPath(homeDir)
	} else {
		filePath = spec.projectPath(projectRoot)
	}
	if err := mergeAndWriteJSONConfig(filePath, config, spec.configKey, "rhizome-mcp"); err != nil {
		return err
	}
	_, err := fmt.Fprintf(stdout, "Wrote %s.\n", filePath)
	return err
}

func resolveZedGlobalConfigPath(homeDir string) string {
	return resolveZedGlobalConfigPathForOS(
		goruntime.GOOS,
		homeDir,
		os.Getenv,
		func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
	)
}

func resolveZedGlobalConfigPathForOS(goos, homeDir string, getenv func(string) string, dirExists func(string) bool) string {
	if goos == "windows" {
		appData := strings.TrimSpace(getenv("APPDATA"))
		if appData != "" {
			return filepath.Join(appData, "Zed", "settings.json")
		}
		return filepath.Join(homeDir, "AppData", "Roaming", "Zed", "settings.json")
	}

	xdgConfig := strings.TrimSpace(getenv("XDG_CONFIG_HOME"))
	defaultConfigRoot := filepath.Join(homeDir, ".config")
	configRoot := defaultConfigRoot
	if xdgConfig != "" {
		configRoot = xdgConfig
	}

	standardDir := filepath.Join(configRoot, "zed")
	if goos == "linux" && !dirExists(standardDir) && (xdgConfig == "" || filepath.Clean(xdgConfig) == filepath.Clean(defaultConfigRoot)) {
		flatpakAppDir := filepath.Join(homeDir, ".var", "app", "dev.zed.Zed")
		flatpakDir := filepath.Join(flatpakAppDir, "config", "zed")
		if dirExists(flatpakDir) || dirExists(flatpakAppDir) {
			return filepath.Join(flatpakDir, "settings.json")
		}
	}

	return filepath.Join(standardDir, "settings.json")
}

func connectClaude(projectRoot string, invocation connectServeInvocation, printOnly bool, stdout io.Writer) error {
	return connectJSONTarget("claude", projectRoot, false, printOnly, invocation, os.UserHomeDir, stdout)
}

func connectVSCode(projectRoot string, invocation connectServeInvocation, printOnly bool, stdout io.Writer) error {
	config := buildJSONConfig("servers", invocation, true)
	if printOnly {
		return writeJSONToWriter(stdout, config)
	}
	if projectRoot == "" {
		return cliadapter.NewUsageError("VS Code MCP configuration is workspace-scoped (.vscode/mcp.json); pass --print for a global snippet")
	}

	mcpJSONPath := filepath.Join(projectRoot, ".vscode", "mcp.json")
	if err := mergeAndWriteJSONConfig(mcpJSONPath, config, "servers", "rhizome-mcp"); err != nil {
		return err
	}

	fmt.Fprintln(stdout, "Wrote .vscode/mcp.json.")
	fmt.Fprintln(stdout, "Tip: the Rhizome MCP extension on the VS Code Marketplace bundles this binary and")
	fmt.Fprintln(stdout, "registers the server automatically, so most users won't need `connect vscode` at all:")
	fmt.Fprintln(stdout, "https://marketplace.visualstudio.com/items?itemName=odrin.rhizome-mcp")
	return nil
}

func connectCodex(ctx context.Context, invocation connectServeInvocation, printOnly bool, stdout, stderr io.Writer) error {
	quotedArgs := make([]string, len(invocation.Args))
	for index, arg := range invocation.Args {
		quotedArgs[index] = fmt.Sprintf("%q", arg)
	}
	tomlSnippet := fmt.Sprintf(`[mcp_servers.rhizome-mcp]
command = %q
args = [%s]
`, invocation.Command, strings.Join(quotedArgs, ", "))

	if printOnly || !canExecuteCodex() {
		if printOnly {
			fmt.Fprint(stdout, "Add the following to your Codex configuration:\n\n")
		} else {
			fmt.Fprint(stdout, "Codex not found on PATH. Add the following to your Codex configuration:\n\n")
		}
		fmt.Fprint(stdout, tomlSnippet)
		return nil
	}

	cmdArgs := append([]string{"mcp", "add", "rhizome-mcp", "--", invocation.Command}, invocation.Args...)
	cmd := exec.CommandContext(ctx, "codex", cmdArgs...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func connectJSON(invocation connectServeInvocation, stdout io.Writer) error {
	return writeJSONToWriter(stdout, buildJSONConfig("mcpServers", invocation, false))
}

func canExecuteCodex() bool {
	_, err := exec.LookPath("codex")
	return err == nil
}

type configSecurity struct {
	restore func(*os.File) error
	verify  func() error
}

func mergeAndWriteJSONConfig(filePath string, newConfig map[string]interface{}, configKey string, serverKey string) (resultErr error) {
	name := filepath.Base(filePath)
	if name == "." || name == string(filepath.Separator) || !filepath.IsLocal(name) || strings.ContainsRune(name, 0) {
		return errors.New("stat config file: invalid destination name")
	}
	dir, err := openConfigDirectory(filepath.Dir(filePath))
	if err != nil {
		return fmt.Errorf("stat config file or create config directory: %w", err)
	}
	published := false
	defer func() {
		if err := dir.Close(); err != nil {
			if published {
				err = fmt.Errorf("config published but directory close failed: %w", err)
			}
			resultErr = errors.Join(resultErr, err)
		}
	}()

	source, err := dir.openSource(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat config file or write config file: %w", err)
	}
	var existingConfig map[string]interface{}
	var originalData []byte
	var security configSecurity
	if source != nil {
		defer func() {
			if err := source.Close(); err != nil {
				if published {
					err = fmt.Errorf("config published but source close failed: %w", err)
				}
				resultErr = errors.Join(resultErr, err)
			}
		}()
		originalData, err = io.ReadAll(source)
		if err != nil {
			return fmt.Errorf("read config file: %w", err)
		}
		normalized, err := normalizeJSONC(originalData)
		if err != nil {
			return fmt.Errorf("parse config file: %w", err)
		}
		if len(bytes.TrimSpace(normalized)) > 0 {
			decoder := json.NewDecoder(bytes.NewReader(normalized))
			decoder.UseNumber()
			if err := decoder.Decode(&existingConfig); err != nil {
				return fmt.Errorf("parse config file: %w", err)
			}
			var trailing any
			if err := decoder.Decode(&trailing); err != io.EOF {
				if err == nil {
					return errors.New("parse config file: unexpected trailing JSON data")
				}
				return fmt.Errorf("parse config file: %w", err)
			}
			if existingConfig == nil {
				return fmt.Errorf("parse config file: expected a JSON object")
			}
		}
	}

	if existingConfig == nil {
		existingConfig = make(map[string]interface{})
	}

	rawServers, exists := existingConfig[configKey]
	var servers map[string]interface{}
	if !exists || rawServers == nil {
		servers = make(map[string]interface{})
		existingConfig[configKey] = servers
	} else {
		var ok bool
		servers, ok = rawServers.(map[string]interface{})
		if !ok {
			return fmt.Errorf("parse config file: %q must be a JSON object", configKey)
		}
	}

	newServer := newConfig[configKey].(map[string]interface{})[serverKey]
	servers[serverKey] = newServer

	data, err := json.MarshalIndent(existingConfig, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	if source != nil {
		security, err = captureConfigSecurity(source)
		if err != nil {
			return fmt.Errorf("read config security: %w", err)
		}
	}

	stage, err := dir.createStage(source != nil)
	if err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	stageClosed := false
	defer func() {
		if !stageClosed {
			if err := stage.Close(); err != nil {
				if published {
					err = fmt.Errorf("config published but staging cleanup failed: %w", err)
				}
				resultErr = errors.Join(resultErr, err)
			}
		}
	}()
	if _, err := stage.file.Write(data); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	if source != nil {
		if err := security.restore(stage.file); err != nil {
			return fmt.Errorf("preserve config security: %w", err)
		}
	} else if err := setNewConfigSecurity(stage.file); err != nil {
		return fmt.Errorf("set config security: %w", err)
	}
	if err := stage.file.Sync(); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	if err := stage.sync(); err != nil {
		return fmt.Errorf("sync config staging directory: %w", err)
	}
	if _, err := stage.file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("verify staging file: %w", err)
	}
	staged, err := io.ReadAll(stage.file)
	if err != nil || !bytes.Equal(staged, data) {
		if err == nil {
			err = errors.New("staged config changed during update")
		}
		return fmt.Errorf("verify staging file: %w", err)
	}
	if err := verifyConfigSource(dir, name, source, security, originalData); err != nil {
		return err
	}
	if err := stage.publish(name, source != nil); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	published = true
	err = stage.Close()
	stageClosed = true
	if err != nil {
		return fmt.Errorf("config published but staging cleanup failed: %w", err)
	}
	if err := dir.sync(); err != nil {
		return fmt.Errorf("config published but directory sync failed: %w", err)
	}
	return nil
}

func verifyConfigSource(dir *configDirectory, name string, source *os.File, security configSecurity, originalData []byte) error {
	if source != nil {
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("verify original config: %w", err)
		}
		current, err := io.ReadAll(source)
		if err != nil || !bytes.Equal(current, originalData) {
			if err == nil {
				err = errors.New("config content changed during update")
			}
			return fmt.Errorf("verify original config: %w", err)
		}
		if err := security.verify(); err != nil {
			return fmt.Errorf("verify config security: %w", err)
		}
	}
	if err := dir.sourceMatches(name, source); err != nil {
		return fmt.Errorf("verify config destination: %w", err)
	}
	return nil
}

func newConfigTempPath(dir string) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return filepath.Join(dir, fmt.Sprintf(".rhizome-config-%x", random)), nil
}

// normalizeJSONC strips UTF-8 BOM, // and /* */ comments, and trailing commas
// outside string literals so strict encoding/json can parse Zed and Gemini JSONC configs.
func normalizeJSONC(src []byte) ([]byte, error) {
	src = bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
	stripped, err := stripJSONComments(src)
	if err != nil {
		return nil, err
	}
	return stripTrailingCommasJSON(stripped), nil
}

func stripJSONComments(src []byte) ([]byte, error) {
	out := make([]byte, 0, len(src))
	inString := false
	for i := 0; i < len(src); i++ {
		b := src[i]
		if inString {
			out = append(out, b)
			if b == '\\' && i+1 < len(src) {
				i++
				out = append(out, src[i])
			} else if b == '"' {
				inString = false
			}
			continue
		}
		if b == '"' {
			inString = true
			out = append(out, b)
			continue
		}
		if b == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) && src[i] == '\n' {
					out = append(out, '\n')
				}
				continue
			}
			if src[i+1] == '*' {
				out = append(out, ' ')
				i += 2
				closed := false
				for i < len(src) {
					if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
						i++
						closed = true
						break
					}
					if src[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				if !closed {
					return nil, errors.New("unterminated block comment")
				}
				continue
			}
		}
		out = append(out, b)
	}
	return out, nil
}

func stripTrailingCommasJSON(src []byte) []byte {
	out := make([]byte, 0, len(src))
	inString := false
	var prevSig byte
	for i := 0; i < len(src); i++ {
		b := src[i]
		if inString {
			out = append(out, b)
			if b == '\\' && i+1 < len(src) {
				i++
				out = append(out, src[i])
			} else if b == '"' {
				inString = false
			}
			continue
		}
		if b == '"' {
			inString = true
			prevSig = '"'
			out = append(out, b)
			continue
		}
		if b == ',' {
			j := i + 1
			for j < len(src) && isJSONWhitespace(src[j]) {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') &&
				prevSig != 0 && prevSig != '{' && prevSig != '[' && prevSig != ',' {
				continue
			}
		}
		if !isJSONWhitespace(b) {
			prevSig = b
		}
		out = append(out, b)
	}
	return out
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func writeJSONToWriter(w io.Writer, value interface{}) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}
