import type { BoardDTO, IssueDTO } from "../api/decoders";

export interface GraphNodeInput {
  id: string;
  displayId: string;
  title: string;
  effectiveStatus: string;
  type?: string;
  priority?: string;
}

export interface GraphEdgeInput {
  source_issue_id: string;
  target_issue_id: string;
  type: string;
}

export interface NormalizedGraph {
  nodes: GraphNodeInput[];
  edges: GraphEdgeInput[];
  entryPoints: string[];
  blockingNodes: string[];
  summary: {
    nodeCount: number;
    edgeCount: number;
    entryPointCount: number;
    blockingNodeCount: number;
  };
  truncated: boolean;
  truncationReason: string | null;
  retainedNodeCount: number;
}

export interface PositionedNode extends GraphNodeInput {
  x: number;
  y: number;
  width: number;
  height: number;
  layer: number;
  column: number;
}

export interface PositionedEdge extends GraphEdgeInput {
  key: string;
  sourceLabel: string;
  targetLabel: string;
  path: string;
  labelX: number;
  labelY: number;
  directed: boolean;
}

export interface GraphLayout {
  width: number;
  height: number;
  nodes: PositionedNode[];
  edges: PositionedEdge[];
  layers: Record<string, number>;
}

export interface NodePositionOffset {
  dx: number;
  dy: number;
}

export type NodePositionOverrides = Readonly<
  Record<string, NodePositionOffset>
>;

export interface EdgeGeometry {
  path: string;
  labelX: number;
  labelY: number;
}

function routeColumnEdge(
  source: PositionedNode,
  target: PositionedNode,
): EdgeGeometry {
  if (target.column > source.column) {
    const sx = source.x + source.width;
    const sy = source.y + source.height / 2;
    const tx = target.x;
    const ty = target.y + target.height / 2;
    const dx = Math.max(24, (tx - sx) * 0.5);
    return {
      path: `M ${sx} ${sy} C ${sx + dx} ${sy}, ${tx - dx} ${ty}, ${tx} ${ty}`,
      labelX: (sx + tx) / 2,
      labelY: (sy + ty) / 2 - 6,
    };
  }
  if (target.column === source.column) {
    const sx = source.x + source.width;
    const sy = source.y + source.height / 2;
    const tx = target.x + target.width;
    const ty = target.y + target.height / 2;
    const offset = 36 + Math.min(24, Math.abs(ty - sy) * 0.15);
    return {
      path: `M ${sx} ${sy} C ${sx + offset} ${sy}, ${tx + offset} ${ty}, ${tx} ${ty}`,
      labelX: sx + offset - 6,
      labelY: (sy + ty) / 2,
    };
  }
  const sx = source.x + source.width / 2;
  const sy = source.y;
  const tx = target.x + target.width / 2;
  const ty = target.y;
  const arcY = Math.max(8, Math.min(sy, ty) - 34);
  return {
    path: `M ${sx} ${sy} C ${sx} ${arcY}, ${tx} ${arcY}, ${tx} ${ty}`,
    labelX: (sx + tx) / 2,
    labelY: arcY - 2,
  };
}

export function routeCoordinateEdge(
  source: PositionedNode,
  target: PositionedNode,
): EdgeGeometry {
  const scx = source.x + source.width / 2;
  const scy = source.y + source.height / 2;
  const tcx = target.x + target.width / 2;
  const tcy = target.y + target.height / 2;
  const deltaX = tcx - scx;
  const deltaY = tcy - scy;

  // Target is to the right of source.
  if (target.x >= source.x + source.width - 12) {
    const sx = source.x + source.width;
    const sy = scy;
    const tx = target.x;
    const ty = tcy;
    const dx = Math.max(24, Math.abs(tx - sx) * 0.5);
    return {
      path: `M ${sx} ${sy} C ${sx + dx} ${sy}, ${tx - dx} ${ty}, ${tx} ${ty}`,
      labelX: (sx + tx) / 2,
      labelY: (sy + ty) / 2 - 6,
    };
  }

  // Target is to the left of source.
  if (source.x >= target.x + target.width - 12) {
    const sx = source.x;
    const sy = scy;
    const tx = target.x + target.width;
    const ty = tcy;
    const dx = Math.max(24, Math.abs(sx - tx) * 0.5);
    return {
      path: `M ${sx} ${sy} C ${sx - dx} ${sy}, ${tx + dx} ${ty}, ${tx} ${ty}`,
      labelX: (sx + tx) / 2,
      labelY: (sy + ty) / 2 - 6,
    };
  }

  // Target is below source.
  if (deltaY >= 0 && target.y >= source.y + source.height - 12) {
    const sx = scx;
    const sy = source.y + source.height;
    const tx = tcx;
    const ty = target.y;
    const dy = Math.max(24, Math.abs(ty - sy) * 0.5);
    return {
      path: `M ${sx} ${sy} C ${sx} ${sy + dy}, ${tx} ${ty - dy}, ${tx} ${ty}`,
      labelX: (sx + tx) / 2 + 6,
      labelY: (sy + ty) / 2,
    };
  }

  // Target is above source.
  if (deltaY < 0 && source.y >= target.y + target.height - 12) {
    const sx = scx;
    const sy = source.y;
    const tx = tcx;
    const ty = target.y + target.height;
    const dy = Math.max(24, Math.abs(sy - ty) * 0.5);
    return {
      path: `M ${sx} ${sy} C ${sx} ${sy - dy}, ${tx} ${ty + dy}, ${tx} ${ty}`,
      labelX: (sx + tx) / 2 + 6,
      labelY: (sy + ty) / 2,
    };
  }

  // Overlapping boxes fallback.
  if (Math.abs(deltaX) >= Math.abs(deltaY)) {
    const right = deltaX >= 0;
    const sx = right ? source.x + source.width : source.x;
    const sy = scy;
    const tx = right ? target.x : target.x + target.width;
    const ty = tcy;
    const dx = 28;
    return {
      path: right
        ? `M ${sx} ${sy} C ${sx + dx} ${sy}, ${tx - dx} ${ty}, ${tx} ${ty}`
        : `M ${sx} ${sy} C ${sx - dx} ${sy}, ${tx + dx} ${ty}, ${tx} ${ty}`,
      labelX: (sx + tx) / 2,
      labelY: (sy + ty) / 2 - 6,
    };
  }

  const below = deltaY >= 0;
  const sx = scx;
  const sy = below ? source.y + source.height : source.y;
  const tx = tcx;
  const ty = below ? target.y : target.y + target.height;
  const dy = 28;
  return {
    path: below
      ? `M ${sx} ${sy} C ${sx} ${sy + dy}, ${tx} ${ty - dy}, ${tx} ${ty}`
      : `M ${sx} ${sy} C ${sx} ${sy - dy}, ${tx} ${ty + dy}, ${tx} ${ty}`,
    labelX: (sx + tx) / 2 + 6,
    labelY: (sy + ty) / 2,
  };
}

export function collectContainsDescendants(
  rootNodeId: string,
  nodes: readonly { id: string }[],
  edges: readonly GraphEdgeInput[],
): string[] {
  const validIds = new Set(nodes.map((node) => node.id));
  if (!validIds.has(rootNodeId)) {
    return [];
  }

  const childrenByParent = new Map<string, string[]>();
  for (const edge of edges) {
    if (edge.type !== "contains") continue;
    if (
      !validIds.has(edge.source_issue_id) ||
      !validIds.has(edge.target_issue_id) ||
      edge.source_issue_id === edge.target_issue_id
    ) {
      continue;
    }
    let children = childrenByParent.get(edge.source_issue_id);
    if (!children) {
      children = [];
      childrenByParent.set(edge.source_issue_id, children);
    }
    children.push(edge.target_issue_id);
  }

  const visited = new Set<string>([rootNodeId]);
  const order: string[] = [rootNodeId];
  for (let i = 0; i < order.length; i += 1) {
    const current = order[i]!;
    const children = childrenByParent.get(current);
    if (!children) continue;
    for (const child of children) {
      if (visited.has(child)) continue;
      visited.add(child);
      order.push(child);
    }
  }
  return order;
}

export function applyNodePositionOverrides(
  base: GraphLayout,
  overrides: NodePositionOverrides | null | undefined,
): GraphLayout {
  if (!overrides || base.nodes.length === 0) {
    return base;
  }

  const cleanOffsets = new Map<string, NodePositionOffset>();
  for (const [id, offset] of Object.entries(overrides)) {
    if (!offset) continue;
    const dx = Number.isFinite(offset.dx) ? offset.dx : 0;
    const dy = Number.isFinite(offset.dy) ? offset.dy : 0;
    if (dx !== 0 || dy !== 0) {
      cleanOffsets.set(id, { dx, dy });
    }
  }
  if (cleanOffsets.size === 0) {
    return base;
  }

  const movedIds = new Set<string>();
  const nextNodes: PositionedNode[] = base.nodes.map((node) => {
    const offset = cleanOffsets.get(node.id);
    if (!offset) {
      return node;
    }
    const x = Math.max(FULL_PADDING, node.x + offset.dx);
    const y = Math.max(FULL_PADDING, node.y + offset.dy);
    if (x === node.x && y === node.y) {
      return node;
    }
    movedIds.add(node.id);
    return { ...node, x, y };
  });

  if (movedIds.size === 0) {
    return base;
  }

  let width = base.width;
  let height = base.height;
  const byId = new Map<string, PositionedNode>();
  for (const node of nextNodes) {
    byId.set(node.id, node);
    if (movedIds.has(node.id)) {
      width = Math.max(width, node.x + node.width + FULL_PADDING);
      height = Math.max(height, node.y + node.height + FULL_PADDING);
    }
  }

  const nextEdges: PositionedEdge[] = base.edges.map((edge) => {
    if (
      !movedIds.has(edge.source_issue_id) &&
      !movedIds.has(edge.target_issue_id)
    ) {
      return edge;
    }
    const source = byId.get(edge.source_issue_id);
    const target = byId.get(edge.target_issue_id);
    if (!source || !target) {
      return edge;
    }
    const geom = routeCoordinateEdge(source, target);
    return { ...edge, ...geom };
  });

  return {
    width,
    height,
    nodes: nextNodes,
    edges: nextEdges,
    layers: base.layers,
  };
}

export const FULL_BOX_WIDTH = 184;
export const FULL_BOX_HEIGHT = 66;
export const FULL_COLUMN_GAP = 72;
export const FULL_ROW_GAP = 32;
export const FULL_PADDING = 20;
export const FULL_MAX_PER_COLUMN = 8;

export const PREVIEW_BOX_WIDTH = 184;
export const PREVIEW_BOX_HEIGHT = 66;
export const PREVIEW_H_GAP = 24;
export const PREVIEW_V_GAP = 40;
export const PREVIEW_PADDING = 16;

function nonEmpty(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

export function normalizeBoardGraph(
  graph: BoardDTO["planning_graph"],
): NormalizedGraph {
  const nodes: GraphNodeInput[] = (graph.nodes ?? []).map((raw) => {
    const id = nonEmpty(raw.id);
    const displayId = nonEmpty(raw.display_id) || id;
    const type = nonEmpty(raw.type);
    const priority = nonEmpty(raw.priority);
    return {
      id,
      displayId,
      title: typeof raw.title === "string" ? raw.title : displayId,
      effectiveStatus:
        nonEmpty(raw.effective_status) || nonEmpty(raw.status) || "open",
      ...(type ? { type } : {}),
      ...(priority ? { priority } : {}),
    };
  });
  const edges: GraphEdgeInput[] = (graph.edges ?? []).map((edge) => ({
    source_issue_id: nonEmpty(edge.source_issue_id),
    target_issue_id: nonEmpty(edge.target_issue_id),
    type: nonEmpty(edge.type),
  }));
  return {
    nodes,
    edges,
    entryPoints: Array.isArray(graph.entry_points)
      ? graph.entry_points.map(nonEmpty).filter(Boolean)
      : [],
    blockingNodes: Array.isArray(graph.blocking_nodes)
      ? graph.blocking_nodes.map(nonEmpty).filter(Boolean)
      : [],
    summary: {
      nodeCount: Number(graph.summary?.node_count ?? nodes.length),
      edgeCount: Number(graph.summary?.edge_count ?? edges.length),
      entryPointCount: Number(graph.summary?.entry_point_count ?? 0),
      blockingNodeCount: Number(graph.summary?.blocking_node_count ?? 0),
    },
    truncated: Boolean(graph.truncated),
    truncationReason:
      typeof graph.truncation_reason === "string" && graph.truncation_reason
        ? graph.truncation_reason
        : null,
    retainedNodeCount: Number(graph.retained_node_count ?? nodes.length),
  };
}

export function normalizeIssueGraph(graph: IssueDTO["Graph"]): NormalizedGraph {
  const nodes: GraphNodeInput[] = (graph.nodes ?? []).map((raw) => {
    const id = nonEmpty(raw.ID);
    const displayId = nonEmpty(raw.DisplayID) || id;
    const type = nonEmpty(raw.Type);
    const priority = nonEmpty(raw.Priority);
    return {
      id,
      displayId,
      title: typeof raw.Title === "string" ? raw.Title : displayId,
      effectiveStatus:
        nonEmpty(raw.EffectiveStatus) || nonEmpty(raw.Status) || "open",
      ...(type ? { type } : {}),
      ...(priority ? { priority } : {}),
    };
  });
  const edges: GraphEdgeInput[] = (graph.edges ?? []).map((edge) => ({
    source_issue_id: nonEmpty(edge.source_issue_id),
    target_issue_id: nonEmpty(edge.target_issue_id),
    type: nonEmpty(edge.type),
  }));
  return {
    nodes,
    edges,
    entryPoints: Array.isArray(graph.entry_points)
      ? graph.entry_points.map(nonEmpty).filter(Boolean)
      : [],
    blockingNodes: Array.isArray(graph.blocking_nodes)
      ? graph.blocking_nodes.map(nonEmpty).filter(Boolean)
      : [],
    summary: {
      nodeCount: Number(graph.summary?.node_count ?? nodes.length),
      edgeCount: Number(graph.summary?.edge_count ?? edges.length),
      entryPointCount: Number(graph.summary?.entry_point_count ?? 0),
      blockingNodeCount: Number(graph.summary?.blocking_node_count ?? 0),
    },
    truncated: Boolean(graph.truncated),
    truncationReason:
      typeof graph.truncation_reason === "string" && graph.truncation_reason
        ? graph.truncation_reason
        : null,
    retainedNodeCount: nodes.length,
  };
}

export function filterValidEdges(
  nodes: readonly GraphNodeInput[],
  edges: readonly GraphEdgeInput[],
): GraphEdgeInput[] {
  const known = new Set(nodes.map((node) => node.id));
  return edges.filter(
    (edge) =>
      Boolean(edge.type) &&
      Boolean(edge.source_issue_id) &&
      Boolean(edge.target_issue_id) &&
      edge.source_issue_id !== edge.target_issue_id &&
      known.has(edge.source_issue_id) &&
      known.has(edge.target_issue_id),
  );
}

/**
 * Exact TypeScript port of boardGraphLayers in internal/adapters/cli/board_graph.go.
 */
export function computeGraphLayers(
  nodes: readonly GraphNodeInput[],
  edges: readonly GraphEdgeInput[],
): Record<string, number> {
  const indegree = new Map<string, number>();
  const adjacency = new Map<string, string[]>();
  const known = new Set<string>();

  for (const node of nodes) {
    known.add(node.id);
    indegree.set(node.id, 0);
  }

  for (const edge of edges) {
    if (edge.type === "related_to") {
      continue;
    }
    if (
      !known.has(edge.source_issue_id) ||
      !known.has(edge.target_issue_id) ||
      edge.source_issue_id === edge.target_issue_id
    ) {
      continue;
    }
    let list = adjacency.get(edge.source_issue_id);
    if (!list) {
      list = [];
      adjacency.set(edge.source_issue_id, list);
    }
    list.push(edge.target_issue_id);
    indegree.set(
      edge.target_issue_id,
      (indegree.get(edge.target_issue_id) ?? 0) + 1,
    );
  }

  const layer: Record<string, number> = {};
  const visited = new Set<string>();
  const queue: string[] = [];

  for (const node of nodes) {
    if ((indegree.get(node.id) ?? 0) === 0) {
      layer[node.id] = 0;
      visited.add(node.id);
      queue.push(node.id);
    }
  }

  while (queue.length > 0) {
    const current = queue.shift()!;
    const currentLayer = layer[current] ?? 0;
    const neighbors = adjacency.get(current) ?? [];
    for (const neighbor of neighbors) {
      if (currentLayer + 1 > (layer[neighbor] ?? 0)) {
        layer[neighbor] = currentLayer + 1;
      }
      const nextIn = (indegree.get(neighbor) ?? 0) - 1;
      indegree.set(neighbor, nextIn);
      if (nextIn <= 0 && !visited.has(neighbor)) {
        visited.add(neighbor);
        queue.push(neighbor);
      }
    }
  }

  let maxLayer = 0;
  for (const value of Object.values(layer)) {
    if (value > maxLayer) {
      maxLayer = value;
    }
  }

  let hasLeftover = false;
  for (const node of nodes) {
    if (!visited.has(node.id)) {
      hasLeftover = true;
      break;
    }
  }

  if (hasLeftover) {
    maxLayer += 1;
    for (const node of nodes) {
      if (!visited.has(node.id)) {
        layer[node.id] = maxLayer;
      }
    }
  }

  return layer;
}

export function selectPreviewGraph(graph: NormalizedGraph): {
  nodes: GraphNodeInput[];
  edges: GraphEdgeInput[];
  seedId: string | null;
} {
  if (graph.nodes.length === 0) {
    return { nodes: [], edges: [], seedId: null };
  }
  const known = new Set(graph.nodes.map((node) => node.id));
  const seedId =
    graph.blockingNodes.find((id) => known.has(id)) ??
    graph.entryPoints.find((id) => known.has(id)) ??
    graph.nodes[0]!.id;

  const validEdges = filterValidEdges(graph.nodes, graph.edges);
  const neighbors = new Map<string, string[]>();
  const addNeighbor = (from: string, to: string) => {
    let list = neighbors.get(from);
    if (!list) {
      list = [];
      neighbors.set(from, list);
    }
    list.push(to);
  };
  for (const edge of validEdges) {
    addNeighbor(edge.source_issue_id, edge.target_issue_id);
    addNeighbor(edge.target_issue_id, edge.source_issue_id);
  }

  const selected = new Set<string>([seedId]);
  const queue: string[] = [seedId];
  while (queue.length > 0 && selected.size < 4) {
    const current = queue.shift()!;
    for (const next of neighbors.get(current) ?? []) {
      if (selected.has(next)) continue;
      selected.add(next);
      queue.push(next);
      if (selected.size >= 4) break;
    }
  }

  const nodes = graph.nodes.filter((node) => selected.has(node.id));
  const edges = validEdges.filter(
    (edge) =>
      selected.has(edge.source_issue_id) && selected.has(edge.target_issue_id),
  );
  return { nodes, edges, seedId };
}

export function layoutFullGraph(
  nodes: readonly GraphNodeInput[],
  edges: readonly GraphEdgeInput[],
): GraphLayout {
  if (nodes.length === 0) {
    return { width: 420, height: 90, nodes: [], edges: [], layers: {} };
  }

  const layers = computeGraphLayers(nodes, edges);
  const validEdges = filterValidEdges(nodes, edges);
  const inputOrder = new Map<string, number>();
  nodes.forEach((node, idx) => inputOrder.set(node.id, idx));

  let maxLayer = 0;
  const byLayer = new Map<number, GraphNodeInput[]>();
  for (const node of nodes) {
    const l = layers[node.id] ?? 0;
    if (l > maxLayer) maxLayer = l;
    let bucket = byLayer.get(l);
    if (!bucket) {
      bucket = [];
      byLayer.set(l, bucket);
    }
    bucket.push(node);
  }

  // Compute deterministic parent-epic group ranks from `contains` edges.
  const containsParent = new Map<string, string>();
  const nodeTypeById = new Map<string, string>();
  for (const node of nodes) {
    if (node.type) nodeTypeById.set(node.id, node.type.toLowerCase());
  }
  for (const edge of validEdges) {
    if (edge.type === "contains" && !containsParent.has(edge.target_issue_id)) {
      containsParent.set(edge.target_issue_id, edge.source_issue_id);
    }
  }
  const parentGroupRank = new Map<string, number>();
  for (const node of nodes) {
    let curr = node.id;
    let chosenEpic: string | null = nodeTypeById.get(curr) === "epic" ? curr : null;
    const seen = new Set<string>([curr]);
    while (containsParent.has(curr)) {
      const next = containsParent.get(curr)!;
      if (seen.has(next)) break;
      seen.add(next);
      curr = next;
      if (!chosenEpic && nodeTypeById.get(curr) === "epic") {
        chosenEpic = curr;
      }
    }
    const anchor = chosenEpic ?? curr;
    parentGroupRank.set(node.id, inputOrder.get(anchor) ?? Number.POSITIVE_INFINITY);
  }

  // Seed each layer sorted by parent-epic group then original order.
  for (const bucket of byLayer.values()) {
    bucket.sort((a, b) => {
      const ga = parentGroupRank.get(a.id) ?? Number.POSITIVE_INFINITY;
      const gb = parentGroupRank.get(b.id) ?? Number.POSITIVE_INFINITY;
      if (ga !== gb) return ga - gb;
      return (inputOrder.get(a.id) ?? 0) - (inputOrder.get(b.id) ?? 0);
    });
  }

  // Build weighted cross-layer adjacency for deterministic 2-pass barycenter ordering.
  interface NeighborRef {
    id: string;
    weight: number;
  }
  const preds = new Map<string, NeighborRef[]>();
  const succs = new Map<string, NeighborRef[]>();
  const addRef = (map: Map<string, NeighborRef[]>, key: string, ref: NeighborRef) => {
    let list = map.get(key);
    if (!list) {
      list = [];
      map.set(key, list);
    }
    list.push(ref);
  };
  for (const edge of validEdges) {
    const sl = layers[edge.source_issue_id] ?? 0;
    const tl = layers[edge.target_issue_id] ?? 0;
    if (sl === tl) continue;
    const weight = edge.type === "contains" ? 1.5 : 1;
    if (sl < tl) {
      addRef(preds, edge.target_issue_id, { id: edge.source_issue_id, weight });
      addRef(succs, edge.source_issue_id, { id: edge.target_issue_id, weight });
    } else if (edge.type === "related_to") {
      addRef(preds, edge.source_issue_id, { id: edge.target_issue_id, weight });
      addRef(succs, edge.target_issue_id, { id: edge.source_issue_id, weight });
    }
  }

  const normPos = new Map<string, number>();
  const writeLayerPositions = (bucket: GraphNodeInput[]) => {
    const len = bucket.length || 1;
    for (let i = 0; i < bucket.length; i += 1) {
      normPos.set(bucket[i]!.id, (i + 0.5) / len);
    }
  };
  for (const bucket of byLayer.values()) {
    writeLayerPositions(bucket);
  }

  const reorderLayer = (bucket: GraphNodeInput[], adjacency: Map<string, NeighborRef[]>) => {
    if (bucket.length <= 1) return;
    const scores = new Map<string, number>();
    for (const node of bucket) {
      const refs = adjacency.get(node.id);
      if (!refs || refs.length === 0) {
        scores.set(node.id, normPos.get(node.id) ?? 0.5);
        continue;
      }
      let weightedSum = 0;
      let weightTotal = 0;
      for (const ref of refs) {
        const pos = normPos.get(ref.id);
        if (pos === undefined) continue;
        weightedSum += pos * ref.weight;
        weightTotal += ref.weight;
      }
      scores.set(
        node.id,
        weightTotal > 0 ? weightedSum / weightTotal : (normPos.get(node.id) ?? 0.5),
      );
    }
    bucket.sort((a, b) => {
      const sa = scores.get(a.id) ?? 0.5;
      const sb = scores.get(b.id) ?? 0.5;
      if (Math.abs(sa - sb) > 1e-9) return sa - sb;
      const ga = parentGroupRank.get(a.id) ?? Number.POSITIVE_INFINITY;
      const gb = parentGroupRank.get(b.id) ?? Number.POSITIVE_INFINITY;
      if (ga !== gb) return ga - gb;
      return (inputOrder.get(a.id) ?? 0) - (inputOrder.get(b.id) ?? 0);
    });
    writeLayerPositions(bucket);
  };

  // Pass 1 (forward): align nodes to predecessor positions.
  for (let l = 1; l <= maxLayer; l += 1) {
    const bucket = byLayer.get(l);
    if (bucket) reorderLayer(bucket, preds);
  }
  // Pass 2 (backward): align nodes to successor positions.
  for (let l = maxLayer - 1; l >= 0; l -= 1) {
    const bucket = byLayer.get(l);
    if (bucket) reorderLayer(bucket, succs);
  }

  // Wrap any layer taller than FULL_MAX_PER_COLUMN into multiple columns.
  const columns: { layer: number; nodes: GraphNodeInput[] }[] = [];
  for (let l = 0; l <= maxLayer; l += 1) {
    const bucket = byLayer.get(l) ?? [];
    for (let i = 0; i < bucket.length; i += FULL_MAX_PER_COLUMN) {
      columns.push({
        layer: l,
        nodes: bucket.slice(i, i + FULL_MAX_PER_COLUMN),
      });
    }
  }

  const maxRows = Math.max(...columns.map((col) => col.nodes.length), 1);
  const contentHeight =
    maxRows * FULL_BOX_HEIGHT + (maxRows - 1) * FULL_ROW_GAP;
  const contentWidth =
    columns.length * FULL_BOX_WIDTH + (columns.length - 1) * FULL_COLUMN_GAP;

  const colIndexById = new Map<string, number>();
  columns.forEach((col, colIdx) => {
    for (const node of col.nodes) {
      colIndexById.set(node.id, colIdx);
    }
  });

  // Expand vertical/horizontal padding slightly if same-column or back edges exist.
  let hasBackEdge = false;
  let hasSameColEdge = false;
  for (const edge of validEdges) {
    const sc = colIndexById.get(edge.source_issue_id) ?? 0;
    const tc = colIndexById.get(edge.target_issue_id) ?? 0;
    if (tc < sc) hasBackEdge = true;
    if (tc === sc) hasSameColEdge = true;
  }

  const topExtra = hasBackEdge ? 32 : 0;
  const rightExtra = hasSameColEdge ? 28 : 0;
  const width = Math.max(320, FULL_PADDING * 2 + contentWidth + rightExtra);
  const height = FULL_PADDING * 2 + contentHeight + topExtra;

  const positionedNodes: PositionedNode[] = [];
  const byId = new Map<string, PositionedNode>();

  columns.forEach((col, colIdx) => {
    const colHeight =
      col.nodes.length * FULL_BOX_HEIGHT + (col.nodes.length - 1) * FULL_ROW_GAP;
    const startY = FULL_PADDING + topExtra + (contentHeight - colHeight) / 2;
    const x = FULL_PADDING + colIdx * (FULL_BOX_WIDTH + FULL_COLUMN_GAP);
    col.nodes.forEach((node, rowIdx) => {
      const y = startY + rowIdx * (FULL_BOX_HEIGHT + FULL_ROW_GAP);
      const positioned: PositionedNode = {
        ...node,
        x,
        y,
        width: FULL_BOX_WIDTH,
        height: FULL_BOX_HEIGHT,
        layer: col.layer,
        column: colIdx,
      };
      positionedNodes.push(positioned);
      byId.set(node.id, positioned);
    });
  });

  const positionedEdges: PositionedEdge[] = validEdges.map((edge, idx) => {
    const source = byId.get(edge.source_issue_id)!;
    const target = byId.get(edge.target_issue_id)!;
    const directed = edge.type !== "related_to";
    const { path, labelX, labelY } = routeColumnEdge(source, target);

    return {
      ...edge,
      key: `${edge.source_issue_id}::${edge.type}::${edge.target_issue_id}::${idx}`,
      sourceLabel: source.displayId || source.id,
      targetLabel: target.displayId || target.id,
      path,
      labelX,
      labelY,
      directed,
    };
  });

  return {
    width,
    height,
    nodes: positionedNodes,
    edges: positionedEdges,
    layers,
  };
}

export function layoutPreviewGraph(
  nodes: readonly GraphNodeInput[],
  edges: readonly GraphEdgeInput[],
): GraphLayout {
  if (nodes.length === 0) {
    return { width: 320, height: 90, nodes: [], edges: [], layers: {} };
  }

  const layers = computeGraphLayers(nodes, edges);
  const inputOrder = new Map<string, number>();
  nodes.forEach((n, i) => inputOrder.set(n.id, i));
  const ordered = [...nodes].sort((a, b) => {
    const la = layers[a.id] ?? 0;
    const lb = layers[b.id] ?? 0;
    if (la !== lb) return la - lb;
    return (inputOrder.get(a.id) ?? 0) - (inputOrder.get(b.id) ?? 0);
  });

  const rows: GraphNodeInput[][] = [];
  for (const node of ordered) {
    const layer = layers[node.id] ?? 0;
    const previous = rows[rows.length - 1];
    if (!previous || (layers[previous[0]!.id] ?? 0) !== layer || previous.length === 2) rows.push([node]);
    else previous.push(node);
  }

  const maxCols = Math.max(...rows.map((r) => r.length), 1);
  const width =
    PREVIEW_PADDING * 2 +
    maxCols * PREVIEW_BOX_WIDTH +
    (maxCols - 1) * PREVIEW_H_GAP;
  const height =
    PREVIEW_PADDING * 2 +
    rows.length * PREVIEW_BOX_HEIGHT +
    (rows.length - 1) * PREVIEW_V_GAP;

  const positionedNodes: PositionedNode[] = [];
  const byId = new Map<string, PositionedNode>();

  rows.forEach((row, rowIdx) => {
    const rowWidth =
      row.length * PREVIEW_BOX_WIDTH + (row.length - 1) * PREVIEW_H_GAP;
    const startX = (width - rowWidth) / 2;
    const y = PREVIEW_PADDING + rowIdx * (PREVIEW_BOX_HEIGHT + PREVIEW_V_GAP);
    row.forEach((node, colIdx) => {
      let x = startX + colIdx * (PREVIEW_BOX_WIDTH + PREVIEW_H_GAP);
      if (row.length === 1) {
        const incoming = edges.find(edge => edge.type === "blocks" && edge.target_issue_id === node.id);
        const source = incoming && byId.get(incoming.source_issue_id);
        if (source) x = source.x;
      }
      const positioned: PositionedNode = {
        ...node,
        x,
        y,
        width: PREVIEW_BOX_WIDTH,
        height: PREVIEW_BOX_HEIGHT,
        layer: layers[node.id] ?? 0,
        column: colIdx,
      };
      positionedNodes.push(positioned);
      byId.set(node.id, positioned);
    });
  });

  const validEdges = filterValidEdges(nodes, edges);
  const positionedEdges: PositionedEdge[] = validEdges.map((edge, idx) => {
    const source = byId.get(edge.source_issue_id)!;
    const target = byId.get(edge.target_issue_id)!;
    const directed = edge.type !== "related_to";
    let path: string;
    let labelX: number;
    let labelY: number;

    if (target.y > source.y) {
      const sx = source.x + source.width / 2;
      const sy = source.y + source.height;
      const tx = target.x + target.width / 2;
      const ty = target.y;
      const dy = Math.max(18, (ty - sy) * 0.5);
      path = `M ${sx} ${sy} C ${sx} ${sy + dy}, ${tx} ${ty - dy}, ${tx} ${ty}`;
      labelX = (sx + tx) / 2;
      labelY = (sy + ty) / 2 - 4;
    } else if (target.y === source.y) {
      const right = target.x > source.x;
      const sx = right ? source.x + source.width : source.x;
      const sy = source.y + source.height / 2;
      const tx = right ? target.x : target.x + target.width;
      const ty = target.y + target.height / 2;
      path = `M ${sx} ${sy} C ${(sx + tx) / 2} ${sy}, ${(sx + tx) / 2} ${ty}, ${tx} ${ty}`;
      labelX = (sx + tx) / 2;
      labelY = sy - 6;
    } else {
      const sx = source.x + source.width / 2;
      const sy = source.y;
      const tx = target.x + target.width / 2;
      const ty = target.y + target.height;
      const ctrlOffset = 40;
      path = `M ${sx} ${sy} C ${sx - ctrlOffset} ${sy}, ${tx - ctrlOffset} ${ty}, ${tx} ${ty}`;
      labelX = Math.min(sx, tx) - ctrlOffset + 4;
      labelY = (sy + ty) / 2;
    }

    return {
      ...edge,
      key: `${edge.source_issue_id}::${edge.type}::${edge.target_issue_id}::${idx}`,
      sourceLabel: source.displayId || source.id,
      targetLabel: target.displayId || target.id,
      path,
      labelX,
      labelY,
      directed,
    };
  });

  return { width, height, nodes: positionedNodes, edges: positionedEdges, layers };
}
