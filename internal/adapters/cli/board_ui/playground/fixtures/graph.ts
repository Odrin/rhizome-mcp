import type { NormalizedGraph } from "../../src/graph/layout";

function makeGraph(
  partial: Partial<NormalizedGraph> & {
    nodes: NormalizedGraph["nodes"];
    edges: NormalizedGraph["edges"];
  },
): NormalizedGraph {
  return {
    entryPoints: partial.entryPoints ?? [],
    blockingNodes: partial.blockingNodes ?? [],
    summary: partial.summary ?? {
      nodeCount: partial.nodes.length,
      edgeCount: partial.edges.length,
      entryPointCount: partial.entryPoints?.length ?? 0,
      blockingNodeCount: partial.blockingNodes?.length ?? 0,
    },
    truncated: partial.truncated ?? false,
    truncationReason: partial.truncationReason ?? null,
    retainedNodeCount: partial.retainedNodeCount ?? partial.nodes.length,
    nodes: partial.nodes,
    edges: partial.edges,
  };
}

export function graphFixture(variant: string): NormalizedGraph {
  switch (variant) {
    case "empty":
      return makeGraph({ nodes: [], edges: [] });

    case "isolated":
      return makeGraph({
        nodes: [
          {
            id: "01ISO1",
            displayId: "ISSUE-1",
            title: "Standalone task",
            effectiveStatus: "ready",
            type: "task",
            priority: "medium",
          },
        ],
        edges: [],
        entryPoints: ["01ISO1"],
      });

    case "preview":
      return makeGraph({
        nodes: [
          { id: "n1", displayId: "ISSUE-1", title: "Payments epic", effectiveStatus: "open", type: "epic", priority: "high" },
          { id: "n2", displayId: "ISSUE-2", title: "Provider abstraction", effectiveStatus: "in_progress", type: "task", priority: "high" },
          { id: "n3", displayId: "ISSUE-3", title: "Webhook retries", effectiveStatus: "blocked", type: "task", priority: "critical" },
          { id: "n4", displayId: "ISSUE-4", title: "Invoice migration", effectiveStatus: "ready", type: "task", priority: "medium" },
          { id: "n5", displayId: "ISSUE-5", title: "API docs update", effectiveStatus: "ready", type: "task", priority: "low" },
          { id: "n6", displayId: "ISSUE-6", title: "Refund rounding bug", effectiveStatus: "review", type: "bug", priority: "high" },
        ],
        edges: [
          { source_issue_id: "n1", target_issue_id: "n2", type: "contains" },
          { source_issue_id: "n2", target_issue_id: "n3", type: "blocks" },
          { source_issue_id: "n1", target_issue_id: "n4", type: "contains" },
          { source_issue_id: "n1", target_issue_id: "n5", type: "contains" },
          { source_issue_id: "n3", target_issue_id: "n6", type: "related_to" },
        ],
        blockingNodes: ["n2"],
        entryPoints: ["n4", "n5"],
      });

    case "dependency":
      return makeGraph({
        nodes: [
          { id: "epic", displayId: "ISSUE-1", title: "Epic root", effectiveStatus: "open", type: "epic", priority: "high" },
          { id: "t1", displayId: "ISSUE-2", title: "Blocker issue", effectiveStatus: "in_progress", type: "task", priority: "critical" },
          { id: "t2", displayId: "ISSUE-3", title: "Dependent issue", effectiveStatus: "blocked", type: "task", priority: "medium" },
          { id: "t3", displayId: "ISSUE-4", title: "Duplicate issue", effectiveStatus: "review", type: "bug", priority: "low" },
        ],
        edges: [
          { source_issue_id: "epic", target_issue_id: "t1", type: "contains" },
          { source_issue_id: "t1", target_issue_id: "t2", type: "blocks" },
          { source_issue_id: "t1", target_issue_id: "t3", type: "related_to" },
          { source_issue_id: "t2", target_issue_id: "t3", type: "duplicates" },
        ],
        blockingNodes: ["t1"],
        entryPoints: ["t3"],
      });

    case "cycle":
      return makeGraph({
        nodes: [
          { id: "x", displayId: "ISSUE-20", title: "Cycle node A", effectiveStatus: "ready" },
          { id: "y", displayId: "ISSUE-21", title: "Cycle node B", effectiveStatus: "blocked" },
          { id: "z", displayId: "ISSUE-22", title: "Related cycle node", effectiveStatus: "ready" },
        ],
        edges: [
          { source_issue_id: "x", target_issue_id: "y", type: "contains" },
          { source_issue_id: "y", target_issue_id: "x", type: "blocks" },
          { source_issue_id: "x", target_issue_id: "z", type: "related_to" },
          { source_issue_id: "z", target_issue_id: "x", type: "related_to" },
        ],
      });

    case "barycenter":
      return makeGraph({
        nodes: [
          { id: "e1", displayId: "ISSUE-1", title: "Payments epic", effectiveStatus: "open", type: "epic", priority: "high" },
          { id: "e2", displayId: "ISSUE-2", title: "Auth epic", effectiveStatus: "open", type: "epic", priority: "high" },
          { id: "c2a", displayId: "ISSUE-3", title: "Auth child A", effectiveStatus: "ready", type: "task", priority: "medium" },
          { id: "c1a", displayId: "ISSUE-4", title: "Payments child A", effectiveStatus: "ready", type: "task", priority: "medium" },
          { id: "c2b", displayId: "ISSUE-5", title: "Auth child B", effectiveStatus: "blocked", type: "task", priority: "low" },
          { id: "c1b", displayId: "ISSUE-6", title: "Payments child B", effectiveStatus: "in_progress", type: "bug", priority: "critical" },
        ],
        edges: [
          { source_issue_id: "e1", target_issue_id: "c1a", type: "contains" },
          { source_issue_id: "e1", target_issue_id: "c1b", type: "contains" },
          { source_issue_id: "e2", target_issue_id: "c2a", type: "contains" },
          { source_issue_id: "e2", target_issue_id: "c2b", type: "contains" },
        ],
        entryPoints: ["c1a", "c2a"],
      });

    case "wide": {
      const nodes = [
        { id: "r", displayId: "ISSUE-1", title: "Parent epic", effectiveStatus: "open", type: "epic", priority: "high" },
        ...Array.from({ length: 9 }, (_, i) => ({
          id: `p${i + 1}`,
          displayId: `ISSUE-${i + 2}`,
          title: `Peer task ${i + 1} with longer descriptive title`,
          effectiveStatus: "ready",
          type: i % 3 === 0 ? "bug" : "task",
          priority: i % 4 === 0 ? "high" : "medium",
        })),
      ];
      const edges = Array.from({ length: 9 }, (_, i) => ({
        source_issue_id: "r",
        target_issue_id: `p${i + 1}`,
        type: "contains",
      }));
      return makeGraph({ nodes, edges, entryPoints: nodes.slice(1).map((n) => n.id) });
    }

    case "truncated":
      return makeGraph({
        nodes: [
          { id: "t1", displayId: "ISSUE-1", title: "Retained root", effectiveStatus: "ready", type: "task", priority: "high" },
          { id: "t2", displayId: "ISSUE-2", title: "Retained child", effectiveStatus: "blocked", type: "task", priority: "medium" },
        ],
        edges: [{ source_issue_id: "t1", target_issue_id: "t2", type: "blocks" }],
        entryPoints: ["t1", "01ABSENT-ENTRY-999"],
        summary: {
          nodeCount: 2,
          edgeCount: 1,
          entryPointCount: 2,
          blockingNodeCount: 1,
        },
        truncated: true,
        truncationReason: "node_limit",
        retainedNodeCount: 2,
      });

    case "large": {
      const nodes = Array.from({ length: 100 }, (_, i) => ({
        id: `L-${String(i + 1).padStart(3, "0")}`,
        displayId: `ISSUE-${i + 1}`,
        title: `Deterministic node ${String(i + 1).padStart(3, "0")}`,
        effectiveStatus: i % 5 === 0 ? "blocked" : i % 3 === 0 ? "in_progress" : "ready",
        type: i < 5 ? "epic" : i % 4 === 0 ? "bug" : "task",
        priority: i % 7 === 0 ? "critical" : i % 3 === 0 ? "high" : "medium",
      }));
      const edges = Array.from({ length: 90 }, (_, i) => ({
        source_issue_id: nodes[Math.floor(i / 3)]!.id,
        target_issue_id: nodes[i + 10]!.id,
        type: i % 4 === 0 ? "blocks" : "contains",
      }));
      return makeGraph({ nodes, edges });
    }

    default:
      return makeGraph({ nodes: [], edges: [] });
  }
}
