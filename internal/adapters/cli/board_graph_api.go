package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"rhizome-mcp/internal/domain"
)

const defaultBoardGraphMaxNodes = 100

// BoardGraphScope describes the scope metadata returned by GET /api/graph for
// epic and root queries.
type BoardGraphScope struct {
	Kind                  string `json:"kind"`
	RootID                string `json:"root_id"`
	RootDisplayID         string `json:"root_display_id"`
	CrossBoundaryIncoming int    `json:"cross_boundary_incoming"`
	CrossBoundaryOutgoing int    `json:"cross_boundary_outgoing"`
}

// BoardGraphAPIResponse is the bounded, redacted JSON payload returned by
// GET/HEAD /api/graph.
type BoardGraphAPIResponse struct {
	Scope             *BoardGraphScope     `json:"scope,omitempty"`
	RootIssueID       *string              `json:"root_issue_id,omitempty"`
	Nodes             []BoardIssueListItem `json:"nodes"`
	Edges             []domain.GraphEdge   `json:"edges"`
	EntryPoints       []string             `json:"entry_points"`
	BlockingNodes     []string             `json:"blocking_nodes"`
	Summary           domain.GraphSummary  `json:"summary"`
	Truncated         bool                 `json:"truncated"`
	TruncationReason  *string              `json:"truncation_reason,omitempty"`
	RetainedNodeCount int                  `json:"retained_node_count"`
}

type boardGraphRequest struct {
	EpicID           string
	RootID           string
	Depth            *int
	MaxNodes         int
	IncludeTerminal  bool
	IncludeHierarchy bool
	RelationTypes    []domain.RelationType
}

func parseBoardGraphRequest(requestURL *url.URL) (boardGraphRequest, error) {
	req := boardGraphRequest{
		MaxNodes:         defaultBoardGraphMaxNodes,
		IncludeTerminal:  false,
		IncludeHierarchy: true,
	}
	if requestURL == nil {
		return req, nil
	}
	values, err := url.ParseQuery(requestURL.RawQuery)
	if err != nil {
		return boardGraphRequest{}, fmt.Errorf("invalid query string")
	}
	for key := range values {
		switch key {
		case "epic", "root", "depth", "max_nodes",
			"include_terminal", "include_hierarchy", "relation_type":
			continue
		default:
			return boardGraphRequest{}, fmt.Errorf("unsupported parameter: %s", key)
		}
	}

	singleValue := func(key string) (string, bool, error) {
		raw, exists := values[key]
		if !exists {
			return "", false, nil
		}
		if len(raw) > 1 {
			return "", false, fmt.Errorf("duplicate parameter: %s", key)
		}
		return strings.TrimSpace(raw[0]), true, nil
	}

	if raw, ok, err := singleValue("epic"); err != nil {
		return boardGraphRequest{}, err
	} else if ok {
		if raw == "" {
			return boardGraphRequest{}, fmt.Errorf("invalid epic")
		}
		identifier, err := domain.ParseIssueIdentifier(raw)
		if err != nil {
			return boardGraphRequest{}, fmt.Errorf("invalid epic")
		}
		req.EpicID = identifier.Value
	}
	if raw, ok, err := singleValue("root"); err != nil {
		return boardGraphRequest{}, err
	} else if ok {
		if raw == "" {
			return boardGraphRequest{}, fmt.Errorf("invalid root")
		}
		identifier, err := domain.ParseIssueIdentifier(raw)
		if err != nil {
			return boardGraphRequest{}, fmt.Errorf("invalid root")
		}
		req.RootID = identifier.Value
	}
	if req.EpicID != "" && req.RootID != "" {
		return boardGraphRequest{}, fmt.Errorf("epic and root are mutually exclusive")
	}

	if raw, ok, err := singleValue("depth"); err != nil {
		return boardGraphRequest{}, err
	} else if ok {
		if raw == "" {
			return boardGraphRequest{}, fmt.Errorf("invalid depth")
		}
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > domain.MaxGraphDepth {
			return boardGraphRequest{}, fmt.Errorf("invalid depth")
		}
		req.Depth = &parsed
	}
	if raw, ok, err := singleValue("max_nodes"); err != nil {
		return boardGraphRequest{}, err
	} else if ok {
		if raw == "" {
			return boardGraphRequest{}, fmt.Errorf("invalid max_nodes")
		}
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > domain.MaxGraphNodes {
			return boardGraphRequest{}, fmt.Errorf("invalid max_nodes")
		}
		req.MaxNodes = parsed
	}
	if raw, ok, err := singleValue("include_terminal"); err != nil {
		return boardGraphRequest{}, err
	} else if ok {
		parsed, valid := parseBoardIssueListBool(raw)
		if !valid {
			return boardGraphRequest{}, fmt.Errorf("invalid include_terminal")
		}
		req.IncludeTerminal = parsed
	}
	if raw, ok, err := singleValue("include_hierarchy"); err != nil {
		return boardGraphRequest{}, err
	} else if ok {
		parsed, valid := parseBoardIssueListBool(raw)
		if !valid {
			return boardGraphRequest{}, fmt.Errorf("invalid include_hierarchy")
		}
		req.IncludeHierarchy = parsed
	}

	seenRelationTypes := make(map[domain.RelationType]struct{})
	for _, raw := range values["relation_type"] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return boardGraphRequest{}, fmt.Errorf("invalid relation_type")
		}
		relationType := domain.RelationType(trimmed)
		if !relationType.Valid() {
			return boardGraphRequest{}, fmt.Errorf("invalid relation_type: %s", trimmed)
		}
		if _, exists := seenRelationTypes[relationType]; exists {
			return boardGraphRequest{}, fmt.Errorf("duplicate parameter: relation_type")
		}
		seenRelationTypes[relationType] = struct{}{}
		req.RelationTypes = append(req.RelationTypes, relationType)
	}

	return req, nil
}

func boardGraphItemsFromProjections(nodes []domain.IssueProjection) []BoardIssueListItem {
	items := make([]BoardIssueListItem, len(nodes))
	for i, node := range nodes {
		items[i] = boardIssueListItemFromDomain(node)
	}
	return items
}

func buildUnscopedGraphAPIResponse(graph domain.GraphResult, req boardGraphRequest) BoardGraphAPIResponse {
	nodesByID := make(map[string]domain.IssueProjection, len(graph.Nodes))
	for _, node := range graph.Nodes {
		nodesByID[node.ID] = node
	}
	edges := make([]domain.GraphEdge, 0, len(graph.Edges))
	for _, edge := range graph.Edges {
		if !filterGraphEdgesByScope(edge, req.IncludeHierarchy, req.RelationTypes) {
			continue
		}
		edges = append(edges, edge)
	}
	blocking := make(map[string]struct{})
	for _, edge := range edges {
		if edge.Type == string(domain.RelationTypeBlocks) {
			if node, found := nodesByID[edge.SourceIssueID]; found && node.Status != domain.StatusDone && node.Status != domain.StatusCancelled {
				blocking[edge.SourceIssueID] = struct{}{}
			}
		}
	}
	blockingNodes := make([]string, 0, len(blocking))
	for _, node := range graph.Nodes {
		if _, exists := blocking[node.ID]; exists {
			blockingNodes = append(blockingNodes, node.ID)
		}
	}
	entryPoints := make([]string, len(graph.EntryPoints))
	copy(entryPoints, graph.EntryPoints)
	items := boardGraphItemsFromProjections(graph.Nodes)
	return BoardGraphAPIResponse{
		Nodes:         items,
		Edges:         edges,
		EntryPoints:   entryPoints,
		BlockingNodes: blockingNodes,
		Summary: domain.GraphSummary{
			NodeCount:         len(items),
			EdgeCount:         len(edges),
			EntryPointCount:   graph.Summary.EntryPointCount,
			BlockingNodeCount: len(blockingNodes),
		},
		Truncated:         graph.Truncated,
		TruncationReason:  boardTruncationReason(graph.TruncationReason),
		RetainedNodeCount: len(items),
	}
}

func writeGraphJSONError(w http.ResponseWriter, method string, statusCode int, message string) {
	payload, err := json.Marshal(map[string]string{"error": message})
	if err != nil {
		payload = []byte(`{"error":"invalid graph request"}`)
	}
	writeBoardHTTPResponse(w, statusCode, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func serveGraphAPI(w http.ResponseWriter, method string, boardService BoardHTTPService, ctx context.Context, requestURL *url.URL, ifNoneMatch string) {
	provider, ok := boardService.(BoardGraphProvider)
	if !ok {
		writeGraphJSONError(w, method, http.StatusServiceUnavailable, "graph unavailable")
		return
	}
	req, err := parseBoardGraphRequest(requestURL)
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "invalid graph request"
		}
		writeGraphJSONError(w, method, http.StatusBadRequest, message)
		return
	}

	var response BoardGraphAPIResponse
	if req.EpicID == "" && req.RootID == "" {
		includeReview := true
		includeRelated := slices.Contains(req.RelationTypes, domain.RelationTypeRelatedTo)
		graph, err := provider.GetPlanningGraph(ctx, domain.GetPlanningGraphInput{
			Depth:           req.Depth,
			MaxNodes:        &req.MaxNodes,
			IncludeReview:   &includeReview,
			IncludeRelated:  &includeRelated,
			IncludeTerminal: &req.IncludeTerminal,
		})
		if err != nil {
			writeGraphProviderError(w, method, err)
			return
		}
		response = buildUnscopedGraphAPIResponse(graph, req)
	} else {
		maxBaseNodes := domain.MaxGraphNodes
		includeReview := true
		includeRelated := len(req.RelationTypes) == 0 || slices.Contains(req.RelationTypes, domain.RelationTypeRelatedTo)
		baseGraph, err := provider.GetPlanningGraph(ctx, domain.GetPlanningGraphInput{
			MaxNodes:        &maxBaseNodes,
			IncludeReview:   &includeReview,
			IncludeRelated:  &includeRelated,
			IncludeTerminal: &req.IncludeTerminal,
		})
		if err != nil {
			writeGraphProviderError(w, method, err)
			return
		}
		maxNodes := req.MaxNodes
		scoped, err := assembleScopedGraph(ctx, provider, baseGraph.Edges, scopedGraphOptions{
			EpicID:           req.EpicID,
			RootID:           req.RootID,
			Depth:            req.Depth,
			MaxNodes:         &maxNodes,
			RelationTypes:    req.RelationTypes,
			IncludeHierarchy: req.IncludeHierarchy,
			IncludeTerminal:  req.IncludeTerminal,
		})
		if err != nil {
			writeGraphProviderError(w, method, err)
			return
		}
		items := boardGraphItemsFromProjections(scoped.Nodes)
		edges := scoped.IntraEdges
		if edges == nil {
			edges = []domain.GraphEdge{}
		}
		entryPoints := scoped.EntryPoints
		if entryPoints == nil {
			entryPoints = []string{}
		}
		blockingNodes := scoped.BlockingNodes
		if blockingNodes == nil {
			blockingNodes = []string{}
		}
		rootID := scoped.RootIssue.ID
		response = BoardGraphAPIResponse{
			Scope: &BoardGraphScope{
				Kind:                  scoped.Kind,
				RootID:                rootID,
				RootDisplayID:         scoped.RootIssue.DisplayID,
				CrossBoundaryIncoming: scoped.CrossBoundaryIncoming,
				CrossBoundaryOutgoing: scoped.CrossBoundaryOutgoing,
			},
			RootIssueID:   &rootID,
			Nodes:         items,
			Edges:         edges,
			EntryPoints:   entryPoints,
			BlockingNodes: blockingNodes,
			Summary: domain.GraphSummary{
				NodeCount:         len(items),
				EdgeCount:         len(edges),
				EntryPointCount:   len(entryPoints),
				BlockingNodeCount: len(blockingNodes),
			},
			Truncated:         scoped.Truncated,
			TruncationReason:  scoped.TruncationReason,
			RetainedNodeCount: len(items),
		}
	}

	payload, err := json.Marshal(response)
	if err != nil {
		writeGraphJSONError(w, method, http.StatusInternalServerError, "internal server error")
		return
	}
	etag := semanticETag(payload)
	if etagMatches(ifNoneMatch, etag) {
		w.Header().Set("ETag", etag)
		writeBoardHTTPResponse(w, http.StatusNotModified, "application/json; charset=utf-8", nil, false)
		return
	}
	w.Header().Set("ETag", etag)
	writeBoardHTTPResponse(w, http.StatusOK, "application/json; charset=utf-8", payload, method != http.MethodHead)
}

func writeGraphProviderError(w http.ResponseWriter, method string, err error) {
	var valErr scopedGraphValidationError
	if errors.As(err, &valErr) {
		writeGraphJSONError(w, method, http.StatusBadRequest, valErr.Error())
		return
	}
	var domainErr *domain.Error
	if errors.As(err, &domainErr) {
		switch domainErr.Code {
		case domain.CodeIssueNotFound:
			writeGraphJSONError(w, method, http.StatusNotFound, "issue not found")
			return
		case domain.CodeInvalidArgument, domain.CodeIssueArchived:
			message := strings.TrimSpace(domainErr.Message)
			if message == "" {
				message = "invalid graph request"
			}
			writeGraphJSONError(w, method, http.StatusBadRequest, message)
			return
		}
	}
	writeGraphJSONError(w, method, http.StatusInternalServerError, "internal server error")
}
