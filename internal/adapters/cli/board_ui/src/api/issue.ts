import type { IssueDTO } from "./decoders";

export interface NormalizedGateUnmet {
  policyId: string;
  requirementKey: string;
  reason: string;
  nextAction: string | null;
}

export interface NormalizedGates {
  enforcementPoint: string;
  snapshotFingerprint: string | null;
  requirementCount: number;
  satisfiedCount: number;
  state: "none" | "complete" | "unmet";
  unmet: NormalizedGateUnmet[];
}

export interface NormalizedReservation {
  id: string;
  issueId: string;
  attemptId: string;
  kind: string;
  displayValue: string;
  status: string;
  createdAt: string;
  releasedAt: string | null;
  releaseReason: string | null;
}

export interface NormalizedActivityItem {
  key: string;
  entityType: string;
  entityId: string;
  summary: string;
  occurredAt: string;
  meta?: string[];
}

export interface NormalizedDecision {
  id: string;
  title: string;
  summary: string;
  status: string;
  createdAt: string;
}

export interface NormalizedOpenReviewState {
  targetFreshness: "fresh" | "stale" | "unknown";
  reviewClaimable: boolean;
}

export interface NormalizedGraphNode {
  id: string;
  displayId: string;
  title: string;
  effectiveStatus: string;
}

export interface NormalizedGraphEdge {
  sourceId: string;
  sourceLabel: string;
  targetId: string;
  targetLabel: string;
  type: string;
}

export interface NormalizedIssueDetail {
  id: string;
  displayId: string;
  identifier: string;
  title: string;
  type: string;
  priority: string;
  version: number;
  effectiveStatus: string;
  storedStatus: string;
  createdAt: string;
  updatedAt: string;
  closedAt: string | null;
  archivedAt: string | null;
  description: string | null;
  acceptanceCriteria: string | null;
  blockedReason: string | null;
  labels: string[];
  rootIssue: { id: string; displayId: string; title: string } | null;
  latestAttempt: {
    id: string;
    kind: string;
    status: string;
    agentLabel: string | null;
    startedAt: string;
    leaseExpiresAt: string;
    finishedAt: string | null;
    resultSummary: string | null;
  } | null;
  openReview: {
    id: string;
    status: string;
    targetIssueVersion: number;
    targetEventId: number | null;
    purposes: string[];
    createdAt: string;
  } | null;
  openReviewState: NormalizedOpenReviewState | null;
  latestDecision: NormalizedDecision | null;
  decisions: NormalizedDecision[];
  gates: NormalizedGates;
  reservations: NormalizedReservation[];
  hasMoreReservations: boolean;
  activity: NormalizedActivityItem[];
  hasMoreActivity: boolean;
  graph: {
    nodes: NormalizedGraphNode[];
    edges: NormalizedGraphEdge[];
    warnings: string[];
    truncated: boolean;
  };
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function nonEmptyString(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  return trimmed ? trimmed : null;
}

export function formatUTC(value: unknown): string {
  const str = nonEmptyString(value);
  if (!str) return "";
  const date = new Date(str);
  if (Number.isNaN(date.getTime())) return str;
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const BARE_ENTITY_FALLBACKS = new Set([
  "attempt",
  "review",
  "event",
  "comment",
  "decision",
  "artifact",
  "reservation",
]);

const ACTIVITY_TYPE_LABELS: Record<string, string> = {
  comment: "Comment",
  decision: "Decision",
  attempt: "Attempt",
  attempt_note: "Note",
  review: "Review",
  reservation: "Reservation",
  artifact: "Artifact",
  gate_evidence: "Gate",
  event: "Event",
};

export function humanizeActivityText(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) return value;
  if (
    /^[a-z][a-z0-9]*(?:_[a-z0-9]+)+$/.test(trimmed) ||
    BARE_ENTITY_FALLBACKS.has(trimmed)
  ) {
    const spaced = trimmed.replaceAll("_", " ");
    return spaced.charAt(0).toUpperCase() + spaced.slice(1);
  }
  return value;
}

export function formatActivityEntityType(entityType: string): string {
  const key = entityType.trim().toLowerCase();
  if (!key) return "Event";
  return ACTIVITY_TYPE_LABELS[key] ?? humanizeActivityText(key);
}

function summarizeActivity(raw: Record<string, unknown>): string {
  const entityType = nonEmptyString(raw.entity_type) ?? "event";
  switch (entityType) {
    case "comment": {
      const comment = asRecord(raw.comment);
      return nonEmptyString(comment?.content) ?? humanizeActivityText(entityType);
    }
    case "decision": {
      const decision = asRecord(raw.decision);
      return (
        nonEmptyString(decision?.title) ??
        nonEmptyString(decision?.summary) ??
        humanizeActivityText(entityType)
      );
    }
    case "attempt": {
      const attempt = asRecord(raw.attempt);
      return (
        nonEmptyString(attempt?.ResultSummary) ??
        (nonEmptyString(attempt?.FailureReasonCode)
          ? humanizeActivityText(nonEmptyString(attempt?.FailureReasonCode)!)
          : humanizeActivityText(entityType))
      );
    }
    case "review": {
      const review = asRecord(raw.review);
      const status = nonEmptyString(review?.Status);
      return status ? humanizeActivityText(status) : humanizeActivityText(entityType);
    }
    case "event": {
      const event = asRecord(raw.event);
      return humanizeActivityText(nonEmptyString(event?.event_type) ?? entityType);
    }
    case "artifact": {
      const artifact = asRecord(raw.artifact);
      return (
        nonEmptyString(artifact?.Title) ??
        nonEmptyString(artifact?.URI) ??
        humanizeActivityText(entityType)
      );
    }
    case "attempt_note": {
      const note = asRecord(raw.attempt_note);
      return nonEmptyString(note?.Content) ?? humanizeActivityText(entityType);
    }
    case "reservation": {
      const res = asRecord(raw.reservation);
      return nonEmptyString(res?.DisplayValue) ?? humanizeActivityText(entityType);
    }
    case "gate_evidence": {
      const evidence = asRecord(raw.gate_evidence);
      return (
        nonEmptyString(evidence?.Summary) ??
        nonEmptyString(evidence?.Key) ??
        humanizeActivityText(entityType)
      );
    }
    default:
      return humanizeActivityText(entityType);
  }
}

function summarizeActivityMeta(raw: Record<string, unknown>): string[] {
  const entityType = nonEmptyString(raw.entity_type) ?? "event";
  switch (entityType) {
    case "attempt": {
      const attempt = asRecord(raw.attempt);
      if (!attempt) return [];
      const parts: string[] = [];
      const kind = nonEmptyString(attempt.Kind);
      if (kind) parts.push(humanizeActivityText(kind));
      const status = nonEmptyString(attempt.Status);
      if (status) parts.push(humanizeActivityText(status));
      const agent = nonEmptyString(attempt.AgentLabel);
      if (agent) parts.push(agent);
      return parts;
    }
    case "decision": {
      const decision = asRecord(raw.decision);
      const status = nonEmptyString(decision?.status);
      return status ? [humanizeActivityText(status)] : [];
    }
    case "review": {
      const review = asRecord(raw.review);
      if (!review) return [];
      const parts: string[] = [];
      const version = Number(review.TargetIssueVersion ?? 0);
      if (Number.isSafeInteger(version) && version > 0) {
        parts.push(`v${version}`);
      }
      const eventId = Number(review.TargetEventID ?? 0);
      if (Number.isSafeInteger(eventId) && eventId > 0) {
        parts.push(`#${eventId}`);
      }
      return parts;
    }
    default:
      return [];
  }
}

function normalizeDecision(raw: unknown): NormalizedDecision | null {
  const row = asRecord(raw);
  if (!row) return null;
  const id = nonEmptyString(row.id);
  if (!id) return null;
  return {
    id,
    title: String(row.title ?? ""),
    summary: String(row.summary ?? ""),
    status: String(row.status ?? ""),
    createdAt: formatUTC(row.created_at),
  };
}

export function normalizeIssueDetail(dto: IssueDTO): NormalizedIssueDetail {
  const issue = dto.Issue as Record<string, unknown>;
  const id = String(issue.ID);
  const displayId = nonEmptyString(issue.DisplayID) ?? id;
  const identifier = displayId;

  const rawRoot = asRecord(dto.RootIssueProjection);
  let rootIssue: NormalizedIssueDetail["rootIssue"] = null;
  if (rawRoot) {
    const rootId = nonEmptyString(rawRoot.ID) ?? "";
    const rootDisplayId = nonEmptyString(rawRoot.DisplayID) ?? rootId;
    if (rootId && rootId !== id && rootDisplayId !== displayId) {
      rootIssue = {
        id: rootId,
        displayId: rootDisplayId,
        title: nonEmptyString(rawRoot.Title) ?? rootDisplayId,
      };
    }
  }

  const rawAttempt = asRecord(dto.LatestAttempt);
  const latestAttempt = rawAttempt
    ? {
        id: String(rawAttempt.ID ?? ""),
        kind: String(rawAttempt.Kind ?? ""),
        status: String(rawAttempt.Status ?? ""),
        agentLabel: nonEmptyString(rawAttempt.AgentLabel),
        startedAt: formatUTC(rawAttempt.StartedAt),
        leaseExpiresAt: formatUTC(rawAttempt.LeaseExpiresAt),
        finishedAt: rawAttempt.FinishedAt ? formatUTC(rawAttempt.FinishedAt) : null,
        resultSummary: nonEmptyString(rawAttempt.ResultSummary),
      }
    : null;

  const rawReview = asRecord(dto.OpenReview);
  const rawTargetEventId = Number(rawReview?.TargetEventID ?? 0);
  const rawPurposes = Array.isArray(rawReview?.Purposes) ? rawReview.Purposes : [];
  const openReview = rawReview
    ? {
        id: String(rawReview.ID ?? ""),
        status: String(rawReview.Status ?? ""),
        targetIssueVersion: Number(rawReview.TargetIssueVersion ?? 0),
        targetEventId:
          Number.isSafeInteger(rawTargetEventId) && rawTargetEventId > 0
            ? rawTargetEventId
            : null,
        purposes: rawPurposes
          .map((item) => nonEmptyString(item))
          .filter((item): item is string => Boolean(item)),
        createdAt: formatUTC(rawReview.CreatedAt),
      }
    : null;

  const rawReviewState = asRecord(dto.OpenReviewState);
  const rawFreshness = rawReviewState?.target_freshness;
  const openReviewState: NormalizedOpenReviewState | null =
    openReview && rawReviewState
      ? {
          targetFreshness:
            rawFreshness === "fresh" ||
            rawFreshness === "stale" ||
            rawFreshness === "unknown"
              ? rawFreshness
              : "unknown",
          reviewClaimable: rawReviewState.review_claimable === true,
        }
      : null;

  const latestDecision = normalizeDecision(dto.LatestDecision);
  const decisions: NormalizedDecision[] = Array.isArray(dto.Decisions)
    ? dto.Decisions.map(normalizeDecision).filter(
        (item): item is NormalizedDecision => item !== null,
      )
    : [];

  const rawGates = dto.Gates as Record<string, unknown>;
  const reqCount = Number(rawGates.requirement_count ?? 0);
  const satCount = Number(rawGates.satisfied_count ?? 0);
  const rawUnmet = Array.isArray(rawGates.unmet) ? rawGates.unmet : [];
  const rawActions = Array.isArray(rawGates.next_actions) ? rawGates.next_actions : [];
  const unmet: NormalizedGateUnmet[] = rawUnmet.map((entry, idx) => {
    const row = asRecord(entry) ?? {};
    return {
      policyId: String(row.policy_id ?? ""),
      requirementKey: String(row.requirement_key ?? ""),
      reason: String(row.reason ?? ""),
      nextAction: nonEmptyString(rawActions[idx]),
    };
  });
  const gates: NormalizedGates = {
    enforcementPoint: String(rawGates.enforcement_point ?? ""),
    snapshotFingerprint: nonEmptyString(rawGates.snapshot_fingerprint),
    requirementCount: reqCount,
    satisfiedCount: satCount,
    state: reqCount === 0 ? "none" : unmet.length === 0 ? "complete" : "unmet",
    unmet,
  };

  const reservations: NormalizedReservation[] = (dto.Reservations ?? []).map((item) => {
    const row = item as Record<string, unknown>;
    return {
      id: String(row.ID),
      issueId: String(row.IssueID),
      attemptId: String(row.AttemptID),
      kind: String(row.Kind ?? ""),
      displayValue: String(row.DisplayValue ?? ""),
      status: String(row.Status ?? ""),
      createdAt: formatUTC(row.CreatedAt),
      releasedAt: row.ReleasedAt ? formatUTC(row.ReleasedAt) : null,
      releaseReason: nonEmptyString(row.ReleaseReason),
    };
  });

  const activity: NormalizedActivityItem[] = (dto.Activity?.Items ?? []).map(
    (entry, idx) => {
      const row = entry as Record<string, unknown>;
      const entityType = String(row.entity_type ?? "event");
      const entityId = String(row.entity_id ?? idx);
      const meta = summarizeActivityMeta(row);
      return {
        key: `${entityType}::${entityId}::${idx}`,
        entityType,
        entityId,
        summary: summarizeActivity(row),
        occurredAt: formatUTC(row.occurred_at),
        ...(meta.length > 0 ? { meta } : {}),
      };
    },
  );

  const labelById = new Map<string, string>();
  const nodes: NormalizedGraphNode[] = (dto.Graph?.nodes ?? []).map((rawNode) => {
    const row = rawNode as Record<string, unknown>;
    const nodeId = String(row.ID ?? "");
    const nodeDisplay = nonEmptyString(row.DisplayID) ?? nodeId;
    labelById.set(nodeId, nodeDisplay);
    return {
      id: nodeId,
      displayId: nodeDisplay,
      title: String(row.Title ?? nodeDisplay),
      effectiveStatus: String(row.EffectiveStatus ?? row.Status ?? ""),
    };
  });
  const edges: NormalizedGraphEdge[] = (dto.Graph?.edges ?? []).map((edge) => ({
    sourceId: edge.source_issue_id,
    sourceLabel: labelById.get(edge.source_issue_id) ?? edge.source_issue_id,
    targetId: edge.target_issue_id,
    targetLabel: labelById.get(edge.target_issue_id) ?? edge.target_issue_id,
    type: edge.type,
  }));

  const rawLabels = Array.isArray(issue.Labels) ? issue.Labels : [];
  const labels = rawLabels
    .map((entry) => nonEmptyString(asRecord(entry)?.Name))
    .filter((item): item is string => Boolean(item));

  return {
    id,
    displayId,
    identifier,
    title: String(issue.Title ?? identifier),
    type: String(issue.Type ?? ""),
    priority: String(issue.Priority ?? ""),
    version: Number(issue.Version ?? 0),
    effectiveStatus: String(dto.effective_status),
    storedStatus: String(issue.Status ?? ""),
    createdAt: formatUTC(issue.CreatedAt),
    updatedAt: formatUTC(issue.UpdatedAt),
    closedAt: issue.ClosedAt ? formatUTC(issue.ClosedAt) : null,
    archivedAt: issue.ArchivedAt ? formatUTC(issue.ArchivedAt) : null,
    description: nonEmptyString(issue.Description),
    acceptanceCriteria: nonEmptyString(issue.AcceptanceCriteria),
    blockedReason: nonEmptyString(issue.BlockedReason),
    labels,
    rootIssue,
    latestAttempt,
    openReview,
    openReviewState,
    latestDecision,
    decisions,
    gates,
    reservations,
    hasMoreReservations: Boolean(dto.HasMoreReservations),
    activity,
    hasMoreActivity: Boolean(dto.Activity?.HasMore),
    graph: {
      nodes,
      edges,
      warnings: Array.isArray(dto.Graph?.warnings) ? [...dto.Graph.warnings] : [],
      truncated: Boolean(dto.Graph?.truncated),
    },
  };
}

export const RETURN_CONTEXT_KEY = "rhizome.board.returnContext.v1";

export interface BoardReturnContext {
  targetIds: string[];
  label: string;
  path: string;
}

export function normalizeSafeBoardPath(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  if (!trimmed) return null;
  if (
    /[\u0000-\u001f\u007f\\]/.test(trimmed) ||
    trimmed.startsWith("//") ||
    /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)
  ) {
    return null;
  }
  if (!trimmed.startsWith("/") || trimmed.includes("..")) {
    return null;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed, "http://rhizome.local");
  } catch {
    return null;
  }
  if (parsed.origin !== "http://rhizome.local") {
    return null;
  }
  const { pathname, search, hash } = parsed;
  if (pathname === "/search") {
    if (hash) return null;
    return `/search${search}`;
  }
  if (pathname === "/") {
    if (search) return null;
    if (!hash || hash === "#") return "/";
    if (/^#issues(?:\?.*)?$/i.test(hash)) {
      const qIdx = hash.indexOf("?");
      if (qIdx < 0) return "/#issues";
      const rawQuery = hash.slice(qIdx + 1);
      return rawQuery ? `/#issues?${rawQuery}` : "/#issues";
    }
    if (/^#graph(?:\?.*)?$/i.test(hash)) {
      const qIdx = hash.indexOf("?");
      if (qIdx < 0) return "/#graph";
      const rawQuery = hash.slice(qIdx + 1);
      return rawQuery ? `/#graph?${rawQuery}` : "/#graph";
    }
  }
  return null;
}

export function returnLabelForBoardPath(path: string): string {
  if (path.startsWith("/search")) return "Back to search";
  if (path.startsWith("/#issues")) return "Back to issues";
  if (path.startsWith("/#graph")) return "Back to graph";
  return "Overview";
}

export function saveBoardReturnContext(
  targetIds: string | readonly string[],
  path: string,
  label?: string,
): void {
  const safePath = normalizeSafeBoardPath(path);
  if (!safePath) return;
  const rawList = Array.isArray(targetIds) ? targetIds : [targetIds];
  const ids = Array.from(
    new Set(
      rawList
        .map((entry) => (typeof entry === "string" ? entry.trim() : ""))
        .filter(Boolean),
    ),
  );
  if (ids.length === 0) return;
  const resolvedLabel = label?.trim() || returnLabelForBoardPath(safePath);
  try {
    window.sessionStorage.setItem(
      RETURN_CONTEXT_KEY,
      JSON.stringify({
        targetIds: ids,
        label: resolvedLabel,
        path: safePath,
      } satisfies BoardReturnContext),
    );
  } catch {
    // Storage may be disabled; native browser Back remains available.
  }
}

export function readBoardReturnContext(
  issueIds: readonly string[],
): BoardReturnContext | null {
  try {
    const raw = window.sessionStorage.getItem(RETURN_CONTEXT_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as {
      targetIds?: unknown;
      label?: unknown;
      path?: unknown;
    };
    const safePath = normalizeSafeBoardPath(parsed?.path);
    if (!safePath) {
      window.sessionStorage.removeItem(RETURN_CONTEXT_KEY);
      return null;
    }
    const storedIds = Array.isArray(parsed?.targetIds)
      ? parsed.targetIds
          .map((entry) =>
            typeof entry === "string" ? entry.trim().toUpperCase() : "",
          )
          .filter(Boolean)
      : [];
    if (storedIds.length === 0) {
      window.sessionStorage.removeItem(RETURN_CONTEXT_KEY);
      return null;
    }
    const lookup = new Set(storedIds);
    const matched = issueIds.some((candidate) =>
      lookup.has(candidate.trim().toUpperCase()),
    );
    if (!matched) {
      return null;
    }
    const label =
      typeof parsed?.label === "string" && parsed.label.trim()
        ? parsed.label.trim()
        : returnLabelForBoardPath(safePath);
    return {
      targetIds: storedIds,
      label,
      path: safePath,
    };
  } catch {
    return null;
  }
}

export function isSafeSearchReturnPath(value: unknown): value is string {
  return (
    typeof value === "string" &&
    /^\/search(?:\?[^#]*)?$/.test(value)
  );
}

export function saveSearchReturnMarker(
  targetId: string,
  returnPath: string,
  _nowMs = Date.now(),
): void {
  saveBoardReturnContext([targetId], returnPath, "Back to search");
}

export function consumeSearchReturnMarker(
  issueIds: string[],
  _nowMs = Date.now(),
): string | null {
  const ctx = readBoardReturnContext(issueIds);
  if (!ctx || !isSafeSearchReturnPath(ctx.path)) {
    return null;
  }
  return ctx.path;
}
