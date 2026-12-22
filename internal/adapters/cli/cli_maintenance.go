package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
)

func (c *CLI) runMaintenance(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return c.usageError()
	}
	if args[0] == "normalize-issue-timestamps" {
		return c.runMaintenanceNormalizeIssueTimestamps(ctx, args[1:])
	}
	switch args[0] {
	case "release-attempt":
		return c.runMaintenanceReleaseAttempt(ctx, args[1:])
	case "rebuild-search-index":
		return c.runMaintenanceRebuildSearchIndex(ctx, args[1:])
	default:
		return c.usageError()
	}
}

func (c *CLI) runMaintenanceNormalizeIssueTimestamps(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("maintenance normalize-issue-timestamps", flag.ContinueOnError)
	backup := fs.String("backup", "", "new backup database path (required)")
	format := fs.String("format", "table", "output format")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 0 || strings.TrimSpace(*backup) == "" {
		return c.usageError()
	}
	if *format != "table" && *format != "json" {
		return NewUsageError(fmt.Sprintf("unsupported format %q", *format))
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.issueTimestampNormalizationHandler == nil {
		return fmt.Errorf("issue timestamp normalization handler is not configured")
	}
	report, err := c.issueTimestampNormalizationHandler(ctx, *backup)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), report)
	}
	_, err = fmt.Fprintf(c.stdoutWriter(), "backup_path\tnormalized_count\n%s\t%d\n", report.BackupPath, report.NormalizedCount)
	return err
}

func (c *CLI) runMaintenanceReleaseAttempt(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("maintenance release-attempt", flag.ContinueOnError)
	format := fs.String("format", "table", "output format")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 1 {
		return c.usageError()
	}
	if *format != "table" && *format != "json" {
		return NewUsageError(fmt.Sprintf("unsupported format %q", *format))
	}
	if _, err := ids.ParseStrict(positionals[0]); err != nil {
		return wrapUsageError(domain.NewError(domain.CodeInvalidArgument, "attempt release command is invalid", false))
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.MaintenanceService == nil {
		return fmt.Errorf("maintenance service is not configured")
	}
	result, err := c.services.MaintenanceService.ForceReleaseAttempt(ctx, positionals[0])
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), maintenanceReleaseAttemptResponseFromDomain(result))
	}
	return c.writeMaintenanceReleaseAttemptTable(result)
}

func (c *CLI) runMaintenanceRebuildSearchIndex(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("maintenance rebuild-search-index", flag.ContinueOnError)
	format := fs.String("format", "table", "output format")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 0 {
		return c.usageError()
	}
	if *format != "table" && *format != "json" {
		return NewUsageError(fmt.Sprintf("unsupported format %q", *format))
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.MaintenanceService == nil {
		return fmt.Errorf("maintenance service is not configured")
	}
	if err := c.services.MaintenanceService.RebuildSearchIndex(ctx); err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), MaintenanceRebuildResponse{Rebuilt: true})
	}
	_, err = fmt.Fprintln(c.stdoutWriter(), "search index rebuilt")
	return err
}

func (c *CLI) writeMaintenanceReleaseAttemptTable(result application.ForceReleaseAttemptResult) error {
	var builder strings.Builder
	builder.WriteString("attempt_id\tstatus\tinterruption_reason\tfinished_at\tlatest_event_id\n")
	interruptionReason := ""
	if result.Attempt.InterruptionReasonCode != nil {
		interruptionReason = string(*result.Attempt.InterruptionReasonCode)
	}
	finishedAt := ""
	if result.Attempt.FinishedAt != nil {
		finishedAt = result.Attempt.FinishedAt.Format(time.RFC3339Nano)
	}
	builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%d\n", result.Attempt.ID, result.Attempt.Status, interruptionReason, finishedAt, result.LatestEventID))
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

type MaintenanceReleaseAttemptResponse struct {
	Attempt       domain.WorkAttempt `json:"attempt"`
	LatestEventID int64              `json:"latest_event_id"`
}

func maintenanceReleaseAttemptResponseFromDomain(result application.ForceReleaseAttemptResult) MaintenanceReleaseAttemptResponse {
	return MaintenanceReleaseAttemptResponse{Attempt: result.Attempt, LatestEventID: result.LatestEventID}
}

type MaintenanceRebuildResponse struct {
	Rebuilt bool `json:"rebuilt"`
}
