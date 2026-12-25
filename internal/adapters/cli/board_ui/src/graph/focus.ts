import type {
  GraphEdgeInput,
  GraphNodeInput,
  NormalizedGraph,
} from "./layout";

export interface FocusRelationItem {
  readonly edgeSig: string;
  readonly type: string;
  readonly peerId: string;
  readonly peerDisplayId: string;
  readonly peerTitle: string;
  readonly direction: "incoming" | "outgoing" | "undirected";
}

export interface GraphFocusResult {
  readonly query: string;
  readonly node: GraphNodeInput | null;
  readonly highlightedNodeIds: ReadonlySet<string>;
  readonly highlightedEdgeSigs: ReadonlySet<string>;
  readonly incoming: readonly FocusRelationItem[];
  readonly outgoing: readonly FocusRelationItem[];
  readonly related: readonly FocusRelationItem[];
  readonly missingLabel: string | null;
  readonly missingDetailHref: string | null;
  readonly missingScopeNote: string | null;
}

export function isGraphHash(hash: string): boolean {
  const raw = hash.startsWith("#") ? hash.slice(1) : hash;
  return raw === "graph" || raw.startsWith("graph?");
}

export function parseGraphFocusHash(hash: string): string | null {
  const raw = hash.startsWith("#") ? hash.slice(1) : hash;
  if (!raw.startsWith("graph?")) return null;
  const params = new URLSearchParams(raw.slice("graph?".length));
  const value = (params.get("focus") ?? "").trim();
  return value || null;
}

export function buildGraphFocusHash(identifier: string | null): string {
  const trimmed = typeof identifier === "string" ? identifier.trim() : "";
  if (!trimmed) return "#graph";
  const params = new URLSearchParams();
  params.set("focus", trimmed);
  return `#graph?${params.toString()}`;
}

export function normalizeIssueLookupId(value: string): string | null {
  const trimmed = value.trim();
  if (/^ISSUE-[1-9][0-9]*$/i.test(trimmed)) return trimmed.toUpperCase();
  if (/^[0-9A-HJKMNP-TV-Z]{26}$/i.test(trimmed)) return trimmed.toUpperCase();
  return null;
}

export function edgeSignature(
  edge: Pick<GraphEdgeInput, "source_issue_id" | "type" | "target_issue_id">,
): string {
  return `${edge.source_issue_id}::${edge.type}::${edge.target_issue_id}`;
}

export function resolveGraphNode(
  graph: NormalizedGraph,
  query: string,
): GraphNodeInput | null {
  const trimmed = query.trim();
  if (!trimmed) return null;
  const upper = trimmed.toUpperCase();
  for (const node of graph.nodes) {
    if (
      node.id === trimmed ||
      node.id.toUpperCase() === upper ||
      node.displayId.toUpperCase() === upper
    ) {
      return node;
    }
  }
  return null;
}

export function suggestGraphNodes(
  graph: NormalizedGraph,
  query: string,
  limit = 6,
): GraphNodeInput[] {
  const trimmed = query.trim().toLowerCase();
  if (!trimmed || limit <= 0) return [];

  const scored: { rank: number; node: GraphNodeInput }[] = [];
  for (const node of graph.nodes) {
    const idLower = node.id.toLowerCase();
    const displayLower = node.displayId.toLowerCase();
    const titleLower = node.title.toLowerCase();
    let rank = -1;
    if (displayLower === trimmed || idLower === trimmed) rank = 0;
    else if (displayLower.startsWith(trimmed) || idLower.startsWith(trimmed))
      rank = 1;
    else if (displayLower.includes(trimmed) || idLower.includes(trimmed))
      rank = 2;
    else if (titleLower.includes(trimmed)) rank = 3;
    if (rank >= 0) scored.push({ rank, node });
  }

  scored.sort((a, b) => {
    if (a.rank !== b.rank) return a.rank - b.rank;
    return a.node.displayId.localeCompare(b.node.displayId);
  });
  return scored.slice(0, limit).map((item) => item.node);
}

export function computeGraphFocus(
  graph: NormalizedGraph,
  rawQuery: string | null,
): GraphFocusResult | null {
  const query = typeof rawQuery === "string" ? rawQuery.trim() : "";
  if (!query) return null;

  const node = resolveGraphNode(graph, query);
  if (!node) {
    const normalizedId = normalizeIssueLookupId(query);
    const missingLabel = normalizedId ?? query;
    const missingDetailHref = normalizedId
      ? `/issues/${encodeURIComponent(normalizedId)}`
      : null;
    const retained = graph.retainedNodeCount || graph.nodes.length;
    const missingScopeNote = graph.truncated
      ? graph.summary.nodeCount > retained
        ? `"${missingLabel}" is not in the retained planning graph (${retained} of ${graph.summary.nodeCount} nodes retained; the planning graph also excludes done, cancelled, and archived issues).`
        : `"${missingLabel}" is not in the retained planning graph (truncated to the first ${retained} nodes; the planning graph also excludes done, cancelled, and archived issues).`
      : `"${missingLabel}" is not in the loaded planning graph (the planning graph excludes done, cancelled, and archived issues).`;

    return {
      query,
      node: null,
      highlightedNodeIds: new Set<string>(),
      highlightedEdgeSigs: new Set<string>(),
      incoming: [],
      outgoing: [],
      related: [],
      missingLabel,
      missingDetailHref,
      missingScopeNote,
    };
  }

  const nodeById = new Map<string, GraphNodeInput>();
  for (const item of graph.nodes) {
    nodeById.set(item.id, item);
  }

  const highlightedNodeIds = new Set<string>([node.id]);
  const highlightedEdgeSigs = new Set<string>();
  const incoming: FocusRelationItem[] = [];
  const outgoing: FocusRelationItem[] = [];
  const related: FocusRelationItem[] = [];

  for (const edge of graph.edges) {
    if (
      !edge.type ||
      !edge.source_issue_id ||
      !edge.target_issue_id ||
      edge.source_issue_id === edge.target_issue_id
    ) {
      continue;
    }
    const sourceNode = nodeById.get(edge.source_issue_id);
    const targetNode = nodeById.get(edge.target_issue_id);
    if (!sourceNode || !targetNode) continue;

    if (edge.source_issue_id !== node.id && edge.target_issue_id !== node.id) {
      continue;
    }
    const sig = edgeSignature(edge);
    highlightedEdgeSigs.add(sig);
    highlightedNodeIds.add(sourceNode.id);
    highlightedNodeIds.add(targetNode.id);

    if (edge.type === "related_to") {
      const peer = sourceNode.id === node.id ? targetNode : sourceNode;
      related.push({
        edgeSig: sig,
        type: edge.type,
        peerId: peer.id,
        peerDisplayId: peer.displayId || peer.id,
        peerTitle: peer.title,
        direction: "undirected",
      });
    } else if (edge.source_issue_id === node.id) {
      outgoing.push({
        edgeSig: sig,
        type: edge.type,
        peerId: targetNode.id,
        peerDisplayId: targetNode.displayId || targetNode.id,
        peerTitle: targetNode.title,
        direction: "outgoing",
      });
    } else {
      incoming.push({
        edgeSig: sig,
        type: edge.type,
        peerId: sourceNode.id,
        peerDisplayId: sourceNode.displayId || sourceNode.id,
        peerTitle: sourceNode.title,
        direction: "incoming",
      });
    }
  }

  return {
    query,
    node,
    highlightedNodeIds,
    highlightedEdgeSigs,
    incoming,
    outgoing,
    related,
    missingLabel: null,
    missingDetailHref: null,
    missingScopeNote: null,
  };
}
