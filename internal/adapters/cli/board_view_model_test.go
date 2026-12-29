package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/domain"
)

func TestBoardReviewLabelsUsePlanningGraphDisplayID(t *testing.T) {
	id := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	board := domain.BoardResult{
		ReviewRequests: []domain.ReviewRequest{{IssueID: id}},
		PlanningGraph: domain.GraphResult{Nodes: []domain.IssueProjection{
			{Issue: domain.Issue{ID: id, DisplayID: "ISSUE-42"}},
		}},
	}
	static := newBoardStaticPageViewModel(board)
	served := newBoardServedPageViewModel(board, servedBoardSearchState{})
	if static.ReviewRequests[0].IssueLabel != "ISSUE-42" || served.ReviewRequests[0].IssueLabel != "ISSUE-42" {
		t.Fatalf("review labels = %q, %q, want ISSUE-42", static.ReviewRequests[0].IssueLabel, served.ReviewRequests[0].IssueLabel)
	}
}

func TestBoardReviewLabelsUseBoardMappingWhenIssueAbsentFromPlanningGraph(t *testing.T) {
	id := "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	board := domain.BoardResult{
		ReviewRequests:  []domain.ReviewRequest{{IssueID: id}},
		PlanningGraph:   domain.GraphResult{Nodes: []domain.IssueProjection{}},
		IssueDisplayIDs: map[string]string{id: "ISSUE-367"},
	}
	static := newBoardStaticPageViewModel(board)
	served := newBoardServedPageViewModel(board, servedBoardSearchState{})
	if static.ReviewRequests[0].IssueLabel != "ISSUE-367" || served.ReviewRequests[0].IssueLabel != "ISSUE-367" {
		t.Fatalf("review labels = %q, %q, want ISSUE-367", static.ReviewRequests[0].IssueLabel, served.ReviewRequests[0].IssueLabel)
	}
}

func TestBoardJSONDoesNotSerializeIssueDisplayIDMapping(t *testing.T) {
	board := domain.BoardResult{
		ReviewRequests:  []domain.ReviewRequest{{IssueID: "issue-367"}},
		IssueDisplayIDs: map[string]string{"issue-367": "ISSUE-367"},
	}
	payload, err := json.Marshal(board)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	text := string(payload)
	if strings.Contains(text, "IssueDisplayIDs") || strings.Contains(text, "issue_display_ids") {
		t.Fatalf("BoardResult JSON unexpectedly contains issue display-ID mapping: %s", text)
	}
}

func TestBoardViewModelShowsTruncationMarkerWhenTruncated(t *testing.T) {
	truncated := true
	now := time.Now().UTC()
	result := domain.BoardResult{
		GeneratedAt: now,
		StatusCounts: []domain.EffectiveStatusCount{
			{EffectiveStatus: domain.EffectiveStatusReady, Count: 5},
		},
		ActiveAttempts:     []domain.ActiveAttemptSummary{},
		ActiveReservations: []domain.Reservation{},
		BlockedIssues:      []domain.IssueProjection{},
		ReviewRequests:     []domain.ReviewRequest{},
		PlanningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{
				{Issue: domain.Issue{ID: "1", DisplayID: "ISSUE-1"}, EffectiveStatus: domain.EffectiveStatusReady},
				{Issue: domain.Issue{ID: "2", DisplayID: "ISSUE-2"}, EffectiveStatus: domain.EffectiveStatusReady},
			},
			Edges:         []domain.GraphEdge{},
			EntryPoints:   []string{"1", "2"},
			BlockingNodes: []string{},
			Summary: domain.GraphSummary{
				NodeCount:         2,
				EdgeCount:         0,
				EntryPointCount:   2,
				BlockingNodeCount: 0,
			},
			Warnings:         []string{},
			Truncated:        truncated,
			TruncationReason: &([]string{"node_limit"}[0]),
		},
	}

	vm := newBoardStaticPageViewModel(result)

	// Asserted on the rendered summary the template actually prints, not on a
	// field, so this fails if the marker stops reaching the page.
	if !strings.Contains(vm.PlanningGraphSummary, "(truncated)") {
		t.Fatalf("planning graph summary = %q, want a (truncated) marker", vm.PlanningGraphSummary)
	}
	if !strings.Contains(vm.PlanningGraphSummary, "2 nodes") {
		t.Fatalf("planning graph summary = %q, want the retained node count", vm.PlanningGraphSummary)
	}
}

func TestBoardViewModelHidesTruncationMarkerWhenNotTruncated(t *testing.T) {
	now := time.Now().UTC()
	result := domain.BoardResult{
		GeneratedAt: now,
		StatusCounts: []domain.EffectiveStatusCount{
			{EffectiveStatus: domain.EffectiveStatusReady, Count: 2},
		},
		ActiveAttempts:     []domain.ActiveAttemptSummary{},
		ActiveReservations: []domain.Reservation{},
		BlockedIssues:      []domain.IssueProjection{},
		ReviewRequests:     []domain.ReviewRequest{},
		PlanningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{
				{Issue: domain.Issue{ID: "1", DisplayID: "ISSUE-1"}, EffectiveStatus: domain.EffectiveStatusReady},
				{Issue: domain.Issue{ID: "2", DisplayID: "ISSUE-2"}, EffectiveStatus: domain.EffectiveStatusReady},
			},
			Edges:         []domain.GraphEdge{},
			EntryPoints:   []string{"1", "2"},
			BlockingNodes: []string{},
			Summary: domain.GraphSummary{
				NodeCount:         2,
				EdgeCount:         0,
				EntryPointCount:   2,
				BlockingNodeCount: 0,
			},
			Warnings:  []string{},
			Truncated: false,
		},
	}

	vm := newBoardStaticPageViewModel(result)

	if strings.Contains(vm.PlanningGraphSummary, "truncated") {
		t.Fatalf("planning graph summary = %q, want no truncation marker", vm.PlanningGraphSummary)
	}
	if !strings.Contains(vm.PlanningGraphSummary, "2 nodes") {
		t.Fatalf("planning graph summary = %q, want the node count", vm.PlanningGraphSummary)
	}
}

func TestBoardServedViewModelShowsTruncationMarkerWhenTruncated(t *testing.T) {
	truncated := true
	now := time.Now().UTC()
	result := domain.BoardResult{
		GeneratedAt: now,
		StatusCounts: []domain.EffectiveStatusCount{
			{EffectiveStatus: domain.EffectiveStatusReady, Count: 5},
		},
		ActiveAttempts:     []domain.ActiveAttemptSummary{},
		ActiveReservations: []domain.Reservation{},
		BlockedIssues:      []domain.IssueProjection{},
		ReviewRequests:     []domain.ReviewRequest{},
		PlanningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{
				{Issue: domain.Issue{ID: "1", DisplayID: "ISSUE-1"}, EffectiveStatus: domain.EffectiveStatusReady},
				{Issue: domain.Issue{ID: "2", DisplayID: "ISSUE-2"}, EffectiveStatus: domain.EffectiveStatusReady},
			},
			Edges:         []domain.GraphEdge{},
			EntryPoints:   []string{"1", "2"},
			BlockingNodes: []string{},
			Summary: domain.GraphSummary{
				NodeCount:         2,
				EdgeCount:         0,
				EntryPointCount:   2,
				BlockingNodeCount: 0,
			},
			Warnings:         []string{},
			Truncated:        truncated,
			TruncationReason: &([]string{"node_limit"}[0]),
		},
	}

	vm := newBoardServedPageViewModel(result, servedBoardSearchState{})

	// Asserted on the rendered summary the template actually prints, not on a
	// field, so this fails if the marker stops reaching the page.
	if !strings.Contains(vm.PlanningGraphSummary, "(truncated)") {
		t.Fatalf("planning graph summary = %q, want a (truncated) marker", vm.PlanningGraphSummary)
	}
	if !strings.Contains(vm.PlanningGraphSummary, "2 nodes") {
		t.Fatalf("planning graph summary = %q, want the retained node count", vm.PlanningGraphSummary)
	}
}

func TestBoardTableFormatShowsTruncationMarkerWhenTruncated(t *testing.T) {
	truncated := true
	now := time.Now().UTC()
	result := domain.BoardResult{
		GeneratedAt: now,
		StatusCounts: []domain.EffectiveStatusCount{
			{EffectiveStatus: domain.EffectiveStatusReady, Count: 5},
		},
		ActiveAttempts:     []domain.ActiveAttemptSummary{},
		ActiveReservations: []domain.Reservation{},
		BlockedIssues:      []domain.IssueProjection{},
		ReviewRequests:     []domain.ReviewRequest{},
		PlanningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{
				{Issue: domain.Issue{ID: "1", DisplayID: "ISSUE-1"}, EffectiveStatus: domain.EffectiveStatusReady},
				{Issue: domain.Issue{ID: "2", DisplayID: "ISSUE-2"}, EffectiveStatus: domain.EffectiveStatusReady},
			},
			Edges:         []domain.GraphEdge{},
			EntryPoints:   []string{"1", "2"},
			BlockingNodes: []string{},
			Summary: domain.GraphSummary{
				NodeCount:         2,
				EdgeCount:         0,
				EntryPointCount:   2,
				BlockingNodeCount: 0,
			},
			Warnings:         []string{},
			Truncated:        truncated,
			TruncationReason: &([]string{"node_limit"}[0]),
		},
	}

	// Asserted on the rendered table, so this fails if writeBoardTable stops
	// printing the docs/06 §7 truncation marker.
	var stdout bytes.Buffer
	cli := New(Services{}, &stdout, nil, nil, nil)
	if err := cli.writeBoardTable(result); err != nil {
		t.Fatalf("writeBoardTable: %v", err)
	}
	if !strings.Contains(stdout.String(), "truncated\ttrue\t(2 retained)") {
		t.Fatalf("table output = %q, want a truncated row with the retained count", stdout.String())
	}

	response := boardResponseFromDomain(result)
	if !response.PlanningGraph.Truncated {
		t.Fatal("expected Truncated to be true in BoardResponse")
	}
	if response.PlanningGraph.RetainedNodeCount != 2 {
		t.Fatalf("expected RetainedNodeCount to be 2, got %d", response.PlanningGraph.RetainedNodeCount)
	}
}

func TestBoardTableFormatHidesTruncationMarkerWhenNotTruncated(t *testing.T) {
	now := time.Now().UTC()
	result := domain.BoardResult{
		GeneratedAt: now,
		StatusCounts: []domain.EffectiveStatusCount{
			{EffectiveStatus: domain.EffectiveStatusReady, Count: 2},
		},
		ActiveAttempts:     []domain.ActiveAttemptSummary{},
		ActiveReservations: []domain.Reservation{},
		BlockedIssues:      []domain.IssueProjection{},
		ReviewRequests:     []domain.ReviewRequest{},
		PlanningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{
				{Issue: domain.Issue{ID: "1", DisplayID: "ISSUE-1"}, EffectiveStatus: domain.EffectiveStatusReady},
				{Issue: domain.Issue{ID: "2", DisplayID: "ISSUE-2"}, EffectiveStatus: domain.EffectiveStatusReady},
			},
			Edges:         []domain.GraphEdge{},
			EntryPoints:   []string{"1", "2"},
			BlockingNodes: []string{},
			Summary: domain.GraphSummary{
				NodeCount:         2,
				EdgeCount:         0,
				EntryPointCount:   2,
				BlockingNodeCount: 0,
			},
			Warnings:  []string{},
			Truncated: false,
		},
	}

	var stdout bytes.Buffer
	cli := New(Services{}, &stdout, nil, nil, nil)
	if err := cli.writeBoardTable(result); err != nil {
		t.Fatalf("writeBoardTable: %v", err)
	}
	if strings.Contains(stdout.String(), "truncated") {
		t.Fatalf("table output = %q, want no truncation row", stdout.String())
	}

	response := boardResponseFromDomain(result)
	if response.PlanningGraph.Truncated {
		t.Fatal("expected Truncated to be false in BoardResponse")
	}
	if response.PlanningGraph.RetainedNodeCount != 2 {
		t.Fatalf("expected RetainedNodeCount to be 2, got %d", response.PlanningGraph.RetainedNodeCount)
	}
}

func TestBoardStaticAndServedViewModelsShareCommonContentAndLinkBehavior(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	reason := "waiting on upstream"
	label := "agent-a"
	board := domain.BoardResult{
		GeneratedAt:  now,
		StatusCounts: []domain.EffectiveStatusCount{{EffectiveStatus: domain.EffectiveStatusInProgress, Count: 1}, {EffectiveStatus: domain.EffectiveStatusBlocked, Count: 1}},
		ActiveAttempts: []domain.ActiveAttemptSummary{{
			AttemptID: "att-1", IssueID: "id-1", IssueDisplayID: "ISSUE-1", IssueTitle: "Active work",
			Kind: domain.AttemptKindWork, SessionLabel: &label, StartedAt: now, LeaseExpiresAt: now.Add(time.Hour),
		}},
		AttemptGates: []domain.AttemptGateProgress{{
			AttemptID: "att-1", IssueID: "id-1", IssueDisplayID: "ISSUE-1",
			Gates: domain.WorkContextGateSummary{
				Point: domain.EnforcementPointCompleteWorkToDone, RequirementCount: 2, SatisfiedCount: 1,
				Unmet: []domain.WorkContextUnmetRequirement{{RequirementKey: "tests", Reason: "missing evidence"}},
			},
		}},
		ActiveReservations: []domain.Reservation{
			{ID: "res-1", IssueID: "id-1", AttemptID: "att-1", Kind: domain.ResourceKindFile, DisplayValue: "a.go", Status: domain.ReservationStatusActive, Version: 1},
			{ID: "res-2", IssueID: "id-9", AttemptID: "att-9", Kind: domain.ResourceKindFile, DisplayValue: "outside.go", Status: domain.ReservationStatusActive, Version: 1},
		},
		BlockedIssues: []domain.IssueProjection{{
			Issue: domain.Issue{ID: "id-2", DisplayID: "ISSUE-2", Title: "Blocked work", BlockedReason: &reason},
		}},
		ReviewRequests: []domain.ReviewRequest{{
			ID: "rev-1", IssueID: "id-3", Status: domain.ReviewRequestStatusOpen, TargetIssueVersion: 2, CreatedAt: now,
		}},
		IssueDisplayIDs: map[string]string{"id-3": "ISSUE-3", "id-9": "ISSUE-9"},
		PlanningGraph: domain.GraphResult{
			Nodes:     []domain.IssueProjection{{Issue: domain.Issue{ID: "id-1", DisplayID: "ISSUE-1"}, EffectiveStatus: domain.EffectiveStatusInProgress}},
			Summary:   domain.GraphSummary{NodeCount: 1},
			Truncated: true,
		},
		Truncation: domain.BoardTruncation{BlockedIssues: true},
	}

	staticVM := newBoardStaticPageViewModel(board)
	servedVM := newBoardServedPageViewModel(board, servedBoardSearchState{})

	if len(staticVM.StatusCounts) != len(servedVM.StatusCounts) || staticVM.ActiveReservationCount != servedVM.ActiveReservationCount {
		t.Fatalf("shared counts mismatch: static=%+v served=%+v", staticVM.StatusCounts, servedVM.StatusCounts)
	}
	if staticVM.PlanningGraphSummary != servedVM.PlanningGraphSummary || staticVM.PlanningGraphMermaid != servedVM.PlanningGraphMermaid {
		t.Fatalf("graph summary/mermaid mismatch")
	}
	if staticVM.BlockedIssuesTruncated != servedVM.BlockedIssuesTruncated || !staticVM.BlockedIssuesTruncated {
		t.Fatalf("truncation flag mismatch: static=%v served=%v", staticVM.BlockedIssuesTruncated, servedVM.BlockedIssuesTruncated)
	}
	if staticVM.ActiveAttempts[0].HasIssueLink || !servedVM.ActiveAttempts[0].HasIssueLink || servedVM.ActiveAttempts[0].IssueHref != "/issues/ISSUE-1" {
		t.Fatalf("attempt link mismatch: static=%+v served=%+v", staticVM.ActiveAttempts[0], servedVM.ActiveAttempts[0])
	}
	if staticVM.BlockedIssues[0].HasIssueLink || !servedVM.BlockedIssues[0].HasIssueLink || servedVM.BlockedIssues[0].IssueHref != "/issues/ISSUE-2" {
		t.Fatalf("blocked link mismatch: static=%+v served=%+v", staticVM.BlockedIssues[0], servedVM.BlockedIssues[0])
	}
	if staticVM.ReviewRequests[0].HasIssueLink || !servedVM.ReviewRequests[0].HasIssueLink || servedVM.ReviewRequests[0].IssueHref != "/issues/ISSUE-3" {
		t.Fatalf("review link mismatch: static=%+v served=%+v", staticVM.ReviewRequests[0], servedVM.ReviewRequests[0])
	}
	if len(staticVM.UnlistedReservations) != 1 || staticVM.UnlistedReservations[0].IssueLabel != "ISSUE-9" || servedVM.UnlistedReservations[0].IssueLabel != "ISSUE-9" {
		t.Fatalf("unlisted reservation mismatch: static=%+v served=%+v", staticVM.UnlistedReservations, servedVM.UnlistedReservations)
	}

	staticHTML, err := renderBoardHTML(board)
	if err != nil {
		t.Fatalf("renderBoardHTML() error = %v", err)
	}
	if strings.Contains(staticHTML, "<script") || strings.Contains(staticHTML, "href=\"/issues/") {
		t.Fatalf("static HTML must remain self-contained without scripts or served links")
	}
	servedHTML, err := renderServedBoardHTML(board)
	if err != nil {
		t.Fatalf("renderServedBoardHTML() error = %v", err)
	}
	for _, want := range []string{`href="/issues/ISSUE-1"`, `href="/issues/ISSUE-2"`, `href="/issues/ISSUE-3"`, "ISSUE-9", "outside.go", "1/2 satisfied", "tests: missing evidence"} {
		if !strings.Contains(servedHTML, want) {
			t.Fatalf("served HTML missing %q", want)
		}
	}
}

func TestBoardViewModelTitlesIncludeProjectNameWhenSet(t *testing.T) {
	projectName := "  Rhizome Demo  "
	blankName := "   "

	boardWithName := domain.BoardResult{ProjectName: &projectName}
	boardBlank := domain.BoardResult{ProjectName: &blankName}
	boardNil := domain.BoardResult{}

	if got := newBoardServedPageViewModel(boardWithName, servedBoardSearchState{}).Title; got != "Rhizome Demo · Overview — Rhizome" {
		t.Fatalf("served board title with project = %q", got)
	}
	if got := newBoardServedPageViewModel(boardBlank, servedBoardSearchState{}).Title; got != "Overview — Rhizome" {
		t.Fatalf("served board title with blank project = %q", got)
	}
	if got := newBoardServedPageViewModel(boardNil, servedBoardSearchState{}).Title; got != "Overview — Rhizome" {
		t.Fatalf("served board title without project = %q", got)
	}
	if got := newBoardStaticPageViewModel(boardWithName).Title; got != "Rhizome status board" {
		t.Fatalf("static board title = %q, want %q", got, "Rhizome status board")
	}

	detailWithName := domain.IssueDetail{
		ProjectName: &projectName,
		Issue:       domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-42"},
	}
	detailBlank := domain.IssueDetail{
		ProjectName: &blankName,
		Issue:       domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayID: "ISSUE-42"},
	}
	detailNoDisplay := domain.IssueDetail{
		Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV"},
	}
	if got := newIssueDetailPageViewModel(detailWithName).Title; got != "ISSUE-42 · Rhizome Demo — Rhizome" {
		t.Fatalf("issue detail title with project = %q", got)
	}
	if got := newIssueDetailPageViewModel(detailBlank).Title; got != "ISSUE-42 — Rhizome" {
		t.Fatalf("issue detail title with blank project = %q", got)
	}
	if got := newIssueDetailPageViewModel(detailNoDisplay).Title; got != "01ARZ3NDEKTSV4RRFFQ69G5FAV — Rhizome" {
		t.Fatalf("issue detail title without display ID = %q", got)
	}
}
