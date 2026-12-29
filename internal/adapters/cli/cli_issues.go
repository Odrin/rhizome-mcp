package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/querycursor"
	projectruntime "rhizome-mcp/internal/runtime"
)

func (c *CLI) runIssue(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return c.usageError()
	}
	switch args[0] {
	case "list":
		return c.runIssueList(ctx, args[1:])
	case "show":
		return c.runIssueShow(ctx, args[1:])
	default:
		return c.usageError()
	}
}

func (c *CLI) runIssueList(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("issue list", flag.ContinueOnError)
	format := fs.String("format", "table", "output format")
	limit := fs.Int("limit", 0, "maximum items to return")
	cursor := fs.String("cursor", "", "pagination cursor")
	sortOrder := fs.String("sort", "", "sort order: priority, created_desc, updated_desc, or sequence_desc")
	types := newStringSliceValue()
	statuses := newStringSliceValue()
	effectiveStatuses := newStringSliceValue()
	priorities := newStringSliceValue()
	fs.Var(types, "type", "repeatable issue type")
	fs.Var(statuses, "status", "repeatable issue status")
	fs.Var(effectiveStatuses, "effective-status", "repeatable effective status")
	fs.Var(priorities, "priority", "repeatable issue priority")
	includeArchived := fs.Bool("include-archived", false, "include archived issues")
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

	input := domain.ListIssuesInput{
		Types:             toDomainTypes(types.values()),
		Statuses:          toDomainStatuses(statuses.values()),
		EffectiveStatuses: toDomainEffectiveStatuses(effectiveStatuses.values()),
		Priorities:        toDomainPriorities(priorities.values()),
		IncludeArchived:   *includeArchived,
		Limit:             *limit,
		Cursor:            *cursor,
		Sort:              domain.IssueSortOrder(strings.TrimSpace(*sortOrder)),
	}
	normalized, err := input.Validate()
	if err != nil {
		return wrapUsageError(err)
	}
	if input.Cursor != "" {
		if _, err := querycursor.DecodeIssue(input.Cursor, normalized.Sort); err != nil {
			return wrapUsageError(err)
		}
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.IssueService == nil {
		return fmt.Errorf("issue service is not configured")
	}
	page, err := c.services.IssueService.ListIssues(ctx, input)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), issueListResponseFromDomain(page))
	}
	return c.writeIssueListTable(page)
}

func (c *CLI) runIssueShow(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("issue show", flag.ContinueOnError)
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
	if _, err := domain.ParseIssueIdentifier(positionals[0]); err != nil {
		return wrapUsageError(err)
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.IssueService == nil {
		return fmt.Errorf("issue service is not configured")
	}
	projection, err := c.services.IssueService.GetIssueProjection(ctx, positionals[0])
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), IssueResponse{Issue: issueFromDomainProjection(projection)})
	}
	return c.writeIssueTable(projection.Issue)
}

func (c *CLI) runSearch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	format := fs.String("format", "table", "output format")
	limit := fs.Int("limit", 0, "maximum items to return")
	cursor := fs.String("cursor", "", "pagination cursor")
	entityTypes := newStringSliceValue()
	issue := newOptionalStringValue()
	epic := newOptionalStringValue()
	statuses := newStringSliceValue()
	labels := newStringSliceValue()
	fs.Var(entityTypes, "entity-type", "repeatable entity type")
	fs.Var(issue, "issue", "issue ID filter")
	fs.Var(epic, "epic", "epic ID filter")
	fs.Var(statuses, "status", "repeatable issue status")
	fs.Var(labels, "label", "repeatable label")
	snippetLength := fs.Int("snippet-length", 0, "snippet length")
	includeArchived := fs.Bool("include-archived", false, "include archived items")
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

	input := domain.SearchInput{
		Query:           positionals[0],
		EntityTypes:     toDomainSearchEntityTypes(entityTypes.values()),
		IssueID:         issue.value(),
		EpicID:          epic.value(),
		Statuses:        toDomainStatuses(statuses.values()),
		Labels:          labels.values(),
		IncludeArchived: *includeArchived,
		Limit:           *limit,
		Cursor:          *cursor,
		SnippetLength:   *snippetLength,
	}
	if _, err := input.Validate(); err != nil {
		return wrapUsageError(err)
	}
	if input.Cursor != "" {
		if _, err := querycursor.DecodeSearch(input.Cursor); err != nil {
			return wrapUsageError(err)
		}
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.SearchService == nil {
		return fmt.Errorf("search service is not configured")
	}
	page, err := c.services.SearchService.Search(ctx, input)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), searchResponseFromDomain(page))
	}
	return c.writeSearchTable(page)
}

func (c *CLI) runGraph(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	format := fs.String("format", "table", "output format")
	depth := newOptionalIntValue()
	maxNodes := newOptionalIntValue()
	relationTypes := newStringSliceValue()
	includeHierarchy := newOptionalBoolValue()
	includeTerminal := newOptionalBoolValue()
	fs.Var(depth, "depth", "graph traversal depth")
	fs.Var(maxNodes, "max-nodes", "maximum number of nodes")
	direction := fs.String("direction", "", "graph traversal direction")
	fs.Var(relationTypes, "relation-type", "repeatable relation type")
	fs.Var(includeHierarchy, "include-hierarchy", "include hierarchy relations")
	fs.Var(includeTerminal, "include-terminal", "include terminal nodes")
	positionals, err := c.parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 1 {
		return c.usageError()
	}
	if *format != "table" && *format != "json" && *format != "mermaid" {
		return NewUsageError(fmt.Sprintf("unsupported format %q", *format))
	}

	input := domain.GetIssueGraphInput{RootIssueID: positionals[0], Direction: domain.GraphDirection(*direction)}
	if depth.set {
		value := *depth.value
		input.Depth = &value
	}
	if maxNodes.set {
		value := *maxNodes.value
		input.MaxNodes = &value
	}
	if includeHierarchy.set {
		value := *includeHierarchy.value
		input.IncludeHierarchy = &value
	}
	if includeTerminal.set {
		value := *includeTerminal.value
		input.IncludeTerminal = &value
	}
	input.RelationTypes = toDomainRelationTypes(relationTypes.values())
	if _, err := input.Validate(); err != nil {
		return wrapUsageError(err)
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if c.services.GraphService == nil {
		return fmt.Errorf("graph service is not configured")
	}
	result, err := c.services.GraphService.GetIssueGraph(ctx, input)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(c.stdoutWriter(), result)
	}
	if *format == "mermaid" {
		_, err := fmt.Fprint(c.stdoutWriter(), renderMermaid(result))
		return err
	}
	return c.writeGraphTable(result)
}

func (c *CLI) runBoard(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("board", flag.ContinueOnError)
	format := fs.String("format", "table", "output format")
	output := fs.String("output", "", "write a fully self-contained HTML status board to this path")
	serve := fs.Bool("serve", false, "serve the board over loopback HTTP")
	httpAddress := fs.String("http-address", "127.0.0.1:0", "loopback HTTP address for served board mode")
	// Only omitted selectors may default to a full export.
	var epicID, rootID string
	scopeID := func(dst *string) func(string) error {
		return func(raw string) error {
			id, err := domain.ParseIssueIdentifier(strings.TrimSpace(raw))
			if err != nil {
				return err
			}
			*dst = id.Value
			return nil
		}
	}
	fs.Func("epic", "scope export to an unarchived epic and its descendants", scopeID(&epicID))
	fs.Func("root", "scope export to a graph fragment rooted at this issue", scopeID(&rootID))
	depth := newOptionalIntValue()
	maxNodes := newOptionalIntValue()
	fs.Var(depth, "depth", "graph traversal depth (requires --root)")
	fs.Var(maxNodes, "max-nodes", "maximum number of nodes (requires --root)")
	preview := fs.Bool("preview", false, "print included issues and scope summary without writing full board output (requires --epic or --root)")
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
	hasScope := epicID != "" || rootID != ""
	if *serve && *output != "" {
		return NewUsageError("--serve and --output are mutually exclusive")
	}
	if *serve && (hasScope || depth.set || maxNodes.set || *preview) {
		return NewUsageError("--serve cannot be combined with --epic, --root, --depth, --max-nodes, or --preview")
	}
	if epicID != "" && rootID != "" {
		return NewUsageError("--epic and --root are mutually exclusive")
	}
	if (depth.set || maxNodes.set) && rootID == "" {
		return NewUsageError("--depth and --max-nodes require --root")
	}
	if depth.set && (*depth.value < 0 || *depth.value > domain.MaxGraphDepth) {
		return NewUsageError(fmt.Sprintf("--depth must be between 0 and %d", domain.MaxGraphDepth))
	}
	if maxNodes.set && (*maxNodes.value < 1 || *maxNodes.value > 500) {
		return NewUsageError("--max-nodes must be between 1 and 500")
	}
	if *preview && !hasScope {
		return NewUsageError("--preview requires --epic or --root")
	}
	if *preview && *output != "" {
		return NewUsageError("--preview and --output are mutually exclusive")
	}
	if *serve {
		if _, err := projectruntime.ValidateLoopbackAddress(*httpAddress); err != nil {
			return NewUsageError(err.Error())
		}
	}
	if err := c.loadProject(ctx); err != nil {
		return err
	}
	if *serve {
		if c.boardServeHandler == nil {
			return fmt.Errorf("board serve handler is not configured")
		}
		return c.boardServeHandler(ctx, *httpAddress, c.stdoutWriter())
	}
	if c.services.BoardService == nil {
		return fmt.Errorf("board service is not configured")
	}

	result, err := c.services.BoardService.GetBoard(ctx)
	if err != nil {
		return err
	}
	if !hasScope {
		if *format == "json" {
			if err := writeJSON(c.stdoutWriter(), boardResponseFromDomain(result)); err != nil {
				return err
			}
		} else if err := c.writeBoardTable(result); err != nil {
			return err
		}
		if *output != "" {
			html, err := renderBoardHTML(result)
			if err != nil {
				return fmt.Errorf("render board HTML: %w", err)
			}
			if err := os.WriteFile(*output, []byte(html), 0o644); err != nil {
				return fmt.Errorf("write board HTML: %w", err)
			}
		}
		return nil
	}

	opts := boardScopeOptions{
		EpicID: epicID,
		RootID: rootID,
	}
	if depth.set {
		v := *depth.value
		opts.Depth = &v
	}
	if maxNodes.set {
		v := *maxNodes.value
		opts.MaxNodes = &v
	}
	scopedBoard, scope, err := c.buildScopedBoardSnapshot(ctx, result, opts)
	if err != nil {
		return err
	}
	if *preview {
		if *format == "json" {
			if err := writeJSON(c.stdoutWriter(), scope); err != nil {
				return err
			}
		} else if err := c.writeBoardScopePreviewTable(scope); err != nil {
			return err
		}
	} else if *format == "json" {
		if err := writeJSON(c.stdoutWriter(), boardResponseFromDomain(scopedBoard)); err != nil {
			return err
		}
	} else if err := c.writeBoardTable(scopedBoard); err != nil {
		return err
	}
	if *output != "" {
		html, err := renderScopedBoardHTML(scopedBoard, scope)
		if err != nil {
			return fmt.Errorf("render scoped board HTML: %w", err)
		}
		if err := os.WriteFile(*output, []byte(html), 0o644); err != nil {
			return fmt.Errorf("write scoped board HTML: %w", err)
		}
	}
	return nil
}

type boardScopeOptions struct {
	EpicID   string
	RootID   string
	Depth    *int
	MaxNodes *int
}

type boardScopeIssue struct {
	ID              string `json:"id"`
	DisplayID       string `json:"display_id"`
	Type            string `json:"type"`
	EffectiveStatus string `json:"effective_status"`
	Title           string `json:"title"`
}

type boardExportScope struct {
	Kind                  string            `json:"scope_kind"`
	RootID                string            `json:"root_id"`
	RootDisplayID         string            `json:"root_display_id"`
	IncludedCount         int               `json:"included_count"`
	Truncated             bool              `json:"truncated"`
	CrossBoundaryIncoming int               `json:"cross_boundary_incoming"`
	CrossBoundaryOutgoing int               `json:"cross_boundary_outgoing"`
	Included              []boardScopeIssue `json:"included"`
}

type scopedGraphValidationError struct {
	kind       string
	target     string
	actualType string
	message    string
}

func (e scopedGraphValidationError) Error() string {
	return e.message
}

type scopedGraphSource interface {
	GetIssue(context.Context, string) (domain.Issue, error)
	GetIssueProjection(context.Context, string) (domain.IssueProjection, error)
	ListIssues(context.Context, domain.ListIssuesInput) (domain.IssueList, error)
	GetIssueGraph(context.Context, domain.GetIssueGraphInput) (domain.GraphResult, error)
}

type scopedGraphOptions struct {
	EpicID           string
	RootID           string
	Depth            *int
	MaxNodes         *int
	RelationTypes    []domain.RelationType
	IncludeHierarchy bool
	IncludeTerminal  bool
}

type scopedGraphResult struct {
	Kind                  string
	RootIssue             domain.Issue
	Nodes                 []domain.IssueProjection
	IntraEdges            []domain.GraphEdge
	CrossBoundaryIncoming int
	CrossBoundaryOutgoing int
	EntryPoints           []string
	BlockingNodes         []string
	Truncated             bool
	TruncationReason      *string
}

type servicesScopedGraphSource struct {
	services Services
}

func (s servicesScopedGraphSource) GetIssue(ctx context.Context, identifier string) (domain.Issue, error) {
	return s.services.IssueService.GetIssue(ctx, identifier)
}

func (s servicesScopedGraphSource) GetIssueProjection(ctx context.Context, identifier string) (domain.IssueProjection, error) {
	return s.services.IssueService.GetIssueProjection(ctx, identifier)
}

func (s servicesScopedGraphSource) ListIssues(ctx context.Context, input domain.ListIssuesInput) (domain.IssueList, error) {
	return s.services.IssueService.ListIssues(ctx, input)
}

func (s servicesScopedGraphSource) GetIssueGraph(ctx context.Context, input domain.GetIssueGraphInput) (domain.GraphResult, error) {
	return s.services.GraphService.GetIssueGraph(ctx, input)
}

func filterGraphEdgesByScope(edge domain.GraphEdge, includeHierarchy bool, relationTypes []domain.RelationType) bool {
	if edge.Type == "contains" {
		return includeHierarchy
	}
	if len(relationTypes) == 0 {
		return true
	}
	return slices.Contains(relationTypes, domain.RelationType(edge.Type))
}

func assembleScopedGraph(ctx context.Context, source scopedGraphSource, baseEdges []domain.GraphEdge, opts scopedGraphOptions) (scopedGraphResult, error) {
	targetRef := opts.EpicID
	scopeKind := "epic"
	if opts.RootID != "" {
		targetRef = opts.RootID
		scopeKind = "graph"
	}
	rootIssue, err := source.GetIssue(ctx, targetRef)
	if err != nil {
		return scopedGraphResult{}, err
	}
	if rootIssue.ArchivedAt != nil {
		return scopedGraphResult{}, scopedGraphValidationError{
			kind:    "archived",
			target:  targetRef,
			message: fmt.Sprintf("issue %s is archived", targetRef),
		}
	}
	if scopeKind == "epic" && rootIssue.Type != domain.TypeEpic {
		return scopedGraphResult{}, scopedGraphValidationError{
			kind:       "not_epic",
			target:     rootIssue.DisplayID,
			actualType: string(rootIssue.Type),
			message:    fmt.Sprintf("epic target %s is %s, expected epic", rootIssue.DisplayID, rootIssue.Type),
		}
	}

	maxNodes := domain.MaxGraphNodes
	if opts.MaxNodes != nil && *opts.MaxNodes > 0 {
		maxNodes = *opts.MaxNodes
	}

	var (
		retainedNodes  []domain.IssueProjection
		candidateEdges []domain.GraphEdge
		truncated      bool
		truncReason    *string
	)
	if scopeKind == "epic" {
		rootProj, err := source.GetIssueProjection(ctx, rootIssue.ID)
		if err != nil {
			return scopedGraphResult{}, err
		}
		retainedNodes = append(retainedNodes, rootProj)
		seenRetained := map[string]struct{}{rootProj.ID: {}}
		directChildIDs := make([]string, 0)
		cursor := ""
		for {
			parentID := rootIssue.ID
			page, err := source.ListIssues(ctx, domain.ListIssuesInput{
				ParentIssueID:   &parentID,
				IncludeArchived: false,
				Limit:           100,
				Cursor:          cursor,
			})
			if err != nil {
				return scopedGraphResult{}, err
			}
			for _, item := range page.Items {
				if item.ArchivedAt != nil || item.ID == rootIssue.ID {
					continue
				}
				if _, exists := seenRetained[item.ID]; exists {
					continue
				}
				if !opts.IncludeTerminal && (item.Status == domain.StatusDone || item.Status == domain.StatusCancelled) {
					continue
				}
				if len(retainedNodes) >= maxNodes {
					truncated = true
					reason := "node_limit"
					truncReason = &reason
					break
				}
				seenRetained[item.ID] = struct{}{}
				retainedNodes = append(retainedNodes, item)
				directChildIDs = append(directChildIDs, item.ID)
			}
			if truncated || len(page.Items) == 0 || !page.HasMore || page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
				break
			}
			cursor = *page.NextCursor
		}

		includeHierarchy := opts.IncludeHierarchy
		includeTerminal := opts.IncludeTerminal
		limit := maxNodes
		graph, err := source.GetIssueGraph(ctx, domain.GetIssueGraphInput{
			RootIssueID:      rootIssue.ID,
			MaxNodes:         &limit,
			RelationTypes:    opts.RelationTypes,
			IncludeHierarchy: &includeHierarchy,
			IncludeTerminal:  &includeTerminal,
		})
		if err != nil {
			return scopedGraphResult{}, err
		}
		candidateEdges = append(candidateEdges, graph.Edges...)
		if opts.IncludeHierarchy {
			for _, childID := range directChildIDs {
				candidateEdges = append(candidateEdges, domain.GraphEdge{
					SourceIssueID: rootIssue.ID,
					TargetIssueID: childID,
					Type:          "contains",
				})
			}
		}
		candidateEdges = append(candidateEdges, baseEdges...)
		if graph.Truncated {
			truncated = true
			if truncReason == nil {
				truncReason = boardTruncationReason(graph.TruncationReason)
			}
		}
	} else {
		includeHierarchy := opts.IncludeHierarchy
		includeTerminal := opts.IncludeTerminal
		input := domain.GetIssueGraphInput{
			RootIssueID:      rootIssue.ID,
			Depth:            opts.Depth,
			MaxNodes:         opts.MaxNodes,
			RelationTypes:    opts.RelationTypes,
			IncludeHierarchy: &includeHierarchy,
			IncludeTerminal:  &includeTerminal,
		}
		graph, err := source.GetIssueGraph(ctx, input)
		if err != nil {
			return scopedGraphResult{}, err
		}
		retainedNodes = graph.Nodes
		candidateEdges = append(candidateEdges, graph.Edges...)
		candidateEdges = append(candidateEdges, baseEdges...)
		truncated = graph.Truncated
		truncReason = boardTruncationReason(graph.TruncationReason)
	}

	inScope := make(map[string]struct{}, len(retainedNodes))
	nodesByID := make(map[string]domain.IssueProjection, len(retainedNodes))
	dedupNodes := make([]domain.IssueProjection, 0, len(retainedNodes))
	for _, node := range retainedNodes {
		if node.ArchivedAt != nil {
			continue
		}
		if _, exists := inScope[node.ID]; exists {
			continue
		}
		inScope[node.ID] = struct{}{}
		nodesByID[node.ID] = node
		dedupNodes = append(dedupNodes, node)
	}

	type edgeKey struct {
		src, dst, typ string
	}
	seenEdges := make(map[edgeKey]struct{})
	intraEdges := make([]domain.GraphEdge, 0)
	incomingCross := 0
	outgoingCross := 0
	for _, edge := range candidateEdges {
		if !filterGraphEdgesByScope(edge, opts.IncludeHierarchy, opts.RelationTypes) {
			continue
		}
		key := edgeKey{edge.SourceIssueID, edge.TargetIssueID, edge.Type}
		if _, exists := seenEdges[key]; exists {
			continue
		}
		seenEdges[key] = struct{}{}
		_, srcIn := inScope[edge.SourceIssueID]
		_, dstIn := inScope[edge.TargetIssueID]
		if srcIn && dstIn {
			intraEdges = append(intraEdges, edge)
		} else if srcIn && !dstIn {
			outgoingCross++
		} else if !srcIn && dstIn {
			incomingCross++
		}
	}
	sort.Slice(intraEdges, func(i, j int) bool {
		left, right := intraEdges[i], intraEdges[j]
		if left.Type != right.Type {
			return left.Type < right.Type
		}
		if nodesByID[left.SourceIssueID].SequenceNo != nodesByID[right.SourceIssueID].SequenceNo {
			return nodesByID[left.SourceIssueID].SequenceNo < nodesByID[right.SourceIssueID].SequenceNo
		}
		if left.SourceIssueID != right.SourceIssueID {
			return left.SourceIssueID < right.SourceIssueID
		}
		if nodesByID[left.TargetIssueID].SequenceNo != nodesByID[right.TargetIssueID].SequenceNo {
			return nodesByID[left.TargetIssueID].SequenceNo < nodesByID[right.TargetIssueID].SequenceNo
		}
		return left.TargetIssueID < right.TargetIssueID
	})

	entryPoints := make([]string, 0)
	for _, node := range dedupNodes {
		if node.IsClaimable && node.Status != domain.StatusDone && node.Status != domain.StatusCancelled {
			entryPoints = append(entryPoints, node.ID)
		}
	}
	blocking := make(map[string]struct{})
	for _, edge := range intraEdges {
		if edge.Type == string(domain.RelationTypeBlocks) {
			if node, found := nodesByID[edge.SourceIssueID]; found && node.Status != domain.StatusDone && node.Status != domain.StatusCancelled {
				blocking[edge.SourceIssueID] = struct{}{}
			}
		}
	}
	blockingNodes := make([]string, 0, len(blocking))
	for _, node := range dedupNodes {
		if _, exists := blocking[node.ID]; exists {
			blockingNodes = append(blockingNodes, node.ID)
		}
	}

	return scopedGraphResult{
		Kind:                  scopeKind,
		RootIssue:             rootIssue,
		Nodes:                 dedupNodes,
		IntraEdges:            intraEdges,
		CrossBoundaryIncoming: incomingCross,
		CrossBoundaryOutgoing: outgoingCross,
		EntryPoints:           entryPoints,
		BlockingNodes:         blockingNodes,
		Truncated:             truncated,
		TruncationReason:      truncReason,
	}, nil
}

func (c *CLI) buildScopedBoardSnapshot(ctx context.Context, base domain.BoardResult, opts boardScopeOptions) (domain.BoardResult, boardExportScope, error) {
	if c.services.IssueService == nil || c.services.GraphService == nil {
		return domain.BoardResult{}, boardExportScope{}, fmt.Errorf("issue and graph services are required for scoped export")
	}
	scoped, err := assembleScopedGraph(ctx, servicesScopedGraphSource{services: c.services}, base.PlanningGraph.Edges, scopedGraphOptions{
		EpicID:           opts.EpicID,
		RootID:           opts.RootID,
		Depth:            opts.Depth,
		MaxNodes:         opts.MaxNodes,
		IncludeHierarchy: true,
		IncludeTerminal:  true,
	})
	if err != nil {
		var domainErr *domain.Error
		if errors.As(err, &domainErr) && domainErr.Code == domain.CodeIssueNotFound {
			return domain.BoardResult{}, boardExportScope{}, wrapUsageError(err)
		}
		var valErr scopedGraphValidationError
		if errors.As(err, &valErr) {
			switch valErr.kind {
			case "archived":
				return domain.BoardResult{}, boardExportScope{}, NewUsageError(fmt.Sprintf("cannot export archived issue %s", valErr.target))
			case "not_epic":
				return domain.BoardResult{}, boardExportScope{}, NewUsageError(fmt.Sprintf("--epic target %s is %s, expected epic", valErr.target, valErr.actualType))
			default:
				return domain.BoardResult{}, boardExportScope{}, NewUsageError(valErr.Error())
			}
		}
		return domain.BoardResult{}, boardExportScope{}, err
	}

	inScope := make(map[string]struct{}, len(scoped.Nodes))
	included := make([]boardScopeIssue, 0, len(scoped.Nodes))
	statusTotals := make(map[domain.EffectiveStatus]int64)
	displayIDs := make(map[string]string, len(scoped.Nodes))
	titles := make(map[string]string, len(scoped.Nodes))

	for _, node := range scoped.Nodes {
		inScope[node.ID] = struct{}{}
		displayID := node.DisplayID
		if displayID == "" {
			displayID = node.ID
		}
		displayIDs[node.ID] = displayID
		titles[node.ID] = node.Title
		statusTotals[node.EffectiveStatus]++
		included = append(included, boardScopeIssue{
			ID:              node.ID,
			DisplayID:       displayID,
			Type:            string(node.Type),
			EffectiveStatus: string(node.EffectiveStatus),
			Title:           node.Title,
		})
	}

	// Recompute aggregate counts strictly over retained in-scope issues.
	statusOrder := []domain.EffectiveStatus{
		domain.EffectiveStatusOpen,
		domain.EffectiveStatusReady,
		domain.EffectiveStatusInProgress,
		domain.EffectiveStatusBlocked,
		domain.EffectiveStatusReview,
		domain.EffectiveStatusDone,
		domain.EffectiveStatusCancelled,
	}
	scopedCounts := make([]domain.EffectiveStatusCount, 0, len(statusOrder))
	for _, st := range statusOrder {
		scopedCounts = append(scopedCounts, domain.EffectiveStatusCount{
			EffectiveStatus: st,
			Count:           statusTotals[st],
		})
	}

	// Redact every side collection strictly to in-scope issue IDs.
	scopedAttempts := make([]domain.ActiveAttemptSummary, 0)
	allowedAttempts := make(map[string]struct{})
	for _, att := range base.ActiveAttempts {
		if _, ok := inScope[att.IssueID]; ok {
			scopedAttempts = append(scopedAttempts, att)
			allowedAttempts[att.AttemptID] = struct{}{}
		}
	}
	scopedGates := make([]domain.AttemptGateProgress, 0)
	for _, g := range base.AttemptGates {
		if _, ok := allowedAttempts[g.AttemptID]; ok {
			scopedGates = append(scopedGates, g)
		}
	}
	scopedReservations := make([]domain.Reservation, 0)
	for _, res := range base.ActiveReservations {
		if _, ok := inScope[res.IssueID]; ok {
			scopedReservations = append(scopedReservations, res)
		}
	}
	scopedBlocked := make([]domain.IssueProjection, 0)
	for _, node := range scoped.Nodes {
		if node.IsBlocked {
			scopedBlocked = append(scopedBlocked, node)
		}
	}
	scopedReviews := make([]domain.ReviewRequest, 0)
	scopedReviewStates := make(map[string]domain.BoardReviewState)
	for _, rev := range base.ReviewRequests {
		if _, ok := inScope[rev.IssueID]; ok {
			scopedReviews = append(scopedReviews, rev)
			if st, exists := base.ReviewStates[rev.ID]; exists {
				scopedReviewStates[rev.ID] = st
			}
		}
	}

	inScopeEntryPoints := make(map[string]struct{}, len(scoped.EntryPoints))
	for _, id := range scoped.EntryPoints {
		inScopeEntryPoints[id] = struct{}{}
	}
	scopedEntryPointPrompts := make([]domain.BoardEntryPointPrompt, 0, len(scoped.EntryPoints))
	for _, prompt := range base.EntryPointPrompts {
		if _, ok := inScopeEntryPoints[prompt.IssueID]; ok {
			scopedEntryPointPrompts = append(scopedEntryPointPrompts, prompt)
		}
	}

	scopedBoard := domain.BoardResult{
		ProjectID:          base.ProjectID,
		ProjectName:        copyOptionalNonBlankString(base.ProjectName),
		GeneratedAt:        base.GeneratedAt,
		StatusCounts:       scopedCounts,
		ActiveAttempts:     scopedAttempts,
		AttemptGates:       scopedGates,
		ActiveReservations: scopedReservations,
		BlockedIssues:      scopedBlocked,
		ReviewRequests:     scopedReviews,
		ReviewStates:       scopedReviewStates,
		EntryPointPrompts:  scopedEntryPointPrompts,
		IssueDisplayIDs:    displayIDs,
		IssueTitles:        titles,
		PlanningGraph: domain.GraphResult{
			RootIssueID:      copyOptionalString(&scoped.RootIssue.ID),
			Nodes:            scoped.Nodes,
			Edges:            scoped.IntraEdges,
			EntryPoints:      scoped.EntryPoints,
			BlockingNodes:    scoped.BlockingNodes,
			Truncated:        scoped.Truncated,
			TruncationReason: scoped.TruncationReason,
			Summary: domain.GraphSummary{
				NodeCount:         len(scoped.Nodes),
				EdgeCount:         len(scoped.IntraEdges),
				EntryPointCount:   len(scoped.EntryPoints),
				BlockingNodeCount: len(scoped.BlockingNodes),
			},
		},
		Truncation: domain.BoardTruncation{
			BlockedIssues:      scoped.Truncated,
			ActiveAttempts:     base.Truncation.ActiveAttempts,
			ActiveReservations: base.Truncation.ActiveReservations,
			ReviewRequests:     base.Truncation.ReviewRequests,
		},
	}

	scope := boardExportScope{
		Kind:                  scoped.Kind,
		RootID:                scoped.RootIssue.ID,
		RootDisplayID:         scoped.RootIssue.DisplayID,
		IncludedCount:         len(included),
		Truncated:             scoped.Truncated,
		CrossBoundaryIncoming: scoped.CrossBoundaryIncoming,
		CrossBoundaryOutgoing: scoped.CrossBoundaryOutgoing,
		Included:              included,
	}
	return scopedBoard, scope, nil
}

func (c *CLI) writeBoardScopePreviewTable(scope boardExportScope) error {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("scope\t%s\n", scope.Kind))
	b.WriteString(fmt.Sprintf("root\t%s\n", scope.RootDisplayID))
	b.WriteString(fmt.Sprintf("included_count\t%d\n", scope.IncludedCount))
	b.WriteString(fmt.Sprintf("truncated\t%t\n", scope.Truncated))
	b.WriteString(fmt.Sprintf("cross_boundary_incoming\t%d\n", scope.CrossBoundaryIncoming))
	b.WriteString(fmt.Sprintf("cross_boundary_outgoing\t%d\n", scope.CrossBoundaryOutgoing))
	b.WriteString("\nincluded_issues\n")
	b.WriteString("display_id\ttype\teffective_status\ttitle\n")
	for _, item := range scope.Included {
		b.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\n", item.DisplayID, item.Type, item.EffectiveStatus, escapeTableValue(item.Title)))
	}
	_, err := fmt.Fprint(c.stdoutWriter(), b.String())
	return err
}

func (c *CLI) writeIssueListTable(page domain.IssueList) error {
	var builder strings.Builder
	builder.WriteString("display_id\ttype\tstatus\tpriority\ttitle\n")
	for _, item := range page.Items {
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%s\n", item.DisplayID, item.Type, item.Status, item.Priority, escapeTableValue(item.Title)))
	}
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

func (c *CLI) writeIssueTable(issue domain.Issue) error {
	lines := []string{
		fmt.Sprintf("display_id\t%s", issue.DisplayID),
		fmt.Sprintf("type\t%s", issue.Type),
		fmt.Sprintf("status\t%s", issue.Status),
		fmt.Sprintf("priority\t%s", issue.Priority),
		fmt.Sprintf("title\t%s", escapeTableValue(issue.Title)),
	}
	_, err := fmt.Fprintln(c.stdoutWriter(), strings.Join(lines, "\n"))
	return err
}

func (c *CLI) writeSearchTable(page domain.SearchPage) error {
	var builder strings.Builder
	builder.WriteString("entity_type\tentity_id\tissue_id\ttitle\n")
	for _, item := range page.Results {
		var issueID string
		if item.IssueID != nil {
			issueID = *item.IssueID
		}
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\n", item.EntityType, item.EntityID, issueID, escapeTableValue(item.Title)))
	}
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

func (c *CLI) writeGraphTable(result domain.GraphResult) error {
	var builder strings.Builder
	builder.WriteString("node\tstate\ttitle\n")
	for _, node := range result.Nodes {
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\n", node.DisplayID, node.Status, escapeTableValue(node.Title)))
	}
	builder.WriteString("edges\n")
	for _, edge := range result.Edges {
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\n", edge.SourceIssueID, edge.TargetIssueID, edge.Type))
	}
	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

func (c *CLI) writeBoardTable(result domain.BoardResult) error {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("generated_at\t%s\n", result.GeneratedAt.Format(time.RFC3339Nano)))

	builder.WriteString("\nstatus_counts\n")
	builder.WriteString("effective_status\tcount\n")
	for _, count := range result.StatusCounts {
		builder.WriteString(fmt.Sprintf("%s\t%d\n", count.EffectiveStatus, count.Count))
	}

	builder.WriteString("\nactive_attempts\n")
	builder.WriteString("attempt_id\tissue\tkind\tsession_label\tlease_expires_at\n")
	for _, attempt := range result.ActiveAttempts {
		label := ""
		if attempt.SessionLabel != nil {
			label = *attempt.SessionLabel
		}
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%s\n",
			attempt.AttemptID, attempt.IssueDisplayID, attempt.Kind, escapeTableValue(label), attempt.LeaseExpiresAt.Format(time.RFC3339Nano)))
	}
	if result.Truncation.ActiveAttempts {
		builder.WriteString(fmt.Sprintf("truncated\ttrue\t(first %d shown)\n", domain.MaxBoardCollectionLimit))
	}

	reservationIssueDisplayIDByAttempt := make(map[string]string, len(result.ActiveAttempts))
	for _, attempt := range result.ActiveAttempts {
		reservationIssueDisplayIDByAttempt[attempt.AttemptID] = attempt.IssueDisplayID
	}
	builder.WriteString("\nactive_reservations\n")
	builder.WriteString("id\tissue\tattempt_id\tkind\tdisplay_value\n")
	for _, reservation := range result.ActiveReservations {
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%s\n",
			reservation.ID, boardReservationIssueDisplayID(result.IssueDisplayIDs, reservationIssueDisplayIDByAttempt, reservation), reservation.AttemptID, reservation.Kind, escapeTableValue(reservation.DisplayValue)))
	}
	if result.Truncation.ActiveReservations {
		builder.WriteString(fmt.Sprintf("truncated\ttrue\t(first %d shown)\n", domain.MaxBoardCollectionLimit))
	}

	builder.WriteString("\nblocked_issues\n")
	builder.WriteString("display_id\ttitle\tblocked_reason\n")
	for _, issue := range result.BlockedIssues {
		reason := ""
		if issue.BlockedReason != nil {
			reason = *issue.BlockedReason
		}
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\n", issue.DisplayID, escapeTableValue(issue.Title), escapeTableValue(reason)))
	}
	if result.Truncation.BlockedIssues {
		builder.WriteString(fmt.Sprintf("truncated\ttrue\t(first %d shown)\n", domain.MaxBoardCollectionLimit))
	}

	builder.WriteString("\nreview_requests\n")
	builder.WriteString("id\tissue_id\tstatus\tcreated_at\n")
	for _, request := range result.ReviewRequests {
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\n", request.ID, request.IssueID, request.Status, request.CreatedAt.Format(time.RFC3339Nano)))
	}
	if result.Truncation.ReviewRequests {
		builder.WriteString(fmt.Sprintf("truncated\ttrue\t(first %d shown)\n", domain.MaxBoardCollectionLimit))
	}

	builder.WriteString("\nplanning_graph\n")
	builder.WriteString(fmt.Sprintf("nodes\t%d\n", result.PlanningGraph.Summary.NodeCount))
	builder.WriteString(fmt.Sprintf("edges\t%d\n", result.PlanningGraph.Summary.EdgeCount))
	builder.WriteString(fmt.Sprintf("entry_points\t%d\n", result.PlanningGraph.Summary.EntryPointCount))
	builder.WriteString(fmt.Sprintf("blocking_nodes\t%d\n", result.PlanningGraph.Summary.BlockingNodeCount))
	if result.PlanningGraph.Truncated {
		builder.WriteString(fmt.Sprintf("truncated\ttrue\t(%d retained)\n", len(result.PlanningGraph.Nodes)))
	}

	_, err := fmt.Fprint(c.stdoutWriter(), builder.String())
	return err
}

// IssueResponse is the JSON payload emitted by issue show.
type IssueResponse struct {
	Issue IssueSummary `json:"issue"`
}

// IssueListResponse is the JSON payload emitted by issue list.
type IssueListResponse struct {
	Items      []IssueSummary `json:"items"`
	NextCursor *string        `json:"next_cursor"`
	HasMore    bool           `json:"has_more"`
}

// IssueSummary is a stable CLI projection of an issue.
type IssueSummary struct {
	ID                     string     `json:"id"`
	DisplayID              string     `json:"display_id"`
	SequenceNo             int64      `json:"sequence_no"`
	Type                   string     `json:"type"`
	Title                  string     `json:"title"`
	Description            *string    `json:"description,omitempty"`
	AcceptanceCriteria     *string    `json:"acceptance_criteria,omitempty"`
	Status                 string     `json:"status"`
	Priority               string     `json:"priority"`
	ParentIssueID          *string    `json:"parent_issue_id,omitempty"`
	BlockedReason          *string    `json:"blocked_reason,omitempty"`
	Version                int64      `json:"version"`
	CreatedBySessionID     *string    `json:"created_by_session_id,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
	ClosedAt               *time.Time `json:"closed_at,omitempty"`
	ArchivedAt             *time.Time `json:"archived_at,omitempty"`
	ArchivedBySessionID    *string    `json:"archived_by_session_id,omitempty"`
	Labels                 []string   `json:"labels"`
	EffectiveStatus        string     `json:"effective_status"`
	UnresolvedBlockerCount int64      `json:"unresolved_blocker_count"`
	IsBlocked              bool       `json:"is_blocked"`
	IsClaimable            bool       `json:"is_claimable"`
	ActiveAttemptID        *string    `json:"active_attempt_id,omitempty"`
}

func issueListResponseFromDomain(page domain.IssueList) IssueListResponse {
	items := make([]IssueSummary, len(page.Items))
	for i, item := range page.Items {
		items[i] = issueFromDomainProjection(item)
	}
	var nextCursor *string
	if page.NextCursor != nil {
		value := *page.NextCursor
		nextCursor = &value
	}
	return IssueListResponse{Items: items, NextCursor: nextCursor, HasMore: page.HasMore}
}

func issueFromDomain(issue domain.Issue) IssueSummary {
	labels := make([]string, len(issue.Labels))
	for i, label := range issue.Labels {
		labels[i] = label.Name
	}
	return IssueSummary{
		ID:                  issue.ID,
		DisplayID:           issue.DisplayID,
		SequenceNo:          issue.SequenceNo,
		Type:                string(issue.Type),
		Title:               issue.Title,
		Description:         copyOptionalString(issue.Description),
		AcceptanceCriteria:  copyOptionalString(issue.AcceptanceCriteria),
		Status:              string(issue.Status),
		Priority:            string(issue.Priority),
		ParentIssueID:       copyOptionalString(issue.ParentID),
		BlockedReason:       copyOptionalString(issue.BlockedReason),
		Version:             issue.Version,
		CreatedBySessionID:  copyOptionalString(issue.CreatedBySessionID),
		CreatedAt:           issue.CreatedAt,
		UpdatedAt:           issue.UpdatedAt,
		ClosedAt:            copyOptionalTime(issue.ClosedAt),
		ArchivedAt:          copyOptionalTime(issue.ArchivedAt),
		ArchivedBySessionID: copyOptionalString(issue.ArchivedBySessionID),
		Labels:              labels,
	}
}

func issueFromDomainProjection(projection domain.IssueProjection) IssueSummary {
	summary := issueFromDomain(projection.Issue)
	summary.EffectiveStatus = string(projection.EffectiveStatus)
	summary.UnresolvedBlockerCount = projection.UnresolvedBlockerCount
	summary.IsBlocked = projection.IsBlocked
	summary.IsClaimable = projection.IsClaimable
	summary.ActiveAttemptID = copyOptionalString(projection.ActiveAttemptID)
	return summary
}

// SearchResponse is the JSON payload emitted by search.
type SearchResponse struct {
	Results    []SearchResultSummary `json:"results"`
	NextCursor *string               `json:"next_cursor"`
	HasMore    bool                  `json:"has_more"`
}

// SearchResultSummary is a stable CLI projection of a search result.
type SearchResultSummary struct {
	EntityType string  `json:"entity_type"`
	EntityID   string  `json:"entity_id"`
	IssueID    *string `json:"issue_id,omitempty"`
	Title      string  `json:"title"`
	Snippet    string  `json:"snippet"`
	Score      float64 `json:"score"`
}

func searchResponseFromDomain(page domain.SearchPage) SearchResponse {
	results := make([]SearchResultSummary, len(page.Results))
	for i, item := range page.Results {
		results[i] = SearchResultSummary{
			EntityType: string(item.EntityType),
			EntityID:   item.EntityID,
			IssueID:    copyOptionalString(item.IssueID),
			Title:      item.Title,
			Snippet:    item.Snippet,
			Score:      item.Score,
		}
	}
	var nextCursor *string
	if page.NextCursor != nil {
		value := *page.NextCursor
		nextCursor = &value
	}
	return SearchResponse{Results: results, NextCursor: nextCursor, HasMore: page.HasMore}
}

// BoardResponse is a stable CLI projection of the board's aggregate status
// summary.
type BoardResponse struct {
	ProjectID          string                  `json:"project_id,omitempty"`
	ProjectName        *string                 `json:"project_name,omitempty"`
	GeneratedAt        time.Time               `json:"generated_at"`
	StatusCounts       []BoardStatusCount      `json:"status_counts"`
	ActiveAttempts     []BoardActiveAttempt    `json:"active_attempts"`
	AttemptGates       []BoardAttemptGates     `json:"attempt_gates"`
	ActiveReservations []BoardReservation      `json:"active_reservations"`
	BlockedIssues      []IssueSummary          `json:"blocked_issues"`
	ReviewRequests     []BoardReviewRequest    `json:"review_requests"`
	EntryPointPrompts  []BoardEntryPointPrompt `json:"entry_point_prompts"`
	PlanningGraph      BoardGraph              `json:"planning_graph"`
	Truncation         BoardTruncation         `json:"truncation"`
}

// BoardEntryPointPrompt is a stable CLI projection of one planning-graph entry
// point's server-computed prompt eligibility.
type BoardEntryPointPrompt struct {
	IssueID         string              `json:"issue_id"`
	DisplayID       string              `json:"display_id"`
	IssueType       string              `json:"issue_type"`
	IsClaimable     bool                `json:"is_claimable"`
	IsBlocked       bool                `json:"is_blocked"`
	ResumeAttemptID *string             `json:"resume_attempt_id,omitempty"`
	Review          *BoardReviewRequest `json:"review,omitempty"`
}

// BoardTruncation reports, per bounded board collection, whether that
// collection was cut at the limit (domain.MaxBoardCollectionLimit). Each flag
// set to true means "first MaxBoardCollectionLimit shown; more exist", not a
// total count.
type BoardTruncation struct {
	BlockedIssues      bool `json:"blocked_issues"`
	ActiveAttempts     bool `json:"active_attempts"`
	ActiveReservations bool `json:"active_reservations"`
	ReviewRequests     bool `json:"review_requests"`
}

// BoardStatusCount is one bounded aggregate count of issues in a single
// effective status.
type BoardStatusCount struct {
	EffectiveStatus string `json:"effective_status"`
	Count           int64  `json:"count"`
}

// BoardActiveAttempt is a stable CLI projection of one currently leased attempt.
type BoardActiveAttempt struct {
	AttemptID        string     `json:"attempt_id"`
	IssueID          string     `json:"issue_id"`
	IssueDisplayID   string     `json:"issue_display_id"`
	IssueTitle       string     `json:"issue_title"`
	Kind             string     `json:"kind"`
	SessionID        *string    `json:"session_id,omitempty"`
	SessionLabel     *string    `json:"session_label,omitempty"`
	StartedAt        time.Time  `json:"started_at"`
	LeaseExpiresAt   time.Time  `json:"lease_expires_at"`
	CheckpointCount  int        `json:"checkpoint_count"`
	LastCheckpointAt *time.Time `json:"last_checkpoint_at,omitempty"`
}

// BoardAttemptGates is a stable CLI projection of one active attempt's
// workflow-gate progress (ISSUE-175 AC2): the enforcement point the attempt
// holder will hit, the frozen snapshot fingerprint when one supplied the
// requirements, progress counts, and each unmet requirement with the same
// key and reason the WORKFLOW_GATE_UNSATISFIED error reports. One row per
// active attempt, joined to active_attempts by attempt_id. Next actions are
// deliberately not projected here; they live on the issue-detail page and in
// get_work_context.
type BoardAttemptGates struct {
	AttemptID           string                  `json:"attempt_id"`
	IssueID             string                  `json:"issue_id"`
	IssueDisplayID      string                  `json:"issue_display_id"`
	EnforcementPoint    string                  `json:"enforcement_point"`
	SnapshotFingerprint *string                 `json:"snapshot_fingerprint,omitempty"`
	RequirementCount    int64                   `json:"requirement_count"`
	SatisfiedCount      int64                   `json:"satisfied_count"`
	Unmet               []BoardUnmetRequirement `json:"unmet"`
}

// BoardUnmetRequirement is one failing gate requirement on a board row.
type BoardUnmetRequirement struct {
	PolicyID       string `json:"policy_id"`
	RequirementKey string `json:"requirement_key"`
	Reason         string `json:"reason"`
}

// BoardReservation is a stable CLI projection of one active resource
// reservation. Never carries a lease token; session label/lease-expiry are
// read from the matching BoardActiveAttempt (grouped by AttemptID) instead
// of duplicating that projection here (ISSUE-181). IssueDisplayID is looked
// up from that same matching attempt so this block can be read (and its
// issue column correlated with the active_attempts block) without a
// separate issue lookup, matching every other board collection's use of
// the human-readable ISSUE-N form over the raw internal ID.
type BoardReservation struct {
	ID             string `json:"id"`
	IssueID        string `json:"issue_id"`
	IssueDisplayID string `json:"issue_display_id"`
	AttemptID      string `json:"attempt_id"`
	Kind           string `json:"kind"`
	DisplayValue   string `json:"display_value"`
}

// BoardReviewRequest is a stable CLI projection of one open review request.
type BoardReviewRequest struct {
	IssueDisplayID     string    `json:"issue_display_id,omitempty"`
	IssueTitle         string    `json:"issue_title,omitempty"`
	ID                 string    `json:"id"`
	IssueID            string    `json:"issue_id"`
	Status             string    `json:"status"`
	TargetIssueVersion int64     `json:"target_issue_version"`
	TargetEventID      int64     `json:"target_event_id"`
	TargetFreshness    string    `json:"target_freshness"`
	ReviewClaimable    bool      `json:"review_claimable"`
	Purposes           []string  `json:"purposes,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}

func boardReviewRequestFromDomain(item domain.ReviewRequest, displayID, title string, state domain.BoardReviewState, hasState bool) BoardReviewRequest {
	freshness := domain.ReviewTargetFreshnessUnknown
	claimable := false
	if hasState && state.TargetFreshness.Valid() {
		freshness = state.TargetFreshness
		claimable = state.ReviewClaimable &&
			item.Status == domain.ReviewRequestStatusOpen &&
			freshness == domain.ReviewTargetFreshnessFresh
	}
	var purposes []string
	if len(item.Purposes) > 0 {
		purposes = slices.Clone(item.Purposes)
	}
	return BoardReviewRequest{
		ID:                 item.ID,
		IssueID:            item.IssueID,
		IssueDisplayID:     displayID,
		IssueTitle:         title,
		Status:             string(item.Status),
		TargetIssueVersion: item.TargetIssueVersion,
		TargetEventID:      item.TargetEventID,
		TargetFreshness:    string(freshness),
		ReviewClaimable:    claimable,
		Purposes:           purposes,
		CreatedAt:          item.CreatedAt.UTC(),
	}
}

func boardEntryPointPromptsFromDomain(items []domain.BoardEntryPointPrompt) []BoardEntryPointPrompt {
	prompts := make([]BoardEntryPointPrompt, 0, len(items))
	for _, item := range items {
		var review *BoardReviewRequest
		if item.Review != nil {
			state := domain.BoardReviewState{
				TargetFreshness: item.Review.TargetFreshness,
				ReviewClaimable: item.Review.ReviewClaimable,
			}
			dto := boardReviewRequestFromDomain(item.Review.Request, item.Review.IssueDisplayID, item.Review.IssueTitle, state, true)
			review = &dto
		}
		prompts = append(prompts, BoardEntryPointPrompt{
			IssueID:         item.IssueID,
			DisplayID:       item.DisplayID,
			IssueType:       string(item.IssueType),
			IsClaimable:     item.IsClaimable,
			IsBlocked:       item.IsBlocked,
			ResumeAttemptID: copyOptionalString(item.ResumeAttemptID),
			Review:          review,
		})
	}
	return prompts
}

func copyOptionalTimeUTC(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	utc := value.UTC()
	return &utc
}

// BoardGraph is a stable CLI projection of the board's planning graph.
type BoardGraph struct {
	TruncationReason  *string             `json:"truncation_reason,omitempty"`
	Nodes             []IssueSummary      `json:"nodes"`
	Edges             []domain.GraphEdge  `json:"edges"`
	EntryPoints       []string            `json:"entry_points"`
	BlockingNodes     []string            `json:"blocking_nodes"`
	Summary           domain.GraphSummary `json:"summary"`
	Truncated         bool                `json:"truncated"`
	RetainedNodeCount int                 `json:"retained_node_count"`
}

func boardReservationIssueDisplayID(byIssue, byAttempt map[string]string, reservation domain.Reservation) string {
	if displayID := strings.TrimSpace(byIssue[reservation.IssueID]); displayID != "" {
		return displayID
	}
	return strings.TrimSpace(byAttempt[reservation.AttemptID])
}

func copyOptionalNonBlankString(value *string) *string {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil
	}
	return copyOptionalString(value)
}

func boardResponseFromDomain(result domain.BoardResult) BoardResponse {
	counts := make([]BoardStatusCount, len(result.StatusCounts))
	for index, item := range result.StatusCounts {
		counts[index] = BoardStatusCount{EffectiveStatus: string(item.EffectiveStatus), Count: item.Count}
	}
	attempts := make([]BoardActiveAttempt, len(result.ActiveAttempts))
	for index, item := range result.ActiveAttempts {
		attempts[index] = BoardActiveAttempt{
			AttemptID: item.AttemptID, IssueID: item.IssueID, IssueDisplayID: item.IssueDisplayID, IssueTitle: item.IssueTitle,
			Kind: string(item.Kind), SessionID: copyOptionalString(item.SessionID), SessionLabel: copyOptionalString(item.SessionLabel),
			StartedAt: item.StartedAt.UTC(), LeaseExpiresAt: item.LeaseExpiresAt.UTC(),
			CheckpointCount: item.CheckpointCount, LastCheckpointAt: copyOptionalTimeUTC(item.LastCheckpointAt),
		}
	}
	issueDisplayIDs := boardIssueDisplayIDMapping(result)
	issueDisplayIDByAttempt := boardAttemptIssueDisplayIDMap(result.ActiveAttempts)
	attemptGates := boardAttemptGatesFromDomain(result.AttemptGates)
	reservations := make([]BoardReservation, len(result.ActiveReservations))
	for index, item := range result.ActiveReservations {
		reservations[index] = BoardReservation{
			ID: item.ID, IssueID: item.IssueID, IssueDisplayID: boardReservationIssueDisplayID(issueDisplayIDs, issueDisplayIDByAttempt, item),
			AttemptID: item.AttemptID, Kind: string(item.Kind), DisplayValue: item.DisplayValue,
		}
	}
	blocked := make([]IssueSummary, len(result.BlockedIssues))
	for index, item := range result.BlockedIssues {
		blocked[index] = issueFromDomainProjection(item)
	}
	reviews := make([]BoardReviewRequest, len(result.ReviewRequests))
	for index, item := range result.ReviewRequests {
		state, hasState := result.ReviewStates[item.ID]
		reviews[index] = boardReviewRequestFromDomain(item, issueDisplayIDs[item.IssueID], result.IssueTitles[item.IssueID], state, hasState)
	}
	nodes := make([]IssueSummary, len(result.PlanningGraph.Nodes))
	for index, item := range result.PlanningGraph.Nodes {
		nodes[index] = issueFromDomainProjection(item)
	}
	return BoardResponse{
		ProjectID:          result.ProjectID,
		ProjectName:        copyOptionalNonBlankString(result.ProjectName),
		GeneratedAt:        result.GeneratedAt.UTC(),
		StatusCounts:       counts,
		ActiveAttempts:     attempts,
		AttemptGates:       attemptGates,
		ActiveReservations: reservations,
		BlockedIssues:      blocked,
		ReviewRequests:     reviews,
		EntryPointPrompts:  boardEntryPointPromptsFromDomain(result.EntryPointPrompts),
		PlanningGraph: BoardGraph{
			Nodes: nodes, Edges: result.PlanningGraph.Edges, EntryPoints: result.PlanningGraph.EntryPoints,
			BlockingNodes: result.PlanningGraph.BlockingNodes, Summary: result.PlanningGraph.Summary, Truncated: result.PlanningGraph.Truncated,
			RetainedNodeCount: len(result.PlanningGraph.Nodes), TruncationReason: boardTruncationReason(result.PlanningGraph.TruncationReason),
		},
		Truncation: BoardTruncation{
			BlockedIssues:      result.Truncation.BlockedIssues,
			ActiveAttempts:     result.Truncation.ActiveAttempts,
			ActiveReservations: result.Truncation.ActiveReservations,
			ReviewRequests:     result.Truncation.ReviewRequests,
		},
	}
}

// boardAttemptGatesFromDomain projects attempt gate-progress rows for the
// CLI JSON, the served board API, and the board's semantic ETag payload.
func boardAttemptGatesFromDomain(rows []domain.AttemptGateProgress) []BoardAttemptGates {
	attemptGates := make([]BoardAttemptGates, len(rows))
	for index, item := range rows {
		unmet := make([]BoardUnmetRequirement, len(item.Gates.Unmet))
		for unmetIndex, requirement := range item.Gates.Unmet {
			unmet[unmetIndex] = BoardUnmetRequirement{
				PolicyID: requirement.PolicyID, RequirementKey: requirement.RequirementKey, Reason: requirement.Reason,
			}
		}
		attemptGates[index] = BoardAttemptGates{
			AttemptID: item.AttemptID, IssueID: item.IssueID, IssueDisplayID: item.IssueDisplayID,
			EnforcementPoint:    string(item.Gates.Point),
			SnapshotFingerprint: copyOptionalString(item.Gates.SnapshotFingerprint),
			RequirementCount:    item.Gates.RequirementCount,
			SatisfiedCount:      item.Gates.SatisfiedCount,
			Unmet:               unmet,
		}
	}
	return attemptGates
}

func renderMermaid(result domain.GraphResult) string {
	var builder strings.Builder
	builder.WriteString("```mermaid\n")
	builder.WriteString("graph TD\n")
	nodeIDs := make(map[string]string, len(result.Nodes))
	for index, node := range result.Nodes {
		id := mermaidNodeID(node, index)
		nodeIDs[node.ID] = id
		label := node.DisplayID
		if label == "" {
			label = node.ID
		}
		builder.WriteString(fmt.Sprintf("  %s[\"%s\"]\n", id, escapeMermaidValue(label)))
	}
	for _, edge := range result.Edges {
		sourceID, sourceOK := nodeIDs[edge.SourceIssueID]
		targetID, targetOK := nodeIDs[edge.TargetIssueID]
		if !sourceOK || !targetOK {
			continue
		}
		builder.WriteString(fmt.Sprintf("  %s -->|%s| %s\n", sourceID, escapeMermaidValue(edge.Type), targetID))
	}
	builder.WriteString("```\n")
	return builder.String()
}

func mermaidNodeID(node domain.IssueProjection, index int) string {
	base := node.DisplayID
	if base == "" {
		base = node.ID
	}
	if base == "" {
		return fmt.Sprintf("node%d", index+1)
	}
	var builder strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			builder.WriteRune(r)
		} else {
			builder.WriteRune('_')
		}
	}
	identifier := builder.String()
	if identifier == "" {
		identifier = fmt.Sprintf("node%d", index+1)
	}
	if identifier[0] >= '0' && identifier[0] <= '9' {
		identifier = "n" + identifier
	}
	return identifier
}

func escapeMermaidValue(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	return value
}

func boardTruncationReason(reason *string) *string {
	if reason != nil && (*reason == "node_limit" || *reason == "entry_point_limit") {
		return copyOptionalString(reason)
	}
	return nil
}
