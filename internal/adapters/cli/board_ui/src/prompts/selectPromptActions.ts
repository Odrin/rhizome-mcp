import type { BoardDTO, BoardReviewDTO, IssueDTO } from "../api/decoders";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { buildPrompt } from "./buildPrompt";
import {
  isCanonicalUlid,
  isIssueDisplayId,
  type PromptDescriptor,
} from "./types";

export function isActionableLiveStatus(status: LiveResourceStatus): boolean {
  return status !== "stale" && status !== "unavailable";
}

export interface OverviewReviewPromptSelection {
  readonly descriptor: PromptDescriptor | null;
  readonly unavailableReason: string | null;
}

export function selectOverviewReviewPromptAction(
  board: BoardDTO,
  review: BoardReviewDTO,
  status: LiveResourceStatus,
): OverviewReviewPromptSelection {
  if (!isActionableLiveStatus(status)) {
    return {
      descriptor: null,
      unavailableReason:
        status === "unavailable"
          ? "Board data is unavailable."
          : "Board data may be stale; wait for live sync.",
    };
  }
  if (!isCanonicalUlid(board.project_id)) {
    return {
      descriptor: null,
      unavailableReason: "Project identity is unavailable.",
    };
  }
  if (review.status !== "open") {
    return {
      descriptor: null,
      unavailableReason: "Review request is not open.",
    };
  }
  if (review.target_freshness === "stale") {
    return {
      descriptor: null,
      unavailableReason: "Review target is stale.",
    };
  }
  if (review.target_freshness !== "fresh") {
    return {
      descriptor: null,
      unavailableReason: "Review target freshness is unknown.",
    };
  }
  if (review.review_claimable !== true) {
    return {
      descriptor: null,
      unavailableReason: "Review request is not claimable.",
    };
  }

  const built = buildPrompt({
    kind: "review",
    projectId: board.project_id,
    issueId: review.issue_id,
    displayId: review.issue_display_id ?? "",
    reviewRequestId: review.id,
    targetIssueVersion: review.target_issue_version,
    targetEventId: review.target_event_id ?? 0,
  });
  if (!built) {
    return {
      descriptor: null,
      unavailableReason: "Incomplete review target metadata.",
    };
  }
  return { descriptor: built, unavailableReason: null };
}

export interface OverviewBlockerPromptSelection {
  readonly descriptor: PromptDescriptor | null;
  readonly unavailableReason: string | null;
}

function hasNonEmptyString(value: unknown): boolean {
  return typeof value === "string" && value.trim().length > 0;
}

function isOverviewRowBlocked(issue: BoardDTO["blocked_issues"][number]): boolean {
  const effectiveStatus = String(issue.effective_status ?? "").trim().toLowerCase();
  const storedStatus = String(issue.status ?? "").trim().toLowerCase();
  return (
    issue.is_blocked === true ||
    effectiveStatus === "blocked" ||
    storedStatus === "blocked" ||
    hasNonEmptyString(issue.blocked_reason) ||
    Number(issue.unresolved_blocker_count ?? 0) > 0
  );
}

export function selectOverviewBlockerPromptAction(
  board: BoardDTO,
  issue: BoardDTO["blocked_issues"][number],
  status: LiveResourceStatus,
): OverviewBlockerPromptSelection {
  if (!isActionableLiveStatus(status)) {
    return {
      descriptor: null,
      unavailableReason:
        status === "unavailable"
          ? "Board data is unavailable."
          : "Board data may be stale; wait for live sync.",
    };
  }
  if (!isCanonicalUlid(board.project_id)) {
    return {
      descriptor: null,
      unavailableReason: "Project identity is unavailable.",
    };
  }
  if (hasNonEmptyString(issue.archived_at)) {
    return {
      descriptor: null,
      unavailableReason: "Issue is archived.",
    };
  }
  if (!isOverviewRowBlocked(issue)) {
    return {
      descriptor: null,
      unavailableReason: "Issue is not marked blocked.",
    };
  }
  const built = buildPrompt({
    kind: "analysis",
    mode: "blockers",
    projectId: board.project_id,
    issueId: String(issue.id ?? ""),
    displayId: String(issue.display_id ?? ""),
  });
  if (!built) {
    return {
      descriptor: null,
      unavailableReason: "Incomplete issue identity.",
    };
  }
  return { descriptor: built, unavailableReason: null };
}

function isIssueBlocked(dto: IssueDTO): boolean {
  const effectiveStatus = String(dto.effective_status ?? "").trim().toLowerCase();
  const storedStatus = String(dto.Issue?.Status ?? "").trim().toLowerCase();
  const root = dto.RootIssueProjection as Record<string, unknown> | null;
  return (
    dto.prompt_context?.is_blocked === true ||
    effectiveStatus === "blocked" ||
    storedStatus === "blocked" ||
    hasNonEmptyString(dto.Issue?.BlockedReason) ||
    root?.IsBlocked === true ||
    Number(root?.UnresolvedBlockerCount ?? 0) > 0
  );
}

function hasUnmetGates(dto: IssueDTO): boolean {
  return Array.isArray(dto.Gates?.unmet) && dto.Gates.unmet.length > 0;
}

export interface IssuePromptSelection {
  readonly descriptors: readonly PromptDescriptor[];
  readonly unavailableReason: string | null;
  readonly copyIssueId: string | null;
  readonly copyIssueLink: string | null;
}

export function selectIssuePromptActions(
  dto: IssueDTO,
  status: LiveResourceStatus,
): IssuePromptSelection {
  const projectId = dto.project_id;
  const issueId = String(dto.Issue?.ID ?? "");
  const displayId = String(dto.Issue?.DisplayID ?? "");
  const issueType = String(dto.Issue?.Type ?? "").trim().toLowerCase();
  const archived =
    dto.Issue?.ArchivedAt !== null &&
    dto.Issue?.ArchivedAt !== undefined &&
    String(dto.Issue.ArchivedAt).trim() !== "";
  const effectiveStatus = String(dto.effective_status ?? "").trim().toLowerCase();

  const copyIssueId = isIssueDisplayId(displayId) ? displayId : null;
  const linkId = isIssueDisplayId(displayId)
    ? displayId
    : isCanonicalUlid(issueId)
      ? issueId
      : null;
  const copyIssueLink = linkId ? `/issues/${encodeURIComponent(linkId)}` : null;

  if (status === "unavailable") {
    return {
      descriptors: [],
      unavailableReason: "Issue is unavailable.",
      copyIssueId,
      copyIssueLink,
    };
  }
  if (!isCanonicalUlid(projectId)) {
    return {
      descriptors: [],
      unavailableReason: "Project identity is unavailable.",
      copyIssueId,
      copyIssueLink,
    };
  }

  const contextPrompt = buildPrompt({
    kind: "context",
    projectId,
    issueId,
    displayId,
  });
  if (!contextPrompt) {
    return {
      descriptors: [],
      unavailableReason: "Issue identity is incomplete.",
      copyIssueId,
      copyIssueLink,
    };
  }

  if (!isActionableLiveStatus(status)) {
    return {
      descriptors: [contextPrompt],
      unavailableReason: "Snapshot data may be stale; actionable prompts are paused.",
      copyIssueId,
      copyIssueLink,
    };
  }
  if (archived) {
    return {
      descriptors: [contextPrompt],
      unavailableReason: "Archived issue — only read-only context is available.",
      copyIssueId,
      copyIssueLink,
    };
  }
  const isExecutable = issueType === "task" || issueType === "bug";
  const pc = dto.prompt_context;
  const blocked = isIssueBlocked(dto);
  const unmetGates = hasUnmetGates(dto);
  const blockerAnalysisPrompt = blocked
    ? buildPrompt({
        kind: "analysis",
        mode: "blockers",
        projectId,
        issueId,
        displayId,
      })
    : null;
  const gateAnalysisPrompt = unmetGates
    ? buildPrompt({
        kind: "analysis",
        mode: "gates",
        projectId,
        issueId,
        displayId,
      })
    : null;

  if (effectiveStatus === "done" || effectiveStatus === "cancelled") {
    return {
      descriptors: [contextPrompt],
      unavailableReason: "Closed issue — only read-only context is available.",
      copyIssueId,
      copyIssueLink,
    };
  }

  if (issueType === "epic") {
    const canOrchestrate =
      !blocked && (effectiveStatus === "open" || effectiveStatus === "ready");
    if (canOrchestrate) {
      const orchestrationPrompt = buildPrompt({
        kind: "orchestration",
        projectId,
        issueId,
        displayId,
      });
      if (orchestrationPrompt) {
        const descriptors: PromptDescriptor[] = [orchestrationPrompt];
        if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
        descriptors.push(contextPrompt);
        return {
          descriptors,
          unavailableReason: null,
          copyIssueId,
          copyIssueLink,
        };
      }
    }
    const descriptors: PromptDescriptor[] = [];
    if (blockerAnalysisPrompt) descriptors.push(blockerAnalysisPrompt);
    if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
    descriptors.push(contextPrompt);
    return {
      descriptors,
      unavailableReason: blocked
        ? "Epic is blocked; orchestration prompt unavailable."
        : effectiveStatus === "in_progress"
          ? "An active attempt is in progress; orchestration prompt unavailable."
          : "Epics are not directly claimable as implementation or review work.",
      copyIssueId,
      copyIssueLink,
    };
  }

  if (effectiveStatus === "ready") {
    if (
      isExecutable &&
      !blocked &&
      pc?.is_claimable === true &&
      pc?.is_blocked === false
    ) {
      const implPrompt = buildPrompt({
        kind: "implementation",
        projectId,
        issueId,
        displayId,
      });
      const resumeAttemptId = isCanonicalUlid(pc.resume_attempt_id)
        ? pc.resume_attempt_id
        : null;
      const resumePrompt = resumeAttemptId
        ? buildPrompt({
            kind: "resume",
            projectId,
            issueId,
            displayId,
            previousAttemptId: resumeAttemptId,
          })
        : null;
      if (implPrompt) {
        const descriptors: PromptDescriptor[] = [];
        if (resumePrompt) descriptors.push(resumePrompt);
        descriptors.push(implPrompt);
        if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
        descriptors.push(contextPrompt);
        return {
          descriptors,
          unavailableReason: null,
          copyIssueId,
          copyIssueLink,
        };
      }
    }
    const descriptors: PromptDescriptor[] = [];
    if (blockerAnalysisPrompt) descriptors.push(blockerAnalysisPrompt);
    if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
    descriptors.push(contextPrompt);
    return {
      descriptors,
      unavailableReason: blocked
        ? "Blocked by unresolved dependencies; implementation prompt unavailable."
        : "Issue is not currently claimable; only read-only context is available.",
      copyIssueId,
      copyIssueLink,
    };
  }

  if (effectiveStatus === "review") {
    if (!isExecutable || blocked || pc?.is_claimable !== true || pc?.is_blocked !== false) {
      const descriptors: PromptDescriptor[] = [];
      if (blockerAnalysisPrompt) descriptors.push(blockerAnalysisPrompt);
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: blocked
          ? "Blocked by unresolved dependencies; review prompt unavailable."
          : "Review issue is not currently claimable.",
        copyIssueId,
        copyIssueLink,
      };
    }
    const rev = pc.review;
    if (!rev) {
      const descriptors: PromptDescriptor[] = [];
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: "No open review request for this issue.",
        copyIssueId,
        copyIssueLink,
      };
    }
    if (
      rev.issue_id !== issueId ||
      (rev.issue_display_id !== undefined && rev.issue_display_id !== displayId)
    ) {
      const descriptors: PromptDescriptor[] = [];
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: "Review target identity does not match this issue.",
        copyIssueId,
        copyIssueLink,
      };
    }
    if (rev.status !== "open") {
      const descriptors: PromptDescriptor[] = [];
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: "Review request is not open.",
        copyIssueId,
        copyIssueLink,
      };
    }
    if (rev.target_freshness === "stale") {
      const descriptors: PromptDescriptor[] = [];
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: "Review target is stale.",
        copyIssueId,
        copyIssueLink,
      };
    }
    if (rev.target_freshness !== "fresh") {
      const descriptors: PromptDescriptor[] = [];
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: "Review target freshness is unknown.",
        copyIssueId,
        copyIssueLink,
      };
    }
    if (rev.review_claimable !== true) {
      const descriptors: PromptDescriptor[] = [];
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: "Review request is not claimable.",
        copyIssueId,
        copyIssueLink,
      };
    }
    const reviewPrompt = buildPrompt({
      kind: "review",
      projectId,
      issueId,
      displayId,
      reviewRequestId: rev.id,
      targetIssueVersion: rev.target_issue_version,
      targetEventId: rev.target_event_id,
    });
    if (reviewPrompt) {
      const descriptors: PromptDescriptor[] = [reviewPrompt];
      if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
      descriptors.push(contextPrompt);
      return {
        descriptors,
        unavailableReason: null,
        copyIssueId,
        copyIssueLink,
      };
    }
    const descriptors: PromptDescriptor[] = [];
    if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
    descriptors.push(contextPrompt);
    return {
      descriptors,
      unavailableReason: "Incomplete review target metadata.",
      copyIssueId,
      copyIssueLink,
    };
  }

  let reason = "Issue is not ready for implementation or review.";
  if (effectiveStatus === "in_progress") {
    reason = "An active attempt is in progress.";
  } else if (effectiveStatus === "blocked") {
    reason = "Issue is blocked.";
  }
  const descriptors: PromptDescriptor[] = [];
  if (blockerAnalysisPrompt) descriptors.push(blockerAnalysisPrompt);
  if (gateAnalysisPrompt) descriptors.push(gateAnalysisPrompt);
  descriptors.push(contextPrompt);
  return {
    descriptors,
    unavailableReason: reason,
    copyIssueId,
    copyIssueLink,
  };
}
