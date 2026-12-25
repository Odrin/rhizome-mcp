package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"

	cliadapter "rhizome-mcp/internal/adapters/cli"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/projectconfig"
)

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
	return Run(ctx, startingPath, binaryPath, "", npxLaunched, cliadapter.ConnectOptions{
		Target:      target,
		PrintOnly:   printOnly,
		BareCommand: bareCommand,
	}, os.UserHomeDir, stdout, stderr)
}

func Run(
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

func writeJSONToWriter(w io.Writer, value interface{}) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}
