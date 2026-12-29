import type { BoardDTO } from "../api/decoders";

export type ImpactTargetClassification =
  | "confirmed_release"
  | "blocked_otherwise"
  | "unknown";

export interface BlockerImpactTarget {
  readonly id: string;
  readonly displayId: string;
  readonly title: string;
  readonly classification: ImpactTargetClassification;
  readonly reason: string;
}

export interface BlockerImpactEntry {
  readonly sourceId: string;
  readonly sourceDisplayId: string;
  readonly sourceTitle: string;
  readonly sourceSequenceNo: number;
  readonly confirmedReleaseCount: number;
  readonly blockedOtherwiseCount: number;
  readonly unknownCount: number;
  readonly directTargetCount: number;
  readonly isLowerBound: boolean;
  readonly targets: readonly BlockerImpactTarget[];
}

export interface BlockerImpactSummary {
  readonly isIncomplete: boolean;
  readonly entries: readonly BlockerImpactEntry[];
}

function isResolvedNode(node: Record<string, unknown>): boolean {
  const status = String(node.status ?? "").toLowerCase();
  const effectiveStatus = String(node.effective_status ?? "").toLowerCase();
  return (
    status === "done" ||
    status === "cancelled" ||
    effectiveStatus === "done" ||
    effectiveStatus === "cancelled" ||
    (node.archived_at !== null && node.archived_at !== undefined)
  );
}

function serverUnresolvedCount(node: Record<string, unknown>): number | null {
  const value = node.unresolved_blocker_count;
  if (typeof value === "number" && Number.isFinite(value) && value >= 0) {
    return Math.floor(value);
  }
  return null;
}

function nodeDisplayId(node: Record<string, unknown> | undefined, fallbackId: string): string {
  if (node && typeof node.display_id === "string" && node.display_id.trim()) {
    return node.display_id.trim();
  }
  return fallbackId;
}

function nodeSequenceNo(node: Record<string, unknown> | undefined): number {
  const value = node?.sequence_no;
  return typeof value === "number" && Number.isFinite(value)
    ? value
    : Number.POSITIVE_INFINITY;
}

export function computeBlockerImpact(
  graph: BoardDTO["planning_graph"],
): BlockerImpactSummary {
  const isIncomplete = Boolean(graph.truncated);
  const nodeById = new Map<string, Record<string, unknown>>();
  for (const node of graph.nodes) {
    const id = String(node.id ?? "");
    if (!id) continue;
    nodeById.set(id, node);
  }

  // Deduplicate unresolved direct `blocks` edges.
  const outgoingBySource = new Map<string, Set<string>>();
  const incomingByTarget = new Map<string, Set<string>>();

  for (const edge of graph.edges) {
    if (edge.type !== "blocks") continue;
    const src = edge.source_issue_id;
    const dst = edge.target_issue_id;
    if (!src || !dst || src === dst) continue;
    const srcNode = nodeById.get(src);
    const dstNode = nodeById.get(dst);
    if (srcNode && isResolvedNode(srcNode)) continue;
    if (dstNode && isResolvedNode(dstNode)) continue;

    let out = outgoingBySource.get(src);
    if (!out) {
      out = new Set<string>();
      outgoingBySource.set(src, out);
    }
    out.add(dst);

    let inc = incomingByTarget.get(dst);
    if (!inc) {
      inc = new Set<string>();
      incomingByTarget.set(dst, inc);
    }
    inc.add(src);
  }

  const entries: BlockerImpactEntry[] = [];

  for (const [sourceId, targetIds] of outgoingBySource.entries()) {
    const srcNode = nodeById.get(sourceId);
    const sourceDisplayId = nodeDisplayId(srcNode, sourceId);
    const sourceTitle =
      srcNode && typeof srcNode.title === "string" ? srcNode.title : sourceDisplayId;
    const sourceSequenceNo = nodeSequenceNo(srcNode);

    const targets: BlockerImpactTarget[] = [];
    let confirmedReleaseCount = 0;
    let blockedOtherwiseCount = 0;
    let unknownCount = 0;

    for (const targetId of targetIds) {
      const dstNode = nodeById.get(targetId);
      if (!dstNode) {
        unknownCount++;
        targets.push({
          id: targetId,
          displayId: targetId,
          title: "Outside loaded graph",
          classification: "unknown",
          reason: "Target node absent from loaded graph",
        });
        continue;
      }

      const displayId = nodeDisplayId(dstNode, targetId);
      const title = typeof dstNode.title === "string" ? dstNode.title : displayId;
      const storedStatus = String(dstNode.status ?? "").toLowerCase();
      const effectiveStatus = String(dstNode.effective_status ?? storedStatus).toLowerCase();
      const issueType = String(dstNode.type ?? "").toLowerCase();
      const manualReason =
        typeof dstNode.blocked_reason === "string" && dstNode.blocked_reason.trim().length > 0;
      const visibleIncoming = incomingByTarget.get(targetId)?.size ?? 1;
      const serverCount = serverUnresolvedCount(dstNode);

      if (storedStatus === "blocked" || manualReason) {
        blockedOtherwiseCount++;
        targets.push({
          id: targetId,
          displayId,
          title,
          classification: "blocked_otherwise",
          reason: "Manual block remains",
        });
        continue;
      }

      if (issueType === "epic") {
        blockedOtherwiseCount++;
        targets.push({
          id: targetId,
          displayId,
          title,
          classification: "blocked_otherwise",
          reason: "Epic container",
        });
        continue;
      }

      if (effectiveStatus === "in_progress" || storedStatus === "review" || storedStatus === "open") {
        blockedOtherwiseCount++;
        targets.push({
          id: targetId,
          displayId,
          title,
          classification: "blocked_otherwise",
          reason: `Status is ${effectiveStatus || storedStatus}`,
        });
        continue;
      }

      if (isIncomplete && serverCount === null) {
        unknownCount++;
        targets.push({
          id: targetId,
          displayId,
          title,
          classification: "unknown",
          reason: "Unresolved blocker count unavailable on partial graph",
        });
        continue;
      }

      const remaining = Math.max(serverCount ?? 0, visibleIncoming);
      if (remaining > 1) {
        blockedOtherwiseCount++;
        const others = remaining - 1;
        targets.push({
          id: targetId,
          displayId,
          title,
          classification: "blocked_otherwise",
          reason:
            others === 1
              ? "1 other blocker remains"
              : `${others} other blockers remain`,
        });
        continue;
      }

      if (storedStatus === "ready" && remaining === 1) {
        confirmedReleaseCount++;
        targets.push({
          id: targetId,
          displayId,
          title,
          classification: "confirmed_release",
          reason: "Only remaining blocker",
        });
        continue;
      }

      unknownCount++;
      targets.push({
        id: targetId,
        displayId,
        title,
        classification: "unknown",
        reason: "Cannot confirm release readiness",
      });
    }

    targets.sort((a, b) => {
      const rank = (c: ImpactTargetClassification) =>
        c === "confirmed_release" ? 0 : c === "blocked_otherwise" ? 1 : 2;
      const byClass = rank(a.classification) - rank(b.classification);
      if (byClass !== 0) return byClass;
      return a.displayId.localeCompare(b.displayId);
    });

    entries.push({
      sourceId,
      sourceDisplayId,
      sourceTitle,
      sourceSequenceNo,
      confirmedReleaseCount,
      blockedOtherwiseCount,
      unknownCount,
      directTargetCount: targets.length,
      isLowerBound: isIncomplete,
      targets,
    });
  }

  entries.sort((a, b) => {
    if (a.confirmedReleaseCount !== b.confirmedReleaseCount) {
      return b.confirmedReleaseCount - a.confirmedReleaseCount;
    }
    if (a.directTargetCount !== b.directTargetCount) {
      return b.directTargetCount - a.directTargetCount;
    }
    if (a.sourceSequenceNo !== b.sourceSequenceNo) {
      return a.sourceSequenceNo - b.sourceSequenceNo;
    }
    return a.sourceDisplayId.localeCompare(b.sourceDisplayId);
  });

  return {
    isIncomplete,
    entries,
  };
}
