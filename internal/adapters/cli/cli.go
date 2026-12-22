package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/inventory"
	projectruntime "rhizome-mcp/internal/runtime"
)

const (
	ansiGreen = "\x1b[32m"
	ansiRed   = "\x1b[31m"
	ansiReset = "\x1b[0m"
)

// ProjectService exposes current project metadata reads and exports for CLI commands.
type ProjectService interface {
	GetProject(context.Context) (domain.Project, error)
	ExportLogicalProject(context.Context) ([]byte, error)
	ValidateLogicalProjectImport(context.Context, []byte) (domain.LogicalProjectImportDryRun, error)
	ApplyLogicalProjectImport(context.Context, []byte) (domain.LogicalProjectImportApplyResult, error)
}

// IssueService exposes issue list/show reads for CLI commands.
type IssueService interface {
	ListIssues(context.Context, domain.ListIssuesInput) (domain.IssueList, error)
	GetIssue(context.Context, string) (domain.Issue, error)
	GetIssueProjection(context.Context, string) (domain.IssueProjection, error)
}

// SearchService exposes full-text search reads for CLI commands.
type SearchService interface {
	Search(context.Context, domain.SearchInput) (domain.SearchPage, error)
}

// GraphService exposes graph traversal reads for CLI commands.
type GraphService interface {
	GetIssueGraph(context.Context, domain.GetIssueGraphInput) (domain.GraphResult, error)
}

// MaintenanceService exposes maintenance-only operations for CLI commands.
type MaintenanceService interface {
	ForceReleaseAttempt(context.Context, string) (application.ForceReleaseAttemptResult, error)
	RebuildSearchIndex(context.Context) error
}

// BoardService exposes the bounded, read-only project status board for CLI
// commands.
type BoardService interface {
	GetBoard(context.Context) (domain.BoardResult, error)
}

// Services packages the application-layer services used by the CLI adapter.
type Services struct {
	ProjectService     ProjectService
	IssueService       IssueService
	SearchService      SearchService
	GraphService       GraphService
	MaintenanceService MaintenanceService
	BoardService       BoardService
}

// InitHandler runs CLI init logic after the adapter parses the command.
type InitHandler func(context.Context, string) error

// ServeOptions carries the parsed command-line options for `serve`.
// Blank fields keep the caller's configured default; runServe guarantees
// at most one of ToolProfile and Toolsets is non-blank.
type ServeOptions struct {
	HTTPAddress string
	ToolProfile string
	Toolsets    string
	ContentMode string
}

// ServeHandler runs CLI serve logic after the adapter parses the command.
type ServeHandler func(context.Context, ServeOptions) error

// BoardServeHandler runs CLI board serve logic after the adapter parses the command.
type BoardServeHandler func(context.Context, string, io.Writer) error

// ProjectsListHandler lists project inventory entries without opening a project.
type ProjectsListHandler func(context.Context, string) (inventory.Result, error)

// ProjectsMigrateHandler migrates an already stored project database selected by canonical ID.
type ProjectsMigrateHandler func(context.Context, string) error

// BackupReport summarizes a validated backup database artifact for CLI output.
type BackupReport struct {
	OutputPath    string
	SchemaVersion int
}

// BackupHandler runs a project backup after the adapter parses the command.
type BackupHandler func(context.Context, string) (BackupReport, error)

type IssueTimestampNormalizationReport struct {
	BackupPath      string `json:"backup_path"`
	NormalizedCount int    `json:"normalized_count"`
}

type IssueTimestampNormalizationHandler func(context.Context, string) (IssueTimestampNormalizationReport, error)

// DoctorReport summarizes a runtime doctor report for CLI output.
type DoctorReport struct {
	Full       bool          `json:"full"`
	AppVersion string        `json:"app_version,omitempty"`
	Checks     []DoctorCheck `json:"checks"`
}

// DoctorCheck is one doctor verification result.
type DoctorCheck struct {
	Check   string `json:"check"`
	Healthy bool   `json:"healthy"`
	Message string `json:"message"`
}

// MarshalJSON writes doctor report JSON with a computed healthy field.
func (report DoctorReport) MarshalJSON() ([]byte, error) {
	type alias struct {
		Full       bool          `json:"full"`
		Healthy    bool          `json:"healthy"`
		AppVersion string        `json:"app_version,omitempty"`
		Checks     []DoctorCheck `json:"checks"`
	}
	return json.Marshal(alias{Full: report.Full, Healthy: report.Healthy(), AppVersion: report.AppVersion, Checks: report.Checks})
}

// Healthy reports whether every named check passed.
func (report DoctorReport) Healthy() bool {
	for _, check := range report.Checks {
		if !check.Healthy {
			return false
		}
	}
	return true
}

// DoctorHandler runs a project doctor check after the adapter parses the command.
type DoctorHandler func(context.Context, bool) (DoctorReport, error)

// ConnectOptions carries the parsed command-line options for `connect`.
// runConnect guarantees Target is a supported client target, at most one of
// Global and ProjectRoot is set, and at most one of ToolProfile and Toolsets
// is non-blank.
type ConnectOptions struct {
	Target      string
	PrintOnly   bool
	BareCommand bool
	Global      bool
	ProjectRoot string
	ToolProfile string
	Toolsets    string
}

// ConnectHandler sets up MCP client configuration after the adapter parses
// the command.
type ConnectHandler func(context.Context, ConnectOptions) error

// CLI adapts CLI command parsing and output rendering over application services.
type CLI struct {
	services                           Services
	projectLoader                      func(context.Context) (Services, error)
	stdout                             io.Writer
	stderr                             io.Writer
	initHandler                        InitHandler
	serveHandler                       ServeHandler
	boardServeHandler                  BoardServeHandler
	backupHandler                      BackupHandler
	issueTimestampNormalizationHandler IssueTimestampNormalizationHandler
	doctorHandler                      DoctorHandler
	connectHandler                     ConnectHandler
	projectsListHandler                ProjectsListHandler
	projectsMigrateHandler             ProjectsMigrateHandler
	appVersion                         string
}

// New constructs a CLI adapter around application services and output writers.
func New(services Services, stdout, stderr io.Writer, initHandler InitHandler, serveHandler ServeHandler) *CLI {
	return &CLI{services: services, stdout: stdout, stderr: stderr, initHandler: initHandler, serveHandler: serveHandler}
}

// SetProjectLoader delays opening project services until command arguments are valid.
func (c *CLI) SetProjectLoader(loader func(context.Context) (Services, error)) {
	c.projectLoader = loader
}

func (c *CLI) loadProject(ctx context.Context) error {
	if c.projectLoader == nil {
		return nil
	}
	services, err := c.projectLoader(ctx)
	if err != nil {
		return err
	}
	c.services = services
	c.projectLoader = nil
	return nil
}

// SetBoardServeHandler installs a handler for the board serve command.
func (c *CLI) SetBoardServeHandler(handler BoardServeHandler) {
	c.boardServeHandler = handler
}

// SetBackupHandler installs a handler for the backup command.
func (c *CLI) SetBackupHandler(handler BackupHandler) {
	c.backupHandler = handler
}

func (c *CLI) SetIssueTimestampNormalizationHandler(handler IssueTimestampNormalizationHandler) {
	c.issueTimestampNormalizationHandler = handler
}

// SetDoctorHandler installs a handler for the doctor command.
func (c *CLI) SetDoctorHandler(handler DoctorHandler) {
	c.doctorHandler = handler
}

// SetConnectHandler installs a handler for the connect command.
func (c *CLI) SetConnectHandler(handler ConnectHandler) {
	c.connectHandler = handler
}

// SetProjectsListHandler installs a handler for the projects list command.
func (c *CLI) SetProjectsListHandler(handler ProjectsListHandler) {
	c.projectsListHandler = handler
}

// SetProjectsMigrateHandler installs a handler for the projects migrate command.
func (c *CLI) SetProjectsMigrateHandler(handler ProjectsMigrateHandler) {
	c.projectsMigrateHandler = handler
}

// SetAppVersion sets the application version string for display in CLI outputs.
func (c *CLI) SetAppVersion(version string) {
	c.appVersion = version
}

// Run parses the supplied arguments and dispatches the matching subcommand.
func (c *CLI) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return c.usageError()
	}

	found, ok := lookupCommand(args[0])
	if !ok {
		return c.usageError()
	}
	err := found.run(c, ctx, args[1:])
	var domainErr *domain.Error
	if errors.As(err, &domainErr) && domainErr.Code == domain.CodeStorageCorrupt {
		var messages []string
		for _, detail := range domainErr.Details {
			if detail.Code == "INVALID_TIMESTAMP" && detail.Message != "" {
				messages = append(messages, detail.Message)
			}
		}
		if len(messages) > 0 {
			return fmt.Errorf("%w: %s", err, strings.Join(messages, "; "))
		}
	}
	return err
}

func (c *CLI) runInit(ctx context.Context, args []string) error {
	if c.initHandler == nil {
		return fmt.Errorf("init handler is not configured")
	}
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	dataRoot := fs.String("data-root", "", "external project data root")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 0 {
		return c.usageError()
	}
	return c.initHandler(ctx, *dataRoot)
}

func (c *CLI) runServe(ctx context.Context, args []string) error {
	if c.serveHandler == nil {
		return fmt.Errorf("serve handler is not configured")
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	httpAddress := fs.String("http-address", "", "serve over loopback HTTP instead of stdio")
	profile := fs.String("profile", "", "tool exposure profile: full, agent, read-only, or migration (default full)")
	toolsets := fs.String("toolsets", "", "comma-separated tool capability groups to advertise instead of a profile (core is always included): issues, planning, review, knowledge, lifecycle, governance, migration, sync")
	contentMode := fs.String("content-mode", "", "tool result content mode: auto, structured, or text (default auto)")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 0 {
		return c.usageError()
	}
	if *profile != "" && *toolsets != "" {
		return NewUsageError("--profile and --toolsets are mutually exclusive; pass at most one")
	}
	if _, err := domain.ParseToolProfile(*profile); err != nil {
		return wrapUsageError(err)
	}
	if _, err := domain.ParseToolsets(*toolsets); err != nil {
		return wrapUsageError(err)
	}
	if _, err := domain.ParseContentMode(*contentMode); err != nil {
		return wrapUsageError(err)
	}
	if *httpAddress != "" {
		if _, err := projectruntime.ValidateLoopbackAddress(*httpAddress); err != nil {
			return NewUsageError(err.Error())
		}
	}
	return c.serveHandler(ctx, ServeOptions{
		HTTPAddress: *httpAddress,
		ToolProfile: *profile,
		Toolsets:    *toolsets,
		ContentMode: *contentMode,
	})
}

func (c *CLI) runBackup(ctx context.Context, args []string) error {
	if c.backupHandler == nil {
		return fmt.Errorf("backup handler is not configured")
	}
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	output := fs.String("output", "", "backup output path")
	format := fs.String("format", "table", "output format")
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
	if *format != "table" && *format != "json" {
		return NewUsageError(fmt.Sprintf("unsupported format %q", *format))
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	report, err := c.backupHandler(ctx, *output)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), BackupResponse{Output: report.OutputPath, SchemaVersion: report.SchemaVersion, Validated: true})
	}
	return c.writeBackupTable(report)
}

func (c *CLI) runDoctor(ctx context.Context, args []string) error {
	if c.doctorHandler == nil {
		return fmt.Errorf("doctor handler is not configured")
	}
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	full := fs.Bool("full", false, "run the full integrity check")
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
	report, err := c.doctorHandler(ctx, *full)
	// An unhealthy verdict is reported even when the handler also errored:
	// the report is the more actionable answer, and TestRunDoctor pins that
	// ordering. The handler error is only surfaced when there is no unhealthy
	// verdict to report, which is what used to be dropped silently.
	if !report.Healthy() {
		if *format == "json" {
			if writeErr := writeJSON(c.stdoutWriter(), report); writeErr != nil {
				return writeErr
			}
		} else if writeErr := c.writeDoctorTable(report); writeErr != nil {
			return writeErr
		}
		return NewDoctorUnhealthyError(failedCheckCount(report))
	}
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), report)
	}
	return c.writeDoctorTable(report)
}

func (c *CLI) runConnect(ctx context.Context, args []string) error {
	if c.connectHandler == nil {
		return fmt.Errorf("connect handler is not configured")
	}
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	printFlag := fs.Bool("print", false, "print configuration instead of writing")
	commandFlag := fs.Bool("command", false, "emit a bare \"rhizome-mcp\" command instead of this binary's absolute path, for a config shareable across machines that have it on PATH")
	globalFlag := fs.Bool("global", false, "write or print a projectless global client configuration instead of pinning --project-root")
	projectRootFlag := fs.String("project-root", "", "explicit project root directory to pin instead of discovering from the current directory")
	profileFlag := fs.String("profile", "", "tool exposure profile to bake into generated args: full, agent, read-only, or migration")
	toolsetsFlag := fs.String("toolsets", "", "comma-separated tool capability groups to bake into generated args (mutually exclusive with --profile)")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 1 {
		return c.usageError()
	}

	target := positionals[0]
	validTargets := []string{"claude", "codex", "vscode", "cursor", "windsurf", "zed", "gemini", "json"}
	isValid := false
	for _, valid := range validTargets {
		if target == valid {
			isValid = true
			break
		}
	}
	if !isValid {
		return NewUsageError(fmt.Sprintf("unsupported target %q (valid targets: %s)", target, strings.Join(validTargets, ", ")))
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	if *globalFlag && (*projectRootFlag != "" || visited["project-root"]) {
		return NewUsageError("--global and --project-root are mutually exclusive; pass at most one")
	}
	if visited["project-root"] && strings.TrimSpace(*projectRootFlag) == "" {
		return NewUsageError("--project-root requires a non-empty path")
	}
	if target == "vscode" && *globalFlag && !*printFlag {
		return NewUsageError("VS Code MCP configuration is workspace-scoped (.vscode/mcp.json); pass --print for a global snippet")
	}
	if *profileFlag != "" && *toolsetsFlag != "" {
		return NewUsageError("--profile and --toolsets are mutually exclusive; pass at most one")
	}
	if _, err := domain.ParseToolProfile(*profileFlag); err != nil {
		return wrapUsageError(err)
	}
	if _, err := domain.ParseToolsets(*toolsetsFlag); err != nil {
		return wrapUsageError(err)
	}

	return c.connectHandler(ctx, ConnectOptions{
		Target:      target,
		PrintOnly:   *printFlag,
		BareCommand: *commandFlag,
		Global:      *globalFlag,
		ProjectRoot: *projectRootFlag,
		ToolProfile: strings.TrimSpace(*profileFlag),
		Toolsets:    strings.TrimSpace(*toolsetsFlag),
	})
}

func (c *CLI) parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	flagArgs, positionals := splitFlagArgs(fs, args)
	fs.SetOutput(c.stderrWriter())
	fs.Usage = func() {
		fmt.Fprint(c.stderrWriter(), c.usage())
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err != flag.ErrHelp {
			fmt.Fprintln(c.stderrWriter())
			fs.Usage()
			return nil, NewUsageError(err.Error())
		}
		return nil, err
	}
	return positionals, nil
}

func splitFlagArgs(fs *flag.FlagSet, args []string) ([]string, []string) {
	flagArgs := make([]string, 0, len(args))
	positionals := make([]string, 0)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positionals = append(positionals, arg)
			continue
		}
		flagArgs = append(flagArgs, arg)
		if strings.Contains(arg, "=") {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if name == "" {
			continue
		}
		if flagExpectsValue(fs, name) && i+1 < len(args) {
			flagArgs = append(flagArgs, args[i+1])
			i++
		}
	}
	return flagArgs, positionals
}

func flagExpectsValue(fs *flag.FlagSet, name string) bool {
	flag := fs.Lookup(name)
	if flag == nil {
		return true
	}
	if boolFlag, ok := flag.Value.(interface{ IsBoolFlag() bool }); ok && boolFlag.IsBoolFlag() {
		return false
	}
	return true
}

func (c *CLI) stderrWriter() io.Writer {
	if c.stderr == nil {
		return io.Discard
	}
	return c.stderr
}

func (c *CLI) stdoutWriter() io.Writer {
	if c.stdout == nil {
		return io.Discard
	}
	return c.stdout
}

func (c *CLI) usage() string {
	var builder strings.Builder
	builder.WriteString("Usage:\n")
	for _, candidate := range commands() {
		for _, line := range candidate.usageLines {
			builder.WriteString("  rhizome-mcp [--data-root PATH] ")
			builder.WriteString(line)
			builder.WriteString("\n")
		}
	}
	return builder.String()
}

func failedCheckCount(report DoctorReport) int {
	failed := 0
	for _, check := range report.Checks {
		if !check.Healthy {
			failed++
		}
	}
	return failed
}

func (c *CLI) usageError() error {
	fmt.Fprint(c.stderrWriter(), c.usage())
	return NewUsageError("usage error")
}

func writeJSON(w io.Writer, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}

func toDomainTypes(values []string) []domain.Type {
	result := make([]domain.Type, len(values))
	for i, value := range values {
		result[i] = domain.Type(value)
	}
	return result
}

func toDomainStatuses(values []string) []domain.Status {
	result := make([]domain.Status, len(values))
	for i, value := range values {
		result[i] = domain.Status(value)
	}
	return result
}

func toDomainEffectiveStatuses(values []string) []domain.EffectiveStatus {
	result := make([]domain.EffectiveStatus, len(values))
	for i, value := range values {
		result[i] = domain.EffectiveStatus(value)
	}
	return result
}

func toDomainPriorities(values []string) []domain.Priority {
	result := make([]domain.Priority, len(values))
	for i, value := range values {
		result[i] = domain.Priority(value)
	}
	return result
}

func toDomainSearchEntityTypes(values []string) []domain.SearchEntityType {
	result := make([]domain.SearchEntityType, len(values))
	for i, value := range values {
		result[i] = domain.SearchEntityType(value)
	}
	return result
}

func toDomainRelationTypes(values []string) []domain.RelationType {
	result := make([]domain.RelationType, len(values))
	for i, value := range values {
		result[i] = domain.RelationType(value)
	}
	return result
}

func copyOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func copyOptionalTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := value.UTC()
	return &copy
}

func formatOptionalString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func escapeTableValue(value string) string {
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "\t", " ")
	return value
}

func (v *stringSliceValue) String() string {
	return strings.Join(v.items, ",")
}

func (v *stringSliceValue) Set(value string) error {
	v.items = append(v.items, value)
	return nil
}

func (v *stringSliceValue) values() []string {
	return append([]string(nil), v.items...)
}

func (v *optionalStringValue) String() string {
	if v.item == nil {
		return ""
	}
	return *v.item
}

func (v *optionalStringValue) Set(value string) error {
	if v.item != nil {
		return errors.New("may only be specified once")
	}
	v.item = &value
	return nil
}

func (v *optionalStringValue) value() *string {
	return copyOptionalString(v.item)
}

func (v *optionalIntValue) String() string {
	if v.value == nil {
		return ""
	}
	return strconv.Itoa(*v.value)
}

func (v *optionalIntValue) Set(value string) error {
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return err
	}
	v.value = &parsed
	v.set = true
	return nil
}

func (v *optionalBoolValue) String() string {
	if v.value == nil {
		return ""
	}
	return strconv.FormatBool(*v.value)
}

func (v *optionalBoolValue) Set(value string) error {
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return err
	}
	v.value = &parsed
	v.set = true
	return nil
}

func (v *optionalBoolValue) IsBoolFlag() bool {
	return true
}
