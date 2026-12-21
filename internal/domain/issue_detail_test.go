package domain

import (
	"testing"
	"time"
)

func TestAssembleIssueDetailEffectiveStatus(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	archivedAt := now.Add(-time.Hour)
	issueA := Issue{
		ID:        "01ARZ3NDEKTSV4RRFFQ69G5FA1",
		DisplayID: "ISSUE-1",
		Title:     "Issue A",
		Status:    StatusReady,
		Type:      TypeTask,
		Priority:  PriorityMedium,
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	issueB := Issue{
		ID:        "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		DisplayID: "ISSUE-2",
		Title:     "Issue B",
		Status:    StatusDone,
		Type:      TypeTask,
		Priority:  PriorityMedium,
		Version:   2,
		CreatedAt: now,
		UpdatedAt: now,
	}
	archivedDone := Issue{
		ID:         "01ARZ3NDEKTSV4RRFFQ69G5FA3",
		DisplayID:  "ISSUE-3",
		Title:      "Archived Done",
		Status:     StatusDone,
		Type:       TypeTask,
		Priority:   PriorityLow,
		Version:    2,
		CreatedAt:  now,
		UpdatedAt:  now,
		ArchivedAt: &archivedAt,
	}

	rootA := issueA.ID
	rootB := issueB.ID

	tests := []struct {
		name             string
		issue            Issue
		graph            GraphResult
		wantRootID       string
		wantRootStatus   EffectiveStatus
		wantLiveStatus   EffectiveStatus
		wantResolved     EffectiveStatus
		wantRootArchived bool
		wantErr          bool
	}{
		{
			name:  "matching root fast path",
			issue: issueA,
			graph: GraphResult{
				RootIssueID: &rootA,
				Nodes:       []IssueProjection{{Issue: issueA, EffectiveStatus: EffectiveStatusInProgress}},
			},
			wantRootID:     issueA.ID,
			wantRootStatus: EffectiveStatusInProgress,
			wantLiveStatus: EffectiveStatusInProgress,
			wantResolved:   EffectiveStatusInProgress,
		},
		{
			name:  "nil root id uses matching live node instead of synthesized stored root",
			issue: issueA,
			graph: GraphResult{
				RootIssueID: nil,
				Nodes:       []IssueProjection{{Issue: issueA, EffectiveStatus: EffectiveStatusInProgress}},
			},
			wantRootID:     issueA.ID,
			wantRootStatus: EffectiveStatusInProgress,
			wantLiveStatus: EffectiveStatusInProgress,
			wantResolved:   EffectiveStatusInProgress,
		},
		{
			name:  "foreign root only never leaks foreign effective status",
			issue: issueA,
			graph: GraphResult{
				RootIssueID: &rootB,
				Nodes:       []IssueProjection{{Issue: issueB, EffectiveStatus: EffectiveStatusDone}},
			},
			wantRootID:     issueB.ID,
			wantRootStatus: EffectiveStatusDone,
			wantLiveStatus: EffectiveStatusReady,
			wantResolved:   EffectiveStatusReady,
		},
		{
			name:  "foreign root with matching live node resolves requested issue live status",
			issue: issueA,
			graph: GraphResult{
				RootIssueID: &rootB,
				Nodes: []IssueProjection{
					{Issue: issueB, EffectiveStatus: EffectiveStatusDone},
					{Issue: issueA, EffectiveStatus: EffectiveStatusInProgress},
				},
			},
			wantRootID:     issueB.ID,
			wantRootStatus: EffectiveStatusDone,
			wantLiveStatus: EffectiveStatusInProgress,
			wantResolved:   EffectiveStatusInProgress,
		},
		{
			name:  "matching node with invalid effective status falls back to stored status",
			issue: issueA,
			graph: GraphResult{
				RootIssueID: &rootA,
				Nodes:       []IssueProjection{{Issue: issueA, EffectiveStatus: EffectiveStatus("invalid")}},
			},
			wantRootID:     issueA.ID,
			wantRootStatus: EffectiveStatus("invalid"),
			wantLiveStatus: EffectiveStatusReady,
			wantResolved:   EffectiveStatusReady,
		},
		{
			name:  "archived done issue with empty graph preserves archived root and done status",
			issue: archivedDone,
			graph: GraphResult{
				RootIssueID: &archivedDone.ID,
				Nodes:       []IssueProjection{},
			},
			wantRootID:       archivedDone.ID,
			wantRootStatus:   EffectiveStatusDone,
			wantLiveStatus:   EffectiveStatusDone,
			wantResolved:     EffectiveStatusDone,
			wantRootArchived: true,
		},
		{
			name:    "empty graph with invalid issue status returns error",
			issue:   Issue{ID: issueA.ID, Status: Status("invalid")},
			graph:   GraphResult{},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			detail, err := AssembleIssueDetail(tt.issue, tt.graph, IssueActivity{}, nil, false, WorkContextGateSummary{})
			if tt.wantErr {
				if err == nil {
					t.Fatal("AssembleIssueDetail() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("AssembleIssueDetail() error = %v", err)
			}
			if detail.RootIssueProjection == nil {
				t.Fatal("RootIssueProjection = nil")
			}
			if detail.RootIssueProjection.ID != tt.wantRootID {
				t.Fatalf("RootIssueProjection.ID = %q, want %q", detail.RootIssueProjection.ID, tt.wantRootID)
			}
			if detail.RootIssueProjection.EffectiveStatus != tt.wantRootStatus {
				t.Fatalf("RootIssueProjection.EffectiveStatus = %q, want %q", detail.RootIssueProjection.EffectiveStatus, tt.wantRootStatus)
			}
			if detail.LiveEffectiveStatus != tt.wantLiveStatus {
				t.Fatalf("LiveEffectiveStatus = %q, want %q", detail.LiveEffectiveStatus, tt.wantLiveStatus)
			}
			if got := ResolveIssueDetailEffectiveStatus(detail); got != tt.wantResolved {
				t.Fatalf("ResolveIssueDetailEffectiveStatus() = %q, want %q", got, tt.wantResolved)
			}
			if tt.wantRootArchived && (detail.RootIssueProjection.ArchivedAt == nil || !detail.RootIssueProjection.ArchivedAt.Equal(archivedAt)) {
				t.Fatalf("RootIssueProjection.ArchivedAt = %v, want %v", detail.RootIssueProjection.ArchivedAt, archivedAt)
			}
		})
	}

	t.Run("empty issue id does not match empty root id", func(t *testing.T) {
		detail := IssueDetail{
			Issue:               Issue{ID: "", Status: StatusReady},
			RootIssueProjection: &IssueProjection{Issue: Issue{ID: ""}, EffectiveStatus: EffectiveStatusDone},
			LiveEffectiveStatus: EffectiveStatusReady,
		}
		if got := ResolveIssueDetailEffectiveStatus(detail); got != EffectiveStatusReady {
			t.Fatalf("ResolveIssueDetailEffectiveStatus() = %q, want %q", got, EffectiveStatusReady)
		}
	})
}
