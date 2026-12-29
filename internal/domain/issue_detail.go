package domain

// IssuePromptReview holds the current open review request and computed
// target freshness/claimability for an issue's prompt context.
type IssuePromptReview struct {
	Request         ReviewRequest
	IssueDisplayID  string
	IssueTitle      string
	TargetFreshness ReviewTargetFreshness
	ReviewClaimable bool
}

// IssuePromptContext holds safe, server-computed eligibility inputs for
// contextual agent prompts on the issue detail surface. It carries no
// checkpoint or attempt note bodies and no lease tokens.
type IssuePromptContext struct {
	IsClaimable     bool
	IsBlocked       bool
	Review          *IssuePromptReview
	ResumeAttemptID *string
}

// IssueDetail is a bounded, documented projection for one served issue page.
//
// Reservations is the issue's own reservations, current (active) and
// historical (released), newest first, bounded by
// DefaultReservationHistoryLimit (ISSUE-181: "issue detail shows current
// and historical rows"). ReservationSummary, not Reservation, because this
// struct is marshaled directly as the served issue-detail JSON API's body
// with no further per-field conversion -- Reservation's ComparisonValue
// must never reach that response.
type IssueDetail struct {
	ProjectID           string              `json:"-"`
	ProjectName         *string             `json:"-"`
	PromptContext       *IssuePromptContext `json:"-"`
	Issue               Issue
	RootIssueProjection *IssueProjection
	LiveEffectiveStatus EffectiveStatus `json:"-"`
	Graph               GraphResult
	Activity            IssueActivity
	LatestAttempt       *WorkAttempt
	OpenReview          *ReviewRequest
	OpenReviewState     *BoardReviewState `json:"OpenReviewState,omitempty"`
	LatestDecision      *Decision
	Decisions           []Decision
	Reservations        []ReservationSummary
	HasMoreReservations bool
	// Gates is the issue's compact workflow-gate summary -- the same
	// projection get_work_context carries -- so a human inspecting the
	// issue page sees exactly what an agent sees in context (ISSUE-175
	// AC2). Always populated; a project with no matching policies reports
	// requirement_count 0 and an empty unmet list.
	Gates WorkContextGateSummary
}

// IssueDetailSummaries carries authoritative issue-detail summary fields
// loaded directly from durable tables rather than inferred from the bounded
// activity page.
type IssueDetailSummaries struct {
	LatestAttempt   *WorkAttempt
	OpenReview      *ReviewRequest
	OpenReviewState *BoardReviewState
	LatestDecision  *Decision
	Decisions       []Decision
}

// ApplyIssueDetailSummaries overwrites IssueDetail's summary fields with
// authoritative values, normalizing a nil Decisions slice to a non-nil empty
// slice.
func ApplyIssueDetailSummaries(detail *IssueDetail, summaries IssueDetailSummaries) {
	if detail == nil {
		return
	}
	detail.LatestAttempt = summaries.LatestAttempt
	detail.OpenReview = summaries.OpenReview
	detail.OpenReviewState = summaries.OpenReviewState
	detail.LatestDecision = summaries.LatestDecision
	if summaries.Decisions == nil {
		detail.Decisions = []Decision{}
	} else {
		detail.Decisions = summaries.Decisions
	}
}

// AssembleIssueDetail derives RootIssueProjection, latest activity highlights,
// and redacted reservation summaries from the loaded issue detail sections.
func AssembleIssueDetail(issue Issue, graph GraphResult, activity IssueActivity, reservations []Reservation, hasMoreReservations bool, gates WorkContextGateSummary) (IssueDetail, error) {
	var rootProjection *IssueProjection
	var issueProjection *IssueProjection
	for _, node := range graph.Nodes {
		if rootProjection == nil && graph.RootIssueID != nil && node.ID == *graph.RootIssueID {
			projection := node
			rootProjection = &projection
		}
		if issueProjection == nil && issue.ID != "" && node.ID == issue.ID {
			projection := node
			issueProjection = &projection
		}
		if (graph.RootIssueID == nil || rootProjection != nil) && (issue.ID == "" || issueProjection != nil) {
			break
		}
	}

	var liveEffectiveStatus EffectiveStatus
	if issueProjection != nil && issueProjection.EffectiveStatus.Valid() {
		liveEffectiveStatus = issueProjection.EffectiveStatus
	} else {
		effectiveStatus, err := EffectiveStatusFor(issue.Status, false)
		if err != nil {
			return IssueDetail{}, err
		}
		liveEffectiveStatus = effectiveStatus
	}

	if rootProjection == nil {
		if issueProjection != nil {
			rootProjection = issueProjection
		} else {
			rootProjection = &IssueProjection{Issue: issue, EffectiveStatus: liveEffectiveStatus}
		}
	}

	var latestAttempt *WorkAttempt
	var openReview *ReviewRequest
	var latestDecision *Decision
	for _, item := range activity.Items {
		switch {
		case item.Attempt != nil && latestAttempt == nil:
			latestAttempt = item.Attempt
		case item.Review != nil && openReview == nil && item.Review.Status == ReviewRequestStatusOpen:
			openReview = item.Review
		case item.Decision != nil && latestDecision == nil:
			latestDecision = item.Decision
		}
	}

	return IssueDetail{
		Issue:               issue,
		RootIssueProjection: rootProjection,
		LiveEffectiveStatus: liveEffectiveStatus,
		Graph:               graph,
		Activity:            activity,
		LatestAttempt:       latestAttempt,
		OpenReview:          openReview,
		LatestDecision:      latestDecision,
		Decisions:           []Decision{},
		Reservations:        SummarizeReservations(reservations),
		HasMoreReservations: hasMoreReservations,
		Gates:               gates,
	}, nil
}

// ResolveIssueDetailEffectiveStatus returns the issue's effective status using
// the matching-root projection fast path, then any matching graph node, then
// the precomputed live status snapshot, and finally the stored status. It never
// reads wall-clock time or derives live state from bounded attempt history.
func ResolveIssueDetailEffectiveStatus(detail IssueDetail) EffectiveStatus {
	if root := detail.RootIssueProjection; detail.Issue.ID != "" && root != nil && root.ID == detail.Issue.ID && root.EffectiveStatus.Valid() {
		return root.EffectiveStatus
	}
	if detail.Issue.ID != "" {
		for _, node := range detail.Graph.Nodes {
			if node.ID == detail.Issue.ID && node.EffectiveStatus.Valid() {
				return node.EffectiveStatus
			}
		}
	}
	if detail.LiveEffectiveStatus.Valid() {
		return detail.LiveEffectiveStatus
	}
	status, err := EffectiveStatusFor(detail.Issue.Status, false)
	if err != nil {
		return EffectiveStatus(detail.Issue.Status)
	}
	return status
}
