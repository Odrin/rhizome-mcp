package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/inventory"
)

func (c *CLI) runProject(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return c.usageError()
	}
	switch args[0] {
	case "info":
		return c.runProjectInfo(ctx, args[1:])
	case "export":
		return c.runProjectExport(ctx, args[1:])
	case "import":
		return c.runProjectImport(ctx, args[1:])
	default:
		return c.usageError()
	}
}

func (c *CLI) runProjects(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return c.usageError()
	}
	switch args[0] {
	case "list":
		return c.runProjectsList(ctx, args[1:])
	case "migrate":
		return c.runProjectsMigrate(ctx, args[1:])
	default:
		return c.usageError()
	}
}

func (c *CLI) runProjectsMigrate(ctx context.Context, args []string) error {
	if c.projectsMigrateHandler == nil {
		return fmt.Errorf("projects migrate handler is not configured")
	}
	fs := flag.NewFlagSet("projects migrate", flag.ContinueOnError)
	projectID := fs.String("project-id", "", "canonical project ID to migrate")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 0 || *projectID == "" {
		return c.usageError()
	}
	return c.projectsMigrateHandler(ctx, *projectID)
}

func (c *CLI) runProjectsList(ctx context.Context, args []string) error {
	if c.projectsListHandler == nil {
		return fmt.Errorf("projects list handler is not configured")
	}
	fs := flag.NewFlagSet("projects list", flag.ContinueOnError)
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
	result, err := c.projectsListHandler(ctx, "")
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), result)
	}
	return c.writeProjectsListTable(result)
}

func (c *CLI) runProjectInfo(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("project info", flag.ContinueOnError)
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
	if c.services.ProjectService == nil {
		return fmt.Errorf("project service is not configured")
	}
	project, err := c.services.ProjectService.GetProject(ctx)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), ProjectInfoResponse{Project: projectInfoFromDomain(project, c.appVersion)})
	}
	return c.writeProjectInfoTable(project, c.appVersion)
}

func (c *CLI) runProjectExport(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("project export", flag.ContinueOnError)
	output := fs.String("output", "", "export output path or '-' for stdout")
	overwrite := fs.Bool("overwrite", false, "replace an existing output file")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 0 {
		return c.usageError()
	}
	if *output == "" {
		return NewUsageError("output is required")
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.ProjectService == nil {
		return fmt.Errorf("project service is not configured")
	}
	data, err := c.services.ProjectService.ExportLogicalProject(ctx)
	if err != nil {
		return err
	}
	// Keep CLI exports importable even when the JSON fills the entire budget.
	if len(data) < domain.MaxLogicalProjectImportBytes {
		data = append(data, '\n')
	}
	if *output == "-" {
		if c.stdout != nil {
			_, err = c.stdout.Write(data)
			return err
		}
		return nil
	}
	return c.writeProjectExportFile(*output, data, *overwrite)
}

func (c *CLI) runProjectImport(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("project import", flag.ContinueOnError)
	inputPath := fs.String("input", "", "input path or '-' for stdin")
	dryRun := fs.Bool("dry-run", false, "validate without applying imports")
	apply := fs.Bool("apply", false, "apply a validated import into an empty destination")
	// Defaults to json, not table: this command was JSON-only before it gained
	// a --format flag, so defaulting to table would silently change what
	// existing scripts read from stdout.
	format := fs.String("format", "json", "output format: table|json")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 0 {
		return c.usageError()
	}
	if *inputPath == "" {
		return NewUsageError("input is required")
	}
	if *dryRun && *apply {
		return NewUsageError("--dry-run and --apply are mutually exclusive")
	}
	if !*dryRun && !*apply {
		return NewUsageError("--dry-run or --apply is required")
	}
	if *format != "table" && *format != "json" {
		return NewUsageError(fmt.Sprintf("unsupported format %q", *format))
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.ProjectService == nil {
		return fmt.Errorf("project service is not configured")
	}
	data, err := readProjectImportInput(*inputPath, os.Stdin)
	if err != nil {
		return err
	}
	if *apply {
		result, err := c.services.ProjectService.ApplyLogicalProjectImport(ctx, data)
		if err != nil {
			return err
		}
		if *format == "table" {
			return c.writeProjectImportResultTable(result)
		}
		return writeJSON(c.stdoutWriter(), result)
	}
	result, err := c.services.ProjectService.ValidateLogicalProjectImport(ctx, data)
	if err != nil {
		return err
	}
	if *format == "table" {
		return c.writeProjectImportDryRunTable(result)
	}
	return writeJSON(c.stdoutWriter(), result)
}
func (c *CLI) writeProjectImportDryRunTable(result domain.LogicalProjectImportDryRun) error {
	var builder strings.Builder
	builder.WriteString("entity_type\tcount\n")
	builder.WriteString(fmt.Sprintf("project\t%d\n", result.Counts.Project))
	builder.WriteString(fmt.Sprintf("issues\t%d\n", result.Counts.Issues))
	builder.WriteString(fmt.Sprintf("labels\t%d\n", result.Counts.Labels))
	builder.WriteString(fmt.Sprintf("issue_labels\t%d\n", result.Counts.IssueLabels))
	builder.WriteString(fmt.Sprintf("relations\t%d\n", result.Counts.Relations))
	builder.WriteString(fmt.Sprintf("comments\t%d\n", result.Counts.Comments))
	builder.WriteString(fmt.Sprintf("decisions\t%d\n", result.Counts.Decisions))
	builder.WriteString(fmt.Sprintf("attempts\t%d\n", result.Counts.Attempts))
	builder.WriteString(fmt.Sprintf("attempt_notes\t%d\n", result.Counts.AttemptNotes))
	builder.WriteString(fmt.Sprintf("artifacts\t%d\n", result.Counts.Artifacts))
	builder.WriteString(fmt.Sprintf("events\t%d\n", result.Counts.Events))
	if result.Counts.ReviewTargets > 0 || result.Counts.ReviewRequests > 0 || result.Counts.ReviewOutcomes > 0 || result.Counts.ReviewEvents > 0 {
		builder.WriteString(fmt.Sprintf("review_targets\t%d\n", result.Counts.ReviewTargets))
		builder.WriteString(fmt.Sprintf("review_requests\t%d\n", result.Counts.ReviewRequests))
		builder.WriteString(fmt.Sprintf("review_outcomes\t%d\n", result.Counts.ReviewOutcomes))
		builder.WriteString(fmt.Sprintf("review_events\t%d\n", result.Counts.ReviewEvents))
	}
	if result.Counts.Reservations > 0 {
		builder.WriteString(fmt.Sprintf("reservations\t%d\n", result.Counts.Reservations))
	}
	builder.WriteString(fmt.Sprintf("writes\t%d\n", result.Writes.Count))
	if len(result.Conflicts) > 0 {
		builder.WriteString("\nconflicts:\n")
		builder.WriteString("code\tmessage\tfield\n")
		for _, conflict := range result.Conflicts {
			builder.WriteString(fmt.Sprintf("%s\t%s\t%s\n", conflict.Code, conflict.Message, conflict.Field))
		}
	}
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

func (c *CLI) writeProjectImportResultTable(result domain.LogicalProjectImportApplyResult) error {
	var builder strings.Builder
	builder.WriteString("entity_type\tcount\n")
	builder.WriteString(fmt.Sprintf("project\t%d\n", result.Counts.Project))
	builder.WriteString(fmt.Sprintf("issues\t%d\n", result.Counts.Issues))
	builder.WriteString(fmt.Sprintf("labels\t%d\n", result.Counts.Labels))
	builder.WriteString(fmt.Sprintf("issue_labels\t%d\n", result.Counts.IssueLabels))
	builder.WriteString(fmt.Sprintf("relations\t%d\n", result.Counts.Relations))
	builder.WriteString(fmt.Sprintf("comments\t%d\n", result.Counts.Comments))
	builder.WriteString(fmt.Sprintf("decisions\t%d\n", result.Counts.Decisions))
	builder.WriteString(fmt.Sprintf("attempts\t%d\n", result.Counts.Attempts))
	builder.WriteString(fmt.Sprintf("attempt_notes\t%d\n", result.Counts.AttemptNotes))
	builder.WriteString(fmt.Sprintf("artifacts\t%d\n", result.Counts.Artifacts))
	builder.WriteString(fmt.Sprintf("events\t%d\n", result.Counts.Events))
	if result.Counts.ReviewTargets > 0 || result.Counts.ReviewRequests > 0 || result.Counts.ReviewOutcomes > 0 || result.Counts.ReviewEvents > 0 {
		builder.WriteString(fmt.Sprintf("review_targets\t%d\n", result.Counts.ReviewTargets))
		builder.WriteString(fmt.Sprintf("review_requests\t%d\n", result.Counts.ReviewRequests))
		builder.WriteString(fmt.Sprintf("review_outcomes\t%d\n", result.Counts.ReviewOutcomes))
		builder.WriteString(fmt.Sprintf("review_events\t%d\n", result.Counts.ReviewEvents))
	}
	if result.Counts.Reservations > 0 {
		builder.WriteString(fmt.Sprintf("reservations\t%d\n", result.Counts.Reservations))
	}
	builder.WriteString(fmt.Sprintf("latest_event_id\t%d\n", result.LatestEventID))
	if len(result.Conflicts) > 0 {
		builder.WriteString("\nconflicts:\n")
		builder.WriteString("code\tmessage\tfield\n")
		for _, conflict := range result.Conflicts {
			builder.WriteString(fmt.Sprintf("%s\t%s\t%s\n", conflict.Code, conflict.Message, conflict.Field))
		}
	}
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

func readProjectImportInput(path string, stdin io.Reader) ([]byte, error) {
	var reader io.Reader
	var file *os.File
	if path == "-" {
		if stdin == nil {
			return nil, fmt.Errorf("stdin is not available")
		}
		reader = stdin
	} else {
		var err error
		file, err = os.Open(path)
		if err != nil {
			return nil, err
		}
		reader = file
	}
	data, err := io.ReadAll(io.LimitReader(reader, domain.MaxLogicalProjectImportBytes+1))
	if file != nil {
		err = errors.Join(err, file.Close())
	}
	if err != nil {
		return nil, err
	}
	if err := domain.ValidateLogicalProjectSize("$.document", len(data)); err != nil {
		return nil, err
	}
	return data, nil
}

func (c *CLI) writeProjectExportFile(path string, data []byte, overwrite bool) error {
	if _, err := os.Stat(path); err == nil {
		if !overwrite {
			return fmt.Errorf("refusing to overwrite existing path %q", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	temp, err := os.CreateTemp(dir, ".rhizome-export-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() {
		_ = os.Remove(tempPath)
	}()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	return nil
}

func (c *CLI) writeProjectsListTable(result inventory.Result) error {
	var builder strings.Builder
	builder.WriteString("project_id\tid\tname\torigin\tissue_count\tschema_version\tsize\tstatus\tdiagnostics\n")
	for _, item := range result.Items {
		id := ""
		if item.ID != nil {
			id = *item.ID
		}
		name := ""
		if item.Name != nil {
			name = *item.Name
		}
		origin := ""
		if item.Origin != nil {
			origin = *item.Origin
		}
		issueCount := ""
		if item.IssueCount != nil {
			issueCount = strconv.FormatInt(*item.IssueCount, 10)
		}
		schemaVersion := ""
		if item.SchemaVersion != nil {
			schemaVersion = strconv.Itoa(*item.SchemaVersion)
		}
		size := ""
		if item.Size != nil {
			size = strconv.FormatInt(*item.Size, 10)
		}
		status := item.Status
		if status == "" {
			status = "unknown"
		}
		diagnostics := make([]string, 0, len(item.Diagnostics))
		for _, diagnostic := range item.Diagnostics {
			piece := diagnostic.Code
			if diagnostic.Field != "" {
				piece = piece + "@" + diagnostic.Field
			}
			if diagnostic.Message != "" {
				piece = piece + ": " + diagnostic.Message
			}
			if piece != "" {
				diagnostics = append(diagnostics, escapeTableValue(piece))
			}
		}
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			item.ProjectID,
			id,
			escapeTableValue(name),
			escapeTableValue(origin),
			issueCount,
			schemaVersion,
			size,
			status,
			strings.Join(diagnostics, "; "),
		))
	}
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

func (c *CLI) writeProjectInfoTable(project domain.Project, appVersion string) error {
	lines := []string{
		fmt.Sprintf("id\t%s", project.ID),
		fmt.Sprintf("name\t%s", formatOptionalString(project.Name)),
		fmt.Sprintf("next_issue_number\t%d", project.NextIssueNumber),
		fmt.Sprintf("schema_version\t%d", project.SchemaVersion),
	}
	if appVersion != "" {
		lines = append(lines, fmt.Sprintf("app_version\t%s", appVersion))
	}
	lines = append(lines, fmt.Sprintf("latest_event_id\t%d", project.LatestEventID))
	_, err := fmt.Fprintln(c.stdoutWriter(), strings.Join(lines, "\n"))
	return err
}

func (c *CLI) writeDoctorTable(report DoctorReport) error {
	var builder strings.Builder
	checkWidth := len("overall_health")
	for _, check := range report.Checks {
		if len(check.Check) > checkWidth {
			checkWidth = len(check.Check)
		}
	}
	statusWidth := len("healthy")
	builder.WriteString(fmt.Sprintf("%-*s  %-*s\n", checkWidth, "mode", statusWidth, strconv.FormatBool(report.Full)))
	if report.AppVersion != "" {
		builder.WriteString(fmt.Sprintf("%-*s  %s\n", checkWidth, "app_version", report.AppVersion))
	}
	builder.WriteString(fmt.Sprintf("%-*s  %s\n", checkWidth, "overall_health", colorizeDoctorStatus(padStatus(report.Healthy()), report.Healthy())))
	builder.WriteString(fmt.Sprintf("%-*s  %-*s  %s\n", checkWidth, "check", statusWidth, "healthy", "message"))
	for _, check := range report.Checks {
		builder.WriteString(fmt.Sprintf("%-*s  %s  %s\n", checkWidth, check.Check, colorizeDoctorStatus(padStatus(check.Healthy), check.Healthy), check.Message))
	}
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

func padStatus(healthy bool) string {
	return fmt.Sprintf("%-*s", len("healthy"), strconv.FormatBool(healthy))
}

func colorizeDoctorStatus(value string, healthy bool) string {
	if healthy {
		return ansiGreen + value + ansiReset
	}
	return ansiRed + value + ansiReset
}

func (c *CLI) writeBackupTable(report BackupReport) error {
	lines := []string{
		fmt.Sprintf("output\t%s", report.OutputPath),
		fmt.Sprintf("schema_version\t%d", report.SchemaVersion),
		"validated\ttrue",
	}
	_, err := fmt.Fprintln(c.stdoutWriter(), strings.Join(lines, "\n"))
	return err
}

type BackupResponse struct {
	Output        string `json:"output"`
	SchemaVersion int    `json:"schema_version"`
	Validated     bool   `json:"validated"`
}

// InitResponse is the JSON payload emitted by the init command.
type InitResponse struct {
	Root         string   `json:"root"`
	ProjectID    string   `json:"project_id"`
	DatabasePath string   `json:"database_path"`
	NextActions  []string `json:"next_actions,omitempty"`
}

// ProjectInfoResponse is the JSON payload emitted by project info.
type ProjectInfoResponse struct {
	Project ProjectInfo `json:"project"`
}

// ProjectInfo is a stable CLI projection of project metadata.
type ProjectInfo struct {
	ID              string    `json:"id"`
	Name            *string   `json:"name,omitempty"`
	Instructions    *string   `json:"instructions,omitempty"`
	NextIssueNumber int64     `json:"next_issue_number"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	SchemaVersion   int       `json:"schema_version"`
	AppVersion      string    `json:"app_version,omitempty"`
	LatestEventID   int64     `json:"latest_event_id"`
}

func projectInfoFromDomain(project domain.Project, appVersion string) ProjectInfo {
	return ProjectInfo{
		ID:              project.ID,
		Name:            copyOptionalString(project.Name),
		Instructions:    copyOptionalString(project.Instructions),
		NextIssueNumber: project.NextIssueNumber,
		CreatedAt:       project.CreatedAt,
		UpdatedAt:       project.UpdatedAt,
		SchemaVersion:   project.SchemaVersion,
		AppVersion:      appVersion,
		LatestEventID:   project.LatestEventID,
	}
}
