import { decodeIssueListPage, type IssueListItemDTO } from "./issues";
import type { GraphEdgeInput, GraphNodeInput, NormalizedGraph } from "../graph/layout";

export interface GraphScopeParams {
  epic?: string;
  root?: string;
  depth?: number;
  maxNodes?: number;
  includeTerminal?: boolean;
  includeHierarchy?: boolean;
  relationTypes?: string[];
}

export interface BoardGraphScopeDTO {
  kind: string;
  root_id: string;
  root_display_id: string;
  cross_boundary_incoming: number;
  cross_boundary_outgoing: number;
}

export interface BoardGraphAPIDTO {
  scope?: BoardGraphScopeDTO;
  root_issue_id?: string | null;
  nodes: IssueListItemDTO[];
  edges: GraphEdgeInput[];
  entry_points: string[];
  blocking_nodes: string[];
  summary: {
    node_count: number;
    edge_count: number;
    entry_point_count: number;
    blocking_node_count: number;
  };
  truncated: boolean;
  truncation_reason?: string | null;
  retained_node_count: number;
}

export type GraphFetchResult =
  | { notModified: true; etag: string | null }
  | { notModified: false; etag: string | null; data: BoardGraphAPIDTO };

export class GraphAPIError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = "GraphAPIError";
  }
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function nonEmpty(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

export function buildGraphQueryParams(params: GraphScopeParams): URLSearchParams {
  const query = new URLSearchParams();
  const epic = params.epic?.trim() ?? "";
  const root = params.root?.trim() ?? "";

  if (epic) {
    query.set("epic", epic);
  } else if (root) {
    query.set("root", root);
  }

  if (
    !epic &&
    typeof params.depth === "number" &&
    Number.isInteger(params.depth) &&
    params.depth >= 0 &&
    params.depth <= 5
  ) {
    query.set("depth", String(params.depth));
  }

  if (
    typeof params.maxNodes === "number" &&
    Number.isInteger(params.maxNodes) &&
    params.maxNodes >= 1
  ) {
    query.set("max_nodes", String(params.maxNodes));
  }

  if (params.includeTerminal === true) {
    query.set("include_terminal", "true");
  }
  if (params.includeHierarchy === false) {
    query.set("include_hierarchy", "false");
  }

  if (Array.isArray(params.relationTypes)) {
    const seen = new Set<string>();
    for (const raw of params.relationTypes) {
      const value = raw.trim();
      if (!value || seen.has(value)) continue;
      seen.add(value);
      query.append("relation_type", value);
    }
  }

  return query;
}

export function decodeBoardGraphAPI(value: unknown): BoardGraphAPIDTO {
  const root = asRecord(value);
  if (!root || !Array.isArray(root.nodes) || !Array.isArray(root.edges)) {
    throw new Error("invalid graph response");
  }

  const nodes = decodeIssueListPage({
    items: root.nodes,
    next_cursor: null,
    has_more: false,
  }).items;

  const edges: GraphEdgeInput[] = root.edges.map((raw) => {
    const edge = asRecord(raw);
    const source = edge ? nonEmpty(edge.source_issue_id) : "";
    const target = edge ? nonEmpty(edge.target_issue_id) : "";
    const type = edge ? nonEmpty(edge.type) : "";
    if (!source || !target || !type) {
      throw new Error("invalid graph edge");
    }
    return {
      source_issue_id: source,
      target_issue_id: target,
      type,
    };
  });

  const entryPoints = Array.isArray(root.entry_points)
    ? root.entry_points.map(nonEmpty).filter(Boolean)
    : [];
  const blockingNodes = Array.isArray(root.blocking_nodes)
    ? root.blocking_nodes.map(nonEmpty).filter(Boolean)
    : [];

  const rawSummary = asRecord(root.summary);
  const summary = {
    node_count:
      rawSummary &&
      typeof rawSummary.node_count === "number" &&
      Number.isFinite(rawSummary.node_count)
        ? rawSummary.node_count
        : nodes.length,
    edge_count:
      rawSummary &&
      typeof rawSummary.edge_count === "number" &&
      Number.isFinite(rawSummary.edge_count)
        ? rawSummary.edge_count
        : edges.length,
    entry_point_count:
      rawSummary &&
      typeof rawSummary.entry_point_count === "number" &&
      Number.isFinite(rawSummary.entry_point_count)
        ? rawSummary.entry_point_count
        : entryPoints.length,
    blocking_node_count:
      rawSummary &&
      typeof rawSummary.blocking_node_count === "number" &&
      Number.isFinite(rawSummary.blocking_node_count)
        ? rawSummary.blocking_node_count
        : blockingNodes.length,
  };

  let scope: BoardGraphScopeDTO | undefined;
  if (root.scope !== undefined && root.scope !== null) {
    const rawScope = asRecord(root.scope);
    if (!rawScope || typeof rawScope.kind !== "string" || !rawScope.kind.trim()) {
      throw new Error("invalid graph scope");
    }
    scope = {
      kind: rawScope.kind.trim(),
      root_id: typeof rawScope.root_id === "string" ? rawScope.root_id.trim() : "",
      root_display_id:
        typeof rawScope.root_display_id === "string"
          ? rawScope.root_display_id.trim()
          : "",
      cross_boundary_incoming:
        typeof rawScope.cross_boundary_incoming === "number" &&
        Number.isFinite(rawScope.cross_boundary_incoming)
          ? rawScope.cross_boundary_incoming
          : 0,
      cross_boundary_outgoing:
        typeof rawScope.cross_boundary_outgoing === "number" &&
        Number.isFinite(rawScope.cross_boundary_outgoing)
          ? rawScope.cross_boundary_outgoing
          : 0,
    };
  }

  return {
    ...(scope ? { scope } : {}),
    root_issue_id:
      typeof root.root_issue_id === "string" && root.root_issue_id.trim()
        ? root.root_issue_id.trim()
        : null,
    nodes,
    edges,
    entry_points: entryPoints,
    blocking_nodes: blockingNodes,
    summary,
    truncated: Boolean(root.truncated),
    truncation_reason:
      typeof root.truncation_reason === "string" && root.truncation_reason.trim()
        ? root.truncation_reason.trim()
        : null,
    retained_node_count:
      typeof root.retained_node_count === "number" &&
      Number.isFinite(root.retained_node_count)
        ? root.retained_node_count
        : nodes.length,
  };
}

export function normalizeBoardGraphAPI(dto: BoardGraphAPIDTO): NormalizedGraph {
  const nodes: GraphNodeInput[] = dto.nodes.map((raw) => ({
    id: raw.id,
    displayId: raw.display_id || raw.id,
    title: raw.title || raw.display_id || raw.id,
    effectiveStatus: raw.effective_status || raw.status || "open",
    ...(raw.type ? { type: raw.type } : {}),
    ...(raw.priority ? { priority: raw.priority } : {}),
  }));
  return {
    nodes,
    edges: dto.edges.map((edge) => ({
      source_issue_id: edge.source_issue_id,
      target_issue_id: edge.target_issue_id,
      type: edge.type,
    })),
    entryPoints: [...dto.entry_points],
    blockingNodes: [...dto.blocking_nodes],
    summary: {
      nodeCount: dto.summary.node_count,
      edgeCount: dto.summary.edge_count,
      entryPointCount: dto.summary.entry_point_count,
      blockingNodeCount: dto.summary.blocking_node_count,
    },
    truncated: dto.truncated,
    truncationReason: dto.truncation_reason ?? null,
    retainedNodeCount: dto.retained_node_count,
  };
}

export async function fetchScopedGraph(
  params: GraphScopeParams,
  etag?: string | null,
  signal?: AbortSignal,
): Promise<GraphFetchResult> {
  const query = buildGraphQueryParams(params).toString();
  const url = query ? `/api/graph?${query}` : "/api/graph";
  const headers: Record<string, string> = { Accept: "application/json" };
  if (typeof etag === "string" && etag.trim()) {
    headers["If-None-Match"] = etag.trim();
  }
  const response = await fetch(url, {
    cache: "no-store",
    headers,
    signal,
  });
  const nextEtag = response.headers.get("ETag") ?? response.headers.get("etag");
  if (response.status === 304) {
    return {
      notModified: true,
      etag: nextEtag ?? (typeof etag === "string" && etag.trim() ? etag.trim() : null),
    };
  }
  if (!response.ok) {
    let message = `Request failed (${response.status})`;
    try {
      const body = asRecord(await response.json());
      if (body && typeof body.error === "string" && body.error.trim()) {
        message = body.error.trim();
      }
    } catch {
      // Keep status fallback when body is not JSON.
    }
    throw new GraphAPIError(response.status, message);
  }
  return {
    notModified: false,
    etag: nextEtag,
    data: decodeBoardGraphAPI(await response.json()),
  };
}
