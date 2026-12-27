package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/domain"
)

func TestRenderBoardHTMLCoverage(t *testing.T) {
	fixedAt := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	result := domain.BoardResult{
		GeneratedAt: fixedAt,
		StatusCounts: []domain.EffectiveStatusCount{
			{EffectiveStatus: domain.EffectiveStatusOpen, Count: 2},
			{EffectiveStatus: domain.EffectiveStatusReady, Count: 3},
			{EffectiveStatus: domain.EffectiveStatusBlocked, Count: 1},
			{EffectiveStatus: domain.EffectiveStatusReview, Count: 4},
			{EffectiveStatus: domain.EffectiveStatusDone, Count: 7},
			{EffectiveStatus: domain.EffectiveStatusCancelled, Count: 1},
			{EffectiveStatus: domain.EffectiveStatusInProgress, Count: 2},
		},
		ActiveAttempts: []domain.ActiveAttemptSummary{
			{AttemptID: "attempt-work", IssueID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", IssueDisplayID: "ISSUE-100", IssueTitle: "Implement export", Kind: domain.AttemptKindWork, SessionLabel: strPtr("session-a"), StartedAt: fixedAt, LeaseExpiresAt: fixedAt.Add(15 * time.Minute)},
			{AttemptID: "attempt-review", IssueID: "01ARZ3NDEKTSV4RRFFQ69G5FAV2", IssueDisplayID: "ISSUE-101", IssueTitle: "Review export", Kind: domain.AttemptKindReview, StartedAt: fixedAt.Add(2 * time.Minute), LeaseExpiresAt: fixedAt.Add(20 * time.Minute)},
		},
		ActiveReservations: []domain.Reservation{
			{ID: "reservation-1", IssueID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", AttemptID: "attempt-work", Kind: domain.ResourceKindFile, DisplayValue: "src/<script>alert(4)</script>.go", Status: domain.ReservationStatusActive},
		},
		BlockedIssues: []domain.IssueProjection{{
			Issue:           domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV3", DisplayID: "ISSUE-120", Title: "Blocked by dependency", Status: domain.StatusBlocked, BlockedReason: strPtr("Waiting on umbrella issue")},
			EffectiveStatus: domain.EffectiveStatusBlocked,
		}},
		ReviewRequests: []domain.ReviewRequest{{
			ID:                 "review-1",
			IssueID:            "01ARZ3NDEKTSV4RRFFQ69G5FAV4",
			Status:             domain.ReviewRequestStatusOpen,
			TargetIssueVersion: 4,
			CreatedAt:          fixedAt.Add(5 * time.Minute),
		}},
		PlanningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{
				{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV5", DisplayID: "ISSUE-200", Title: "Root", Status: domain.StatusReady}, EffectiveStatus: domain.EffectiveStatusReady},
				{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV6", DisplayID: "ISSUE-201", Title: "Blocked child", Status: domain.StatusBlocked}, EffectiveStatus: domain.EffectiveStatusBlocked},
				{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV7", DisplayID: "ISSUE-202", Title: "Review child", Status: domain.StatusReview}, EffectiveStatus: domain.EffectiveStatusReview},
				{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV8", Title: "Done child", Status: domain.StatusDone}, EffectiveStatus: domain.EffectiveStatusDone},
				{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV9", DisplayID: "ISSUE-204", Title: "In progress child", Status: domain.StatusReady}, EffectiveStatus: domain.EffectiveStatusInProgress},
				{Issue: domain.Issue{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV10", DisplayID: "ISSUE-205", Title: "Open child", Status: domain.StatusOpen}, EffectiveStatus: domain.EffectiveStatusOpen},
			},
			Edges: []domain.GraphEdge{
				{SourceIssueID: "01ARZ3NDEKTSV4RRFFQ69G5FAV5", TargetIssueID: "01ARZ3NDEKTSV4RRFFQ69G5FAV6", Type: "blocks"},
				{SourceIssueID: "01ARZ3NDEKTSV4RRFFQ69G5FAV5", TargetIssueID: "01ARZ3NDEKTSV4RRFFQ69G5FAV7", Type: "contains"},
			},
			EntryPoints:      []string{"01ARZ3NDEKTSV4RRFFQ69G5FAV5"},
			BlockingNodes:    []string{"01ARZ3NDEKTSV4RRFFQ69G5FAV6"},
			Summary:          domain.GraphSummary{NodeCount: 6, EdgeCount: 2, EntryPointCount: 1, BlockingNodeCount: 1},
			Truncated:        true,
			TruncationReason: strPtr("too many nodes"),
		},
	}

	t.Run("static board", func(t *testing.T) {
		html, err := renderBoardHTML(result)
		if err != nil {
			t.Fatalf("renderBoardHTML: %v", err)
		}
		for _, want := range []string{"Rhizome status board", "Status counts", "ISSUE-120", "Waiting on umbrella issue", "attempt-work", "file: src/&lt;script&gt;alert(4)&lt;/script&gt;.go", "1 active resource reservation,"} {
			if !strings.Contains(html, want) {
				t.Fatalf("static board missing %q:\n%s", want, html)
			}
		}
		if strings.Contains(html, "/issues/") {
			t.Fatalf("static board unexpectedly contained issue route: %s", html)
		}
		if strings.Contains(html, "data-board-search-form") || strings.Contains(html, "board-bootstrap") {
			t.Fatalf("static board unexpectedly included served-only UI/scripts: %s", html)
		}
		if strings.Contains(html, "<script>alert(4)</script>") {
			t.Fatalf("static board rendered raw script-like reservation display value: %s", html)
		}
		reviewRow := tableRowFor(t, html, "attempt-review")
		if strings.Count(reviewRow, "—") != 3 {
			t.Fatalf("attempt-review row should show the empty placeholder for session label, reservations, and gates, got: %s", reviewRow)
		}
		if strings.Contains(reviewRow, "<li>") {
			t.Fatalf("attempt-review has no reservations and should render no <li>: %s", reviewRow)
		}
		workRow := tableRowFor(t, html, "attempt-work")
		if !strings.Contains(workRow, "<li>file: src/&lt;script&gt;alert(4)&lt;/script&gt;.go</li>") {
			t.Fatalf("attempt-work row missing its grouped reservation: %s", workRow)
		}
	})

	t.Run("static snapshot contract", func(t *testing.T) {
		nonUTC := time.FixedZone("UTC+2", 2*3600)
		nonUTCResult := result
		nonUTCResult.GeneratedAt = time.Date(2026, 8, 6, 14, 0, 0, 0, nonUTC)
		nonUTCResult.ActiveAttempts = []domain.ActiveAttemptSummary{
			{
				AttemptID:      "attempt-work",
				IssueID:        "01ARZ3NDEKTSV4RRFFQ69G5FAV",
				IssueDisplayID: "ISSUE-100",
				IssueTitle:     "Implement export",
				Kind:           domain.AttemptKindWork,
				StartedAt:      time.Date(2026, 8, 6, 14, 1, 0, 0, nonUTC),
				LeaseExpiresAt: time.Date(2026, 8, 6, 14, 16, 0, 0, nonUTC),
			},
		}
		nonUTCResult.ReviewRequests = []domain.ReviewRequest{{
			ID:                 "review-1",
			IssueID:            "01ARZ3NDEKTSV4RRFFQ69G5FAV4",
			Status:             domain.ReviewRequestStatusOpen,
			TargetIssueVersion: 4,
			CreatedAt:          time.Date(2026, 8, 6, 14, 5, 0, 0, nonUTC),
		}}

		html, err := renderBoardHTML(nonUTCResult)
		if err != nil {
			t.Fatalf("renderBoardHTML: %v", err)
		}
		for _, want := range []string{
			`<body class="board-snapshot">`,
			`<header class="snapshot-header">`,
			`<main>`,
			`id="theme-system"`,
			`id="theme-light"`,
			`id="theme-dark"`,
			`url(#board-arrow)`,
			`<details>`,
			`Mermaid source`,
			`Generated 2026-08-06T12:00:00Z`,
			`2026-08-06T12:01:00Z`,
			`2026-08-06T12:16:00Z`,
			`2026-08-06T12:05:00Z`,
		} {
			if !strings.Contains(html, want) {
				t.Fatalf("static snapshot missing %q", want)
			}
		}
		for _, forbidden := range []string{
			"<script",
			"localStorage",
			"<form",
			"/issues/",
			"http://",
			"https://",
			`<link rel="stylesheet"`,
		} {
			if strings.Contains(html, forbidden) {
				t.Fatalf("static snapshot unexpectedly contained %q", forbidden)
			}
		}
		styleStart := strings.Index(html, "<style>")
		styleEnd := strings.Index(html, "</style>")
		if styleStart < 0 || styleEnd <= styleStart {
			t.Fatalf("static snapshot missing inline <style> block")
		}
		style := html[styleStart:styleEnd]
		tokensIdx := strings.Index(style, "--canvas:")
		boardCSSIdx := strings.Index(style, ".theme-controls {")
		snapshotCSSIdx := strings.Index(style, "body.board-snapshot {")
		printIdx := strings.Index(style, "@media print {")
		if tokensIdx < 0 || boardCSSIdx <= tokensIdx || snapshotCSSIdx <= boardCSSIdx || printIdx <= snapshotCSSIdx {
			t.Fatalf("inline stylesheet order mismatch: tokens=%d board=%d snapshot=%d print=%d", tokensIdx, boardCSSIdx, snapshotCSSIdx, printIdx)
		}
	})

	t.Run("served board", func(t *testing.T) {
		html, err := renderServedBoardHTML(result)
		if err != nil {
			t.Fatalf("renderServedBoardHTML: %v", err)
		}
		for _, want := range []string{"data-board-main", "Search", "data-board-search-form", "board-search-query", "ISSUE-100", "ISSUE-120", "ISSUE-200", "ISSUE-201", "(truncated)", "href=\"/issues/ISSUE-200\"", "href=\"/issues/ISSUE-201\"", "href=\"/issues/ISSUE-100\"", "1 active resource reservation,"} {
			if !strings.Contains(html, want) {
				t.Fatalf("served board missing %q:\n%s", want, html)
			}
		}
		for _, node := range []struct {
			status string
			title  string
			glyph  string
		}{
			{"blocked", "Blocked child", `d="m6 18 12-12"`},
			{"review", "Review child", `d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7S2 12 2 12Z"`},
			{"done", "Done child", `d="m8 12 3 3 5-6"`},
			{"in-progress", "In progress child", `d="M12 5.5a6.5 6.5 0 0 1 0 13Z"`},
			{"open", "Open child", `stroke-dasharray="2 4.28"`},
		} {
			groupStart := `<g class="graph-status-` + node.status + `">`
			_, rest, found := strings.Cut(html, groupStart)
			if !found {
				t.Fatalf("served board SVG missing node group %q", groupStart)
			}
			group, _, closed := strings.Cut(rest, "</g>")
			if !closed || !strings.Contains(group, "<rect x=") || !strings.Contains(group, node.title) || !strings.Contains(group, node.glyph) {
				t.Fatalf("served board SVG node %q missing rectangle, title, or glyph: %s", node.status, group)
			}
		}
		if !strings.Contains(html, `<a href="/issues/ISSUE-100"`) {
			t.Fatalf("served board failed to link active attempt issue display ID: %s", html)
		}
		if !strings.Contains(html, `<a href="/issues/ISSUE-120"`) {
			t.Fatalf("served board failed to link blocked issue display ID: %s", html)
		}
		if !strings.Contains(html, `aria-label="ISSUE-200"`) {
			t.Fatalf("served board SVG anchor missing aria-label: %s", html)
		}
		if !strings.Contains(html, `href="/issues/ISSUE-101"`) {
			t.Fatalf("served board review request link missing fallback display ID: %s", html)
		}
		if strings.Contains(html, "<script>alert(4)</script>") {
			t.Fatalf("served board rendered raw script-like reservation display value: %s", html)
		}
		workRow := tableRowFor(t, html, "attempt-work")
		if !strings.Contains(workRow, "<li>file: src/&lt;script&gt;alert(4)&lt;/script&gt;.go</li>") {
			t.Fatalf("served board attempt-work row missing its grouped reservation: %s", workRow)
		}
		reviewRow := tableRowFor(t, html, "attempt-review")
		if strings.Contains(reviewRow, "<li>") {
			t.Fatalf("served board attempt-review has no reservations and should render no <li>: %s", reviewRow)
		}
	})
}

func TestBoardRendersReservationsForAttemptsOutsideBound(t *testing.T) {
	now := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	result := domain.BoardResult{
		GeneratedAt:     now,
		ActiveAttempts:  []domain.ActiveAttemptSummary{{AttemptID: "visible-attempt", IssueID: "visible-issue", IssueDisplayID: "ISSUE-1"}},
		IssueDisplayIDs: map[string]string{"other-issue": "ISSUE-2"},
		ActiveReservations: []domain.Reservation{
			{ID: "outside-reservation", AttemptID: "other-attempt", IssueID: "other-issue", Kind: domain.ResourceKindFile, DisplayValue: "outside/<script>.go"},
			{AttemptID: "other-attempt", IssueID: "other-issue", Kind: domain.ResourceKindGlob, DisplayValue: "outside/**"},
			{AttemptID: "visible-attempt", IssueID: "visible-issue", Kind: domain.ResourceKindFile, DisplayValue: "visible.go"},
		},
	}
	response := boardResponseFromDomain(result)
	if response.ActiveReservations[0].IssueDisplayID != "ISSUE-2" || response.ActiveReservations[2].IssueDisplayID != "ISSUE-1" {
		t.Errorf("reservation issue display IDs = %+v", response.ActiveReservations)
	}
	jsonOutput, err := json.Marshal(response)
	if err != nil || !strings.Contains(string(jsonOutput), `"issue_display_id":"ISSUE-2"`) {
		t.Errorf("JSON omits issue display ID: %s, error = %v", jsonOutput, err)
	}
	var output bytes.Buffer
	if err := New(Services{}, &output, nil, nil, nil).writeBoardTable(result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "outside-reservation\tISSUE-2\tother-attempt") {
		t.Errorf("table omits issue display ID for reservation outside attempt page: %s", output.String())
	}
	for name, render := range map[string]func(domain.BoardResult) (string, error){"static": renderBoardHTML, "served": renderServedBoardHTML} {
		t.Run(name, func(t *testing.T) {
			html, err := render(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"other-attempt", "outside/&lt;script&gt;.go", "outside/**", "visible.go"} {
				if !strings.Contains(html, want) {
					t.Errorf("missing %q in board", want)
				}
			}
			if strings.Contains(html, "outside/<script>.go") {
				t.Fatal("unescaped reservation path in board")
			}
		})
	}
}

func reservationReleaseReasonPtr(value domain.ReservationReleaseReason) *domain.ReservationReleaseReason {
	return &value
}

// tableRowFor returns the <tr>...</tr> segment containing marker, for
// asserting on one board table row's full content without over-matching
// against the rest of the page.
func tableRowFor(t *testing.T, html, marker string) string {
	t.Helper()
	index := strings.Index(html, marker)
	if index < 0 {
		t.Fatalf("marker %q not found in html", marker)
	}
	rowStart := strings.LastIndex(html[:index], "<tr>")
	if rowStart < 0 {
		t.Fatalf("no <tr> before marker %q", marker)
	}
	rowEnd := strings.Index(html[index:], "</tr>")
	if rowEnd < 0 {
		t.Fatalf("no </tr> after marker %q", marker)
	}
	return html[rowStart : index+rowEnd+len("</tr>")]
}

func TestEffectiveStatusForIssueUsesSnapshotAndOperationTimeNeverWallClockOrHistory(t *testing.T) {
	now := time.Now()
	issue := domain.Issue{ID: "issue-1", Status: domain.StatusReady}
	tests := []struct {
		name   string
		detail domain.IssueDetail
		want   domain.EffectiveStatus
	}{
		{
			name:   "matching root fast path",
			detail: domain.IssueDetail{Issue: issue, RootIssueProjection: &domain.IssueProjection{Issue: issue, EffectiveStatus: domain.EffectiveStatusInProgress}, LatestAttempt: &domain.WorkAttempt{Status: domain.AttemptStatusCompleted}},
			want:   domain.EffectiveStatusInProgress,
		},
		{
			name:   "missing root uses live status",
			detail: domain.IssueDetail{Issue: issue, LiveEffectiveStatus: domain.EffectiveStatusInProgress},
			want:   domain.EffectiveStatusInProgress,
		},
		{
			name:   "invalid root falls back to live status",
			detail: domain.IssueDetail{Issue: issue, RootIssueProjection: &domain.IssueProjection{Issue: issue, EffectiveStatus: domain.EffectiveStatus("invalid")}, LiveEffectiveStatus: domain.EffectiveStatusInProgress},
			want:   domain.EffectiveStatusInProgress,
		},
		{
			name:   "mismatched root falls back to matching graph node",
			detail: domain.IssueDetail{Issue: issue, RootIssueProjection: &domain.IssueProjection{Issue: domain.Issue{ID: "other"}, EffectiveStatus: domain.EffectiveStatusBlocked}, Graph: domain.GraphResult{Nodes: []domain.IssueProjection{{Issue: issue, EffectiveStatus: domain.EffectiveStatusInProgress}}}},
			want:   domain.EffectiveStatusInProgress,
		},
		{
			name:   "unexpired LatestAttempt alone never triggers wall-clock in_progress",
			detail: domain.IssueDetail{Issue: issue, LatestAttempt: &domain.WorkAttempt{Status: domain.AttemptStatusActive, LeaseExpiresAt: now.Add(time.Hour)}},
			want:   domain.EffectiveStatusReady,
		},
		{
			name:   "completed attempt falls back to stored status",
			detail: domain.IssueDetail{Issue: issue, LatestAttempt: &domain.WorkAttempt{Status: domain.AttemptStatusCompleted, LeaseExpiresAt: now.Add(time.Hour)}},
			want:   domain.EffectiveStatusReady,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EffectiveStatusForIssue(tt.detail); got != tt.want {
				t.Fatalf("effective status = %q, want %q", got, tt.want)
			}
		})
	}

	// HTML rendering uses precomputed LiveEffectiveStatus even without root projection or attempt history.
	archivedAt := time.Date(2026, 8, 6, 14, 0, 0, 0, time.UTC)
	outOfWindow := domain.IssueDetail{
		Issue:               domain.Issue{ID: "issue-2", DisplayID: "ISSUE-2", Title: "Out of window", Status: domain.StatusReady, Type: domain.TypeTask, Priority: domain.PriorityMedium, Version: 1, CreatedAt: archivedAt, UpdatedAt: archivedAt},
		LiveEffectiveStatus: domain.EffectiveStatusInProgress,
	}
	html, err := renderIssueDetailHTML(outOfWindow)
	if err != nil {
		t.Fatalf("renderIssueDetailHTML(outOfWindow): %v", err)
	}
	if !strings.Contains(html, "Effective status: in_progress") {
		t.Fatalf("out-of-window active HTML missing effective status in_progress:\n%s", html)
	}
	archived := domain.IssueDetail{
		Issue:               domain.Issue{ID: "issue-3", DisplayID: "ISSUE-3", Title: "Archived", Status: domain.StatusDone, Type: domain.TypeTask, Priority: domain.PriorityLow, Version: 2, CreatedAt: archivedAt, UpdatedAt: archivedAt, ArchivedAt: &archivedAt},
		LiveEffectiveStatus: domain.EffectiveStatusDone,
	}
	archivedHTML, err := renderIssueDetailHTML(archived)
	if err != nil {
		t.Fatalf("renderIssueDetailHTML(archived): %v", err)
	}
	if !strings.Contains(archivedHTML, "Effective status: done") {
		t.Fatalf("archived HTML missing effective status done:\n%s", archivedHTML)
	}
}

func TestAssembleIssueDetailToHTMLFallbackScenarios(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	archivedAt := now.Add(-time.Hour)
	issueA := domain.Issue{
		ID:        "01ARZ3NDEKTSV4RRFFQ69G5FA1",
		DisplayID: "ISSUE-1",
		Title:     "Requested issue A",
		Status:    domain.StatusReady,
		Type:      domain.TypeTask,
		Priority:  domain.PriorityMedium,
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	issueB := domain.Issue{
		ID:        "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		DisplayID: "ISSUE-2",
		Title:     "Foreign root B",
		Status:    domain.StatusDone,
		Type:      domain.TypeTask,
		Priority:  domain.PriorityMedium,
		Version:   2,
		CreatedAt: now,
		UpdatedAt: now,
	}
	archived := domain.Issue{
		ID:         "01ARZ3NDEKTSV4RRFFQ69G5FA3",
		DisplayID:  "ISSUE-3",
		Title:      "Archived issue",
		Status:     domain.StatusDone,
		Type:       domain.TypeTask,
		Priority:   domain.PriorityLow,
		Version:    2,
		CreatedAt:  now,
		UpdatedAt:  now,
		ArchivedAt: &archivedAt,
	}
	rootB := issueB.ID
	rootArchived := archived.ID

	tests := []struct {
		name        string
		issue       domain.Issue
		graph       domain.GraphResult
		wantContain []string
		wantAbsent  []string
		wantRootArc bool
	}{
		{
			name:  "nil root id with matching active node renders in_progress",
			issue: issueA,
			graph: domain.GraphResult{
				RootIssueID: nil,
				Nodes:       []domain.IssueProjection{{Issue: issueA, EffectiveStatus: domain.EffectiveStatusInProgress}},
			},
			wantContain: []string{"Effective status: in_progress"},
			wantAbsent:  []string{"Effective status: ready"},
		},
		{
			name:  "foreign done root only renders ready for requested issue A and keeps root link",
			issue: issueA,
			graph: domain.GraphResult{
				RootIssueID: &rootB,
				Nodes:       []domain.IssueProjection{{Issue: issueB, EffectiveStatus: domain.EffectiveStatusDone}},
			},
			wantContain: []string{"Effective status: ready", "ISSUE-2"},
			wantAbsent:  []string{"Effective status: done"},
		},
		{
			name:  "foreign done root with matching active node renders in_progress",
			issue: issueA,
			graph: domain.GraphResult{
				RootIssueID: &rootB,
				Nodes: []domain.IssueProjection{
					{Issue: issueB, EffectiveStatus: domain.EffectiveStatusDone},
					{Issue: issueA, EffectiveStatus: domain.EffectiveStatusInProgress},
				},
			},
			wantContain: []string{"Effective status: in_progress"},
			wantAbsent:  []string{"Effective status: done", "Effective status: ready"},
		},
		{
			name:  "archived done issue with empty graph renders done and keeps archived root",
			issue: archived,
			graph: domain.GraphResult{
				RootIssueID: &rootArchived,
				Nodes:       []domain.IssueProjection{},
			},
			wantContain: []string{"Effective status: done"},
			wantRootArc: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			detail, err := domain.AssembleIssueDetail(tt.issue, tt.graph, domain.IssueActivity{}, nil, false, domain.WorkContextGateSummary{})
			if err != nil {
				t.Fatalf("AssembleIssueDetail() error = %v", err)
			}
			if tt.wantRootArc && (detail.RootIssueProjection == nil || detail.RootIssueProjection.ArchivedAt == nil || !detail.RootIssueProjection.ArchivedAt.Equal(archivedAt)) {
				t.Fatalf("RootIssueProjection.ArchivedAt = %#v, want %v", detail.RootIssueProjection, archivedAt)
			}
			html, err := renderIssueDetailHTML(detail)
			if err != nil {
				t.Fatalf("renderIssueDetailHTML() error = %v", err)
			}
			for _, want := range tt.wantContain {
				if !strings.Contains(html, want) {
					t.Fatalf("rendered HTML missing %q:\n%s", want, html)
				}
			}
			for _, absent := range tt.wantAbsent {
				if strings.Contains(html, absent) {
					t.Fatalf("rendered HTML unexpectedly contains %q:\n%s", absent, html)
				}
			}
		})
	}
}

func TestRenderIssueDetailHTMLCoverage(t *testing.T) {
	issueID := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	rootID := "01ARZ3NDEKTSV4RRFFQ69G5FAV2"
	rootGraphID := "01ARZ3NDEKTSV4RRFFQ69G5FAV3"
	fixedAt := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	archivedAt := fixedAt.Add(2 * time.Hour)
	richDetail := domain.IssueDetail{
		Issue: domain.Issue{
			ID:                 issueID,
			DisplayID:          "ISSUE-300",
			Title:              "Export and review",
			Status:             domain.StatusBlocked,
			Priority:           domain.PriorityHigh,
			Type:               domain.TypeTask,
			Version:            7,
			CreatedAt:          fixedAt,
			UpdatedAt:          fixedAt.Add(30 * time.Minute),
			ArchivedAt:         &archivedAt,
			Description:        strPtr("Need <script>alert(1)</script> and details"),
			AcceptanceCriteria: strPtr("Approval <b>required</b>"),
			BlockedReason:      strPtr("Blocked by <script>alert(2)</script>"),
			Labels:             []domain.Label{{Name: "alpha"}, {Name: "beta"}},
		},
		RootIssueProjection: &domain.IssueProjection{Issue: domain.Issue{ID: rootID, DisplayID: "ISSUE-301", Title: "Parent issue"}},
		Graph:               domain.GraphResult{Nodes: []domain.IssueProjection{{Issue: domain.Issue{ID: rootGraphID, DisplayID: "ISSUE-400", Title: "Related issue"}, EffectiveStatus: domain.EffectiveStatusReady}}, Edges: []domain.GraphEdge{{SourceIssueID: rootGraphID, TargetIssueID: rootID, Type: "blocks"}}},
		LatestAttempt:       &domain.WorkAttempt{ID: "attempt-777", IssueID: issueID, Kind: domain.AttemptKindWork, Status: domain.AttemptStatusCompleted, StartedAt: fixedAt.Add(10 * time.Minute), FinishedAt: &archivedAt},
		OpenReview:          &domain.ReviewRequest{ID: "review-open", IssueID: issueID, Status: domain.ReviewRequestStatusOpen},
		LatestDecision:      &domain.Decision{ID: "decision-1", IssueID: &issueID, Title: "Decision title", Summary: "Decision summary", Status: domain.DecisionStatusActive, CreatedAt: fixedAt.Add(45 * time.Minute)},
		Activity: domain.IssueActivity{HasMore: true, Items: []domain.ActivityItem{
			{EntityType: domain.ActivityEntityTypeComment, EntityID: "01ARZ3NDEKTSV4RRFFQ69G5FAV11", IssueID: issueID, OccurredAt: fixedAt.Add(1 * time.Minute), Comment: &domain.Comment{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV11", IssueID: issueID, Content: "Comment <script>alert(3)</script>", CreatedAt: fixedAt.Add(1 * time.Minute)}},
			{EntityType: domain.ActivityEntityTypeDecision, EntityID: "01ARZ3NDEKTSV4RRFFQ69G5FAV12", IssueID: issueID, OccurredAt: fixedAt.Add(2 * time.Minute), Decision: &domain.Decision{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV12", IssueID: &issueID, Title: "Decision title", Summary: "Decision summary", Status: domain.DecisionStatusActive, CreatedAt: fixedAt.Add(2 * time.Minute)}},
			{EntityType: domain.ActivityEntityTypeAttempt, EntityID: "01ARZ3NDEKTSV4RRFFQ69G5FAV13", IssueID: issueID, OccurredAt: fixedAt.Add(3 * time.Minute), Attempt: &domain.WorkAttempt{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV13", IssueID: issueID, Kind: domain.AttemptKindWork, Status: domain.AttemptStatusCompleted, ResultSummary: strPtr("Work done <b>today</b>"), StartedAt: fixedAt.Add(3 * time.Minute)}},
			{EntityType: domain.ActivityEntityTypeReview, EntityID: "01ARZ3NDEKTSV4RRFFQ69G5FAV14", IssueID: issueID, OccurredAt: fixedAt.Add(4 * time.Minute), Review: &domain.ReviewRequest{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV14", IssueID: issueID, Status: domain.ReviewRequestStatusApproved}},
		}},
		Reservations: []domain.ReservationSummary{
			{ID: "reservation-active", IssueID: issueID, AttemptID: "attempt-777", Kind: domain.ResourceKindFile, DisplayValue: "current.go", Status: domain.ReservationStatusActive, CreatedAt: fixedAt.Add(5 * time.Minute)},
			{ID: "reservation-released", IssueID: issueID, AttemptID: "attempt-777", Kind: domain.ResourceKindGlob, DisplayValue: "old/<script>alert(5)</script>/**", Status: domain.ReservationStatusReleased, CreatedAt: fixedAt.Add(6 * time.Minute), ReleasedAt: &archivedAt, ReleaseReason: reservationReleaseReasonPtr(domain.ReservationReleaseReasonExplicit)},
		},
		HasMoreReservations: true,
	}

	sparseDetail := domain.IssueDetail{Issue: domain.Issue{ID: issueID, DisplayID: "ISSUE-301", Title: "Sparse detail", Status: domain.StatusOpen, Priority: domain.PriorityMedium, Type: domain.TypeBug, Version: 1, CreatedAt: fixedAt, UpdatedAt: fixedAt.Add(1 * time.Minute)}}

	t.Run("rich detail", func(t *testing.T) {
		html, err := renderIssueDetailHTML(richDetail)
		if err != nil {
			t.Fatalf("renderIssueDetailHTML: %v", err)
		}
		for _, want := range []string{"ISSUE-300", "Archived:", "alpha, beta", "Need &lt;script&gt;alert(1)&lt;/script&gt;", "Approval &lt;b&gt;required&lt;/b&gt;", "Blocked by &lt;script&gt;alert(2)&lt;/script&gt;", "Root issue", "href=\"/issues/ISSUE-301\"", "Latest attempt", "attempt-777", "Open review", "review-open", "Latest decision", "Decision summary", "Related graph", "aria-label=\"Planning graph\"", "Additional activity is available.", "Comment &lt;script&gt;alert(3)&lt;/script&gt;", "Work done &lt;b&gt;today&lt;/b&gt;", "current.go", "old/&lt;script&gt;alert(5)&lt;/script&gt;/**", "active", "released", "Additional reservations are available."} {
			if !strings.Contains(html, want) {
				t.Fatalf("rich detail missing %q:\n%s", want, html)
			}
		}
		if strings.Contains(html, "<script>alert(1)</script>") || strings.Contains(html, "Blocked by <script>") || strings.Contains(html, "<script>alert(5)</script>") {
			t.Fatalf("rich detail rendered raw script-like content: %s", html)
		}
		releasedRow := tableRowFor(t, html, "old/&lt;script&gt;alert(5)&lt;/script&gt;/**")
		if !strings.Contains(releasedRow, fixedAt.Add(2*time.Hour).Format(time.RFC3339)) {
			t.Fatalf("released reservation row missing its released-at timestamp: %s", releasedRow)
		}
		activeRow := tableRowFor(t, html, "current.go")
		if strings.Count(activeRow, "—") != 1 {
			t.Fatalf("active reservation row should show the empty placeholder for released-at only: %s", activeRow)
		}
	})

	t.Run("self root issue is omitted", func(t *testing.T) {
		selfRootDetail := sparseDetail
		selfRootDetail.RootIssueProjection = &domain.IssueProjection{Issue: domain.Issue{ID: issueID, DisplayID: "ISSUE-301"}}
		html, err := renderIssueDetailHTML(selfRootDetail)
		if err != nil {
			t.Fatalf("renderIssueDetailHTML: %v", err)
		}
		if strings.Contains(html, "<h2>Root issue</h2>") {
			t.Fatalf("self root section should be omitted: %s", html)
		}
		if strings.Contains(html, "href=\"/issues/ISSUE-301\"") {
			t.Fatalf("self root link should be omitted: %s", html)
		}
	})

	t.Run("sparse detail", func(t *testing.T) {
		html, err := renderIssueDetailHTML(sparseDetail)
		if err != nil {
			t.Fatalf("renderIssueDetailHTML: %v", err)
		}
		for _, want := range []string{"ISSUE-301", "Not archived.", "No labels assigned.", "No description provided.", "No acceptance criteria provided.", "No blocked reason provided.", "No activity recorded yet.", "No current or historical reservations.", "Rhizome issue detail"} {
			if !strings.Contains(html, want) {
				t.Fatalf("sparse detail missing %q:\n%s", want, html)
			}
		}
		stripped := stripBoardHTMLScripts(html)
		if strings.Contains(stripped, "Latest attempt") || strings.Contains(stripped, "Related graph") {
			t.Fatalf("sparse detail unexpectedly rendered detail sections: %s", stripped)
		}
	})
}

func TestRenderScopedBoardHTMLRedactionAndEscaping(t *testing.T) {
	fixedAt := time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	board := domain.BoardResult{
		GeneratedAt: fixedAt,
		StatusCounts: []domain.EffectiveStatusCount{
			{EffectiveStatus: domain.EffectiveStatusReady, Count: 1},
		},
		PlanningGraph: domain.GraphResult{
			Nodes: []domain.IssueProjection{
				{
					Issue: domain.Issue{
						ID:        "01ARZ3NDEKTSV4RRFFQ69G5FA1",
						DisplayID: "ISSUE-1\"\r\n<script>alert(1)</script>",
						Title:     "Hostile \"quoted\" \r\n <svg onload=alert(2)> title",
						Type:      domain.TypeEpic,
						Status:    domain.StatusReady,
					},
					EffectiveStatus: domain.EffectiveStatusReady,
				},
			},
			Edges:   []domain.GraphEdge{},
			Summary: domain.GraphSummary{NodeCount: 1},
		},
	}
	scope := boardExportScope{
		Kind:                  "epic",
		RootID:                "01ARZ3NDEKTSV4RRFFQ69G5FA1",
		RootDisplayID:         "ISSUE-1",
		IncludedCount:         1,
		Truncated:             true,
		CrossBoundaryIncoming: 2,
		CrossBoundaryOutgoing: 3,
		Included: []boardScopeIssue{
			{ID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", DisplayID: "ISSUE-1", Type: "epic", EffectiveStatus: "ready", Title: "Scoped"},
		},
	}

	out, err := renderScopedBoardHTML(board, scope)
	if err != nil {
		t.Fatalf("renderScopedBoardHTML: %v", err)
	}
	for _, want := range []string{
		"Scoped offline export (epic: ISSUE-1)",
		"Cross-boundary edges omitted for redaction: 2 incoming, 3 outgoing.",
		"Scoped snapshot is truncated",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("scoped HTML missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"<script>", "<svg onload=", "/issues/", "http://", "https://", "\r"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("scoped HTML leaked unsafe/network string %q:\n%s", forbidden, out)
		}
	}
	preStart := strings.Index(out, "<pre>")
	preEnd := strings.Index(out, "</pre>")
	if preStart < 0 || preEnd <= preStart {
		t.Fatalf("scoped HTML missing Mermaid <pre> block:\n%s", out)
	}
	mermaidBlock := out[preStart:preEnd]
	if strings.Contains(mermaidBlock, "\r") {
		t.Fatalf("Mermaid block leaked raw carriage return:\n%q", mermaidBlock)
	}

	// Default unscoped renderBoardHTML must contain zero scope notice markup.
	defaultOut, err := renderBoardHTML(board)
	if err != nil {
		t.Fatalf("renderBoardHTML: %v", err)
	}
	if strings.Contains(defaultOut, "scope-notice") || strings.Contains(defaultOut, "Scoped offline export") {
		t.Fatalf("default unscoped HTML unexpectedly contained scope notice: %s", defaultOut)
	}
}

func TestBuildScopedBoardSnapshotDerivesScopeCollectionsAndTruncation(t *testing.T) {
	epicID := "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	readyID := "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	blockedID := "01ARZ3NDEKTSV4RRFFQ69G5FA3"
	doneID := "01ARZ3NDEKTSV4RRFFQ69G5FA4"

	epicIssue := domain.Issue{ID: epicID, DisplayID: "ISSUE-1", Type: domain.TypeEpic, Status: domain.StatusOpen, Title: "Epic"}
	epicProj := domain.IssueProjection{Issue: epicIssue, EffectiveStatus: domain.EffectiveStatusOpen}
	readyProj := domain.IssueProjection{
		Issue:           domain.Issue{ID: readyID, DisplayID: "ISSUE-2", Type: domain.TypeTask, Status: domain.StatusReady, Title: "Ready"},
		EffectiveStatus: domain.EffectiveStatusReady,
		IsClaimable:     true,
	}
	blockedProj := domain.IssueProjection{
		Issue:           domain.Issue{ID: blockedID, DisplayID: "ISSUE-3", Type: domain.TypeTask, Status: domain.StatusBlocked, Title: "Blocked"},
		EffectiveStatus: domain.EffectiveStatusBlocked,
		IsBlocked:       true,
	}
	doneProj := domain.IssueProjection{
		Issue:           domain.Issue{ID: doneID, DisplayID: "ISSUE-4", Type: domain.TypeTask, Status: domain.StatusDone, Title: "Done"},
		EffectiveStatus: domain.EffectiveStatusDone,
		IsClaimable:     true, // defensive: done must still be excluded from entry points
	}

	issueStub := &stubIssueService{
		showIssue:      epicIssue,
		showProjection: epicProj,
		listPage:       domain.IssueList{Items: []domain.IssueProjection{readyProj, blockedProj, doneProj}},
	}
	graphStub := &stubGraphService{
		graph: domain.GraphResult{
			Nodes:     []domain.IssueProjection{epicProj, readyProj, blockedProj, doneProj},
			Truncated: true,
		},
	}
	cli := New(Services{IssueService: issueStub, GraphService: graphStub}, io.Discard, io.Discard, nil, nil)

	// Base board simulates project-wide truncation with empty BlockedIssues and EntryPoints.
	base := domain.BoardResult{
		ProjectID:     "01ARZ3NDEKTSV4RRFFQ69G5FA0",
		BlockedIssues: nil,
		PlanningGraph: domain.GraphResult{EntryPoints: nil},
		Truncation: domain.BoardTruncation{
			BlockedIssues:      false,
			ActiveAttempts:     true,
			ActiveReservations: true,
			ReviewRequests:     true,
		},
	}

	scoped, scope, err := cli.buildScopedBoardSnapshot(context.Background(), base, boardScopeOptions{EpicID: epicID})
	if err != nil {
		t.Fatalf("buildScopedBoardSnapshot() error = %v", err)
	}
	if !scope.Truncated {
		t.Fatalf("scope.Truncated = false, want true")
	}
	if len(scoped.BlockedIssues) != 1 || scoped.BlockedIssues[0].ID != blockedID {
		t.Fatalf("scoped.BlockedIssues = %#v, want [%s]", scoped.BlockedIssues, blockedID)
	}
	if len(scoped.PlanningGraph.EntryPoints) != 1 || scoped.PlanningGraph.EntryPoints[0] != readyID {
		t.Fatalf("scoped.PlanningGraph.EntryPoints = %v, want [%s]", scoped.PlanningGraph.EntryPoints, readyID)
	}
	if scoped.PlanningGraph.Summary.EntryPointCount != 1 {
		t.Fatalf("EntryPointCount = %d, want 1", scoped.PlanningGraph.Summary.EntryPointCount)
	}
	wantTrunc := domain.BoardTruncation{
		BlockedIssues:      true,
		ActiveAttempts:     true,
		ActiveReservations: true,
		ReviewRequests:     true,
	}
	if scoped.Truncation != wantTrunc {
		t.Fatalf("scoped.Truncation = %+v, want %+v", scoped.Truncation, wantTrunc)
	}
}
