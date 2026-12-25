package command

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	goruntime "runtime"
	"runtime/debug"
	"syscall"
	"time"

	cliadapter "rhizome-mcp/internal/adapters/cli"
	"rhizome-mcp/internal/config"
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

type process struct {
	skillsFS func() (fs.FS, error)
}

var (
	initRunner  = runInit
	serveRunner = process.runServe
	serveStdio  = process.runServeStdio
	serveHTTP   = process.runServeHTTP
)

// computeVersionInfo computes version, commit, and date with the following precedence:
// 1. VERSION environment variable (if set) - allows runtime override
// 2. ldflags-injected version (if not "dev")
// 3. git VCS info from build info
// 4. "dev" fallback if nothing else is available
//
// This is a pure function that does not mutate globals. It is used by Run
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

// formatVersionOutput returns a formatted version string for display.
func formatVersionOutput(version, commit, date string) string {
	return fmt.Sprintf("rhizome-mcp %s (commit %s, built %s)", version, commit, date)
}

// Run starts the command with the build metadata and the embedded skill files.
func Run(version, commit, date string, skillsFS func() (fs.FS, error)) {
	app := process{skillsFS: skillsFS}
	info, ok := debug.ReadBuildInfo()
	resolvedVersion, resolvedCommit, resolvedDate := computeVersionInfo(version, commit, date, os.Getenv("VERSION"), info, ok)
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

	if err := app.runCLI(ctx, cfg, os.Stdout, os.Stderr, os.Args[1:], startingPath, pathInputs); err != nil {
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
