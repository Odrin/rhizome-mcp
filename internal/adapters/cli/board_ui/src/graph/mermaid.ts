import type { GraphEdgeInput } from "./layout";

export interface MermaidNodeInput {
  id: string;
  displayId?: string;
}

/**
 * Exact TypeScript port of mermaidNodeID in internal/adapters/cli/cli_issues.go.
 */
export function mermaidNodeID(node: MermaidNodeInput, index: number): string {
  let base = node.displayId ?? "";
  if (base === "") {
    base = node.id ?? "";
  }
  if (base === "") {
    return `node${index + 1}`;
  }
  let identifier = "";
  for (const ch of base) {
    const code = ch.codePointAt(0) ?? 0;
    if (
      (code >= 0x61 && code <= 0x7a) || // a-z
      (code >= 0x41 && code <= 0x5a) || // A-Z
      (code >= 0x30 && code <= 0x39) || // 0-9
      code === 0x5f // _
    ) {
      identifier += ch;
    } else {
      identifier += "_";
    }
  }
  if (identifier === "") {
    identifier = `node${index + 1}`;
  }
  const first = identifier.charCodeAt(0);
  if (first >= 0x30 && first <= 0x39) {
    identifier = `n${identifier}`;
  }
  return identifier;
}

/**
 * Exact TypeScript port of escapeMermaidValue in internal/adapters/cli/cli_issues.go.
 */
export function escapeMermaidValue(value: string): string {
  return value
    .replaceAll("\\", "\\\\")
    .replaceAll('"', '\\"')
    .replaceAll("\n", " ");
}

/**
 * Exact TypeScript port of renderMermaid in internal/adapters/cli/cli_issues.go.
 */
export function renderMermaid(
  nodes: readonly MermaidNodeInput[],
  edges: readonly GraphEdgeInput[],
): string {
  let output = "```mermaid\ngraph TD\n";
  const nodeIds = new Map<string, string>();
  nodes.forEach((node, index) => {
    const id = mermaidNodeID(node, index);
    nodeIds.set(node.id, id);
    const label = node.displayId && node.displayId !== "" ? node.displayId : node.id;
    output += `  ${id}["${escapeMermaidValue(label)}"]\n`;
  });
  for (const edge of edges) {
    const sourceId = nodeIds.get(edge.source_issue_id);
    const targetId = nodeIds.get(edge.target_issue_id);
    if (sourceId === undefined || targetId === undefined) {
      continue;
    }
    output += `  ${sourceId} -->|${escapeMermaidValue(edge.type)}| ${targetId}\n`;
  }
  output += "```\n";
  return output;
}
